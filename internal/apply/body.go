package apply

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
)

// errPlaceholder says a body still holds a placeholder for an object no
// operation before it created, which the planner never writes.
var errPlaceholder = errors.New("a placeholder names no object created before it; please report it")

// withIDs replaces each placeholder in a body, {"$operation": N}, with the ID
// operation N's create gave, as ids holds them. It fails, with
// errPlaceholder, on a placeholder that names an operation ids hasn't got, or
// one that isn't as the planner writes it.
func withIDs(body json.RawMessage, ids map[int64]int64) (json.RawMessage, error) {
	v, err := decode(body)
	if err != nil {
		return nil, fmt.Errorf("the body isn't JSON: %w", err)
	}
	var walk func(any) (any, error)
	walk = func(v any) (any, error) {
		switch v := v.(type) {
		case map[string]any:
			if seq, ok, err := placeholder(v); err != nil {
				return nil, err
			} else if ok {
				id, done := ids[seq]
				if !done {
					return nil, fmt.Errorf("%w: operation %d", errPlaceholder, seq)
				}
				return json.Number(fmt.Sprint(id)), nil
			}
			for k, e := range v {
				w, err := walk(e)
				if err != nil {
					return nil, err
				}
				v[k] = w
			}
			return v, nil
		case []any:
			for i, e := range v {
				w, err := walk(e)
				if err != nil {
					return nil, err
				}
				v[i] = w
			}
			return v, nil
		}
		return v, nil
	}
	out, err := walk(v)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("write the body: %w", err)
	}
	return b, nil
}

// placeholders returns the operations a body's placeholders name.
func placeholders(body json.RawMessage) ([]int64, error) {
	v, err := decode(body)
	if err != nil {
		return nil, fmt.Errorf("the body isn't JSON: %w", err)
	}
	var out []int64
	var walk func(any) error
	walk = func(v any) error {
		switch v := v.(type) {
		case map[string]any:
			if seq, ok, err := placeholder(v); err != nil {
				return err
			} else if ok {
				out = append(out, seq)
				return nil
			}
			for _, k := range slices.Sorted(maps.Keys(v)) {
				if err := walk(v[k]); err != nil {
					return err
				}
			}
		case []any:
			for _, e := range v {
				if err := walk(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return out, walk(v)
}

// placeholder reads an object as a placeholder, {"$operation": N}, if it is
// one.
func placeholder(v map[string]any) (int64, bool, error) {
	raw, ok := v["$operation"]
	if !ok {
		return 0, false, nil
	}
	n, isNumber := raw.(json.Number)
	seq, err := n.Int64()
	if len(v) != 1 || !isNumber || err != nil || seq <= 0 {
		return 0, false, fmt.Errorf("%w: %v", errPlaceholder, v)
	}
	return seq, true, nil
}

// decode reads JSON with its numbers as they are written.
func decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("more than one JSON value")
	}
	return v, nil
}

// canonical writes a JSON value so that two that NetBox would take as the
// same write the same: numbers by their value, objects by their keys in
// order, and lists as the sets they are, since NetBox may give nested
// children, such as a front port's mappings, in another order than they
// were sent.
func canonical(v any) string {
	switch v := v.(type) {
	case map[string]any:
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%q:%s", k, canonical(v[k]))
		}
		b.WriteByte('}')
		return b.String()
	case []any:
		items := make([]string, len(v))
		for i, e := range v {
			items[i] = canonical(e)
		}
		slices.Sort(items)
		return "[" + strings.Join(items, ",") + "]"
	case json.Number:
		if r, ok := new(big.Rat).SetString(string(v)); ok {
			return r.RatString()
		}
		return string(v)
	case string:
		return fmt.Sprintf("%q", v)
	}
	return fmt.Sprint(v)
}

// matches reports whether NetBox's object, raw as an answer or a listing
// gives it, holds every field of body as body sets it: what a write of body
// leaves. Each field NetBox holds is written back as EncodeAPI writes it,
// references as IDs, before it is compared.
func matches(specs []*model.Spec, typ string, body, raw json.RawMessage) (bool, error) {
	spec := model.SpecOf(specs, typ)
	if spec == nil {
		return false, fmt.Errorf("%s has no spec", typ)
	}
	_, obj, err := spec.DecodeAPI(specs, raw)
	if err != nil {
		return false, err
	}
	var want map[string]json.RawMessage
	if err := json.Unmarshal(body, &want); err != nil {
		return false, fmt.Errorf("the body isn't a JSON object: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		val, ok := obj.Fields[name]
		if !ok {
			return false, nil
		}
		enc, err := spec.EncodeAPI(specs, map[string]model.Value{name: val}, nil)
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(enc, &got); err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		g, err := decode(got[name])
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		w, err := decode(want[name])
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		if canonical(g) != canonical(w) {
			return false, nil
		}
	}
	return true, nil
}
