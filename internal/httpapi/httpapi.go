// Package httpapi provides the HTTP surface of vellum: health endpoint,
// the /mcp mount, and later the JSON REST API for the SPA (/api/*).
package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/auth"
	"github.com/freema/vellum/internal/obs"
	"github.com/freema/vellum/internal/share"
	"github.com/freema/vellum/internal/vault"
)

// Options configure the router.
type Options struct {
	// MCPHandler, when set, is mounted at /mcp behind the origin check.
	MCPHandler http.Handler
	// API, when set, mounts the JSON REST surface under /api/*.
	API *API
	// SPA, when set, serves static files with an index.html fallback for
	// anything that is not /api/*, /mcp or an OAuth route (PHY-116 supplies
	// the embedded dist).
	SPA fs.FS
	// AllowedOrigins are the browser origins allowed to call /mcp and
	// /api. Same-origin requests and requests without an Origin header
	// (CLI clients) always pass.
	AllowedOrigins []string
	// Auth, when set, mounts the OAuth endpoints and guards /mcp + /api
	// with bearer verification. Nil = auth disabled, everything open.
	Auth *auth.Provider
	// CORSOrigins get CORS response headers (browser clients).
	CORSOrigins []string
	// Activity, when set, records MCP sessions and tool calls hitting /mcp.
	Activity *activity.Recorder
	// Shares, when set, mounts the public /s/{token} routes. This is the one
	// part of vellum that answers without a bearer token, so it exists only
	// when the operator asked for it (VELLUM_SHARING).
	Shares *share.Store
	// Vault backs the public share routes; required alongside Shares.
	Vault *vault.Vault
	// TrustProxy makes the share rate limiter read X-Forwarded-For.
	TrustProxy bool
	// PublicURL is the address vellum is reached at (VELLUM_ISSUER_URL). With
	// auth off, its host joins the Host allowlist: see hostCheck.
	PublicURL string
}

// shareRateLimit bounds anonymous traffic per IP. A reader loads one page and
// one JSON document, so this leaves room for a busy link without leaving the
// endpoint open to being hammered.
const (
	shareRateLimit  = 120
	shareRateWindow = time.Minute
)

// NewRouter returns the root HTTP handler.
func NewRouter(version string, opts Options) http.Handler {
	apiVersion = version
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz(version, opts.Auth != nil))
	guard := func(h http.Handler) http.Handler {
		// Innermost: by then the bearer check has put the token into the
		// request context, which is where the agent name comes from.
		var names TokenNamer
		if opts.Auth != nil {
			names = opts.Auth // a nil *auth.Provider would be a non-nil interface
		}
		h = withAgent(names, h)
		if opts.Auth != nil {
			h = opts.Auth.RequireBearer(h)
		} else {
			// Nothing but the network address protects an open vault, so a
			// rebound DNS name must not count as that address.
			h = hostCheck(allowedHosts(opts), h)
		}
		return originCheck(opts.AllowedOrigins, h)
	}
	if opts.MCPHandler != nil {
		// Never compressed: the Streamable HTTP transport uses SSE.
		mux.Handle("/mcp", guard(mcpRecord(opts.Activity, opts.MCPHandler)))
	}
	if opts.API != nil {
		apiMux := http.NewServeMux()
		opts.API.routes(apiMux)
		mux.Handle("/api/", guard(compress(apiMux)))
	}
	if opts.Shares != nil && opts.Vault != nil {
		// Deliberately outside guard(): a share link has to work for someone
		// who has no token and never will. The token in the URL is the
		// authorization, and publicShares serves nothing else.
		pub := &publicShares{
			store:   opts.Shares,
			vault:   opts.Vault,
			spa:     opts.SPA,
			limiter: newIPLimiter(shareRateLimit, shareRateWindow),
		}
		mux.Handle(PublicMount, compress(pub.handler(opts.TrustProxy)))
	}
	if opts.Auth != nil {
		opts.Auth.Routes(mux)
	}
	if opts.SPA != nil {
		mux.HandleFunc("GET /favicon.ico", faviconHandler(opts.SPA))
		mux.Handle("/", compress(spaHandler(opts.SPA)))
	}
	return auth.CORS(opts.CORSOrigins, recoverAndReport(opts.Activity, mux))
}

// recoverAndReport turns a panic into a 500, reports it to Sentry (when
// enabled) and records an error event into the activity feed so operators see
// MCP/API breakage in the workspace UI, not only in the Sentry dashboard.
func recoverAndReport(rec *activity.Recorder, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				err := fmt.Errorf("panic on %s %s: %v", r.Method, r.URL.Path, v)
				obs.Capture(err, map[string]string{"path": r.URL.Path, "method": r.Method})
				if rec != nil {
					rec.Record(activity.Event{
						Source: "system", Actor: "vellum", Kind: "error",
						Target: r.URL.Path, Detail: fmt.Sprintf("%v", v),
					})
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"internal error"}`))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// spaHandler serves the embedded SPA: real files as-is, unknown *routes* fall
// back to index.html for client-side routing. A missing path that looks like a
// static asset (its last segment has an extension) returns 404 instead of the
// HTML shell — otherwise e.g. /favicon.ico would return HTML and MCP clients
// could not discover a real icon. Client routes (/n/…, /wl/…) are exempt from
// that heuristic: note deep links naturally end in .md and must load the app,
// which then renders its own not-found state.
//
// Cache policy: Vite writes a content hash into every /assets/ filename, so
// those are immutable — cache them for a year. Everything else (index.html,
// favicon) revalidates, so a new deploy is picked up on the next load.
func spaHandler(dist fs.FS) http.Handler {
	fileServer := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" && !spaRoute(path) {
			if f, err := dist.Open(path); err == nil {
				_ = f.Close()
				if strings.HasPrefix(path, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "public, max-age=300")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
			base := path
			if i := strings.LastIndexByte(path, '/'); i >= 0 {
				base = path[i+1:]
			}
			if strings.Contains(base, ".") {
				notFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, dist, "index.html")
	})
}

// spaRoute reports whether path (no leading slash) belongs to the SPA's
// client-side router rather than the static file tree.
func spaRoute(path string) bool {
	return strings.HasPrefix(path, "n/") || strings.HasPrefix(path, "wl/")
}

// faviconHandler serves the vellum SVG mark for /favicon.ico so clients that
// probe the classic path (rather than the HTML <link rel="icon">) get an icon.
func faviconHandler(dist fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := dist.Open("favicon.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer func() { _ = f.Close() }()
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = io.Copy(w, f)
	}
}

// originCheck rejects browser cross-origin requests whose Origin is not
// allowlisted. Same-origin requests (the embedded SPA), loopback origins
// (local tools like the MCP Inspector) and non-browser clients (no Origin
// header) are unaffected; authentication is separate.
func originCheck(allowed []string, next http.Handler) http.Handler {
	set := map[string]bool{}
	for _, o := range allowed {
		set[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && !set[origin] && !sameOrigin(origin, r.Host) &&
			!auth.LoopbackOrigin(origin) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostCheck guards the open (auth off) API and MCP endpoints against DNS
// rebinding. A page on evil.example can point that name at 127.0.0.1 or a LAN
// address and then call vellum "same-origin" from the visitor's browser; the
// only trace is the Host header, which still says evil.example. So without
// auth a request is served only when Host is an IP literal or localhost (a
// rebound name is neither), or a name the operator configured: the host of
// VELLUM_ISSUER_URL or of an allowed origin. With auth on this is not needed:
// the attacker's page has no bearer token.
func hostCheck(allowed map[string]bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(allowed, r.Host) {
			http.Error(w, "host not allowed: with auth off, vellum answers on localhost, on an IP address, "+
				"or on the host of VELLUM_ISSUER_URL / VELLUM_ALLOWED_ORIGINS", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostAllowed reports whether a Host header value passes hostCheck.
func hostAllowed(allowed map[string]bool, hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	return host != "" && allowed[host]
}

// allowedHosts collects the host names the operator configured.
func allowedHosts(opts Options) map[string]bool {
	set := map[string]bool{}
	for _, raw := range append([]string{opts.PublicURL}, opts.AllowedOrigins...) {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			set[strings.ToLower(u.Hostname())] = true
		}
	}
	return set
}

// sameOrigin reports whether the Origin header points at this server.
func sameOrigin(origin, host string) bool {
	rest, ok := strings.CutPrefix(origin, "https://")
	if !ok {
		rest, ok = strings.CutPrefix(origin, "http://")
	}
	return ok && rest == host
}

func handleHealthz(version string, authEnabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": version,
			"auth":    authEnabled,
		})
	}
}
