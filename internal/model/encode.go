package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Resolve gives what to write in place of a reference that has no NetBox ID
// yet: the ID of the object it refers to, or for an object a plan creates
// before it, a placeholder that the plan's executor replaces with the ID the
// create returns (docs/adr/0040-plan-in-runs-against-main-or-a-branch.md).
// It fails if the reference refers to nothing it can name.
type Resolve func(Reference) (json.RawMessage, error)

// EncodeAPI writes fields, the values of some of the fields of an object of
// s's type and of its nested collections, as a JSON object NetBox's REST API
// takes in a POST or a PATCH: the inverse of DecodeAPI. Fields come in the
// order of s's, then nested collections, each child encoded as its spec
// says; values as NetBox reads them:
//
//   - strings, integers and booleans as they are, decimals as JSON numbers in
//     their exact text, dates as YYYY-MM-DD, sets as lists;
//   - a choice as its value, and the blank choice of a nullable field as
//     null, which is how NetBox's own import stores it;
//   - a reference as its object's NetBox ID, a generic one in the two fields
//     that carry it, and one without an ID as resolve gives it.
//
// It refuses a field s doesn't describe, a read-only one, a collection with
// an endpoint of its own (whose children are written apart), and a value of
// the wrong kind or that JSON can't carry exactly, such as text that isn't
// UTF-8. It doesn't validate values: Field.Validate does.
func (s *Spec) EncodeAPI(specs []*Spec, fields map[string]Value, resolve Resolve) (json.RawMessage, error) {
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if s.Field(name) == nil && s.Collection(name) == nil {
			return nil, fmt.Errorf("%s: %s isn't one of its fields", s.Type, name)
		}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	put := func(name string, raw []byte) {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		b.Write(quote(name))
		b.WriteByte(':')
		b.Write(raw)
	}
	for i := range s.Fields {
		f := &s.Fields[i]
		v, ok := fields[f.Name]
		if !ok {
			continue
		}
		if f.ReadOnly {
			return nil, fmt.Errorf("%s: %s is read-only", s.Type, f.Name)
		}
		if f.Kind == KindReference && f.Ref != nil && f.Ref.Shape == ShapeTypeAndID {
			typ, id, err := f.encodeTypeAndID(v, resolve)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", s.Type, f.Name, err)
			}
			put(f.Ref.TypeField, typ)
			put(f.Ref.IDField, id)
			continue
		}
		raw, err := f.encodeValue(v, resolve)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", s.Type, f.Name, err)
		}
		put(f.Name, raw)
	}
	for i := range s.Children {
		col := &s.Children[i]
		v, ok := fields[col.Name]
		if !ok {
			continue
		}
		raw, err := encodeNested(specs, col, v, resolve)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Type, err)
		}
		put(col.Name, raw)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// encodeNested writes a nested collection's children as a list, each as
// its spec says.
func encodeNested(specs []*Spec, col *Collection, v Value, resolve Resolve) ([]byte, error) {
	if !col.Nested {
		return nil, fmt.Errorf("%s: has an endpoint of its own, so its children are written apart", col.Name)
	}
	children, ok := v.(Children)
	if !ok {
		return nil, fmt.Errorf("%s: is %s, not children", col.Name, kindOf(v))
	}
	cs := SpecOf(specs, col.Type)
	if cs == nil {
		return nil, fmt.Errorf("%s: holds a %s, which has no spec", col.Name, col.Type)
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for i, c := range children {
		if c.Type != cs.Type {
			return nil, fmt.Errorf("%s[%d]: is a %s, not a %s", col.Name, i, c.Type, cs.Type)
		}
		raw, err := cs.EncodeAPI(specs, c.Fields, resolve)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", col.Name, i, err)
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(raw)
	}
	b.WriteByte(']')
	return b.Bytes(), nil
}

// encodeValue writes one value of field f.
func (f *Field) encodeValue(v Value, resolve Resolve) ([]byte, error) {
	switch {
	case v == nil:
		return nil, errors.New("has no value")
	case v.Kind() == KindNull:
		if !f.Nullable {
			return nil, errors.New("can't be null")
		}
		return []byte("null"), nil
	case v.Kind() != f.Kind:
		return nil, fmt.Errorf("is %s, not %s", v.Kind().withArticle(), f.Kind.withArticle())
	}
	switch v := v.(type) {
	case String:
		return encodeString(string(v))
	case Integer:
		return strconv.AppendInt(nil, int64(v), 10), nil
	case Boolean:
		return strconv.AppendBool(nil, bool(v)), nil
	case Decimal:
		return []byte(v.String()), nil
	case Date:
		return v.MarshalJSON()
	case Choice:
		if v == "" && f.Nullable {
			return []byte("null"), nil
		}
		return encodeString(string(v))
	case Reference:
		if err := f.checkRefType(v); err != nil {
			return nil, err
		}
		if v.ID != 0 {
			return encodeID(v.ID)
		}
		return resolved(v, resolve)
	case Set:
		if f.Elem == nil {
			return nil, errors.New("has no element type")
		}
		var b bytes.Buffer
		b.WriteByte('[')
		for i, e := range v {
			raw, err := f.Elem.encodeValue(e, resolve)
			if err != nil {
				return nil, fmt.Errorf("element %d %w", i, err)
			}
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(raw)
		}
		b.WriteByte(']')
		return b.Bytes(), nil
	}
	return nil, fmt.Errorf("is %s, which TrueUp doesn't write to NetBox", v.Kind().withArticle())
}

// encodeTypeAndID writes a generic reference as the two fields that carry
// it: both null, or its type and its ID.
func (f *Field) encodeTypeAndID(v Value, resolve Resolve) (typ, id []byte, err error) {
	switch v := v.(type) {
	case nil:
		return nil, nil, errors.New("has no value")
	case Null:
		if !f.Nullable {
			return nil, nil, errors.New("can't be null")
		}
		return []byte("null"), []byte("null"), nil
	case Reference:
		if err := f.checkRefType(v); err != nil {
			return nil, nil, err
		}
		if typ, err = encodeString(v.Type); err != nil {
			return nil, nil, err
		}
		if v.ID != 0 {
			id, err = encodeID(v.ID)
		} else {
			id, err = resolved(v, resolve)
		}
		return typ, id, err
	default:
		return nil, nil, fmt.Errorf("is %s, not a reference", v.Kind().withArticle())
	}
}

// checkRefType checks that f can refer to r's type.
func (f *Field) checkRefType(r Reference) error {
	if f.Ref == nil || !slices.Contains(f.Ref.Types, r.Type) {
		return fmt.Errorf("refers to a %s, which it can't", quoteShort(r.Type))
	}
	return nil
}

// resolved is what resolve gives for a reference without an ID, which must
// be a JSON value.
func resolved(r Reference, resolve Resolve) ([]byte, error) {
	if resolve == nil {
		return nil, fmt.Errorf("refers to %s, which has no NetBox ID", r)
	}
	raw, err := resolve(r)
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("refers to %s, which was resolved to something that isn't JSON", r)
	}
	return raw, nil
}

// encodeID writes a NetBox ID.
func encodeID(id int64) ([]byte, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%d isn't an ID", id)
	}
	return strconv.AppendInt(nil, id, 10), nil
}

// encodeString writes s as a JSON string, exactly: it refuses text that
// isn't UTF-8, which encoding/json would change, and leaves <, > and &
// unescaped.
func encodeString(s string) ([]byte, error) {
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("%s isn't UTF-8", quoteShort(s))
	}
	return quote(s), nil
}

// quote writes a string that is UTF-8 as JSON.
func quote(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	// Encoding a string can't fail.
	_ = enc.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// kindOf describes v's kind, or says it has none.
func kindOf(v Value) string {
	if v == nil {
		return "unset"
	}
	return v.Kind().withArticle()
}
