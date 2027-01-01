package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const testSecret = "0123456789abcdef0123456789abcdef" // 32 chars

func newTestProvider(t *testing.T, mutate ...func(*Config)) *Provider {
	t.Helper()
	cfg := Config{
		Enabled:      true,
		ClientID:     "vellum",
		ClientSecret: testSecret,
		IssuerURL:    "https://vellum.example.com",
	}
	for _, m := range mutate {
		m(&cfg)
	}
	p, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func newAuthServer(t *testing.T, p *Provider) *httptest.Server {
	t.Helper()
	// The limiter is per process and every test comes from 127.0.0.1; start
	// each server with an empty window so tests do not rate-limit each other.
	rateMu.Lock()
	clear(rateBuckets)
	rateMu.Unlock()
	mux := http.NewServeMux()
	p.Routes(mux)
	mux.Handle("/mcp", p.RequireBearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mcp ok"))
	})))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestProviderValidation(t *testing.T) {
	base := Config{Enabled: true, ClientID: "vellum", ClientSecret: testSecret, IssuerURL: "https://x.example"}

	short := base
	short.ClientSecret = "too-short"
	if _, err := NewProvider(short); err == nil {
		t.Error("short secret must be rejected")
	}
	badID := base
	badID.ClientID = "a b!"
	if _, err := NewProvider(badID); err == nil {
		t.Error("invalid client id must be rejected")
	}
	if _, err := NewProvider(Config{}); err == nil {
		t.Error("disabled config must error")
	}
}

func TestASMetadata(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	resp, err := http.Get(srv.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var meta map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if meta["issuer"] != "https://vellum.example.com" {
		t.Errorf("issuer = %v", meta["issuer"])
	}
	if meta["token_endpoint"] != "https://vellum.example.com/token" {
		t.Errorf("token_endpoint = %v", meta["token_endpoint"])
	}
	if meta["registration_endpoint"] != "https://vellum.example.com/register" {
		t.Errorf("registration_endpoint = %v (DCR must be advertised for MCP clients)", meta["registration_endpoint"])
	}
	if fmtSlice(meta["code_challenge_methods_supported"]) != "S256" {
		t.Errorf("challenge methods = %v", meta["code_challenge_methods_supported"])
	}
}

func TestPRMetadata(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var meta map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&meta)
		resp.Body.Close()
		if meta["resource"] != "https://vellum.example.com/mcp" {
			t.Errorf("%s: resource = %v", path, meta["resource"])
		}
		if fmtSlice(meta["authorization_servers"]) != "https://vellum.example.com" {
			t.Errorf("%s: authorization_servers = %v", path, meta["authorization_servers"])
		}
	}
}

func fmtSlice(v any) string {
	items, _ := v.([]any)
	var out []string
	for _, i := range items {
		out = append(out, i.(string))
	}
	return strings.Join(out, ",")
}

// pkce returns a verifier and its S256 challenge.
func pkce() (verifier, challenge string) {
	verifier = "test-verifier-string-with-enough-entropy-123456"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizeAndGetCode walks the consent flow for the confidential "vellum"
// client and returns the authorization code.
func authorizeAndGetCode(t *testing.T, srv *httptest.Server, challenge string) string {
	t.Helper()
	return authorizeAndGetCodeFor(t, srv, "vellum", "https://claude.ai/api/mcp/auth_callback", challenge)
}

// authorizeAndGetCodeFor walks GET /authorize (consent) + POST approve for an
// arbitrary client_id/redirect_uri and extracts the code from the redirect.
func authorizeAndGetCodeFor(t *testing.T, srv *httptest.Server, clientID, redirectURI, challenge string) string {
	t.Helper()
	authURL := srv.URL + "/authorize?response_type=code&client_id=" + url.QueryEscape(clientID) +
		"&redirect_uri=" + url.QueryEscape(redirectURI) +
		"&code_challenge=" + challenge + "&code_challenge_method=S256&state=xyz"

	resp, err := http.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /authorize = %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `<h1 class="serif">Authorize <em>`) || !strings.Contains(string(body), `id="redirect-host">`) {
		t.Fatal("consent page missing title or redirect destination")
	}
	if !strings.Contains(string(body), "delete_note") {
		t.Fatal("consent page missing tool list")
	}

	form := url.Values{
		"decision": {"approve"}, "client_id": {clientID},
		"redirect_uri":   {redirectURI},
		"state":          {"xyz"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"secret": {testSecret}, // the owner approving; ignored for the confidential client
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp2, err := client.PostForm(srv.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusFound {
		t.Fatalf("POST /authorize = %d", resp2.StatusCode)
	}
	loc, err := url.Parse(resp2.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("state") != "xyz" {
		t.Errorf("state not echoed: %s", loc)
	}
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("no code in redirect: %s", loc)
	}
	return code
}

func tokenRequest(t *testing.T, srv *httptest.Server, form url.Values) (map[string]any, int) {
	t.Helper()
	resp, err := http.PostForm(srv.URL+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return body, resp.StatusCode
}

// TestDynamicClientRegistration exercises the full flow an MCP client (the
// Inspector, claude.ai, …) uses: register via DCR, authorize with the dynamic
// client_id, then exchange the code with PKCE and NO client secret.
func TestDynamicClientRegistration(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	redirect := "http://localhost:6274/oauth/callback"

	// 1) register a public client (RFC 7591).
	regBody, _ := json.Marshal(map[string]any{
		"redirect_uris":              []string{redirect},
		"token_endpoint_auth_method": "none",
		"client_name":                "MCP Inspector",
	})
	resp, err := http.Post(srv.URL+"/register", "application/json", bytes.NewReader(regBody))
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /register = %d", resp.StatusCode)
	}
	clientID, _ := reg["client_id"].(string)
	if !strings.HasPrefix(clientID, "mcp-") {
		t.Fatalf("client_id = %q, want mcp-* prefix", clientID)
	}
	if reg["token_endpoint_auth_method"] != "none" {
		t.Errorf("auth method = %v, want none", reg["token_endpoint_auth_method"])
	}

	// 2) authorize with the dynamic client + its loopback redirect.
	verifier, challenge := pkce()
	code := authorizeAndGetCodeFor(t, srv, clientID, redirect, challenge)

	// 3) exchange the code with NO client secret — PKCE is the gate.
	body, status := tokenRequest(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
	})
	if status != http.StatusOK {
		t.Fatalf("public token exchange = %d: %v", status, body)
	}
	access, _ := body["access_token"].(string)
	if access == "" {
		t.Fatal("no access token for public client")
	}

	// 4) the bearer token works on /mcp.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Errorf("authed /mcp = %d, want 200", r2.StatusCode)
	}
}

// registerPublicClient registers a client over DCR, the way anyone on the
// network can, and returns its client_id.
func registerPublicClient(t *testing.T, srv *httptest.Server, redirect string) string {
	t.Helper()
	regBody, _ := json.Marshal(map[string]any{
		"redirect_uris":              []string{redirect},
		"token_endpoint_auth_method": "none",
	})
	resp, err := http.Post(srv.URL+"/register", "application/json", bytes.NewReader(regBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reg map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	clientID, _ := reg["client_id"].(string)
	if clientID == "" {
		t.Fatalf("POST /register = %d, no client_id", resp.StatusCode)
	}
	return clientID
}

// TestConsentRequiresSecretForPublicClient is the regression test for an
// anonymous takeover: register a client, approve your own consent request,
// exchange the code with no secret. Approving for a public client must
// require the vault's client secret.
func TestConsentRequiresSecretForPublicClient(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	redirect := "https://attacker.example/callback"
	clientID := registerPublicClient(t, srv, redirect)
	verifier, challenge := pkce()

	// The consent page for a public client asks for the secret and cannot be
	// framed.
	resp, err := http.Get(srv.URL + "/authorize?response_type=code&client_id=" + clientID +
		"&redirect_uri=" + url.QueryEscape(redirect) + "&code_challenge=" + challenge)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), `name="secret"`) {
		t.Error("consent page for a public client has no secret field")
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy = %q, want frame-ancestors 'none'", csp)
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	approve := func(secret string, withSecret bool) *http.Response {
		form := url.Values{
			"decision": {"approve"}, "client_id": {clientID},
			"redirect_uri":   {redirect},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		}
		if withSecret {
			form.Set("secret", secret)
		}
		resp, err := client.PostForm(srv.URL+"/authorize", form)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	for name, tc := range map[string]struct {
		secret     string
		withSecret bool
	}{
		"no secret":    {"", false},
		"empty secret": {"", true},
		"wrong secret": {strings.Repeat("x", len(testSecret)), true},
	} {
		resp := approve(tc.secret, tc.withSecret)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: approve = %d, want 401", name, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Errorf("%s: approve redirected to %s, want no code issued", name, loc)
		}
		if !strings.Contains(string(body), "That is not the client secret of this vault.") {
			t.Errorf("%s: consent page re-rendered without the error", name)
		}
	}

	// Denying needs no secret.
	resp, err = client.PostForm(srv.URL+"/authorize", url.Values{
		"decision": {"deny"}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_challenge": {challenge},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc, _ := url.Parse(resp.Header.Get("Location")); resp.StatusCode != http.StatusFound || loc.Query().Get("error") != "access_denied" {
		t.Errorf("deny = %d %s, want 302 with error=access_denied", resp.StatusCode, resp.Header.Get("Location"))
	}

	// With the secret the flow completes, still without a secret at /token.
	code := authorizeAndGetCodeFor(t, srv, clientID, redirect, challenge)
	body, status := tokenRequest(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
	})
	if status != http.StatusOK {
		t.Fatalf("token exchange after owner approval = %d: %v", status, body)
	}
}

// TestConsentForConfidentialClientAsksNoSecret: the confidential client proves
// itself with the secret at /token, so its consent screen stays one click.
func TestConsentForConfidentialClientAsksNoSecret(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	_, challenge := pkce()
	resp, err := http.Get(srv.URL + "/authorize?response_type=code&client_id=vellum&redirect_uri=" +
		url.QueryEscape("https://claude.ai/api/mcp/auth_callback") + "&code_challenge=" + challenge)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(page), `name="secret"`) {
		t.Error("consent page for the confidential client asks for the secret")
	}
}

// TestAuthorizeRejectsUnregisteredClient ensures a client_id that never
// registered cannot start the flow.
func TestAuthorizeRejectsUnregisteredClient(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	_, challenge := pkce()
	u := srv.URL + "/authorize?response_type=code&client_id=mcp-neverregistered&redirect_uri=" +
		url.QueryEscape("http://localhost:6274/cb") +
		"&code_challenge=" + challenge + "&code_challenge_method=S256&state=x"
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unregistered authorize = %d, want 400", resp.StatusCode)
	}
}

func TestFullOAuthFlow(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	verifier, challenge := pkce()
	code := authorizeAndGetCode(t, srv, challenge)

	// Exchange the code.
	body, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier},
		"client_id":     {"vellum"}, "client_secret": {testSecret},
		"redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
	})
	if status != http.StatusOK {
		t.Fatalf("token = %d: %v", status, body)
	}
	if body["token_type"] != "bearer" || body["expires_in"] != float64(3600) {
		t.Errorf("token response = %v", body)
	}
	access := body["access_token"].(string)
	refresh := body["refresh_token"].(string)

	// Bearer works on /mcp.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("authed /mcp = %d", resp.StatusCode)
	}

	// Code is single-use.
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier},
		"client_id":     {"vellum"}, "client_secret": {testSecret},
	}); status != http.StatusBadRequest {
		t.Errorf("code reuse = %d, want 400", status)
	}

	// Refresh rotates.
	body2, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"vellum"}, "client_secret": {testSecret},
	})
	if status != http.StatusOK {
		t.Fatalf("refresh = %d: %v", status, body2)
	}
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"vellum"}, "client_secret": {testSecret},
	}); status != http.StatusBadRequest {
		t.Errorf("rotated refresh reuse = %d, want 400", status)
	}

	// Revoke the new access token; /mcp goes back to 401.
	access2 := body2["access_token"].(string)
	resp, err = http.PostForm(srv.URL+"/revoke", url.Values{
		"token": {access2}, "client_id": {"vellum"}, "client_secret": {testSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
	req2.Header.Set("Authorization", "Bearer "+access2)
	resp2, _ := http.DefaultClient.Do(req2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Errorf("revoked token = %d, want 401", resp2.StatusCode)
	}
}

// TestRefreshWithoutClientSecret covers the embedded SPA path: it logs in with
// the secret once (client_credentials) but keeps no secret afterwards, so it
// must be able to refresh the confidential "vellum" client on the strength of
// the rotating refresh token alone. The refresh token still rotates and an
// unknown client is still rejected.
func TestRefreshWithoutClientSecret(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))

	// Initial login — the secret gates minting the first pair.
	body, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {"vellum"}, "client_secret": {testSecret},
	})
	if status != http.StatusOK {
		t.Fatalf("client_credentials = %d: %v", status, body)
	}
	refresh := body["refresh_token"].(string)

	// Refresh with NO client_secret succeeds — the refresh token is the proof.
	body2, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"vellum"},
	})
	if status != http.StatusOK {
		t.Fatalf("secretless refresh = %d: %v", status, body2)
	}
	if body2["access_token"] == nil || body2["refresh_token"] == nil {
		t.Errorf("secretless refresh missing tokens: %v", body2)
	}

	// The consumed refresh token is single-use (rotation), even secretless.
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"vellum"},
	}); status != http.StatusBadRequest {
		t.Errorf("rotated refresh reuse = %d, want 400", status)
	}

	// An unknown client_id is still rejected up front.
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {body2["refresh_token"].(string)},
		"client_id": {"nope"},
	}); status != http.StatusUnauthorized {
		t.Errorf("unknown client refresh = %d, want 401", status)
	}
}

func TestClientCredentialsGrant(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))

	body, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {"vellum"}, "client_secret": {testSecret},
	})
	if status != http.StatusOK {
		t.Fatalf("client_credentials = %d: %v", status, body)
	}
	access := body["access_token"].(string)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("bearer from client_credentials = %d", resp.StatusCode)
	}

	// Wrong secret still 401s.
	if _, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {"vellum"}, "client_secret": {"wrong-secret-wrong-secret-wrong!"},
	}); status != http.StatusUnauthorized {
		t.Errorf("bad secret = %d, want 401", status)
	}
}

func TestTokenRejectsBadClientAndPKCE(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	verifier, challenge := pkce()

	// Wrong secret -> 401 invalid_client.
	code := authorizeAndGetCode(t, srv, challenge)
	body, status := tokenRequest(t, srv, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier},
		"client_id":     {"vellum"}, "client_secret": {"wrong-secret-wrong-secret-wrong!"},
	})
	if status != http.StatusUnauthorized || body["error"] != "invalid_client" {
		t.Errorf("bad secret = %d %v", status, body)
	}

	// Bad verifier -> invalid_grant (and the code is burned).
	code2 := authorizeAndGetCode(t, srv, challenge)
	body, status = tokenRequest(t, srv, url.Values{
		"grant_type": {"authorization_code"}, "code": {code2},
		"code_verifier": {"not-the-right-verifier"},
		"client_id":     {"vellum"}, "client_secret": {testSecret},
	})
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("bad verifier = %d %v", status, body)
	}
}

func TestAuthorizeValidation(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))

	get := func(query string) int {
		resp, err := http.Get(srv.URL + "/authorize?" + query)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	_, challenge := pkce()
	base := "response_type=code&client_id=vellum&redirect_uri=https%3A%2F%2Fx.example%2Fcb&code_challenge=" + challenge

	if got := get(strings.Replace(base, "client_id=vellum", "client_id=evil", 1)); got != http.StatusBadRequest {
		t.Errorf("unknown client = %d", got)
	}
	if got := get(strings.Replace(base, "response_type=code", "response_type=token", 1)); got != http.StatusBadRequest {
		t.Errorf("wrong response_type = %d", got)
	}
	if got := get("response_type=code&client_id=vellum&code_challenge=" + challenge); got != http.StatusBadRequest {
		t.Errorf("missing redirect_uri = %d", got)
	}
	if got := get("response_type=code&client_id=vellum&redirect_uri=https%3A%2F%2Fx.example%2Fcb"); got != http.StatusBadRequest {
		t.Errorf("missing PKCE challenge = %d", got)
	}
	if got := get(base + "&code_challenge_method=plain"); got != http.StatusBadRequest {
		t.Errorf("plain PKCE = %d", got)
	}
	if got := get(base); got != http.StatusOK {
		t.Errorf("valid request = %d, want consent page", got)
	}
}

func TestRedirectURIAllowlist(t *testing.T) {
	p := newTestProvider(t, func(c *Config) {
		c.RedirectURIs = []string{"https://claude.ai/api/mcp/auth_callback", "http://localhost/callback"}
	})
	srv := newAuthServer(t, p)
	_, challenge := pkce()

	get := func(uri string) int {
		resp, err := http.Get(srv.URL + "/authorize?response_type=code&client_id=vellum&code_challenge=" +
			challenge + "&redirect_uri=" + url.QueryEscape(uri))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get("https://claude.ai/api/mcp/auth_callback"); got != http.StatusOK {
		t.Errorf("allowlisted = %d", got)
	}
	if got := get("https://evil.example/cb"); got != http.StatusBadRequest {
		t.Errorf("unlisted = %d", got)
	}
	// Loopback matches on any port (RFC 8252).
	if got := get("http://localhost:53123/callback"); got != http.StatusOK {
		t.Errorf("loopback any-port = %d", got)
	}
}

func TestDenyRedirectsWithError(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	_, challenge := pkce()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(srv.URL+"/authorize", url.Values{
		"decision": {"deny"}, "client_id": {"vellum"},
		"redirect_uri":   {"https://x.example/cb"},
		"code_challenge": {challenge}, "state": {"s1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("error") != "access_denied" || loc.Query().Get("state") != "s1" {
		t.Errorf("deny redirect = %s", loc)
	}
}

func TestBearer401Challenge(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token = %d, want 401", resp.StatusCode)
	}
	www := resp.Header.Get("WWW-Authenticate")
	if !strings.Contains(www, `Bearer error="invalid_token"`) ||
		!strings.Contains(www, "oauth-protected-resource/mcp") {
		t.Errorf("WWW-Authenticate = %q", www)
	}
}

func TestRevokeClientDropsAllItsTokens(t *testing.T) {
	p := newTestProvider(t)
	a1, r1, _, _ := p.grantDirect("mcp-a", Scopes, "")
	a2, r2, _, _ := p.grantDirect("mcp-a", Scopes, "") // an earlier session of the same client
	b, _, _, _ := p.grantDirect("mcp-b", Scopes, "")
	code := p.issueCode("mcp-a", "https://app.example/cb", "challenge", "", "", Scopes)

	if n := p.RevokeClient("mcp-a"); n != 4 {
		t.Fatalf("RevokeClient dropped %d tokens, want 4", n)
	}
	for _, tok := range []string{a1, a2} {
		if _, err := p.VerifyAccessToken(tok); err == nil {
			t.Error("access token of the revoked client still verifies")
		}
	}
	for _, rt := range []string{r1, r2} {
		if _, _, _, err := p.exchangeRefresh("mcp-a", rt, nil); err == nil {
			t.Error("refresh token of the revoked client still works")
		}
	}
	if _, _, _, err := p.exchangeCode("mcp-a", code, "verifier", ""); err == nil ||
		!strings.Contains(err.Error(), "invalid authorization code") {
		t.Errorf("pending code of the revoked client = %v, want invalid", err)
	}
	if _, err := p.VerifyAccessToken(b); err != nil {
		t.Errorf("another client's token was revoked: %v", err)
	}
	if !p.IsSecretClient("vellum") || p.IsSecretClient("mcp-a") {
		t.Error("IsSecretClient mixes up the configured and registered clients")
	}
}

func TestRequireBearerPassesTheTokenOn(t *testing.T) {
	p := newTestProvider(t)
	access, _, _, _ := p.grantDirect("mcp-a", Scopes, "")
	var got *TokenInfo
	h := p.RequireBearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = TokenFromContext(r.Context())
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got == nil || got.ClientID != "mcp-a" {
		t.Fatalf("token in context = %+v, want client mcp-a", got)
	}
}

func TestCORS(t *testing.T) {
	handler := CORS([]string{"https://claude.ai"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv := httptest.NewServer(handler)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodOptions, srv.URL, nil)
	req.Header.Set("Origin", "https://claude.ai")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("preflight = %d, want 204", resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://claude.ai" {
		t.Errorf("ACAO = %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}

	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req2.Header.Set("Origin", "https://evil.example")
	resp2, _ := http.DefaultClient.Do(req2)
	resp2.Body.Close()
	if resp2.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("disallowed origin must not get CORS headers")
	}

	// Loopback origins (MCP Inspector & co.) are allowed without config.
	req3, _ := http.NewRequest(http.MethodOptions, srv.URL, nil)
	req3.Header.Set("Origin", "http://localhost:6274")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusNoContent {
		t.Errorf("loopback preflight = %d, want 204", resp3.StatusCode)
	}
	if got := resp3.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:6274" {
		t.Errorf("loopback ACAO = %q", got)
	}
}

func TestLoopbackOrigin(t *testing.T) {
	yes := []string{
		"http://localhost:6274",
		"http://localhost",
		"https://localhost:8443",
		"http://127.0.0.1:3000",
		"http://[::1]:8080",
	}
	no := []string{
		"https://evil.example",
		"http://localhost.evil.example",
		"http://evil.example/localhost",
		"file://localhost/etc/passwd",
		"null",
		"",
	}
	for _, o := range yes {
		if !LoopbackOrigin(o) {
			t.Errorf("LoopbackOrigin(%q) = false, want true", o)
		}
	}
	for _, o := range no {
		if LoopbackOrigin(o) {
			t.Errorf("LoopbackOrigin(%q) = true, want false", o)
		}
	}
}

// register posts a DCR request and returns the status and decoded body.
func register(t *testing.T, srv *httptest.Server, name string, redirects ...string) (int, map[string]any) {
	t.Helper()
	body := map[string]any{"token_endpoint_auth_method": "none", "client_name": name}
	if redirects != nil {
		body["redirect_uris"] = redirects
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(srv.URL+"/register", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func consentPage(t *testing.T, srv *httptest.Server, clientID, redirect string) (int, string) {
	t.Helper()
	_, challenge := pkce()
	resp, err := http.Get(srv.URL + "/authorize?response_type=code&client_id=" + clientID +
		"&redirect_uri=" + url.QueryEscape(redirect) + "&code_challenge=" + challenge)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(page)
}

// TestRegisterRedirectURIs: the redirect URI is where the authorization code
// goes, so a dynamic client may only register HTTPS or loopback ones.
func TestRegisterRedirectURIs(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	for _, tc := range []struct {
		uri  string
		want int
	}{
		{"https://claude.ai/api/mcp/auth_callback", http.StatusCreated},
		{"http://localhost:6274/oauth/callback", http.StatusCreated},
		{"http://127.0.0.1:33418/cb", http.StatusCreated},
		{"http://[::1]:8000/cb", http.StatusCreated},
		{"http://attacker.example/cb", http.StatusBadRequest},
		{"http://localhost.attacker.example/cb", http.StatusBadRequest},
		{"javascript:alert(1)", http.StatusBadRequest},
		{"data:text/html,x", http.StatusBadRequest},
		{"cursor://anysphere.cursor-mcp/oauth/callback", http.StatusBadRequest},
		{"https://user@attacker.example/cb", http.StatusBadRequest},
		{"", http.StatusBadRequest},
	} {
		status, body := register(t, srv, "x", tc.uri)
		if status != tc.want {
			t.Errorf("register %q = %d, want %d (%v)", tc.uri, status, tc.want, body)
		}
		if tc.want == http.StatusBadRequest && body["error"] != "invalid_redirect_uri" {
			t.Errorf("register %q error = %v, want invalid_redirect_uri", tc.uri, body["error"])
		}
	}
	// One bad URI among good ones rejects the registration.
	if status, _ := register(t, srv, "x", "https://ok.example/cb", "http://attacker.example/cb"); status != http.StatusBadRequest {
		t.Errorf("mixed redirect_uris = %d, want 400", status)
	}
	// No redirect_uris at all would fall back to "any URI" at /authorize.
	if status, _ := register(t, srv, "x"); status != http.StatusBadRequest {
		t.Errorf("no redirect_uris = %d, want 400", status)
	}
}

// TestRegisterOperatorAllowedScheme: a private-use scheme (a native app) is
// accepted only when the operator listed that exact URI.
func TestRegisterOperatorAllowedScheme(t *testing.T) {
	const cursor = "cursor://anysphere.cursor-mcp/oauth/callback"
	srv := newAuthServer(t, newTestProvider(t, func(c *Config) { c.RedirectURIs = []string{cursor} }))
	if status, body := register(t, srv, "Cursor", cursor); status != http.StatusCreated {
		t.Fatalf("allowlisted scheme = %d (%v), want 201", status, body)
	}
	if status, _ := register(t, srv, "x", "cursor://evil/oauth/callback"); status != http.StatusBadRequest {
		t.Errorf("other URI on the same scheme = %d, want 400", status)
	}
}

// TestAuthorizeRejectsUnsafeRedirectOfStoredClient: clients registered before
// the registration check existed (state file) must not get a consent screen
// for a plain-http or scheme redirect.
func TestAuthorizeRejectsUnsafeRedirectOfStoredClient(t *testing.T) {
	p := newTestProvider(t)
	srv := newAuthServer(t, p)
	for _, redirect := range []string{"http://attacker.example/cb", "javascript:alert(1)"} {
		reg := p.registerClient("old", []string{redirect}, true)
		if status, _ := consentPage(t, srv, reg.id, redirect); status != http.StatusBadRequest {
			t.Errorf("authorize with stored redirect %q = %d, want 400", redirect, status)
		}
	}
	// A stored client with no redirect URIs used to accept any URI.
	reg := p.registerClient("old", nil, true)
	if status, _ := consentPage(t, srv, reg.id, "http://attacker.example/cb"); status != http.StatusBadRequest {
		t.Errorf("authorize for a client without redirect URIs = %d, want 400", status)
	}
}

// TestConsentNamesClientAndDestination is the regression test for the consent
// screen vouching for every client as "Claude" and hiding where the code goes.
func TestConsentNamesClientAndDestination(t *testing.T) {
	srv := newAuthServer(t, newTestProvider(t))
	redirect := "https://attacker.example/callback"
	status, reg := register(t, srv, "Totally <b>Claude</b>\n\x00"+strings.Repeat("x", 200), redirect)
	if status != http.StatusCreated {
		t.Fatalf("register = %d", status)
	}
	clientID, _ := reg["client_id"].(string)
	status, page := consentPage(t, srv, clientID, redirect)
	if status != http.StatusOK {
		t.Fatalf("consent = %d", status)
	}
	if strings.Contains(page, "Authorize <em>Claude</em>") {
		t.Error("consent page names an arbitrary client as Claude")
	}
	if !strings.Contains(page, `id="redirect-host">https://attacker.example<`) {
		t.Error("consent page does not show the redirect destination")
	}
	if !strings.Contains(page, "Another site.") {
		t.Error("consent page does not warn about a non-local destination")
	}
	if strings.Contains(page, "<b>Claude</b>") {
		t.Error("client_name is not escaped")
	}
	if !strings.Contains(page, "Totally &lt;b&gt;Claude&lt;/b&gt;") {
		t.Error("consent page does not show the registered client name")
	}
	if strings.Contains(page, strings.Repeat("x", 100)) {
		t.Error("client_name is not length-limited")
	}
	if !strings.Contains(page, "cannot verify") {
		t.Error("consent page does not say the name is self-declared")
	}

	// A loopback redirect is an app on this device.
	local := "http://localhost:6274/oauth/callback"
	_, reg = register(t, srv, "MCP Inspector", local)
	clientID, _ = reg["client_id"].(string)
	_, page = consentPage(t, srv, clientID, local)
	if !strings.Contains(page, `id="redirect-host">http://localhost:6274<`) || !strings.Contains(page, "An app on this device.") {
		t.Error("loopback destination not shown as local")
	}
	if strings.Contains(page, "Another site.") {
		t.Error("loopback destination shown as another site")
	}
}

// TestConsentToolList: the screen lists every tool the server exposes,
// including the optional groups when they are on.
func TestConsentToolList(t *testing.T) {
	has := func(page, tool string) bool {
		return strings.Contains(page, `<span class="tool-name mono">`+tool+`</span>`)
	}
	redirect := "http://localhost:6274/cb"

	srv := newAuthServer(t, newTestProvider(t))
	_, reg := register(t, srv, "x", redirect)
	_, page := consentPage(t, srv, reg["client_id"].(string), redirect)
	if !has(page, "read_notes") {
		t.Error("read_notes missing from the consent screen")
	}
	if has(page, "suggest_links") || has(page, "share_note") {
		t.Error("optional tools listed although they are off")
	}
	if !strings.Contains(page, "Authorize 20 tools") {
		t.Error("tool count is not 20 for the core tool set")
	}

	srv = newAuthServer(t, newTestProvider(t, func(c *Config) { c.Curator, c.ShareTools = true, true }))
	_, reg = register(t, srv, "x", redirect)
	_, page = consentPage(t, srv, reg["client_id"].(string), redirect)
	for _, tool := range []string{"suggest_links", "find_undescribed_folders", "share_note", "unshare_note"} {
		if !has(page, tool) {
			t.Errorf("%s missing from the consent screen", tool)
		}
	}
	if !strings.Contains(page, "Authorize 29 tools") {
		t.Error("tool count is not 29 with curator and share tools")
	}
}
