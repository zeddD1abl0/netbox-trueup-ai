package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

func TestCheckLinks(t *testing.T) {
	t.Parallel()
	a := store.Link{ID: 1, NetBoxURL: "https://netbox.example.com", ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: fileA, Object: `{"model":"A"}`, LinkedAt: linkAt}
	b := store.Link{ID: 2, NetBoxURL: "https://netbox.example.com", ObjectType: "dcim.devicetype", Follows: store.Follows{Source: "lib", Path: "b.yaml"}, Object: `{"model":"B"}`, RequestedAt: linkAt}
	with := func(l store.Link, f func(*store.Link)) store.Link {
		f(&l)
		return l
	}
	if err := store.CheckLinks([]store.Link{b, a}, []store.Link{a, b}); err != nil {
		t.Errorf("CheckLinks of the links read, in another order = %v", err)
	}
	if err := store.CheckLinks(nil, nil); err != nil {
		t.Errorf("CheckLinks of none = %v", err)
	}
	// The same time in another zone is the same time.
	if err := store.CheckLinks([]store.Link{with(a, func(l *store.Link) { l.LinkedAt = linkAt.In(time.FixedZone("x", 3600)) })}, []store.Link{a}); err != nil {
		t.Errorf("CheckLinks of a time in another zone = %v", err)
	}
	for _, tt := range []struct {
		name          string
		read, current []store.Link
	}{
		{"one removed", []store.Link{a, b}, []store.Link{a}},
		{"one added", []store.Link{a}, []store.Link{a, b}},
		{"one replaced", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.ID = 3 })}},
		{"its type", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.ObjectType = "dcim.manufacturer" })}},
		{"its object linked", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.NetBoxID = 4 })}},
		{"what it follows", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.Follows = store.Follows{} })}},
		{"its identity", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.Object = `{"model":"A2"}` })}},
		{"a request linked", []store.Link{b}, []store.Link{with(b, func(l *store.Link) { l.NetBoxID, l.LinkedAt = 5, linkAt.Add(time.Second) })}},
		{"relinked", []store.Link{a}, []store.Link{with(a, func(l *store.Link) { l.LinkedAt = linkAt.Add(time.Second) })}},
		{"requested again", []store.Link{b}, []store.Link{with(b, func(l *store.Link) { l.RequestedAt = linkAt.Add(time.Second) })}},
	} {
		if err := store.CheckLinks(tt.read, tt.current); !errors.Is(err, store.ErrLinksChanged) {
			t.Errorf("%s: CheckLinks = %v, want ErrLinksChanged", tt.name, err)
		}
	}
}
