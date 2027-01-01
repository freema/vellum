package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/vault"
)

// newAgentsServer is an open (auth off) server with the activity recorder
// and an MCP mount that only answers, enough to see who the router thinks
// is calling.
func newAgentsServer(t *testing.T) (*httptest.Server, *vault.Vault, *vault.Index, *activity.Recorder) {
	t.Helper()
	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ix := vault.NewIndex(v)
	if err := ix.Build(); err != nil {
		t.Fatal(err)
	}
	rec := activity.New()
	srv := httptest.NewServer(NewRouter("test", Options{
		API:      &API{Vault: v, Index: ix, Searcher: vault.NewScanSearcher(v, ix), Structure: vault.DefaultStructure(), Activity: rec},
		Activity: rec,
		MCPHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(r.Header.Get("X-Vellum-Agent")))
		}),
	}))
	t.Cleanup(srv.Close)
	return srv, v, ix, rec
}

func putNote(t *testing.T, srv *httptest.Server, path, content string) {
	t.Helper()
	if resp, body := doReq(t, http.MethodPut, srv.URL+"/api/notes/"+path, content, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s = %d: %s", path, resp.StatusCode, body)
	}
}

// Without auth nothing is verified, so a client names itself; the fallbacks
// keep the workspace the owner and an MCP client named after what it is.
func TestResolveAgentWithoutAuth(t *testing.T) {
	srv, _, _, _ := newAgentsServer(t)
	mcp := func(url string, headers map[string]string) string {
		t.Helper()
		_, body := doReq(t, http.MethodPost, url, "{}", headers)
		return string(body)
	}
	for _, c := range []struct {
		name, url string
		headers   map[string]string
		want      string
	}{
		{"header", "/mcp", map[string]string{"X-Vellum-Agent": "Codex"}, "codex"},
		{"query", "/mcp?agent=claude", nil, "claude"},
		{"header wins over query", "/mcp?agent=claude", map[string]string{"X-Vellum-Agent": "codex"}, "codex"},
		{"known client", "/mcp", map[string]string{"User-Agent": "claude-code/2.1.0"}, "claude-code"},
		{"codex cli", "/mcp", map[string]string{"User-Agent": "codex_cli_rs/0.50.0 (Mac OS 15.1; arm64)"}, "codex"},
		{"unknown client", "/mcp", map[string]string{"User-Agent": "my-tool/1.2 (linux)"}, "my-tool"},
		{"junk header falls through", "/mcp", map[string]string{"X-Vellum-Agent": "---", "User-Agent": "cursor/1"}, "cursor"},
	} {
		if got := mcp(srv.URL+c.url, c.headers); got != c.want {
			t.Errorf("%s: agent = %q, want %q", c.name, got, c.want)
		}
	}

	var who struct {
		Agent           string `json:"agent"`
		ClaimTTLSeconds int    `json:"claimTtlSeconds"`
	}
	_, body := doReq(t, http.MethodGet, srv.URL+"/api/whoami", "", map[string]string{"User-Agent": "Mozilla/5.0"})
	_ = json.Unmarshal(body, &who)
	if who.Agent != "owner" || who.ClaimTTLSeconds != 3600 {
		t.Errorf("workspace whoami = %+v, want owner and 3600", who)
	}
	_, body = doReq(t, http.MethodGet, srv.URL+"/api/whoami", "", map[string]string{"X-Vellum-Agent": "codex"})
	_ = json.Unmarshal(body, &who)
	if who.Agent != "codex" {
		t.Errorf("named REST client whoami = %+v, want codex", who)
	}
}

func TestTasksAPIAssigneeAndAvailable(t *testing.T) {
	srv, _, _, _ := newAgentsServer(t)
	live := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	putNote(t, srv, "a.md", "---\ntype: task\nstatus: backlog\nassignee: codex\nfrom: claude\n---\n# A\n")
	putNote(t, srv, "b.md", "---\ntype: task\nstatus: in-progress\nassignee: codex\nclaimed_by: codex\nclaimed_at: \""+live+"\"\n---\n# B\n")
	putNote(t, srv, "c.md", "---\ntype: task\nstatus: in-progress\nassignee: codex\nclaimed_by: codex\nclaimed_at: \""+old+"\"\n---\n# C\n")
	putNote(t, srv, "d.md", "---\ntype: task\nstatus: backlog\nassignee: claude\n---\n# D\n")
	putNote(t, srv, "e.md", "---\ntype: task\nstatus: done\nassignee: codex\n---\n# E\n")

	type task struct {
		Path, Status, Assignee, From, ClaimedBy, ClaimedAt string
		ClaimLive                                          bool
	}
	list := func(query string, headers map[string]string) map[string]task {
		t.Helper()
		resp, body := doReq(t, http.MethodGet, srv.URL+"/api/tasks"+query, "", headers)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/tasks%s = %d: %s", query, resp.StatusCode, body)
		}
		var out struct{ Tasks []task }
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		m := map[string]task{}
		for _, tk := range out.Tasks {
			m[tk.Path] = tk
		}
		return m
	}
	keys := func(m map[string]task) string {
		var ks []string
		for _, p := range []string{"a.md", "b.md", "c.md", "d.md", "e.md"} {
			if _, ok := m[p]; ok {
				ks = append(ks, p)
			}
		}
		return strings.Join(ks, " ")
	}

	all := list("", nil)
	if keys(all) != "a.md b.md c.md d.md e.md" {
		t.Errorf("all tasks = %s", keys(all))
	}
	if a := all["a.md"]; a.Assignee != "codex" || a.From != "claude" || a.ClaimedBy != "" {
		t.Errorf("a.md = %+v", a)
	}
	if b := all["b.md"]; !b.ClaimLive || b.ClaimedBy != "codex" || b.ClaimedAt != live {
		t.Errorf("b.md = %+v, want a live claim by codex", b)
	}
	if c := all["c.md"]; c.ClaimLive || c.ClaimedBy != "codex" {
		t.Errorf("c.md = %+v, want an expired claim", c)
	}
	if got := keys(list("?assignee=codex", nil)); got != "a.md b.md c.md e.md" {
		t.Errorf("assignee=codex: %s", got)
	}
	// What `vellum watch -agent codex` asks for: free to start now.
	if got := keys(list("?assignee=me&available=true", map[string]string{"X-Vellum-Agent": "codex"})); got != "a.md c.md" {
		t.Errorf("available for codex: %s", got)
	}
	if got := keys(list("?assignee=me&available=true", nil)); got != "" {
		t.Errorf("available for the owner: %s", got)
	}
	if resp, _ := doReq(t, http.MethodGet, srv.URL+"/api/tasks?status=bogus", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bogus status = %d, want 400", resp.StatusCode)
	}
}

func TestHandoffAPI(t *testing.T) {
	srv, v, ix, _ := newAgentsServer(t)
	putNote(t, srv, "projects/p/task.md", "# Ship it\n")

	resp, body := doReq(t, http.MethodPost, srv.URL+"/api/tasks/handoff",
		`{"path":"projects/p/task.md","to":"codex","message":"go"}`, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handoff = %d: %s", resp.StatusCode, body)
	}
	var out struct{ Path, Assignee, From, Status, Etag string }
	_ = json.Unmarshal(body, &out)
	note, _ := v.Read("projects/p/task.md")
	if out.Assignee != "codex" || out.From != "owner" || out.Status != "backlog" || out.Etag != note.Hash {
		t.Errorf("handoff response = %+v (note hash %s)", out, note.Hash)
	}
	if e, _ := ix.Get("projects/p/task.md"); e.Assignee != "codex" || e.From != "owner" {
		t.Errorf("index after handoff = %+v", e)
	}

	for name, c := range map[string]struct {
		body string
		want int
	}{
		"bad name":     {`{"path":"projects/p/task.md","to":"Co dex"}`, http.StatusBadRequest},
		"missing note": {`{"path":"nope.md","to":"codex"}`, http.StatusNotFound},
		"stale hash":   {`{"path":"projects/p/task.md","to":"codex","expectedHash":"old"}`, http.StatusConflict},
		"traversal":    {`{"path":"../x.md","to":"codex"}`, http.StatusBadRequest},
		"not json":     {`to=codex`, http.StatusBadRequest},
	} {
		if resp, body := doReq(t, http.MethodPost, srv.URL+"/api/tasks/handoff", c.body, nil); resp.StatusCode != c.want {
			t.Errorf("%s = %d, want %d: %s", name, resp.StatusCode, c.want, body)
		}
	}

	// While Codex holds it, the workspace cannot hand it elsewhere.
	if _, err := v.Claim("projects/p/task.md", "codex", vault.ClaimOptions{}); err != nil {
		t.Fatal(err)
	}
	if resp, body := doReq(t, http.MethodPost, srv.URL+"/api/tasks/handoff",
		`{"path":"projects/p/task.md","to":"claude"}`, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("handoff over a live claim = %d, want 409: %s", resp.StatusCode, body)
	}
}

func TestAgentsAPI(t *testing.T) {
	srv, _, _, rec := newAgentsServer(t)
	live := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	putNote(t, srv, "wait.md", "---\ntype: task\nstatus: backlog\nassignee: codex\nfrom: claude\n---\n# Waiting\n")
	putNote(t, srv, "work.md", "---\ntype: task\nstatus: in-progress\nassignee: codex\nclaimed_by: codex\nclaimed_at: \""+live+"\"\n---\n# Working\n")
	putNote(t, srv, "stale.md", "---\ntype: task\nstatus: in-progress\nassignee: cursor\nclaimed_by: cursor\nclaimed_at: \""+old+"\"\n---\n# Stale\n")
	putNote(t, srv, "done.md", "---\ntype: task\nstatus: done\nassignee: codex\n---\n# Done\n")
	putNote(t, srv, "free.md", "---\ntype: task\nstatus: backlog\n---\n# Nobody's\n")

	// Codex calls over MCP; Claude is connected with nothing on its plate.
	doReq(t, http.MethodPost, srv.URL+"/mcp", `{"method":"tools/call","params":{"name":"whoami"}}`, map[string]string{"X-Vellum-Agent": "codex", "Authorization": "Bearer t1"})
	doReq(t, http.MethodPost, srv.URL+"/mcp", `{"method":"tools/list"}`, map[string]string{"X-Vellum-Agent": "claude", "Authorization": "Bearer t2"})
	if n := len(rec.Agents()); n != 2 {
		t.Fatalf("recorder knows %d agents, want 2", n)
	}

	_, body := doReq(t, http.MethodGet, srv.URL+"/api/agents", "", nil)
	var out struct {
		Agents []struct {
			Name, Status string
			Working      []struct{ Path string }
			Waiting      []struct{ Path, From string }
		}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range out.Agents {
		var w, q []string
		for _, x := range a.Working {
			w = append(w, x.Path)
		}
		for _, x := range a.Waiting {
			q = append(q, x.Path)
		}
		got[a.Name] = a.Status + " working[" + strings.Join(w, ",") + "] waiting[" + strings.Join(q, ",") + "]"
	}
	want := map[string]string{
		"codex":  "active working[work.md] waiting[wait.md]",
		"claude": "active working[] waiting[]",
		// Known only from a task note; its claim expired, so the task is
		// back to waiting for it.
		"cursor": "offline working[] waiting[stale.md]",
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %q, want %q", name, got[name], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("agents = %v", got)
	}
	if last := out.Agents[len(out.Agents)-1].Name; last != "cursor" {
		t.Errorf("offline agents go last, got %s", last)
	}

	// Connections carry the name too.
	_, body = doReq(t, http.MethodGet, srv.URL+"/api/connections", "", nil)
	if !strings.Contains(string(body), `"agent":"codex"`) {
		t.Errorf("connections lack the agent name: %s", body)
	}
	_, body = doReq(t, http.MethodGet, srv.URL+"/api/activity", "", nil)
	if !strings.Contains(string(body), `"agent":"codex"`) {
		t.Errorf("activity lacks the agent name: %s", body)
	}
}

func TestAgentMessagesTimeline(t *testing.T) {
	srv, v, ix, _ := newAgentsServer(t)
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	write := func(path, body string) {
		t.Helper()
		if err := v.Write(path, body, vault.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	write("projects/a/one.md", "# One\n")
	write("projects/a/two.md", "# Two\n\n- **codex** not a vellum line\n")
	step := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := v.Handoff("projects/a/one.md", vault.HandoffOptions{From: "claude", To: "codex", Message: "please fix", Now: at})
	step(err)
	_, err = v.Handoff("projects/a/two.md", vault.HandoffOptions{From: "owner", To: "claude", Message: "docs", Now: at.Add(time.Minute)})
	step(err)
	_, err = v.Claim("projects/a/one.md", "codex", vault.ClaimOptions{Progress: "found it", Now: at.Add(2 * time.Minute)})
	step(err)
	step(ix.Build())

	get := func(q string) (out struct {
		Messages []struct {
			Agent, To, Message, Path, Title, Status string
			At                                      time.Time
		}
		Total int
	}) {
		t.Helper()
		res, err := http.Get(srv.URL + "/api/agents/messages" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status %d", res.StatusCode)
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := get("")
	var lines []string
	for _, m := range got.Messages {
		lines = append(lines, m.Agent+">"+m.To+":"+m.Message+"@"+m.Title)
	}
	want := "claude>codex:please fix@One | owner>claude:docs@Two | codex>:claimed: found it@One"
	if strings.Join(lines, " | ") != want {
		t.Fatalf("timeline:\n got %s\nwant %s", strings.Join(lines, " | "), want)
	}
	if got.Messages[2].Status != "in-progress" || !got.Messages[0].At.Equal(at) {
		t.Errorf("status %q at %v", got.Messages[3].Status, got.Messages[0].At)
	}

	// limit keeps the newest; the cache follows a changed note.
	if last := get("?limit=1"); len(last.Messages) != 1 || last.Messages[0].Message != "claimed: found it" || last.Total != 3 {
		t.Errorf("limit=1: %+v", last)
	}
	_, err = v.Claim("projects/a/one.md", "codex", vault.ClaimOptions{Progress: "done soon", Now: at.Add(3 * time.Minute)})
	step(err)
	step(ix.Build())
	if again := get(""); again.Total != 4 || again.Messages[3].Message != "done soon" {
		t.Errorf("after another line: %+v", again)
	}
}
