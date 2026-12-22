package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/auth"
)

// hostReq sends a request to srv with the given Host (and Origin) header, the
// way a browser does after a DNS name was rebound to this server's address.
func hostReq(t *testing.T, srv *httptest.Server, method, path, host, origin string) int {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// TestHostCheckBlocksDNSRebinding: with auth off, a request whose Host is a
// name nobody configured (a rebound attacker domain) must not reach /api or
// /mcp, even though its Origin matches that Host.
func TestHostCheckBlocksDNSRebinding(t *testing.T) {
	srv := newAPIServer(t) // auth off
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/notes"},
		{http.MethodDelete, "/api/notes/welcome.md"},
	} {
		if got := hostReq(t, srv, tc.method, tc.path, "evil.example", "http://evil.example"); got != http.StatusForbidden {
			t.Errorf("%s %s with a rebound Host = %d, want 403", tc.method, tc.path, got)
		}
		if got := hostReq(t, srv, tc.method, tc.path, "evil.example:8080", ""); got != http.StatusForbidden {
			t.Errorf("%s %s with a rebound Host and no Origin = %d, want 403", tc.method, tc.path, got)
		}
	}
	for _, host := range []string{"localhost:8080", "localhost", "127.0.0.1:8080", "[::1]:8080", "192.168.1.20:8080", "LOCALHOST:8080"} {
		if got := hostReq(t, srv, http.MethodGet, "/api/notes", host, ""); got != http.StatusOK {
			t.Errorf("GET /api/notes with Host %q = %d, want 200", host, got)
		}
	}
	// The SPA shell and health check carry no vault data and stay reachable.
	if got := hostReq(t, srv, http.MethodGet, "/healthz", "evil.example", ""); got != http.StatusOK {
		t.Errorf("/healthz with a foreign Host = %d, want 200", got)
	}
}

func TestHostCheckCoversMCPAndConfiguredHosts(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := httptest.NewServer(NewRouter("test", Options{
		MCPHandler:     ok,
		PublicURL:      "https://notes.example.com",
		AllowedOrigins: []string{"http://nas.local:8080"},
	}))
	t.Cleanup(srv.Close)
	for host, want := range map[string]int{
		"evil.example":           http.StatusForbidden,
		"notes.example.com.evil": http.StatusForbidden,
		"notes.example.com":      http.StatusOK,
		"Notes.Example.com:443":  http.StatusOK,
		"nas.local:8080":         http.StatusOK,
		"127.0.0.1:8080":         http.StatusOK,
	} {
		if got := hostReq(t, srv, http.MethodPost, "/mcp", host, ""); got != want {
			t.Errorf("POST /mcp with Host %q = %d, want %d", host, got, want)
		}
	}
}

// TestHostCheckOffWithAuth: with auth on the bearer token is the gate, and a
// deployment behind a proxy must keep working whatever Host it forwards.
func TestHostCheckOffWithAuth(t *testing.T) {
	if !hostAllowed(nil, "127.0.0.1:1") || hostAllowed(nil, "evil.example") || hostAllowed(nil, "") {
		t.Fatal("hostAllowed basics")
	}
	provider, err := auth.NewProvider(auth.Config{
		Enabled: true, ClientID: "vellum", ClientSecret: strings.Repeat("s", 32), IssuerURL: "https://vellum.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(provider.Close)
	srv := httptest.NewServer(NewRouter("test", Options{
		MCPHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }),
		Auth:       provider,
	}))
	t.Cleanup(srv.Close)
	if got := hostReq(t, srv, http.MethodPost, "/mcp", "evil.example", ""); got != http.StatusUnauthorized {
		t.Errorf("auth on, foreign Host, no token = %d, want 401 (not 403)", got)
	}
}

// TestMCPRecordKeepsLargeBodies is the regression test for the activity
// recorder cutting every MCP request over 1 MiB short, which the MCP handler
// then rejected as bad JSON although notes may be up to 10 MB.
func TestMCPRecordKeepsLargeBodies(t *testing.T) {
	rec := activity.New()
	var got int
	var parsed bool
	srv := httptest.NewServer(NewRouter("test", Options{
		Activity: rec,
		MCPHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = len(b)
			parsed = json.Valid(b)
			w.WriteHeader(http.StatusOK)
		}),
	}))
	t.Cleanup(srv.Close)

	for _, size := range []int{3 << 20, mcpInspectLimit + (1 << 20)} {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "write_note", "arguments": map[string]any{
				"path": "big.md", "content": strings.Repeat("a", size),
			}},
		})
		resp, err := http.Post(srv.URL+"/mcp", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got != len(body) || !parsed {
			t.Errorf("%d-byte request: handler saw %d bytes (valid JSON: %v)", len(body), got, parsed)
		}
	}
	// The 3 MiB call is within the inspection limit, so it is logged.
	events := rec.Events("mcp")
	if len(events) != 1 || events[0].Detail != "write_note" {
		t.Errorf("activity events = %+v, want the one write_note call", events)
	}
}
