package vault

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var handoffNow = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func TestAgentName(t *testing.T) {
	for in, want := range map[string]string{
		"Claude Code":           "claude-code",
		"codex":                 "codex",
		"  Codex CLI ":          "codex-cli",
		"claude.ai":             "claude-ai",
		"Žluťoučký":             "lu-ou-k",
		"---":                   "",
		"":                      "",
		"_x":                    "x",
		strings.Repeat("a", 50): strings.Repeat("a", 32),
	} {
		if got := AgentName(in); got != want {
			t.Errorf("AgentName(%q) = %q, want %q", in, got, want)
		}
		if got := AgentName(in); got != "" && !ValidAgentName(got) {
			t.Errorf("AgentName(%q) = %q is not a valid name", in, got)
		}
	}
	for _, bad := range []string{"", "Codex", "a b", "-a", "a/b", "a:b", strings.Repeat("a", 33), "a\nb"} {
		if ValidAgentName(bad) {
			t.Errorf("ValidAgentName(%q) = true", bad)
		}
	}
}

func TestHandoffWritesOnlyItsFields(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "---\ntitle: Fix login   \ntags: [a, b]\ncustom: keep me\n---\n# Fix login\n\nDetails.\n")

	st, err := v.Handoff("t.md", HandoffOptions{From: "claude", To: "codex", Message: "please\nreview  the diff", Now: handoffNow})
	if err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	note, _ := v.Read("t.md")
	want := "---\ntitle: Fix login   \ntags: [a, b]\ncustom: keep me\nstatus: backlog\ntype: task\nassignee: codex\nfrom: claude\n---\n" +
		"# Fix login\n\nDetails.\n\n## Progress\n\n- **claude → codex** 2027-01-01 12:00 UTC: please review the diff\n"
	if note.Content != want {
		t.Errorf("content:\n%s\nwant:\n%s", note.Content, want)
	}
	if st.Hash != note.Hash || st.Assignee != "codex" || st.From != "claude" || st.Status != StatusBacklog {
		t.Errorf("state = %+v", st)
	}
}

func TestHandoffCreatesFrontmatterAndAppendsToProgress(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "# Task\n\n## Progress\n\n- earlier line\n\n## Notes\n\nkeep\n")
	if _, err := v.Handoff("t.md", HandoffOptions{To: "codex", Now: handoffNow}); err != nil {
		t.Fatal(err)
	}
	note, _ := v.Read("t.md")
	want := "---\nstatus: backlog\ntype: task\nassignee: codex\n---\n# Task\n\n## Progress\n\n- earlier line\n- **codex** 2027-01-01 12:00 UTC: handed over\n\n## Notes\n\nkeep\n"
	if note.Content != want {
		t.Errorf("content:\n%q\nwant:\n%q", note.Content, want)
	}
}

func TestHandoffRejectsBadNamesAndStaleHash(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "body\n")
	for _, to := range []string{"", "Codex", "a b", "x: y", "a\nstatus: done"} {
		if _, err := v.Handoff("t.md", HandoffOptions{To: to}); !errors.Is(err, ErrInvalidAgent) {
			t.Errorf("Handoff to %q: err = %v, want ErrInvalidAgent", to, err)
		}
	}
	if _, err := v.Handoff("t.md", HandoffOptions{To: "codex", ExpectedHash: "nope"}); !errors.Is(err, ErrConflict) {
		t.Errorf("stale hash: err = %v, want ErrConflict", err)
	}
	if note, _ := v.Read("t.md"); note.Content != "body\n" {
		t.Errorf("a refused handoff wrote the note: %q", note.Content)
	}
}

func TestClaimLifecycle(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "---\ntype: task\nstatus: backlog\nassignee: codex\nfrom: claude\n---\n# T\n")

	// Someone the task is not for cannot take it.
	if _, err := v.Claim("t.md", "claude", ClaimOptions{Now: handoffNow}); !errors.Is(err, ErrAssigned) {
		t.Fatalf("claim by another agent: err = %v, want ErrAssigned", err)
	}

	st, err := v.Claim("t.md", "codex", ClaimOptions{Now: handoffNow})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if st.Status != StatusInProgress || st.ClaimedBy != "codex" || !st.ClaimedAt.Equal(handoffNow) {
		t.Errorf("state after claim = %+v", st)
	}
	note, _ := v.Read("t.md")
	want := "---\ntype: task\nstatus: in-progress\nassignee: codex\nfrom: claude\nclaimed_by: codex\nclaimed_at: \"2027-01-01T12:00:00Z\"\n---\n# T\n\n## Progress\n\n- **codex** 2027-01-01 12:00 UTC: claimed\n"
	if note.Content != want {
		t.Errorf("content:\n%s\nwant:\n%s", note.Content, want)
	}

	// A renewal without a message moves claimed_at and adds no line.
	later := handoffNow.Add(20 * time.Minute)
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Now: later}); err != nil {
		t.Fatal(err)
	}
	note, _ = v.Read("t.md")
	if !strings.Contains(note.Content, `claimed_at: "2027-01-01T12:20:00Z"`) || strings.Count(note.Body, "\n- ") != 1 {
		t.Errorf("renewal:\n%s", note.Content)
	}

	// With a message it adds a line.
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Progress: "tests pass", Now: later}); err != nil {
		t.Fatal(err)
	}
	note, _ = v.Read("t.md")
	if !strings.HasSuffix(note.Body, "- **codex** 2027-01-01 12:00 UTC: claimed\n- **codex** 2027-01-01 12:20 UTC: tests pass\n") {
		t.Errorf("progress:\n%s", note.Body)
	}

	// Release gives it back.
	st, err = v.Claim("t.md", "codex", ClaimOptions{Release: true, Progress: "blocked on API key", Now: later})
	if err != nil {
		t.Fatal(err)
	}
	note, _ = v.Read("t.md")
	if st.Status != StatusBacklog || st.ClaimedBy != "" || strings.Contains(note.Content, "claimed_") {
		t.Errorf("after release: %+v\n%s", st, note.Content)
	}
	if !strings.HasSuffix(note.Body, ": released: blocked on API key\n") {
		t.Errorf("release line:\n%s", note.Body)
	}
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Release: true}); !errors.Is(err, ErrNotClaimed) {
		t.Errorf("second release: err = %v, want ErrNotClaimed", err)
	}
}

func TestClaimExpiry(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "---\ntype: task\nstatus: backlog\n---\n# T\n")
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Now: handoffNow}); err != nil {
		t.Fatal(err)
	}

	// Within the TTL the claim holds.
	_, err := v.Claim("t.md", "claude", ClaimOptions{Now: handoffNow.Add(DefaultClaimTTL - time.Second)})
	if !errors.Is(err, ErrClaimed) || !strings.Contains(err.Error(), "codex") {
		t.Fatalf("live claim: err = %v, want ErrClaimed naming codex", err)
	}
	if _, err := v.Handoff("t.md", HandoffOptions{From: "claude", To: "cursor", Now: handoffNow.Add(time.Minute)}); !errors.Is(err, ErrClaimed) {
		t.Fatalf("handoff over a live claim: err = %v, want ErrClaimed", err)
	}

	// After it, another agent takes over, and the note says so.
	st, err := v.Claim("t.md", "claude", ClaimOptions{Now: handoffNow.Add(DefaultClaimTTL)})
	if err != nil {
		t.Fatalf("claim after expiry: %v", err)
	}
	note, _ := v.Read("t.md")
	if st.ClaimedBy != "claude" || !strings.HasSuffix(note.Body, ": took over from codex (claim expired)\n") {
		t.Errorf("takeover: %+v\n%s", st, note.Body)
	}
}

func TestClaimTTLOption(t *testing.T) {
	dir := t.TempDir()
	v, err := New(dir, WithClaimTTL(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, v, "t.md", "# T\n")
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Now: handoffNow}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Claim("t.md", "claude", ClaimOptions{Now: handoffNow.Add(2 * time.Minute)}); err != nil {
		t.Errorf("claim after a 1m TTL: %v", err)
	}
}

func TestClaimRefusesDoneAndHandoffByHolderWorks(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "done.md", "---\ntype: task\nstatus: done\n---\n# D\n")
	if _, err := v.Claim("done.md", "codex", ClaimOptions{}); !errors.Is(err, ErrTaskDone) {
		t.Errorf("claim of a done task: err = %v, want ErrTaskDone", err)
	}

	mustWrite(t, v, "t.md", "# T\n")
	if _, err := v.Claim("t.md", "claude", ClaimOptions{Now: handoffNow}); err != nil {
		t.Fatal(err)
	}
	st, err := v.Handoff("t.md", HandoffOptions{From: "claude", To: "codex", Message: "your turn", Now: handoffNow})
	if err != nil {
		t.Fatalf("handoff by the holder: %v", err)
	}
	if st.Status != StatusBacklog || st.ClaimedBy != "" || st.Assignee != "codex" {
		t.Errorf("state = %+v", st)
	}
}

func TestSetStatusDropsClaim(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "t.md", "# T\n")
	if _, err := v.Claim("t.md", "codex", ClaimOptions{Now: handoffNow}); err != nil {
		t.Fatal(err)
	}
	if err := v.SetStatus("t.md", StatusDone, ""); err != nil {
		t.Fatal(err)
	}
	note, _ := v.Read("t.md")
	if strings.Contains(note.Content, "claimed_") || !strings.Contains(note.Content, "status: done") {
		t.Errorf("after done:\n%s", note.Content)
	}
}

func TestIndexTasksFilter(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "a.md", "---\ntype: task\nstatus: backlog\nassignee: codex\nfrom: claude\n---\n# A\n")
	mustWrite(t, v, "b.md", "---\ntype: task\nstatus: in-progress\nassignee: codex\nclaimed_by: codex\nclaimed_at: \"2027-01-01T12:00:00Z\"\n---\n# B\n")
	mustWrite(t, v, "c.md", "---\ntype: task\nstatus: backlog\nassignee: claude\n---\n# C\n")
	mustWrite(t, v, "d.md", "---\ntype: task\nstatus: done\nassignee: codex\n---\n# D\n")
	// A timestamp written by hand without quotes is still read.
	mustWrite(t, v, "e.md", "---\ntype: task\nstatus: in-progress\nassignee: codex\nclaimed_by: codex\nclaimed_at: 2027-01-01T10:00:00Z\n---\n# E\n")
	ix := NewIndex(v)
	if err := ix.Build(); err != nil {
		t.Fatal(err)
	}
	paths := func(es []Entry) string {
		var ps []string
		for _, e := range es {
			ps = append(ps, e.Path)
		}
		return strings.Join(ps, " ")
	}
	if got := paths(ix.Tasks(TaskFilter{Assignee: "codex"})); got != "a.md b.md d.md e.md" {
		t.Errorf("assignee codex: %s", got)
	}
	now := handoffNow.Add(30 * time.Minute) // b is live, e (claimed 10:00) has expired
	if got := paths(ix.Tasks(TaskFilter{Assignee: "codex", Available: true, Now: now})); got != "a.md e.md" {
		t.Errorf("available for codex: %s", got)
	}
	e, _ := ix.Get("b.md")
	if e.ClaimedBy != "codex" || e.ClaimedAt != handoffNow.Unix() || !e.ClaimLive(now, DefaultClaimTTL) {
		t.Errorf("entry b = %+v", e)
	}
	if a, _ := ix.Get("a.md"); a.From != "claude" || a.ClaimLive(now, DefaultClaimTTL) {
		t.Errorf("entry a = %+v", a)
	}
}
