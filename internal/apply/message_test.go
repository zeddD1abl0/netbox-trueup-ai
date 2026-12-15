package apply

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

func by(name, id, sudoUser, sudoID string) audit.By {
	return audit.By{
		Actor:   audit.Actor{Kind: audit.OSUser, Name: name, ID: id, SudoUser: sudoUser, SudoUserID: sudoID, Host: "test-host"},
		Through: audit.CommandLine,
	}
}

func TestMessage(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 300)
	room := netbox.MaxChangelogMessage - len("TrueUp plan 42 by ")
	for _, tt := range []struct {
		by   audit.By
		want string
	}{
		{by("alice", "1000", "", ""), "TrueUp plan 42 by alice"},
		{by("", "1000", "", ""), "TrueUp plan 42 by uid 1000"},
		{by("root", "0", "bob", "1001"), "TrueUp plan 42 by bob via sudo"},
		{by("root", "0", "", "1001"), "TrueUp plan 42 by uid 1001 via sudo"},
		{by("a\nb\u202ec\x00d\xffe", "1000", "", ""), "TrueUp plan 42 by a\ufffdb\ufffdc\ufffdd\ufffde"},
		{by(long, "1000", "", ""), "TrueUp plan 42 by " + long[:2*(netbox.MaxChangelogMessage-len("TrueUp plan 42 by ")-1)] + "…"},
		// A name that fits exactly isn't cut; one character more is.
		{by(strings.Repeat("a", room), "1000", "", ""), "TrueUp plan 42 by " + strings.Repeat("a", room)},
		{by(strings.Repeat("a", room+1), "1000", "", ""), "TrueUp plan 42 by " + strings.Repeat("a", room-1) + "…"},
	} {
		got := Message(42, tt.by)
		if got != tt.want {
			t.Errorf("Message(42, %q) = %q, want %q", tt.by.Actor.Name, got, tt.want)
		}
		if err := netbox.CheckChangelogMessage(got); err != nil {
			t.Errorf("Message(42, %q) = %q, which NetBox mustn't hold: %v", tt.by.Actor.Name, got, err)
		}
	}
}

// Every message, whatever the user's names, is one NetBox holds, and names
// the plan.
func FuzzChangelogMessage(f *testing.F) {
	f.Add(int64(42), "alice", "1000", "", "")
	f.Add(int64(1), "root", "0", "bob\u2028", "1001")
	f.Add(int64(9_223_372_036_854_775_807), strings.Repeat("\u202e", 300), "", "", "")
	f.Fuzz(func(t *testing.T, plan int64, name, id, sudoUser, sudoID string) {
		if plan <= 0 {
			return
		}
		got := Message(plan, by(name, id, sudoUser, sudoID))
		if err := netbox.CheckChangelogMessage(got); err != nil {
			t.Fatalf("Message = %q, which NetBox mustn't hold: %v", got, err)
		}
		if !strings.HasPrefix(got, "TrueUp plan ") || utf8.RuneCountInString(got) > netbox.MaxChangelogMessage {
			t.Fatalf("Message = %q", got)
		}
	})
}

// An error is recorded as text PostgreSQL holds, and never as nothing.
func TestErrorText(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ err, want string }{
		{"refused", "refused"},
		{"a\x00b\xffc", "a\ufffdb\ufffdc"},
		{"", "failed"},
	} {
		if got := errorText(errors.New(tt.err)); got != tt.want {
			t.Errorf("errorText(%q) = %q, want %q", tt.err, got, tt.want)
		}
	}
}
