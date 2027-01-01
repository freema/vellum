package auth

import (
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// approveAs posts the consent form for a public client with the given name
// field and returns the response (redirects are not followed).
func approveAs(t *testing.T, srvURL, clientID, redirect, challenge, agentName string) *http.Response {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(srvURL+"/authorize", url.Values{
		"decision": {"approve"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"secret": {testSecret}, "agent": {agentName},
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestAgentNameIsBoundToTheToken walks the flow an MCP client takes: the
// owner names the connection on the consent screen, and that name is what
// the token, and every token refreshed from it, acts under.
func TestAgentNameIsBoundToTheToken(t *testing.T) {
	p := newTestProvider(t)
	srv := newAuthServer(t, p)
	redirect := "http://localhost:6274/cb"
	_, reg := register(t, srv, "Codex CLI", redirect)
	clientID := reg["client_id"].(string)

	// The field is prefilled with the slug of the client's own name.
	_, page := consentPage(t, srv, clientID, redirect)
	if !strings.Contains(page, `name="agent" value="codex-cli"`) {
		t.Errorf("name field is not prefilled with codex-cli")
	}

	verifier, challenge := pkce()
	resp := approveAs(t, srv.URL, clientID, redirect, challenge, "Codex")
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	code := loc.Query().Get("code")
	if resp.StatusCode != http.StatusFound || code == "" {
		t.Fatalf("approve = %d, location %s", resp.StatusCode, loc)
	}
	tok, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier}, "client_id": {clientID}, "redirect_uri": {redirect},
	})
	if status != http.StatusOK {
		t.Fatalf("token = %d: %v", status, tok)
	}
	info, err := p.VerifyAccessToken(tok["access_token"].(string))
	if err != nil || info.Agent != "codex" {
		t.Fatalf("token agent = %+v, %v; want codex", info, err)
	}

	// A refresh keeps the name: it belongs to the grant, not to one token.
	tok2, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)},
		"client_id": {clientID},
	})
	if status != http.StatusOK {
		t.Fatalf("refresh = %d: %v", status, tok2)
	}
	info, err = p.VerifyAccessToken(tok2["access_token"].(string))
	if err != nil || info.Agent != "codex" {
		t.Fatalf("refreshed token agent = %+v, %v; want codex", info, err)
	}
}

func TestConsentAgentNameDefaultsAndRejects(t *testing.T) {
	p := newTestProvider(t)
	srv := newAuthServer(t, p)
	redirect := "http://localhost:6274/cb"
	agentOfCode := func(resp *http.Response) string {
		t.Helper()
		defer resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		code := loc.Query().Get("code")
		if code == "" {
			t.Fatalf("no code: status %d", resp.StatusCode)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.codes[code].agent
	}
	_, challenge := pkce()

	// Left empty: the slug of the registered name, or "agent" without one.
	_, named := register(t, srv, "Claude Code", redirect)
	if got := agentOfCode(approveAs(t, srv.URL, named["client_id"].(string), redirect, challenge, "")); got != "claude-code" {
		t.Errorf("empty name for Claude Code = %q, want claude-code", got)
	}
	_, anon := register(t, srv, "", redirect)
	if got := agentOfCode(approveAs(t, srv.URL, anon["client_id"].(string), redirect, challenge, "  ")); got != "agent" {
		t.Errorf("empty name for an unnamed client = %q, want agent", got)
	}

	// Typed text is made into a slug rather than refused ...
	if got := agentOfCode(approveAs(t, srv.URL, named["client_id"].(string), redirect, challenge, "Codex CLI!")); got != "codex-cli" {
		t.Errorf("typed Codex CLI! = %q, want codex-cli", got)
	}
	// ... unless nothing usable is left: then the form comes back and no
	// code is issued.
	resp := approveAs(t, srv.URL, named["client_id"].(string), redirect, challenge, "---")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
		t.Fatalf("name of dashes = %d, location %q; want 400 and the form", resp.StatusCode, resp.Header.Get("Location"))
	}
	if !strings.Contains(string(body), "Use letters, digits") {
		t.Errorf("the refused name is not explained on the form")
	}

	// The name is only read once the secret is right.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(srv.URL+"/authorize", url.Values{
		"decision": {"approve"}, "client_id": {named["client_id"].(string)}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"secret": {"wrong"}, "agent": {`co"><script>dex`},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), `name="agent" value="co&#34;&gt;&lt;script&gt;dex"`) {
		t.Errorf("wrong secret = %d; want 401 with the typed name kept and escaped", resp.StatusCode)
	}
	if strings.Contains(string(body), "<script>") {
		t.Error("the typed name came back unescaped")
	}
}

// The owner's own tokens carry no name unless the secret holder asks for
// one, which is how `vellum watch` acts as an agent.
func TestClientCredentialsAgent(t *testing.T) {
	p := newTestProvider(t)
	srv := newAuthServer(t, p)
	grant := func(agentName string) (map[string]any, int) {
		form := url.Values{
			"grant_type": {"client_credentials"}, "client_id": {"vellum"}, "client_secret": {testSecret},
		}
		if agentName != "" {
			form.Set("agent", agentName)
		}
		return tokenRequest(t, srv, form)
	}
	tok, status := grant("")
	if status != http.StatusOK {
		t.Fatalf("plain grant = %d", status)
	}
	if info, _ := p.VerifyAccessToken(tok["access_token"].(string)); info == nil || info.Agent != "" {
		t.Errorf("plain grant agent = %+v, want none", info)
	}
	tok, status = grant("codex")
	if status != http.StatusOK {
		t.Fatalf("named grant = %d: %v", status, tok)
	}
	if info, _ := p.VerifyAccessToken(tok["access_token"].(string)); info == nil || info.Agent != "codex" {
		t.Errorf("named grant agent = %+v, want codex", info)
	}
	for _, bad := range []string{"Codex", "a b", "x\nstatus: done", strings.Repeat("a", 33)} {
		if body, status := grant(bad); status != http.StatusBadRequest {
			t.Errorf("grant with agent %q = %d %v, want 400", bad, status, body)
		}
	}
	// Without the secret a name buys nothing.
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"vellum"}, "client_secret": {"nope"}, "agent": {"codex"},
	}); status != http.StatusUnauthorized {
		t.Errorf("wrong secret with a name = %d, want 401", status)
	}
}

func TestAgentNameSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth-state.json")
	withState := func(c *Config) { c.StateFile = path }

	p1 := newTestProvider(t, withState)
	access, refresh, _, err := p1.grantDirect("vellum", Scopes, "codex")
	if err != nil {
		t.Fatal(err)
	}
	p2 := newTestProvider(t, withState) // "restart"
	info, err := p2.VerifyAccessToken(access)
	if err != nil || info.Agent != "codex" {
		t.Fatalf("after restart: %+v, %v; want agent codex", info, err)
	}
	access2, _, _, err := p2.exchangeRefresh("vellum", refresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := p2.VerifyAccessToken(access2); info == nil || info.Agent != "codex" {
		t.Errorf("refreshed after restart: %+v, want agent codex", info)
	}
}

// A token from before names existed (no agent on it) is still not the
// owner's unless it belongs to the configured client.
func TestAgentOfUnnamedTokens(t *testing.T) {
	p := newTestProvider(t)
	named := p.registerClient("Claude Code", []string{"http://localhost/cb"}, true)
	anon := p.registerClient("", []string{"http://localhost/cb"}, true)
	for _, c := range []struct {
		info *TokenInfo
		want string
	}{
		{&TokenInfo{ClientID: "vellum"}, ""},
		{&TokenInfo{ClientID: "vellum", Agent: "codex"}, "codex"},
		{&TokenInfo{ClientID: named.id}, "claude-code"},
		{&TokenInfo{ClientID: named.id, Agent: "claude"}, "claude"},
		{&TokenInfo{ClientID: anon.id}, "agent"},
		{&TokenInfo{ClientID: "mcp-gone"}, "agent"},
	} {
		if got := p.AgentOf(c.info); got != c.want {
			t.Errorf("AgentOf(%+v) = %q, want %q", *c.info, got, c.want)
		}
	}
}
