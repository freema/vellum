package mcpserver_test

// Handing work between agents (M9), over real HTTP with OAuth: two tokens
// with two agent names call the same server, as Claude and Codex would.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// agentToken gets a token that acts under name, the way `vellum watch` and
// the owner's scripts do (client_credentials with `agent`).
func agentToken(t *testing.T, srv *httptest.Server, name string) string {
	t.Helper()
	resp, err := http.PostForm(srv.URL+"/token", url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"vellum"},
		"client_secret": {testSecret}, "agent": {name},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.AccessToken == "" {
		t.Fatalf("token for %s: %v (status %d)", name, err, resp.StatusCode)
	}
	return body.AccessToken
}

// toolCall calls a tool and returns its structured result, or the error
// text when the tool failed.
func toolCall(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (out map[string]any, errText string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: transport error: %v", name, err)
	}
	if res.IsError {
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				errText += tc.Text
			}
		}
		if errText == "" {
			errText = "error"
		}
		return nil, errText
	}
	raw, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(raw, &out)
	return out, ""
}

func mustCall(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	out, errText := toolCall(t, s, name, args)
	if errText != "" {
		t.Fatalf("%s failed: %s", name, errText)
	}
	return out
}

func TestHandoffBetweenTwoAgents(t *testing.T) {
	srv := newHTTPServer(t)
	claude := connectHTTP(t, srv, agentToken(t, srv, "claude"))
	codex := connectHTTP(t, srv, agentToken(t, srv, "codex"))
	const path = "projects/demo/review-parser.md"

	if who := mustCall(t, claude, "whoami", nil); who["agent"] != "claude" || who["claimMinutes"] != float64(60) {
		t.Fatalf("claude whoami = %v", who)
	}
	mustCall(t, claude, "write_note", map[string]any{"path": path, "content": "# Review the parser\n\nThe diff is on branch parser-v2.\n"})

	// Claude hands the note to Codex.
	h := mustCall(t, claude, "handoff_task", map[string]any{"path": path, "to": "codex", "message": "please review the diff"})
	if h["assignee"] != "codex" || h["from"] != "claude" || h["status"] != "backlog" || h["hash"] == "" {
		t.Fatalf("handoff_task = %v", h)
	}

	// Codex sees it waiting, with who sent it.
	if who := mustCall(t, codex, "whoami", nil); who["agent"] != "codex" || who["waiting"] != float64(1) || who["working"] != float64(0) {
		t.Fatalf("codex whoami = %v", who)
	}
	mine := mustCall(t, codex, "list_tasks", map[string]any{"assignee": "me"})
	tasks, _ := mine["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("list_tasks assignee me = %v", mine)
	}
	if task := tasks[0].(map[string]any); task["path"] != path || task["from"] != "claude" || task["status"] != "backlog" {
		t.Errorf("task = %v", task)
	}
	if other := mustCall(t, claude, "list_tasks", map[string]any{"assignee": "me"}); len(other["tasks"].([]any)) != 0 {
		t.Errorf("claude's own list has Codex's task: %v", other)
	}

	// The task is Codex's: Claude cannot start it.
	if _, errText := toolCall(t, claude, "claim_task", map[string]any{"path": path}); !strings.Contains(errText, "assigned to another agent") {
		t.Errorf("claim by claude: %q, want an assigned-to-another error", errText)
	}

	// Codex claims it, reports progress, and while it holds the task nobody
	// can hand it elsewhere.
	c := mustCall(t, codex, "claim_task", map[string]any{"path": path})
	if c["status"] != "in-progress" || c["claimedBy"] != "codex" || c["expires"] == "" {
		t.Fatalf("claim_task = %v", c)
	}
	mustCall(t, codex, "claim_task", map[string]any{"path": path, "progress": "two findings so far"})
	if who := mustCall(t, codex, "whoami", nil); who["waiting"] != float64(0) || who["working"] != float64(1) {
		t.Errorf("codex whoami while working = %v", who)
	}
	if _, errText := toolCall(t, claude, "handoff_task", map[string]any{"path": path, "to": "cursor"}); !strings.Contains(errText, "claimed by codex") {
		t.Errorf("handoff over a live claim: %q, want a claimed-by-codex error", errText)
	}

	// Codex hands it back with its findings; the note keeps the whole trail.
	back := mustCall(t, codex, "handoff_task", map[string]any{"path": path, "to": "claude", "message": "two issues, see the note"})
	if back["assignee"] != "claude" || back["from"] != "codex" {
		t.Fatalf("handoff back = %v", back)
	}
	note := mustCall(t, claude, "read_note", map[string]any{"path": path})
	content, _ := note["content"].(string)
	for _, want := range []string{
		"assignee: claude\n", "from: codex\n", "status: backlog\n",
		"## Progress\n",
		"claude → codex** ", ": please review the diff\n",
		"- **codex** ", ": claimed\n", ": two findings so far\n",
		"codex → claude** ", ": two issues, see the note\n",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("note lacks %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "claimed_by") || strings.Contains(content, "claimed_at") {
		t.Errorf("a handed-over note still carries a claim:\n%s", content)
	}

	// An agent name that is not a slug never reaches the frontmatter.
	if _, errText := toolCall(t, claude, "handoff_task", map[string]any{"path": path, "to": "codex\nstatus: done"}); !strings.Contains(errText, "invalid agent name") {
		t.Errorf("handoff to a bad name: %q", errText)
	}
}

// spoofTransport adds the agent header a client might try to name itself
// with.
type spoofTransport struct {
	token, agent string
}

func (s spoofTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+s.token)
	r.Header.Set("X-Vellum-Agent", s.agent)
	return http.DefaultTransport.RoundTrip(r)
}

// With auth on, the name comes from the token and nothing else: a client
// that sends the header, or puts ?agent= on the URL, is still who the owner
// said it is.
func TestAgentNameCannotBeSpoofedWithAuth(t *testing.T) {
	srv := newHTTPServer(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "spoof", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp?agent=claude",
		HTTPClient: &http.Client{Transport: spoofTransport{token: agentToken(t, srv, "codex"), agent: "claude"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if who := mustCall(t, session, "whoami", nil); who["agent"] != "codex" {
		t.Errorf("whoami with a spoofed header = %v, want codex", who)
	}

	// The owner's own token (no name asked for) is the owner.
	owner := connectHTTP(t, srv, fetchToken(t, srv))
	if who := mustCall(t, owner, "whoami", nil); who["agent"] != "owner" {
		t.Errorf("owner whoami = %v", who)
	}
}

// An agent introduces itself with whoami; the others find it there, and the
// workspace gets its icon, its line and where it runs.
func TestAgentsIntroduceThemselves(t *testing.T) {
	srv := newHTTPServer(t)
	codexToken := agentToken(t, srv, "codex")
	claude := connectHTTP(t, srv, agentToken(t, srv, "claude"))
	codex := connectHTTP(t, srv, codexToken)

	me := mustCall(t, codex, "whoami", map[string]any{
		"about": "Go and shell work, runs tests.", "where": "build server · vellum", "icon": "🤖",
	})
	if me["icon"] != "🤖" || me["about"] != "Go and shell work, runs tests." {
		t.Fatalf("codex whoami = %v", me)
	}
	// A later plain whoami keeps what was said.
	if again := mustCall(t, codex, "whoami", nil); again["icon"] != "🤖" {
		t.Errorf("profile not kept: %v", again)
	}
	if _, errText := toolCall(t, codex, "whoami", map[string]any{"icon": "not an icon at all"}); errText == "" {
		t.Error("a sentence was accepted as an icon")
	}

	// Claude sees Codex among the other agents, and not itself.
	who := mustCall(t, claude, "whoami", nil)
	others, _ := who["agents"].([]any)
	if len(others) != 1 {
		t.Fatalf("claude sees %v", who["agents"])
	}
	if o := others[0].(map[string]any); o["name"] != "codex" || o["connected"] != true || o["about"] != "Go and shell work, runs tests." {
		t.Errorf("other agent = %v", o)
	}

	// The workspace's view.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/agents", nil)
	req.Header.Set("Authorization", "Bearer "+codexToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Agents []struct {
			Name, Icon, About string
			Places            []struct{ Where, Client, Status string }
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	for _, a := range body.Agents {
		if a.Name != "codex" {
			continue
		}
		if a.Icon != "🤖" || len(a.Places) != 1 || a.Places[0].Where != "build server · vellum" {
			t.Errorf("codex in /api/agents = %+v", a)
		}
		return
	}
	t.Errorf("codex missing from /api/agents: %+v", body.Agents)
}
