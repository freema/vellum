package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The fixes the curator card offers: each is one edit, and each shows up in
// the next report as one finding fewer.
func TestCuratorFixes(t *testing.T) {
	srv, _ := newActivityServer(t)
	read := func(path string) (string, error) {
		t.Helper()
		resp, raw := doReq(t, http.MethodGet, srv.URL+"/api/notes/"+path, "", nil)
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("get %s: %d", path, resp.StatusCode)
		}
		var n struct{ Content string }
		_ = json.Unmarshal(raw, &n)
		return n.Content, nil
	}
	write := func(path, body string) {
		t.Helper()
		resp, _ := doReq(t, http.MethodPut, srv.URL+"/api/notes/"+path, body, nil)
		if resp.StatusCode >= 300 {
			t.Fatalf("put %s: %d", path, resp.StatusCode)
		}
	}
	fix := func(body string) map[string]any {
		t.Helper()
		resp, raw := doReq(t, http.MethodPost, srv.URL+"/api/curator/fix", body, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("fix %s: %d %s", body, resp.StatusCode, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	write("projects/x/plan.md", "---\ntags: [opensource]\n---\n# Plan\n\nSee [[relase-notes]] and [[nowhere]].\n")
	write("projects/x/release-notes.md", "---\ntags: [open-source]\n---\n# Release notes\n")
	write("projects/x/task.md", "---\ntype: task\nstatus: todo\n---\n# Odd\n")

	fix(`{"action":"fix-link","path":"projects/x/plan.md","link":"relase-notes","to":"projects/x/release-notes.md"}`)
	fix(`{"action":"remove-link","path":"projects/x/plan.md","link":"nowhere"}`)
	fix(`{"action":"set-status","path":"projects/x/task.md","status":"backlog"}`)
	if out := fix(`{"action":"merge-tags","from":["opensource"],"tag":"open-source"}`); out["changed"] != float64(1) {
		t.Errorf("merge-tags = %v", out)
	}
	fix(`{"action":"add-link","path":"projects/x/release-notes.md","target":"projects/x/plan.md"}`)

	plan, _ := read("projects/x/plan.md")
	if want := "---\ntags: [open-source]\n---\n# Plan\n\nSee [[projects/x/release-notes]] and nowhere.\n"; plan != want {
		t.Errorf("plan:\n%s\nwant:\n%s", plan, want)
	}
	if notes, _ := read("projects/x/release-notes.md"); !strings.Contains(notes, "## Related\n\n- [[projects/x/plan|Plan]]") {
		t.Errorf("release notes:\n%s", notes)
	}

	// A finding that needs reading becomes a task for an agent.
	out := fix(`{"action":"handoff","agent":"Codex","title":"Merge two similar notes","detail":"They share 80 % of their text.","paths":["projects/x/plan.md","projects/x/release-notes.md","gone.md"]}`)
	taskPath, _ := out["path"].(string)
	task, err := read(taskPath)
	if err != nil || out["assignee"] != "codex" {
		t.Fatalf("handoff = %v, %v", out, err)
	}
	for _, want := range []string{"assignee: codex", "from: curator", "# Merge two similar notes", "- [[projects/x/plan]]", "**curator → codex**"} {
		if !strings.Contains(task, want) {
			t.Errorf("task lacks %q:\n%s", want, task)
		}
	}
	if again := fix(`{"action":"handoff","agent":"codex","title":"Merge two similar notes","detail":"x","paths":[]}`); again["path"] != taskPath || again["existing"] != true {
		t.Errorf("a second handoff of the same finding made another task: %v", again)
	}
	if strings.Contains(task, "gone") {
		t.Errorf("a note that does not exist was listed:\n%s", task)
	}

	_, raw := doReq(t, http.MethodPost, srv.URL+"/api/curator/run", "", nil)
	var got struct {
		Report struct {
			BrokenLinks, UnknownStatus struct{ Count int }
			Tags                       struct{ Variants [][]any }
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Report.BrokenLinks.Count != 0 || got.Report.UnknownStatus.Count != 0 || len(got.Report.Tags.Variants) != 0 {
		t.Errorf("after the fixes the report still has: %s", raw)
	}

	for _, bad := range []string{
		`{"action":"nope"}`,
		`{"action":"fix-link","path":"projects/x/plan.md","link":"x","to":"missing.md"}`,
		`{"action":"handoff","agent":"","title":"x"}`,
	} {
		if resp, _ := doReq(t, http.MethodPost, srv.URL+"/api/curator/fix", bad, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, resp.StatusCode)
		}
	}
}
