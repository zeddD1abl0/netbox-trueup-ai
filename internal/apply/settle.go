package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// errStop ends a listing early.
var errStop = errors.New("stop")

// readError is a failure to read NetBox, which may pass, unlike an answer
// that can't be settled by, which won't.
type readError struct{ err error }

// passes says whether a failure to read NetBox may pass, so that reading
// again may settle a write: any but an answer from NetBox itself that will be
// the same next time, such as 400 for a filter naming an object NetBox
// hasn't got, which a parent deleted since gives, or one made in a branch
// deleted since. NetBox busy or failing (408, 429, 5xx), or refusing the
// token (401, 403), which its operator can put right, may pass, as may an
// answer from something in front of it.
func passes(err error) bool {
	var se *netbox.StatusError
	if !errors.As(err, &se) || !se.FromNetBox() {
		return true
	}
	switch se.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}
	return se.StatusCode < 400 || se.StatusCode >= 500
}

func (e readError) Error() string { return e.err.Error() }
func (e readError) Unwrap() error { return e.err }

// settle reads NetBox to tell what became of writes whose outcome was
// uncertain, sent together, with their bodies as sent and, for an update,
// the ETag it sent (or "" where it isn't known): a create made shows in a
// listing by a uniqueness rule's fields, holding what was sent; an update
// not made leaves the object's ETag as it was, and one made leaves the
// object holding what was sent. A batch is made whole or not at all, so one
// that shows otherwise is uncertain throughout. With strict, a failure to
// read NetBox is returned; otherwise it leaves the write uncertain, as an
// answer that can't be settled by always does.
func (ex *execution) settle(ctx context.Context, ops []store.PlanOperation, bodies []json.RawMessage, etag string, strict bool) ([]settled, error) {
	out := make([]settled, len(ops))
	for i, op := range ops {
		t, err := ex.typ(op)
		if err != nil {
			return nil, err
		}
		var s settled
		switch op.Kind {
		case "create":
			s, err = ex.settleCreate(ctx, t, op, bodies[i])
		case "update":
			s, err = ex.settleUpdate(ctx, t, op, bodies[i], etag)
		default:
			return nil, fmt.Errorf("operation %d is a %s, which sends nothing to settle; please report it", op.Seq, op.Kind)
		}
		var rerr readError
		switch {
		case err == nil:
		case !errors.As(err, &rerr):
			s = settled{result: store.OpUncertain, note: "NetBox's answer couldn't settle it: " + errorText(err)}
		case strict:
			return nil, fmt.Errorf("settle operation %d: %w", op.Seq, err)
		default:
			s = settled{result: store.OpUncertain, note: "NetBox couldn't be read to settle it: " + errorText(err)}
		}
		out[i] = s
	}
	return batchSettled(ops, out), nil
}

// batchSettled is the outcome of writes sent together, as each was settled: a
// batch is made whole or not at all, so one that NetBox shows some of made
// and some not is uncertain throughout, and one some of which couldn't be
// settled is uncertain throughout too, each keeping what was found of it.
func batchSettled(ops []store.PlanOperation, out []settled) []settled {
	mixed, unsettled := false, int64(0)
	for i, s := range out {
		mixed = mixed || s.result != out[0].result
		if s.result == store.OpUncertain && unsettled == 0 {
			unsettled = ops[i].Seq
		}
	}
	if !mixed {
		return out
	}
	for j, s := range out {
		switch {
		case unsettled == 0:
			out[j] = settled{result: store.OpUncertain, note: "NetBox shows some of the batch made and some not, though it makes a batch whole or not at all"}
		case s.result != store.OpUncertain:
			out[j] = settled{result: store.OpUncertain, note: fmt.Sprintf("%s, but operation %d of its batch couldn't be settled, and NetBox makes a batch whole or not at all", s.note, unsettled)}
		}
	}
	return out
}

// settleCreate looks for the object a create would have made, by the
// fields of each of its type's uniqueness rules that the body sets: the
// first that finds one settles it, and only none finding any is not made.
func (ex *execution) settleCreate(ctx context.Context, t netbox.ObjectType, op store.PlanOperation, body json.RawMessage) (settled, error) {
	spec := model.SpecOf(ex.a.Specs, op.ObjectType)
	if spec == nil {
		return settled{result: store.OpUncertain, note: op.ObjectType + " has no spec to settle it by"}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return settled{}, fmt.Errorf("its body isn't a JSON object: %w", err)
	}
	looked := false
	var answer error
	for _, u := range spec.Unique {
		q, ok := uniqueQuery(spec, u, fields)
		if !ok {
			continue
		}
		looked = true
		var found []json.RawMessage
		err := ex.a.NetBox.List(ctx, t.Endpoint, q, func(raw json.RawMessage) error {
			found = append(found, raw)
			if len(found) > 1 {
				return errStop
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStop) {
			err = fmt.Errorf("look for the %s: %w", op.ObjectType, err)
			if passes(err) {
				return settled{}, readError{err}
			}
			// Another rule may find it.
			answer = err
			continue
		}
		switch len(found) {
		case 0:
			// Another rule may find it, if NetBox keeps a value otherwise
			// than it was sent.
			continue
		case 1:
			ok, err := matches(ex.a.Specs, op.ObjectType, body, found[0])
			if err != nil {
				return settled{}, err
			}
			if !ok {
				return settled{result: store.OpUncertain, note: "NetBox has such an object, but not as it was sent"}, nil
			}
			w, err := writtenOf(found[0])
			if err != nil {
				return settled{}, err
			}
			return settled{result: store.OpSucceeded, written: w, note: "NetBox has it, as it was sent"}, nil
		default:
			return settled{result: store.OpUncertain, note: "NetBox has more than one such object"}, nil
		}
	}
	switch {
	case answer != nil:
		return settled{}, answer
	case !looked:
		return settled{result: store.OpUncertain, note: "the body sets no fields NetBox keeps unique, to look for it by"}, nil
	}
	return settled{result: store.OpNotMade, note: "NetBox has no such object"}, nil
}

// uniqueQuery is a listing's filters for the fields of a uniqueness rule, as
// a body sets them: a reference by its ID, as field_id, and text and numbers
// as they are. It says false if the body leaves a field out, or null.
func uniqueQuery(spec *model.Spec, u model.Unique, fields map[string]json.RawMessage) (url.Values, bool) {
	q := url.Values{}
	for _, name := range u.Fields {
		f := spec.Field(name)
		raw, ok := fields[name]
		if f == nil || !ok {
			return nil, false
		}
		v, err := decode(raw)
		if err != nil {
			return nil, false
		}
		switch x := v.(type) {
		case string:
			if f.Kind == model.KindReference {
				return nil, false
			}
			q.Set(name, x)
		case json.Number:
			if f.Kind == model.KindReference {
				q.Set(name+"_id", x.String())
			} else {
				q.Set(name, x.String())
			}
		default:
			return nil, false
		}
	}
	return q, true
}

// settleUpdate reads the object an update would have changed.
func (ex *execution) settleUpdate(ctx context.Context, t netbox.ObjectType, op store.PlanOperation, body json.RawMessage, etag string) (settled, error) {
	raw, found, err := ex.read(ctx, ex.a.NetBox, t, op.NetBoxID)
	if err != nil {
		if passes(err) {
			return settled{}, readError{err}
		}
		return settled{}, err
	}
	if !found {
		return settled{result: store.OpUncertain, note: "NetBox no longer has the object"}, nil
	}
	now, err := netbox.ETagOf(raw)
	if err != nil {
		return settled{}, fmt.Errorf("%s #%d: %w", op.ObjectType, op.NetBoxID, err)
	}
	if etag != "" && now == etag {
		return settled{result: store.OpNotMade, note: "NetBox shows the object unchanged"}, nil
	}
	ok, err := matches(ex.a.Specs, op.ObjectType, body, raw)
	if err != nil {
		return settled{}, err
	}
	if !ok {
		return settled{result: store.OpUncertain, note: "NetBox shows the object changed, but not as it was sent"}, nil
	}
	return settled{result: store.OpSucceeded, written: netbox.Written{ID: op.NetBoxID, ETag: now, Object: raw}, note: "NetBox shows the object as it was sent"}, nil
}

// writtenOf is an object NetBox holds, as a write that made it would have
// given it.
func writtenOf(raw json.RawMessage) (netbox.Written, error) {
	var obj struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj.ID <= 0 {
		return netbox.Written{}, errors.New("NetBox gave an object without an ID")
	}
	etag, err := netbox.ETagOf(raw)
	if err != nil {
		return netbox.Written{}, err
	}
	return netbox.Written{ID: obj.ID, ETag: etag, Object: raw}, nil
}
