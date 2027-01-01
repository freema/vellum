// Package activity records what touches the vault at runtime — MCP tool
// calls, connected clients and curator actions — in memory, so the workspace
// UI can show a live Connections panel and an Activity/curator log without a
// database. Everything here is best-effort and bounded: a fixed-size event
// ring and a session map that the HTTP layer populates. Nothing is persisted.
package activity

import (
	"sort"
	"sync"
	"time"
)

// maxEvents caps the in-memory event ring.
const maxEvents = 300

// Event is one thing that happened to the vault.
type Event struct {
	ID     string `json:"id"`
	Source string `json:"source"` // mcp | curator | user
	Actor  string `json:"actor"`  // client name, "Curator" or "You"
	Kind   string `json:"kind"`   // write|read|search|move|delete|tag|link|organize|archive|summary
	Target string `json:"target"` // note title/path or a phrase
	Detail string `json:"detail"`
	// Agent is the agent name of the connection behind an mcp event.
	Agent   string    `json:"agent,omitempty"`
	Pending bool      `json:"pending,omitempty"`
	At      time.Time `json:"at"`
}

// Session is a live (or recently seen) MCP client, keyed by its bearer token.
type Session struct {
	ID        string    `json:"id"` // short, non-secret handle
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	LastTool  string    `json:"lastTool,omitempty"`
	Calls     int       `json:"calls"`
	// Agent is the name the connection acts under (whoami), "" when the
	// HTTP layer did not resolve one.
	Agent string `json:"agent,omitempty"`
	// Where is what the agent said about where it runs (whoami), such as a
	// machine and a project.
	Where    string `json:"where,omitempty"`
	revoked  bool
	clientID string // OAuth client behind the token; empty without auth
}

// Recorder is a concurrency-safe, bounded store of events and sessions.
type Recorder struct {
	mu       sync.Mutex
	events   []Event
	sessions map[string]*Session
	agents   map[string]time.Time // agent name -> last call
	seq      int64
	now      func() time.Time
}

// New returns an empty Recorder using the wall clock.
func New() *Recorder {
	return &Recorder{sessions: map[string]*Session{}, now: time.Now}
}

// idleAfter is how long since LastSeen before a session is reported "idle".
const idleAfter = 90 * time.Second

// agentGone is how long after its last call an agent stops counting as
// connected, and maxAgents how many names are remembered.
const (
	agentGone = time.Hour
	maxAgents = 200
)

// Record appends an event, assigning it an id and timestamp. The oldest
// events are dropped once the ring is full.
func (r *Recorder) Record(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	ev.ID = "e" + itoa(r.seq)
	if ev.At.IsZero() {
		ev.At = r.now()
	}
	r.events = append([]Event{ev}, r.events...)
	if len(r.events) > maxEvents {
		r.events = r.events[:maxEvents]
	}
}

// Touch upserts a session by key and, when tool is non-empty, counts a call.
// key is a stable non-secret handle (e.g. a token hash prefix); clientID is
// the OAuth client the token was issued to, empty when auth is off.
func (r *Recorder) Touch(key, clientID, name, kind, tool string) {
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[key]
	now := r.now()
	if s == nil {
		s = &Session{ID: key, Name: name, Kind: kind, FirstSeen: now}
		r.sessions[key] = s
	}
	if name != "" {
		s.Name = name
	}
	if kind != "" {
		s.Kind = kind
	}
	if clientID != "" {
		s.clientID = clientID
	}
	s.LastSeen = now
	s.revoked = false
	if tool != "" {
		s.LastTool = tool
		s.Calls++
	}
}

// SetAgent records the agent name a session acts under. Unknown keys are
// ignored: Touch creates the session.
func (r *Recorder) SetAgent(key, agent string) {
	if key == "" || agent == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sessions[key]; s != nil {
		s.Agent = agent
	}
}

// SetWhere notes where the agent behind a session says it runs.
func (r *Recorder) SetWhere(key, where string) {
	if key == "" || where == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sessions[key]; s != nil {
		s.Where = where
	}
}

// AgentSeen is one agent name with the time any of its sessions last
// called.
type AgentSeen struct {
	Name     string
	LastSeen time.Time
	Active   bool // called within the idle window
}

// SeenAgent notes that an agent of this name just called. Agents are
// tracked apart from sessions: without auth a session is keyed by address,
// so two agents on one machine share one, and `vellum watch` calls the REST
// API, which has no session at all.
func (r *Recorder) SeenAgent(name string) {
	if name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.agents == nil {
		r.agents = map[string]time.Time{}
	}
	if _, known := r.agents[name]; !known && len(r.agents) >= maxAgents {
		// Without auth a client picks its own name, so the map is bounded:
		// the name seen longest ago makes room.
		oldest, at := "", now
		for n, t := range r.agents {
			if !t.After(at) {
				oldest, at = n, t
			}
		}
		delete(r.agents, oldest)
	}
	r.agents[name] = now
}

// Agents lists the agents that called within agentGone, most recently seen
// first.
func (r *Recorder) Agents() []AgentSeen {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	out := make([]AgentSeen, 0, len(r.agents))
	for name, at := range r.agents {
		if now.Sub(at) > agentGone {
			delete(r.agents, name)
			continue
		}
		out = append(out, AgentSeen{Name: name, LastSeen: at, Active: now.Sub(at) <= idleAfter})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ClientID is the OAuth client the session's token was issued to, empty
// when auth is off.
func (s Session) ClientID() string { return s.clientID }

// ClientOf returns the OAuth client of a session ("" without auth) and
// whether the session exists.
func (r *Recorder) ClientOf(id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	if !ok {
		return "", false
	}
	return s.clientID, true
}

// RevokeClient drops every session of an OAuth client (one per access token
// it used) and reports how many it dropped.
func (r *Recorder) RevokeClient(clientID string) int {
	if clientID == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for k, s := range r.sessions {
		if s.clientID == clientID {
			delete(r.sessions, k)
			n++
		}
	}
	return n
}

// Events returns a copy filtered by source ("", "all" or a source name),
// newest first.
func (r *Recorder) Events(source string) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Event, 0, len(r.events))
	for _, e := range r.events {
		if source != "" && source != "all" && e.Source != source {
			continue
		}
		out = append(out, e)
	}
	return out
}

// SessionView is a Session enriched with a derived status for the API.
type SessionView struct {
	Session
	Status string `json:"status"` // active | idle
}

// Sessions returns non-revoked sessions that called within agentGone, most
// recently seen first, each with an active/idle status derived from
// LastSeen. The server cannot tell a quiet client from one that left, and a
// client gets a new session with every new token, so older ones would only
// pile up.
func (r *Recorder) Sessions() []SessionView {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []SessionView
	for _, s := range r.sessions {
		if s.revoked || now.Sub(s.LastSeen) > agentGone {
			continue
		}
		status := "active"
		if now.Sub(s.LastSeen) > idleAfter {
			status = "idle"
		}
		out = append(out, SessionView{Session: *s, Status: status})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// TotalCalls sums calls across live sessions.
func (r *Recorder) TotalCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, s := range r.sessions {
		if !s.revoked {
			n += s.Calls
		}
	}
	return n
}

// CuratorChangesSince counts curator events newer than d ago.
func (r *Recorder) CuratorChangesSince(d time.Duration) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := r.now().Add(-d)
	n := 0
	for _, e := range r.events {
		if e.Source == "curator" && e.At.After(cutoff) {
			n++
		}
	}
	return n
}

// itoa is a tiny base-10 formatter avoiding an strconv import churn.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
