package vault

import (
	"strings"
	"testing"
	"time"
)

func hygieneVault(t *testing.T, notes map[string]string) (*Vault, *Index) {
	t.Helper()
	v, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for p, c := range notes {
		if err := v.Write(p, c, WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	ix := NewIndex(v)
	if err := ix.Build(); err != nil {
		t.Fatal(err)
	}
	return v, ix
}

func TestHygieneReport(t *testing.T) {
	long := "The parser reads the header first and then walks every block of the file in order. " +
		"Each block starts with a two byte tag that names its kind and a length that says how far to skip. " +
		"Unknown kinds are kept as raw bytes so that a newer writer never loses data in an older reader. " +
		"Errors carry the byte offset where they happened, which makes a broken file easy to inspect by hand. " +
		"The writer mirrors the reader and is tested by reading back everything it has written before. "
	v, ix := hygieneVault(t, map[string]string{
		"projects/a/setup.md": "# Server setup\n\nLogin with password: hunter2secret99 on the box.\n\n" +
			"```\nexport API_KEY=sk-abcdefghijklmnopqrstuvwx\n```\n" +
			"The token lives in Keychain, password: <your password here>.\n",
		"projects/a/plan.md":          "# Release plan\n\nShip on Friday (ověřit). TODO ask about DNS.\n\n```\nTODO in code is not prose\n```\nSee [[setup]], [[relase-notes]] and [old](gone.md). The Parser design covers it.\n",
		"projects/a/release-notes.md": "# Release notes\n\nNothing yet.\n",
		"projects/a/parser.md":        "# Parser design\n\n" + long,
		"projects/a/parser2.md":       "# Parser design copy\n\n" + long + "One more sentence at the end.\n",
		"projects/a/other.md":         "# Other\n\n" + strings.Repeat("Completely different words about gardens, weather and trains across the country. ", 6),
		"projects/a/t1.md":            "---\ntype: task\nstatus: todo\n---\n# Odd status\n",
		"projects/a/t2.md":            "---\ntype: task\nstatus: done\n---\n# Old done\n",
		"projects/a/t3.md":            "---\ntype: task\nstatus: in-progress\nclaimed_by: codex\nclaimed_at: \"2027-01-01T06:00:00Z\"\n---\n# Left behind\n",
		"archive/t4.md":               "---\ntype: task\nstatus: done\n---\n# Archived\n",
	})
	now := time.Now().Add(60 * 24 * time.Hour) // every note is two months old
	h := NewHygiene()
	r := h.Report(ix, HygieneOptions{Archive: "archive", Now: now})

	if len(r.Secrets) != 1 || r.Secrets[0].Path != "projects/a/setup.md" || r.Secrets[0].Count != 2 || r.Secrets[0].Line != 3 {
		t.Fatalf("secrets = %+v", r.Secrets)
	}
	if s := r.Secrets[0].Text; strings.Contains(s, "hunt") {
		t.Errorf("a password shows in the report: %q", s)
	}
	if len(r.Markers) != 1 || r.Markers[0].Path != "projects/a/plan.md" || r.Markers[0].Count != 1 || r.Markers[0].Line != 3 {
		t.Errorf("markers = %+v", r.Markers)
	}
	if len(r.BrokenLinks) != 2 {
		t.Fatalf("broken links = %+v", r.BrokenLinks)
	}
	for _, b := range r.BrokenLinks {
		if b.Link == "relase-notes" && b.Suggest != "projects/a/release-notes.md" {
			t.Errorf("a typo one letter off got no suggestion: %+v", b)
		}
		if b.Link == "gone.md" && b.Suggest != "" {
			t.Errorf("a link to nothing alike got a suggestion: %+v", b)
		}
	}
	if len(r.Similar) != 1 || r.Similar[0].A != "projects/a/parser.md" || r.Similar[0].B != "projects/a/parser2.md" || r.Similar[0].Percent < 60 {
		t.Errorf("similar = %+v", r.Similar)
	}
	found := false
	for _, m := range r.MissingLinks {
		found = found || (m.Path == "projects/a/plan.md" && m.Target == "projects/a/parser.md")
	}
	if !found {
		t.Errorf("missing links = %+v", r.MissingLinks)
	}
	if len(r.UnknownStatus) != 1 || r.UnknownStatus[0].Status != "todo" {
		t.Errorf("unknown status = %+v", r.UnknownStatus)
	}
	if len(r.DoneLingering) != 1 || r.DoneLingering[0].Path != "projects/a/t2.md" {
		t.Errorf("done and lingering = %+v", r.DoneLingering)
	}
	if len(r.Abandoned) != 1 || r.Abandoned[0].Detail != "codex" {
		t.Errorf("abandoned = %+v", r.Abandoned)
	}

	// A second report on an unchanged vault reuses the scans and the
	// pairwise result, and says the same.
	again := h.Report(ix, HygieneOptions{Archive: "archive", Now: now})
	if len(again.Secrets) != 1 || len(again.Similar) != 1 || len(again.MissingLinks) != len(r.MissingLinks) {
		t.Errorf("second report differs: %+v", again)
	}
	// A changed note is seen by the next one.
	if err := v.Write("projects/a/parser2.md", "# Parser design copy\n\nRewritten from scratch, nothing in common now.\n", WriteOptions{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if err := ix.Update("projects/a/parser2.md"); err != nil {
		t.Fatal(err)
	}
	if after := h.Report(ix, HygieneOptions{Archive: "archive", Now: now}); len(after.Similar) != 0 {
		t.Errorf("similar after the rewrite = %+v", after.Similar)
	}
}

func TestLinkFixes(t *testing.T) {
	v, ix := hygieneVault(t, map[string]string{
		"projects/a/plan.md":   "---\ntags: [x]\n---\n# Plan\n\nSee [[relase-notes]], [[relase-notes|the notes]] and [old](gone.md#top).\n",
		"projects/b/notes.md":  "# Release notes\n",
		"projects/a/design.md": "# Design\n",
	})
	_ = ix
	n, _, err := v.RewriteLink("projects/a/plan.md", "relase-notes", "projects/b/notes.md", "")
	if err != nil || n != 2 {
		t.Fatalf("rewrite: %d %v", n, err)
	}
	n, _, err = v.RewriteLink("projects/a/plan.md", "gone.md", "", "")
	if err != nil || n != 1 {
		t.Fatalf("remove: %d %v", n, err)
	}
	added, _, err := v.AddRelatedLink("projects/a/plan.md", "projects/a/design.md", "Design", "")
	if err != nil || !added {
		t.Fatalf("add related: %v %v", added, err)
	}
	if again, _, _ := v.AddRelatedLink("projects/a/plan.md", "projects/a/design.md", "Design", ""); again {
		t.Error("the same link was added twice")
	}
	got, _ := v.ReadRaw("projects/a/plan.md")
	want := "---\ntags: [x]\n---\n# Plan\n\nSee [[projects/b/notes]], [[projects/b/notes|the notes]] and old.\n\n## Related\n\n- [[projects/a/design|Design]]\n"
	if got != want {
		t.Errorf("note:\n%s\nwant:\n%s", got, want)
	}
	if rel := relLink("projects/a/plan.md", "projects/b/notes.md"); rel != "../b/notes.md" {
		t.Errorf("relLink = %q", rel)
	}
}

func TestMergeTags(t *testing.T) {
	v, ix := hygieneVault(t, map[string]string{
		"a.md": "---\ntags: [OpenSource, go]\n---\n# A\n",
		"b.md": "---\ntags: [opensource]\n---\n# B\n\nPosted with #opensource\n",
		"c.md": "---\ntags: [open-source]\n---\n# C\n",
	})
	res, err := v.MergeTags(ix, []string{"opensource"}, "open-source")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Changed, ",") != "a.md,b.md" || strings.Join(res.Inline, ",") != "b.md" {
		t.Fatalf("merge = %+v", res)
	}
	// b.md had no other tag: its frontmatter block is reused, not doubled.
	if b, _ := v.ReadRaw("b.md"); b != "---\ntags: [open-source]\n---\n# B\n\nPosted with #opensource\n" {
		t.Errorf("b.md:\n%s", b)
	}
	a, _ := v.Read("a.md")
	if strings.Join(a.Tags, ",") != "go,open-source" {
		t.Errorf("a tags = %v", a.Tags)
	}
	if got := ix.PathsByTag("open-source"); len(got) != 3 {
		t.Errorf("open-source now on %v", got)
	}
}
