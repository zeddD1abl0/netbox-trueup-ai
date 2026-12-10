package apply

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

// Message returns the changelog message every write of a plan carries, which
// names the plan and the person who applies it, and so approves it:
//
//	TrueUp plan 42 by alice
//
// The plan's number finds the rest in TrueUp: its run, its change reference,
// and what each write changed (history). The approver is as Approver gives
// them, with any character NetBox's changelog mustn't hold replaced with
// U+FFFD, and cut with an ellipsis to keep the message within what NetBox
// stores (netbox.CheckChangelogMessage).
func Message(planID int64, by audit.By) string {
	prefix := "TrueUp plan " + strconv.FormatInt(planID, 10) + " by "
	approver := []rune(clean(Approver(by)))
	room := netbox.MaxChangelogMessage - utf8.RuneCountInString(prefix)
	if len(approver) > room {
		approver = append(approver[:room-1], '…')
	}
	return prefix + string(approver)
}

// Approver names the person who applies a plan: the operating system user's
// name, or their ID, as uid 1000, where the system has no name for it; and
// under sudo, the user who ran sudo, as bob via sudo.
func Approver(by audit.By) string {
	a := by.Actor
	if a.SudoUser != "" || a.SudoUserID != "" {
		return orUID(a.SudoUser, a.SudoUserID) + " via sudo"
	}
	return orUID(a.Name, a.ID)
}

func orUID(name, id string) string {
	if name != "" {
		return name
	}
	return "uid " + id
}

// clean replaces invalid UTF-8, control characters, line breaks and
// bidirectional controls with U+FFFD: a user's name is the operating
// system's, which could hold any of them.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(s, string(unicode.ReplacementChar)))
}
