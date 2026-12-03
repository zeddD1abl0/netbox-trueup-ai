package netbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
)

// ObjectType is a NetBox model, such as dcim.devicetype, and the REST
// endpoint that lists it. The object model's specs (internal/model) say
// which TrueUp reads, and where.
type ObjectType struct {
	Name     string
	Endpoint string
	// Nested are the models NetBox writes along with an object of this type,
	// from fields that carry them, such as a front port template's mappings
	// to rear ports (dcim.porttemplatemapping, in rear_ports). A write in a
	// branch needs the branch to hold them too, or NetBox would write them to
	// main.
	Nested []string
}

// ReadCheck says whether the token may read one object type.
type ReadCheck struct {
	Type     ObjectType
	Readable bool
}

// CheckRead checks, for each type, whether the token may read it (see
// CanRead), and returns the results in the same order. If any can't be read,
// it checks the token again, so that a token that stopped working partway
// through, by expiring say, is reported as refused, not as lacking
// permissions. If any type fails, its error is returned, saying how many
// others failed too, instead of the results.
func (c *Client) CheckRead(ctx context.Context, types []ObjectType) ([]ReadCheck, error) {
	results := make([]ReadCheck, len(types))
	errs := make([]error, len(types))
	var wg sync.WaitGroup
	for i, t := range types {
		// The client's slots cap how many of these are in flight.
		wg.Go(func() {
			ok, err := c.CanRead(ctx, t.Endpoint)
			results[i], errs[i] = ReadCheck{Type: t, Readable: ok}, err
		})
	}
	wg.Wait()
	if err := failures(errs); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(results, func(r ReadCheck) bool { return !r.Readable }) {
		if _, err := c.checkToken(ctx); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// failures returns the first of errs that isn't nil, saying how many others
// failed too, or nil if none failed.
func failures(errs []error) error {
	var first error
	failed := 0
	for _, err := range errs {
		if err != nil {
			if first == nil {
				first = err
			}
			failed++
		}
	}
	switch {
	case failed > 2:
		return fmt.Errorf("%w (and %d other object types failed too)", first, failed-1)
	case failed == 2:
		return fmt.Errorf("%w (and 1 other object type failed too)", first)
	default:
		return first
	}
}

// WriteCheck says whether the token may add and change one object type, and
// for a client bound to a branch, whether the branch holds it.
type WriteCheck struct {
	Type ObjectType
	// CanAdd and CanChange say whether NetBox lets the token create objects of
	// the type, and change them (CanWrite).
	CanAdd, CanChange bool
	// Unbranched are, for a client bound to a branch, those of the type and
	// its Nested models that netbox-branching doesn't branch: TrueUp doesn't
	// write a type in a branch unless the branch holds them all, since NetBox
	// would write them to main. On main it is always empty.
	Unbranched []string
}

// Branched says whether the branch holds the type and its Nested models, as
// it always does on main.
func (w WriteCheck) Branched() bool { return len(w.Unbranched) == 0 }

// CheckWrite checks, for each type, whether the token may add and change it
// (see CanWrite), and for a client bound to a branch, whether the branch
// holds it, and returns the results in the same order. It writes nothing. If
// any type fails, its error is returned, saying how many others failed too,
// instead of the results.
func (c *Client) CheckWrite(ctx context.Context, types []ObjectType) ([]WriteCheck, error) {
	var branched map[string]bool
	if c.branch != nil {
		var err error
		if branched, err = c.branched(ctx); err != nil {
			return nil, err
		}
	}
	results := make([]WriteCheck, len(types))
	errs := make([]error, len(types))
	var wg sync.WaitGroup
	for i, t := range types {
		// The client's slots cap how many of these are in flight.
		wg.Go(func() {
			add, change, err := c.CanWrite(ctx, t.Endpoint)
			results[i] = WriteCheck{Type: t, CanAdd: add, CanChange: change}
			if c.branch != nil {
				results[i].Unbranched = unbranched(t, branched)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	if err := failures(errs); err != nil {
		return nil, err
	}
	return results, nil
}

// notFromNetBox reports whether the answer that made a request fail, whose
// header is h if it was read, didn't come from NetBox, which gives
// API-Version with every answer of its API: a proxy in front of it may answer
// OPTIONS itself. A gateway's error that a later attempt might not get, such
// as a 502 while NetBox restarts, says nothing of how it treats OPTIONS.
func notFromNetBox(h http.Header, err error) bool {
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.APIVersion == "" && !retryableStatus(se.StatusCode)
	}
	return h != nil && h.Get("API-Version") == ""
}

// CanWrite reports whether the token may add and change the objects at
// endpoint, without writing: it asks with OPTIONS, which needs no permission
// but an authenticated user's, and NetBox's answer lists, as actions, POST
// only if the token may add the objects, and PUT only if it may change them
// (BulkOperationMetadata.determine_actions in netbox/netbox/api/metadata.py).
// Either needs the permission on the model and a token whose write_enabled
// is on (TokenPermissions in netbox/netbox/api/authentication.py). A
// permission with constraints counts as one, although the token may then
// write only some objects, as CanRead counts one.
func (c *Client) CanWrite(ctx context.Context, endpoint string) (add, change bool, err error) {
	if err := checkEndpoint(endpoint); err != nil {
		return false, false, fmt.Errorf("OPTIONS %q: %w", endpoint, err)
	}
	var meta struct {
		Actions json.RawMessage `json:"actions"`
	}
	if h, err := c.read(ctx, http.MethodOptions, endpoint, nil, &meta); err != nil {
		if notFromNetBox(h, err) {
			return false, false, fmt.Errorf("%w; anything in front of NetBox must pass OPTIONS on to it", err)
		}
		return false, false, err
	}
	if len(meta.Actions) == 0 {
		return false, false, nil // no actions at all, as NetBox leaves them out
	}
	var actions map[string]json.RawMessage // nil for null
	if err := json.Unmarshal(meta.Actions, &actions); err != nil {
		return false, false, fmt.Errorf("OPTIONS %s: the answer's actions aren't a JSON object: %w", endpoint, err)
	}
	_, add = actions[http.MethodPost]
	_, change = actions[http.MethodPut]
	return add, change, nil
}
