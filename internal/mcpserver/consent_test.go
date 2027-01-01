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
	// The consent screen belongs to the HTTP server, which always has the
	// handoff tools.
	check("core", toolNames(t, newSession(t, func(d *Deps) { d.Handoff = true })), auth.ConsentToolNames(false, false))
	check("curator", toolNames(t, newSession(t, func(d *Deps) { d.Curator, d.Handoff = true, true })), auth.ConsentToolNames(true, false))
	withShares := openShares(t, true)
	shared, _ := sharingSession(t, func(d *Deps) { withShares(d); d.Handoff = true })
	check("sharing", toolNames(t, shared), auth.ConsentToolNames(false, true))
}

// Over stdio there is one local client and nobody to hand work to: the
// handoff tools are registered only where the server says so.
func TestHandoffToolsAreOptIn(t *testing.T) {
	for _, name := range toolNames(t, newSession(t)) {
		switch name {
		case "whoami", "handoff_task", "claim_task":
			t.Errorf("%s is registered without Deps.Handoff", name)
		}
	}
}
