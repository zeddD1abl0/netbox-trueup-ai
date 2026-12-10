package store_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

func TestCheckStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind, result string
		want               string
		applying           bool
	}{
		{name: "a create not reached", kind: "create"},
		{name: "an update not reached", kind: "update"},
		{name: "a link", kind: "link", want: "plan 1: operation 2 is a link, which writes nothing to NetBox"},
		{name: "a write started", kind: "create", result: store.OpStarted, want: "plan 1's operation 2 is started already", applying: true},
		{name: "a write done", kind: "update", result: store.OpSucceeded, want: "plan 1's operation 2 is succeeded already", applying: true},
	} {
		err := store.CheckStart(1, c.kind, c.result, 2)
		if (c.want == "") != (err == nil) || err != nil && (!strings.Contains(err.Error(), c.want) || errors.Is(err, store.ErrNotApplying) != c.applying) {
			t.Errorf("%s: CheckStart = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestCheckDone(t *testing.T) {
	t.Parallel()
	started := store.PlanOperation{Seq: 2, Kind: "create", Result: store.OpStarted, EventID: 7}
	completes := &audit.Event{Completes: 7}
	for _, c := range []struct {
		name     string
		op       store.PlanOperation
		done     store.WriteDone
		want     string
		applying bool
	}{
		{name: "a write started", op: started, done: store.WriteDone{Seq: 2, Result: store.OpSucceeded, WrittenID: 9, Event: completes}},
		{name: "a write not sent", op: store.PlanOperation{Seq: 2, Kind: "update"}, done: store.WriteDone{Seq: 2, Result: store.OpStale}},
		{
			name: "a write started, with no event", op: started, done: store.WriteDone{Seq: 2, Result: store.OpSucceeded},
			want: "plan 1's operation 2 was started, so its result completes its event, 7", applying: true,
		},
		{
			name: "a write not started, with an event", op: store.PlanOperation{Seq: 2, Kind: "update"}, done: store.WriteDone{Seq: 2, Result: store.OpStale, Event: completes},
			want: "plan 1's operation 2 wasn't started, so its result completes no event", applying: true,
		},
		{
			name: "a write done already", op: store.PlanOperation{Seq: 2, Kind: "create", Result: store.OpSucceeded}, done: store.WriteDone{Seq: 2, Result: store.OpSucceeded},
			want: "plan 1's operation 2 is succeeded already", applying: true,
		},
		{
			name: "an update that made an object",
			op:   store.PlanOperation{Seq: 2, Kind: "update", Result: store.OpStarted, EventID: 7}, done: store.WriteDone{Seq: 2, Result: store.OpSucceeded, WrittenID: 9, Event: completes},
			want: "plan 1: operation 2 is a update, which writes no new object",
		},
	} {
		err := store.CheckDone(1, c.op, c.done)
		if (c.want == "") != (err == nil) || err != nil && (!strings.Contains(err.Error(), c.want) || errors.Is(err, store.ErrNotApplying) != c.applying) {
			t.Errorf("%s: CheckDone = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestReverting(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	file := store.Follows{Source: "lib", Path: "device-types/Huawei/NE8000-X8.yaml"}
	linked := store.Link{ID: 3, NetBoxID: 11, Follows: file, RequestedAt: at, LinkedAt: at.Add(time.Hour), BranchSchemaID: "lab00001"}
	for _, c := range []struct {
		name   string
		link   store.Link
		want   store.Link
		remove bool
	}{
		{name: "a request linked", link: linked, want: store.Link{ID: 3, Follows: file, RequestedAt: at}},
		{name: "a link made with no request", link: func() store.Link { l := linked; l.RequestedAt = time.Time{}; return l }(), remove: true},
		{name: "a request that follows NetBox now", link: func() store.Link { l := linked; l.Follows = store.Follows{}; return l }(), remove: true},
	} {
		back, remove := store.Reverting(c.link)
		if remove != c.remove || !remove && !cmp.Equal(c.want, back) {
			t.Errorf("%s: Reverting = %+v, %t; want %+v, %t", c.name, back, remove, c.want, c.remove)
		}
	}
}
