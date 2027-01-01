// Package agent holds the one rule every layer shares about agent names:
// what a valid name looks like. A name identifies who is connected (auth
// binds it to the token), who a task is for and who works on it (vault
// writes it into frontmatter), so all of them agree on the same slug.
package agent

import (
	"regexp"
	"strings"
)

// Owner is the name of whoever holds the vault's client secret: the person
// in the web workspace, or a script of theirs.
const Owner = "owner"

// Header carries the resolved agent name from the HTTP layer to the MCP
// tools. With auth on it is always overwritten from the token, so a client
// cannot pick its own; with auth off a client may send it to name itself.
const Header = "X-Vellum-Agent"

// MaxLen is the longest agent name.
const MaxLen = 32

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Valid reports whether s can name an agent: 1 to 32 characters of a-z,
// 0-9, - and _, starting with a letter or a digit.
func Valid(s string) bool { return nameRe.MatchString(s) }

// Slug turns free text (a client's self-declared name, a header, what the
// owner typed) into a valid agent name, or "" when nothing usable is left:
// lower case, every run of other characters becomes one dash.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if b.Len() >= MaxLen {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	name := strings.TrimLeft(b.String(), "_")
	if len(name) > MaxLen {
		name = name[:MaxLen]
	}
	name = strings.TrimRight(name, "-")
	if !Valid(name) {
		return ""
	}
	return name
}

// SessionHeader carries the non-secret handle of the caller's connection
// from the HTTP layer to the MCP tools, like Header carries its name.
const SessionHeader = "X-Vellum-Session"
