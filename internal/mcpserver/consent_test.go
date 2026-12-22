package mcpserver

import (
	"sort"
	"strings"
	"testing"

	"github.com/freema/vellum/internal/auth"
)

// TestConsentToolsMatchServer keeps the OAuth consent screen honest: it must
// list exactly the tools this server registers, for every optional group.
func TestConsentToolsMatchServer(t *testing.T) {
	check := func(name string, got, want []string) {
		t.Helper()
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: consent lists %v\nserver registers %v", name, want, got)
		}
	}
	check("core", toolNames(t, newSession(t)), auth.ConsentToolNames(false, false))
	check("curator", toolNames(t, newSession(t, func(d *Deps) { d.Curator = true })), auth.ConsentToolNames(true, false))
	shared, _ := sharingSession(t, openShares(t, true))
	check("sharing", toolNames(t, shared), auth.ConsentToolNames(false, true))
}
