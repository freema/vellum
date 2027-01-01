// Package auth implements vellum's OAuth 2.1 authorization server and the
// bearer check that guards /mcp and /api.
//
// The model: vellum is both the authorization server and the resource
// server. The owner holds one pre-configured confidential client
// (VELLUM_CLIENT_ID/VELLUM_CLIENT_SECRET); clients such as Claude may also
// register themselves (RFC 7591) as public clients without a secret. A
// public client proves nothing at /token, so approving it on the consent
// screen requires the owner's VELLUM_CLIENT_SECRET. Authorization-code flow
// with mandatory PKCE (S256), opaque in-memory tokens. No user database, no
// external identity provider, no persistence: tokens die with the process,
// clients silently re-authorize. Set StateFile
// (VELLUM_AUTH_STATE_FILE) to keep tokens and registered clients across
// restarts (persist.go).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Lifetimes recycled from openclaw-mcp (production-proven), except the refresh
// token, extended to 30 days so a client re-authorizes far less often.
const (
	AccessTokenTTL  = time.Hour
	AuthCodeTTL     = 10 * time.Minute
	RefreshTokenTTL = 30 * 24 * time.Hour
	reaperInterval  = 5 * time.Minute
)

// Scopes advertised in metadata and shown on the consent screen.
var Scopes = []string{"vault.read", "vault.write", "vault.delete"}

var clientIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{2,63}$`)

// Config is the auth configuration (env names per PHY-112).
type Config struct {
	Enabled      bool     // AUTH_ENABLED
	ClientID     string   // VELLUM_CLIENT_ID (default "vellum")
	ClientSecret string   // VELLUM_CLIENT_SECRET (>= 32 chars)
	IssuerURL    string   // VELLUM_ISSUER_URL — public HTTPS URL behind a proxy
	RedirectURIs []string // VELLUM_REDIRECT_URIS — empty allows any non-empty URI
	// Curator and ShareTools mirror the optional MCP tool groups, so the
	// consent screen lists exactly the tools this server exposes.
	Curator    bool
	ShareTools bool
	TrustProxy bool   // TRUST_PROXY — derive client IP from X-Forwarded-For
	StateFile  string // VELLUM_AUTH_STATE_FILE — optional; empty = in-memory only
}

// TokenInfo is the server-side record of an access token.
type TokenInfo struct {
	Token     string
	ClientID  string
	Scopes    []string
	ExpiresAt time.Time
	// Agent is the name this connection acts under (agent.Valid), given on
	// the consent screen or with the client_credentials grant. It travels
	// with the grant: a refreshed token keeps it. Empty for the owner's own
	// tokens that did not ask for a name.
	Agent string
}

// Authenticator verifies bearer tokens. It is an interface so a future team
// mode (identity→role mapping in vellum.yaml, PHY-119) can slot in.
type Authenticator interface {
	VerifyAccessToken(token string) (*TokenInfo, error)
}

// ErrInvalidToken is returned for unknown or expired access tokens.
var ErrInvalidToken = errors.New("invalid or expired token")

type codeData struct {
	clientID    string
	redirectURI string
	challenge   string // PKCE S256 challenge
	scopes      []string
	resource    string
	agent       string
	createdAt   time.Time
}

type refreshData struct {
	clientID  string
	scopes    []string
	agent     string
	expiresAt time.Time
}

// clientReg is a registered OAuth client. Two kinds exist: the single
// configured confidential client (client_credentials with the shared secret,
// used by the embedded web SPA) and any number of PUBLIC clients that
// self-register via Dynamic Client Registration (RFC 7591) — the MCP clients
// (Inspector, claude.ai, Cursor, …), which authenticate with PKCE and no
// secret. Open registration only hands out a client_id: a public client gets
// a code only after the owner enters the client secret at /authorize.
type clientReg struct {
	id           string
	name         string // client_name from registration: self-declared, shown at consent
	redirectURIs []string
	public       bool // token_endpoint_auth_method == "none" (no client secret)
	secret       string
	createdAt    time.Time
}

// Provider is the single-client OAuth 2.1 provider. All state is in memory;
// lazy expiry on every lookup plus a 5-minute reaper sweep.
type Provider struct {
	cfg    Config
	issuer string // normalized, no trailing slash

	mu      sync.Mutex
	codes   map[string]*codeData
	tokens  map[string]*TokenInfo
	refresh map[string]*refreshData
	clients map[string]*clientReg // configured + dynamically-registered

	stopReaper chan struct{}
}

// NewProvider validates the configuration and builds the provider.
func NewProvider(cfg Config) (*Provider, error) {
	if !cfg.Enabled {
		return nil, errors.New("auth disabled")
	}
	if !clientIDRe.MatchString(cfg.ClientID) {
		return nil, fmt.Errorf("invalid client id %q: need 3-64 chars [a-zA-Z0-9_-]", cfg.ClientID)
	}
	if len(cfg.ClientSecret) < 32 {
		return nil, errors.New("VELLUM_CLIENT_SECRET must be at least 32 characters (openssl rand -hex 32)")
	}
	issuer := strings.TrimRight(cfg.IssuerURL, "/")
	if issuer == "" {
		return nil, errors.New("issuer URL must not be empty")
	}
	if _, err := url.Parse(issuer); err != nil {
		return nil, fmt.Errorf("invalid issuer URL: %w", err)
	}
	p := &Provider{
		cfg:        cfg,
		issuer:     issuer,
		codes:      map[string]*codeData{},
		tokens:     map[string]*TokenInfo{},
		refresh:    map[string]*refreshData{},
		clients:    map[string]*clientReg{},
		stopReaper: make(chan struct{}),
	}
	// The configured confidential client (for the SPA's client_credentials).
	p.clients[cfg.ClientID] = &clientReg{
		id:           cfg.ClientID,
		redirectURIs: cfg.RedirectURIs,
		public:       false,
		secret:       cfg.ClientSecret,
		createdAt:    time.Now(),
	}
	if err := p.loadState(); err != nil {
		return nil, fmt.Errorf("auth state file: %w", err)
	}
	go p.reaper()
	return p, nil
}

// registerClient stores a dynamically-registered client (RFC 7591). MCP
// clients register as public (PKCE, no secret).
func (p *Provider) registerClient(name string, redirectURIs []string, public bool) *clientReg {
	reg := &clientReg{
		id:           "mcp-" + randomToken()[:24],
		name:         name,
		redirectURIs: redirectURIs,
		public:       public,
		createdAt:    time.Now(),
	}
	p.mu.Lock()
	p.clients[reg.id] = reg
	p.saveLocked()
	p.mu.Unlock()
	return reg
}

func (p *Provider) lookupClient(id string) (*clientReg, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reg, ok := p.clients[id]
	return reg, ok
}

// Close stops the background reaper.
func (p *Provider) Close() { close(p.stopReaper) }

// Issuer returns the normalized issuer URL (no trailing slash).
func (p *Provider) Issuer() string { return p.issuer }

func (p *Provider) reaper() {
	t := time.NewTicker(reaperInterval)
	defer t.Stop()
	for {
		select {
		case <-p.stopReaper:
			return
		case now := <-t.C:
			p.mu.Lock()
			for c, d := range p.codes {
				if now.Sub(d.createdAt) > AuthCodeTTL {
					delete(p.codes, c)
				}
			}
			for tk, d := range p.tokens {
				if now.After(d.ExpiresAt) {
					delete(p.tokens, tk)
				}
			}
			for rt, d := range p.refresh {
				if now.After(d.expiresAt) {
					delete(p.refresh, rt)
				}
			}
			p.saveLocked()
			p.mu.Unlock()
		}
	}
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand failure is unrecoverable
	}
	return hex.EncodeToString(b)
}

// secretEquals is a constant-time comparison of the client secret.
func (p *Provider) secretEquals(secret string) bool {
	return subtle.ConstantTimeCompare([]byte(p.cfg.ClientSecret), []byte(secret)) == 1
}

// redirectAllowed applies the openclaw rules: empty allowlist accepts any
// non-empty URI; otherwise exact match, with loopback hosts matching on any
// port (RFC 8252).
func (p *Provider) redirectAllowed(uri string) bool {
	if uri == "" {
		return false
	}
	if len(p.cfg.RedirectURIs) == 0 {
		return true
	}
	req, err := url.Parse(uri)
	if err != nil {
		return false
	}
	for _, allowed := range p.cfg.RedirectURIs {
		if uri == allowed {
			return true
		}
		al, err := url.Parse(allowed)
		if err != nil {
			continue
		}
		if isLoopback(al.Hostname()) && isLoopback(req.Hostname()) &&
			al.Scheme == req.Scheme && al.Hostname() == req.Hostname() && al.Path == req.Path {
			return true // loopback: any port matches
		}
	}
	return false
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// redirectSafe reports whether a dynamically-registered (public) client may
// send the authorization code to uri. The MCP authorization spec requires
// redirect URIs to be HTTPS or loopback: plain http to another machine leaks
// the code on the wire, and schemes such as javascript: or data: run in the
// browser instead of redirecting. Anything else (a native app's private
// scheme, for example) is accepted only when the operator listed that exact
// URI in VELLUM_REDIRECT_URIS.
func (p *Provider) redirectSafe(uri string) bool {
	for _, allowed := range p.cfg.RedirectURIs {
		if uri == allowed {
			return true
		}
	}
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u.Hostname()))
}

// cleanClientName makes a self-declared client_name safe to show: printable
// characters only, trimmed, and short enough that it cannot push the rest of
// the consent screen out of view.
func cleanClientName(name string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(name) {
		if !unicode.IsPrint(r) {
			continue
		}
		if n == 60 {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// redirectAllowedFor validates a redirect URI for a specific client. A
// registered client's own redirect_uris are its allowlist (loopback matches
// on any port, RFC 8252); a client without registered URIs falls back to the
// global VELLUM_REDIRECT_URIS allowlist.
func (p *Provider) redirectAllowedFor(reg *clientReg, uri string) bool {
	if uri == "" {
		return false
	}
	// Checked here as well as at registration: clients registered by an
	// older version (kept in the state file) never went through that check.
	if reg.public && !p.redirectSafe(uri) {
		return false
	}
	if len(reg.redirectURIs) == 0 {
		return p.redirectAllowed(uri)
	}
	req, err := url.Parse(uri)
	if err != nil {
		return false
	}
	for _, allowed := range reg.redirectURIs {
		if uri == allowed {
			return true
		}
		al, err := url.Parse(allowed)
		if err != nil {
			continue
		}
		if isLoopback(al.Hostname()) && isLoopback(req.Hostname()) &&
			al.Scheme == req.Scheme && al.Hostname() == req.Hostname() && al.Path == req.Path {
			return true // loopback: any port matches
		}
	}
	return false
}

func (p *Provider) secretEqualsFor(reg *clientReg, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(reg.secret), []byte(secret)) == 1
}

// issueCode stores a fresh single-use authorization code.
func (p *Provider) issueCode(clientID, redirectURI, challenge, resource, agent string, scopes []string) string {
	code := randomToken()
	p.mu.Lock()
	p.codes[code] = &codeData{
		clientID:    clientID,
		redirectURI: redirectURI,
		challenge:   challenge,
		scopes:      scopes,
		resource:    resource,
		agent:       agent,
		createdAt:   time.Now(),
	}
	p.mu.Unlock()
	return code
}

// exchangeCode redeems an authorization code (single use) after verifying
// the PKCE verifier: BASE64URL(SHA256(verifier)) must equal the challenge.
func (p *Provider) exchangeCode(clientID, code, verifier, redirectURI string) (access, refresh string, scopes []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	data, ok := p.codes[code]
	if !ok || time.Since(data.createdAt) > AuthCodeTTL {
		delete(p.codes, code)
		return "", "", nil, errors.New("invalid authorization code")
	}
	delete(p.codes, code) // single use, even on failure below

	if data.clientID != clientID {
		return "", "", nil, errors.New("client_id mismatch")
	}
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != data.challenge {
		return "", "", nil, errors.New("PKCE verification failed")
	}
	if redirectURI != "" && redirectURI != data.redirectURI {
		return "", "", nil, errors.New("redirect_uri mismatch")
	}

	scopes = data.scopes
	if len(scopes) == 0 {
		scopes = Scopes
	}
	access, refresh = p.issueTokensLocked(clientID, scopes, data.agent)
	return access, refresh, scopes, nil
}

// exchangeRefresh rotates a refresh token and issues a new pair.
func (p *Provider) exchangeRefresh(clientID, token string, requested []string) (access, refresh string, scopes []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	data, ok := p.refresh[token]
	if !ok || time.Now().After(data.expiresAt) {
		delete(p.refresh, token)
		p.saveLocked()
		return "", "", nil, errors.New("invalid refresh token")
	}
	delete(p.refresh, token) // rotation

	if data.clientID != clientID {
		p.saveLocked() // the rotated-out token must not come back after a restart
		return "", "", nil, errors.New("client_id mismatch")
	}
	scopes = data.scopes
	if len(requested) > 0 {
		scopes = requested
	}
	access, refresh = p.issueTokensLocked(clientID, scopes, data.agent)
	return access, refresh, scopes, nil
}

func (p *Provider) issueTokensLocked(clientID string, scopes []string, agent string) (access, refresh string) {
	access, refresh = randomToken(), randomToken()
	now := time.Now()
	p.tokens[access] = &TokenInfo{
		Token:     access,
		ClientID:  clientID,
		Scopes:    scopes,
		ExpiresAt: now.Add(AccessTokenTTL),
		Agent:     agent,
	}
	p.refresh[refresh] = &refreshData{
		clientID:  clientID,
		scopes:    scopes,
		agent:     agent,
		expiresAt: now.Add(RefreshTokenTTL),
	}
	p.saveLocked()
	return access, refresh
}

// grantDirect issues a token pair for the client_credentials grant. The
// caller must have authenticated the client secret already. agent is the
// name the holder of the secret asked to act under, "" for none.
func (p *Provider) grantDirect(clientID string, scopes []string, agent string) (access, refresh string, granted []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	access, refresh = p.issueTokensLocked(clientID, scopes, agent)
	return access, refresh, scopes, nil
}

// VerifyAccessToken implements Authenticator.
func (p *Provider) VerifyAccessToken(token string) (*TokenInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	info, ok := p.tokens[token]
	if !ok || time.Now().After(info.ExpiresAt) {
		delete(p.tokens, token)
		return nil, ErrInvalidToken
	}
	return info, nil
}

// revokeToken drops an access or refresh token (RFC 7009: unknown tokens
// are not an error).
func (p *Provider) revokeToken(token string) {
	p.mu.Lock()
	delete(p.tokens, token)
	delete(p.refresh, token)
	p.saveLocked()
	p.mu.Unlock()
}

// AgentOf names the caller behind a verified token: the name bound to the
// token; for a token without one, "" when it belongs to the configured
// confidential client (the owner) and otherwise the slug of the name the
// client registered with. That last case is a connection approved before
// names existed: it is some agent, not the owner.
func (p *Provider) AgentOf(info *TokenInfo) string {
	if info.Agent != "" || info.ClientID == p.cfg.ClientID {
		return info.Agent
	}
	if reg, ok := p.lookupClient(info.ClientID); ok {
		name, _ := consentAgent(reg, "")
		return name
	}
	return "agent"
}

// IsSecretClient reports whether clientID is the configured confidential
// client. Whoever uses it holds VELLUM_CLIENT_SECRET and can get a new token
// at any time, so revoking its tokens would not disconnect it.
func (p *Provider) IsSecretClient(clientID string) bool {
	return clientID == p.cfg.ClientID
}

// RevokeClient drops every access token, refresh token and pending
// authorization code of a client and reports how many tokens it dropped. The
// registration stays: the client can come back only through the consent
// screen, which asks for the client secret.
func (p *Provider) RevokeClient(clientID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for tk, d := range p.tokens {
		if d.ClientID == clientID {
			delete(p.tokens, tk)
			n++
		}
	}
	for rt, d := range p.refresh {
		if d.clientID == clientID {
			delete(p.refresh, rt)
			n++
		}
	}
	for c, d := range p.codes {
		if d.clientID == clientID {
			delete(p.codes, c)
		}
	}
	p.saveLocked()
	return n
}

type tokenCtxKey struct{}

// TokenFromContext returns the access token RequireBearer verified for the
// request, if any.
func TokenFromContext(ctx context.Context) (*TokenInfo, bool) {
	info, ok := ctx.Value(tokenCtxKey{}).(*TokenInfo)
	return info, ok
}
