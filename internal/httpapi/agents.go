package httpapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/agent"
	"github.com/freema/vellum/internal/auth"
	"github.com/freema/vellum/internal/vault"
)

// Who is calling (M9). Every guarded request gets an agent name, carried in
// the agent.Header request header so the MCP tools (which see the request's
// headers, not its context) and the REST handlers read it the same way.

// withAgent resolves the caller's agent name and writes it into the request
// header, replacing whatever the client sent. It runs inside the bearer
// check.
func withAgent(names TokenNamer, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(agent.Header, resolveAgent(r, names))
		r.Header.Set(agent.SessionHeader, sessionKey(r))
		next.ServeHTTP(w, r)
	})
}

// TokenNamer names the caller behind a verified token (*auth.Provider).
type TokenNamer interface {
	AgentOf(info *auth.TokenInfo) string
}

// resolveAgent names the caller. With auth on the name is the one bound to
// the token (given on the consent screen), and a token without a name is the
// owner's: only the holder of the client secret gets one. With auth off
// nothing is verified, so the client may name itself with the agent.Header
// header or an ?agent= query parameter on the MCP URL; otherwise the
// workspace is the owner and an MCP client is named after its User-Agent.
func resolveAgent(r *http.Request, names TokenNamer) string {
	if info, ok := auth.TokenFromContext(r.Context()); ok {
		name := info.Agent
		if names != nil {
			name = names.AgentOf(info)
		}
		if name != "" {
			return name
		}
		return agent.Owner
	}
	if name := agent.Slug(r.Header.Get(agent.Header)); name != "" {
		return name
	}
	if name := agent.Slug(r.URL.Query().Get("agent")); name != "" {
		return name
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return agent.Owner
	}
	if ua := r.UserAgent(); ua != "" {
		name, _ := clientIdentity(ua)
		if i := strings.IndexAny(name, "/ ("); i > 0 && name == ua[:min(len(ua), len(name))] {
			name = name[:i] // an unknown client: its product token, without the version
		}
		if name = agent.Slug(name); name != "" {
			return name
		}
	}
	return "agent"
}

// agentOf returns the agent name withAgent resolved for the request.
func agentOf(r *http.Request) string {
	if name := r.Header.Get(agent.Header); agent.Valid(name) {
		return name
	}
	return agent.Owner
}

// apiTask is a task as /api/tasks and /api/agents report it.
type apiTask struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Assignee  string `json:"assignee,omitempty"`
	From      string `json:"from,omitempty"`
	ClaimedBy string `json:"claimedBy,omitempty"`
	// ClaimedAt is RFC 3339; ClaimLive says whether the claim still holds,
	// so a client needs neither the TTL nor a clock in step with the server.
	ClaimedAt string `json:"claimedAt,omitempty"`
	ClaimLive bool   `json:"claimLive,omitempty"`
}

func (a *API) apiTask(e vault.Entry, now time.Time) apiTask {
	t := apiTask{
		Path: e.Path, Title: e.Title, Status: e.Status,
		Assignee: e.Assignee, From: e.From, ClaimedBy: e.ClaimedBy,
	}
	if e.ClaimedAt != 0 {
		t.ClaimedAt = time.Unix(e.ClaimedAt, 0).UTC().Format(time.RFC3339)
		t.ClaimLive = e.ClaimLive(now, a.Vault.ClaimTTL())
	}
	return t
}

// handleTasks lists task notes. assignee filters by who the task is for
// ("me" is the caller); available=true keeps what an agent could start now:
// backlog, or in-progress with an expired claim. `vellum watch` polls it
// with both.
func (a *API) handleTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status != "" && !vault.ValidStatus(status) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}
	caller := agentOf(r)
	assignee := q.Get("assignee")
	if assignee == "me" {
		assignee = caller
	}
	// A named REST caller asking for its own tasks is an agent waiting for
	// work (`vellum watch`): it counts as connected, so handoff_task does
	// not tell the sender that nobody is there.
	if a.Activity != nil && caller != agent.Owner && assignee == caller {
		a.Activity.SeenAgent(caller)
	}
	now := time.Now()
	entries := a.Index.Tasks(vault.TaskFilter{
		Status: status, Project: q.Get("project"), Assignee: assignee,
		Available: q.Get("available") == "true", Now: now, TTL: a.Vault.ClaimTTL(),
	})
	tasks := make([]apiTask, len(entries))
	for i, e := range entries {
		tasks[i] = a.apiTask(e, now)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// handleWhoami tells a REST client the name it acts under.
func (a *API) handleWhoami(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"agent":           agentOf(r),
		"claimTtlSeconds": int(a.Vault.ClaimTTL() / time.Second),
	})
}

// handleHandoff assigns a task from the workspace (or a script): the same
// edit as the handoff_task tool, with the caller as `from`.
func (a *API) handleHandoff(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path         string `json:"path"`
		To           string `json:"to"`
		Message      string `json:"message"`
		ExpectedHash string `json:"expectedHash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	from := agentOf(r)
	state, err := a.Vault.Handoff(req.Path, vault.HandoffOptions{
		From: from, To: req.To, Message: req.Message, ExpectedHash: req.ExpectedHash,
	})
	if err != nil {
		apiError(w, err)
		return
	}
	_ = a.Index.Update(state.Path)
	if a.Activity != nil {
		a.Activity.Record(activity.Event{
			Source: "user", Actor: "You", Kind: "handoff", Target: state.Path,
			Detail: "handed over to " + state.Assignee, Agent: from,
		})
	}
	w.Header().Set("ETag", `"`+state.Hash+`"`)
	writeJSON(w, http.StatusOK, map[string]string{
		"path": state.Path, "assignee": state.Assignee, "from": state.From,
		"status": state.Status, "etag": state.Hash,
	})
}

// handleAgents is the workspace's "who is working on what": every agent
// name that is connected or appears on an open task, with the tasks waiting
// for it and the ones it holds.
func (a *API) handleAgents(w http.ResponseWriter, r *http.Request) {
	type agentPlace struct {
		Where   string `json:"where,omitempty"`
		Client  string `json:"client"`
		Status  string `json:"status"`
		LastAgo string `json:"lastAgo"`
	}
	type agentView struct {
		Name string `json:"name"`
		// Status is active or idle for a connected agent, offline for a
		// name known only from task notes.
		Status  string `json:"status"`
		LastAgo string `json:"lastAgo,omitempty"`
		// Icon and About are what the agent said about itself (whoami);
		// Places its connections, with where each says it runs.
		Icon     string       `json:"icon,omitempty"`
		About    string       `json:"about,omitempty"`
		Places   []agentPlace `json:"places"`
		Working  []apiTask    `json:"working"` // held with a live claim
		Waiting  []apiTask    `json:"waiting"` // assigned and free to start
		IsCaller bool         `json:"isCaller,omitempty"`
	}
	now := time.Now()
	views := map[string]*agentView{}
	get := func(name string) *agentView {
		v := views[name]
		if v == nil {
			v = &agentView{Name: name, Status: "offline", Working: []apiTask{}, Waiting: []apiTask{}, Places: []agentPlace{}}
			pr := a.Profiles.Get(name)
			v.Icon, v.About = pr.Icon, pr.About
			views[name] = v
		}
		return v
	}
	// An agent that introduced itself stays listed when it is not connected
	// and holds no task: its face and what it is for are still needed, to
	// read what it said and to pick it for a handoff.
	for _, pr := range a.Profiles.All() {
		get(pr.Name)
	}
	if a.Activity != nil {
		for _, s := range a.Activity.Agents() {
			v := get(s.Name)
			v.Status = "idle"
			if s.Active {
				v.Status = "active"
			}
			v.LastAgo = reltime(now.Sub(s.LastSeen))
		}
		// One place per where (or per client, when it did not say): an
		// agent that reconnects gets a new session for the same place.
		for _, s := range a.Activity.Sessions() {
			v := views[s.Agent]
			if v == nil || len(v.Places) >= 8 {
				continue
			}
			dup := false
			for _, p := range v.Places {
				if p.Where == s.Where && p.Client == s.Name {
					dup = true
					break
				}
			}
			if !dup {
				v.Places = append(v.Places, agentPlace{
					Where: s.Where, Client: s.Name, Status: s.Status, LastAgo: reltime(now.Sub(s.LastSeen)),
				})
			}
		}
	}
	ttl := a.Vault.ClaimTTL()
	for _, e := range a.Index.Tasks(vault.TaskFilter{}) {
		if e.Status == vault.StatusDone {
			continue
		}
		if e.ClaimLive(now, ttl) {
			v := get(e.ClaimedBy)
			v.Working = append(v.Working, a.apiTask(e, now))
			continue
		}
		if e.Assignee != "" && agent.Valid(e.Assignee) {
			v := get(e.Assignee)
			v.Waiting = append(v.Waiting, a.apiTask(e, now))
		}
	}
	caller := agentOf(r)
	out := make([]*agentView, 0, len(views))
	for _, v := range views {
		v.IsCaller = v.Name == caller
		out = append(out, v)
	}
	rank := map[string]int{"active": 0, "idle": 1, "offline": 2}
	sort.Slice(out, func(i, j int) bool {
		if rank[out[i].Status] != rank[out[j].Status] {
			return rank[out[i].Status] < rank[out[j].Status]
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"agents":          out,
		"claimTtlSeconds": int(ttl / time.Second),
	})
}

// progressCache keeps the parsed Progress lines of task notes, keyed by
// path and valid while the note's size and modification time stay the same.
type progressCache struct {
	mu    sync.Mutex
	notes map[string]cachedProgress
}

type cachedProgress struct {
	modTime, size int64
	entries       []vault.ProgressEntry
}

// maxMessageNotes bounds how many task notes one request reads, newest
// first: the feed shows recent traffic, not the vault's whole history.
const maxMessageNotes = 300

// handleAgentMessages returns what agents said to each other: the handoff
// and progress lines of all task notes as one timeline, oldest first, the
// last `limit` of them (default 100, at most 500). It is read from the
// notes on each call, so it survives restarts and needs no store.
func (a *API) handleAgentMessages(w http.ResponseWriter, r *http.Request) {
	type message struct {
		At      time.Time `json:"at"`
		Agent   string    `json:"agent"`
		To      string    `json:"to,omitempty"`
		Message string    `json:"message"`
		Path    string    `json:"path"`
		Title   string    `json:"title"`
		Status  string    `json:"status"`
		seq     int
	}
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, 500)
	}
	tasks := a.Index.Tasks(vault.TaskFilter{})
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ModTime > tasks[j].ModTime })
	if len(tasks) > maxMessageNotes {
		tasks = tasks[:maxMessageNotes]
	}

	a.progress.mu.Lock()
	if a.progress.notes == nil {
		a.progress.notes = map[string]cachedProgress{}
	}
	seen := make(map[string]bool, len(tasks))
	out := []message{}
	for _, e := range tasks {
		seen[e.Path] = true
		c, ok := a.progress.notes[e.Path]
		if !ok || c.modTime != e.ModTime || c.size != e.Size {
			c = cachedProgress{modTime: e.ModTime, size: e.Size}
			if raw, err := a.Vault.ReadRaw(e.Path); err == nil {
				c.entries = vault.ParseProgress(raw)
			}
			a.progress.notes[e.Path] = c
		}
		for i, p := range c.entries {
			out = append(out, message{
				At: p.At, Agent: p.Agent, To: p.To, Message: p.Message,
				Path: e.Path, Title: e.Title, Status: e.Status, seq: i,
			})
		}
	}
	for p := range a.progress.notes {
		if !seen[p] {
			delete(a.progress.notes, p)
		}
	}
	a.progress.mu.Unlock()

	// Lines carry the time to the minute: within one, keep a note's own
	// order and keep notes together.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].seq < out[j].seq
	})
	total := len(out)
	if total > limit {
		out = out[total-limit:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out, "total": total})
}
