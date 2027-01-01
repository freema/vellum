package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/agent"
	"github.com/freema/vellum/internal/auth"
	"github.com/freema/vellum/internal/vault"
)

// mcpInspectLimit is how much of an MCP request mcpRecord buffers to log the
// tool call: a note at the vault's size limit, plus room for JSON escaping.
// Larger requests pass through unlogged.
const mcpInspectLimit = 2 * vault.DefaultMaxFileSize

// mcpRecord wraps the /mcp handler to populate the activity recorder: every
// authorized request touches a session (so the Connections panel is live) and
// every tools/call is logged. It reads and restores the request body, so the
// downstream MCP handler is unaffected.
func mcpRecord(rec *activity.Recorder, next http.Handler) http.Handler {
	if rec == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Body != nil {
			// Only the part that is inspected is capped; the handler still gets
			// the whole request. Replacing the body with the capped read used
			// to cut every request over the cap short.
			orig := r.Body
			body, err := io.ReadAll(io.LimitReader(orig, mcpInspectLimit+1))
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(body), orig), orig}
			if err == nil && len(body) <= mcpInspectLimit {
				key := sessionKey(r)
				clientID := ""
				if info, ok := auth.TokenFromContext(r.Context()); ok {
					clientID = info.ClientID
				}
				name, kind := clientIdentity(r.UserAgent())
				who := r.Header.Get(agent.Header) // set by withAgent
				method, tool, target := parseRPC(body)
				if method == "tools/call" && tool != "" {
					rec.Touch(key, clientID, name, kind, tool)
					rec.Record(activity.Event{
						Source: "mcp", Actor: name, Kind: toolKind(tool),
						Target: target, Detail: tool, Agent: who,
					})
				} else {
					rec.Touch(key, clientID, name, kind, "")
				}
				rec.SetAgent(key, who)
				rec.SeenAgent(who)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sessionKey derives a stable, non-secret handle for a client from its bearer
// token (hashed) or, without auth, its remote address.
func sessionKey(r *http.Request) string {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && tok != "" {
		sum := sha256.Sum256([]byte(tok))
		return "sk-" + hex.EncodeToString(sum[:])[:8]
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	if host == "" {
		host = "local"
	}
	sum := sha256.Sum256([]byte("ip:" + host))
	return "sk-" + hex.EncodeToString(sum[:])[:8]
}

// clientIdentity best-effort names a client from its User-Agent.
func clientIdentity(ua string) (name, kind string) {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "claude-code") || strings.Contains(l, "claude code"):
		return "Claude Code", "CLI · stdio→http"
	case strings.Contains(l, "claude") && strings.Contains(l, "desktop"):
		return "Claude Desktop", "Desktop app"
	case strings.Contains(l, "claude"):
		return "claude.ai", "Web · connector"
	case strings.Contains(l, "codex"):
		return "Codex", "CLI"
	case strings.Contains(l, "cursor"):
		return "Cursor", "Editor"
	case strings.Contains(l, "chatgpt") || strings.Contains(l, "openai"):
		return "ChatGPT", "Web · connector"
	case strings.Contains(l, "python"):
		return "Python client", "SDK"
	case strings.Contains(l, "node"):
		return "Node client", "SDK"
	case ua == "":
		return "MCP client", "Streamable HTTP"
	default:
		if len(ua) > 24 {
			ua = ua[:24]
		}
		return ua, "Streamable HTTP"
	}
}

// parseRPC pulls the method, tool name and a target from a JSON-RPC body
// (single object or the first element of a batch). Best-effort; unknown
// shapes return empty strings.
func parseRPC(body []byte) (method, tool, target string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []json.RawMessage
		if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 {
			trimmed = arr[0]
		}
	}
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Name      string `json:"name"`
			Arguments struct {
				Path  string `json:"path"`
				From  string `json:"from"`
				Query string `json:"query"`
			} `json:"arguments"`
		} `json:"params"`
	}
	if json.Unmarshal(trimmed, &msg) != nil {
		return "", "", ""
	}
	target = msg.Params.Arguments.Path
	if target == "" {
		target = msg.Params.Arguments.From
	}
	if target == "" && msg.Params.Arguments.Query != "" {
		target = "“" + msg.Params.Arguments.Query + "”"
	}
	return msg.Method, msg.Params.Name, target
}

var toolKinds = map[string]string{
	"read_note": "read", "list_notes": "read", "list_tags": "read",
	"get_backlinks": "read", "list_tasks": "read",
	"search_notes": "search",
	"write_note":   "write", "patch_note": "write", "append_to_note": "write", "prepend_to_note": "write", "replace_in_note": "write",
	"move_note": "move", "delete_note": "delete",
	"add_tags": "tag", "remove_tags": "tag", "set_status": "organize",
	"handoff_task": "handoff", "claim_task": "claim", "whoami": "read",
	"share_note": "share", "unshare_note": "unshare",
}

func toolKind(tool string) string {
	if k, ok := toolKinds[tool]; ok {
		return k
	}
	return "read"
}

var kindVerb = map[string]string{
	"check": "checked",
	"read":  "read", "write": "wrote", "search": "searched", "move": "moved",
	"delete": "deleted", "tag": "tagged", "link": "linked",
	"organize": "organized", "archive": "archived", "summary": "summarized",
	"share": "shared", "unshare": "stopped sharing",
	"handoff": "handed over", "claim": "claimed",
	"revoke": "revoked access for",
	"error":  "hit an error in",
}

func kindToVerb(kind string) string {
	if v, ok := kindVerb[kind]; ok {
		return v
	}
	return kind
}

// ---- endpoint handlers ----

func (a *API) handleConnections(w http.ResponseWriter, r *http.Request) {
	type conn struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		Mono     string `json:"mono"`
		Status   string `json:"status"`
		Since    string `json:"since"`
		LastTool string `json:"lastTool,omitempty"`
		LastAgo  string `json:"lastAgo"`
		Calls    int    `json:"calls"`
		// Agent is the name the connection acts under, as whoami reports it.
		Agent string `json:"agent,omitempty"`
		// Revocable is false when Revoke could not cut the client off:
		// auth is off, or the client holds the client secret.
		Revocable bool `json:"revocable"`
	}
	now := time.Now()
	sessions := a.Activity.Sessions()
	conns := make([]conn, 0, len(sessions))
	active := 0
	agents := map[string]bool{}
	for _, s := range sessions {
		if s.Status == "active" {
			active++
		}
		// An agent with three sessions is one agent; a session without a
		// name counts for itself.
		who := s.Agent
		if who == "" {
			who = "session:" + s.ID
		}
		agents[who] = true
		conns = append(conns, conn{
			ID: s.ID, Name: s.Name, Kind: s.Kind, Mono: monogram(s.Name),
			Status: s.Status, Since: durSince(now.Sub(s.FirstSeen)),
			LastTool: s.LastTool, LastAgo: reltime(now.Sub(s.LastSeen)), Calls: s.Calls,
			Agent:     s.Agent,
			Revocable: a.revocable(s.ClientID()),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"endpoint":    a.Endpoint,
		"activeCount": active,
		// connectedCount is how many agents called within the last hour;
		// activeCount how many sessions are calling right now.
		"connectedCount": len(agents),
		"totalCalls":     a.Activity.TotalCalls(),
		"connections":    conns,
	})
}

// revocable reports whether revoking the client's tokens disconnects it.
func (a *API) revocable(clientID string) bool {
	return a.Revoker != nil && clientID != "" && !a.Revoker.IsSecretClient(clientID)
}

// handleRevoke cuts off the OAuth client behind a connection: all its access
// and refresh tokens go, so its next call fails and it has to pass the
// consent screen (and the client secret) again. Hiding the session alone
// would not do: the client's next call would bring it back.
func (a *API) handleRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := a.Activity.ClientOf(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such session"})
		return
	}
	switch {
	case a.Revoker == nil || clientID == "":
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "Auth is off, so this connection has no token to revoke",
		})
		return
	case a.Revoker.IsSecretClient(clientID):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "This connection uses the client secret; rotate VELLUM_CLIENT_SECRET to cut it off",
		})
		return
	}
	name := id
	for _, s := range a.Activity.Sessions() {
		if s.ID == id {
			name = s.Name
			break
		}
	}
	tokens := a.Revoker.RevokeClient(clientID)
	a.Activity.RevokeClient(clientID)
	a.recordUser("revoke", name, id)
	writeJSON(w, http.StatusOK, map[string]any{"revoked": id, "tokens": tokens})
}

func (a *API) handleActivity(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	filter := r.URL.Query().Get("filter")
	all := a.Activity.Events("all")

	type ev struct {
		ID      string `json:"id"`
		Source  string `json:"source"`
		Actor   string `json:"actor"`
		Agent   string `json:"agent,omitempty"`
		Kind    string `json:"kind"`
		Verb    string `json:"verb"`
		Target  string `json:"target"`
		Detail  string `json:"detail"`
		Pending bool   `json:"pending,omitempty"`
		Time    string `json:"time"`
		// error fields (only for kind == "error")
		IsError bool   `json:"isError,omitempty"`
		Level   string `json:"level,omitempty"`
		Tool    string `json:"tool,omitempty"`
		Status  int    `json:"status,omitempty"`
		Session string `json:"session,omitempty"`
	}

	errorCount := 0
	out := []ev{}
	lastRun := "never"
	for _, e := range all {
		isErr := e.Kind == "error"
		if isErr {
			errorCount++
		}
		if e.Source == "curator" && lastRun == "never" {
			lastRun = reltime(now.Sub(e.At))
		}
		switch filter {
		case "", "all":
		case "errors":
			if !isErr {
				continue
			}
		default: // mcp | curator | user
			if e.Source != filter {
				continue
			}
		}
		item := ev{
			ID: e.ID, Source: e.Source, Actor: e.Actor, Agent: e.Agent, Kind: e.Kind, Verb: kindToVerb(e.Kind),
			Target: a.prettyTarget(e.Target), Detail: e.Detail, Pending: e.Pending,
			Time: reltime(now.Sub(e.At)),
		}
		if isErr {
			item.IsError = true
			item.Level = "error"
			item.Tool = e.Target
			item.Status = http.StatusInternalServerError
			item.Session = e.Actor
		}
		out = append(out, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"curator": map[string]any{
			"enabled":  a.Curator,
			"changes":  a.Activity.CuratorChangesSince(24 * time.Hour),
			"watching": a.Index.Len(),
			"lastRun":  lastRun,
			"report":   a.curatorReportOrNil(),
		},
		"events":     out,
		"errorCount": errorCount,
	})
}

// prettyTarget resolves a vault path to its note title where possible.
func (a *API) prettyTarget(target string) string {
	if target == "" {
		return target
	}
	if e, ok := a.Index.Get(target); ok && e.Title != "" {
		return e.Title
	}
	return target
}

func (a *API) handleNotifications(w http.ResponseWriter, r *http.Request) {
	type notif struct {
		ID    string `json:"id"`
		Kind  string `json:"kind"`
		Title string `json:"title"`
		Body  string `json:"body"`
		Time  string `json:"time"`
		Read  bool   `json:"read"`
	}
	var items []notif
	now := time.Now()

	if a.Curator {
		if untagged := a.Index.FindUntagged(); len(untagged) > 0 {
			items = append(items, notif{
				ID: "nt-untagged", Kind: "curator",
				Title: plural(len(untagged), "note needs tags", "notes need tags"),
				Body:  "The curator can suggest tags from content.", Time: "now",
			})
		}
		if stale := a.Index.FindInboxStale(a.Structure.Inbox, 14*24*time.Hour); len(stale) > 0 {
			items = append(items, notif{
				ID: "nt-stale", Kind: "curator",
				Title: plural(len(stale), "inbox note is getting stale", "inbox notes are getting stale"),
				Body:  "Sitting in the inbox for over two weeks.", Time: "now",
			})
		}
	}
	if inprog := a.Index.ListTasks("in-progress", ""); len(inprog) > 0 {
		items = append(items, notif{
			ID: "nt-tasks", Kind: "task",
			Title: plural(len(inprog), "task in progress", "tasks in progress"),
			Body:  "Open work across the vault.", Time: "now",
		})
	}
	for _, s := range a.Activity.Sessions() {
		if s.Status == "active" {
			items = append(items, notif{
				ID: "nt-conn-" + s.ID, Kind: "mcp",
				Title: s.Name + " connected", Body: "Active MCP session",
				Time: reltime(now.Sub(s.FirstSeen)),
			})
		}
	}

	unread := 0
	for _, n := range items {
		if !n.Read {
			unread++
		}
	}
	if items == nil {
		items = []notif{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": items, "unread": unread})
}

// curatorSample is how many notes, folders or tags a report names per
// finding; the count is always the whole number.
const curatorSample = 8

type curatorNote struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

type curatorFinding struct {
	Count  int           `json:"count"`
	Sample []curatorNote `json:"sample"`
}

// curatorReport is what the curator found in the vault: what could use a
// tag, a link, a folder or a description, and how tidy the tags are. It is
// read from the index; nothing in the vault changes.
type curatorReport struct {
	Notes              int            `json:"notes"`
	Untagged           curatorFinding `json:"untagged"`
	Orphans            curatorFinding `json:"orphans"`
	StaleInbox         curatorFinding `json:"staleInbox"`
	UndescribedFolders curatorFinding `json:"undescribedFolders"`
	Tags               struct {
		Total int `json:"total"`
		// UsedOnce are tags on a single note; Once names some of them.
		UsedOnce int      `json:"usedOnce"`
		Once     []string `json:"once"`
		// Variants are groups of tags that look like one tag written in
		// several ways, the most used spelling first.
		Variants [][]vault.TagCount `json:"variants"`
	} `json:"tags"`
	// Findings is the number of things to look at, for the one-line summary.
	Findings int `json:"findings"`
}

func (a *API) curatorReport() curatorReport {
	finding := func(entries []vault.Entry) curatorFinding {
		f := curatorFinding{Count: len(entries), Sample: []curatorNote{}}
		for _, e := range entries[:min(len(entries), curatorSample)] {
			f.Sample = append(f.Sample, curatorNote{Path: e.Path, Title: e.Title})
		}
		return f
	}
	r := curatorReport{Notes: a.Index.Len()}
	r.Untagged = finding(a.Index.FindUntagged())
	r.Orphans = finding(a.Index.FindOrphans())
	r.StaleInbox = finding(a.Index.FindInboxStale(a.Structure.Inbox, 14*24*time.Hour))
	folders := a.Index.FindUndescribedFolders(5)
	r.UndescribedFolders = curatorFinding{Count: len(folders), Sample: []curatorNote{}}
	for _, f := range folders[:min(len(folders), curatorSample)] {
		r.UndescribedFolders.Sample = append(r.UndescribedFolders.Sample, curatorNote{Path: f.Path, Title: f.Dir})
	}
	tags := a.Index.Tags()
	r.Tags.Total = len(tags)
	r.Tags.Once = []string{}
	for _, t := range tags {
		if t.Count == 1 {
			r.Tags.UsedOnce++
			if len(r.Tags.Once) < 3*curatorSample {
				r.Tags.Once = append(r.Tags.Once, t.Tag)
			}
		}
	}
	r.Tags.Variants = a.Index.TagVariants()
	if r.Tags.Variants == nil {
		r.Tags.Variants = [][]vault.TagCount{}
	}
	if len(r.Tags.Variants) > curatorSample {
		r.Tags.Variants = r.Tags.Variants[:curatorSample]
	}
	r.Findings = r.Untagged.Count + r.Orphans.Count + r.StaleInbox.Count + r.UndescribedFolders.Count + len(r.Tags.Variants)
	return r
}

// curatorReportOrNil is the report for the Activity panel, nil with the
// curator off.
func (a *API) curatorReportOrNil() *curatorReport {
	if !a.Curator {
		return nil
	}
	r := a.curatorReport()
	return &r
}

// handleCuratorRun takes a fresh look at the vault and logs one line with
// what it found. It used to log up to three "pending changes" that pointed
// at the first untagged, orphaned and stale note and changed nothing; the
// panel counted them as changes made.
func (a *API) handleCuratorRun(w http.ResponseWriter, r *http.Request) {
	if !a.Curator {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "changes": 0})
		return
	}
	rep := a.curatorReport()
	a.Activity.Record(activity.Event{
		Source: "curator", Actor: "Curator", Kind: "check",
		Target: "the vault",
		Detail: fmt.Sprintf("checked %d notes: %d untagged, %d unlinked, %d stale in the inbox, %d folders without a description, %d tag groups to merge, %d of %d tags used once",
			rep.Notes, rep.Untagged.Count, rep.Orphans.Count, rep.StaleInbox.Count, rep.UndescribedFolders.Count,
			len(rep.Tags.Variants), rep.Tags.UsedOnce, rep.Tags.Total),
	})
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "changes": rep.Findings, "report": rep})
}

func (a *API) handleListFolders(w http.ResponseWriter, r *http.Request) {
	dirs, err := a.Vault.ListDirs()
	if err != nil {
		apiError(w, err)
		return
	}
	if dirs == nil {
		dirs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": dirs})
}

func (a *API) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if err := a.Vault.CreateDir(req.Path); err != nil {
		apiError(w, err)
		return
	}
	path := strings.TrimRight(req.Path, "/")
	a.recordUser("organize", path, "created folder")
	writeJSON(w, http.StatusOK, map[string]string{"created": path})
}

func (a *API) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimRight(r.PathValue("path"), "/")
	prefix := path + "/"
	var affected []string
	for _, e := range a.Index.All() {
		if strings.HasPrefix(e.Path, prefix) {
			affected = append(affected, e.Path)
		}
	}
	if err := a.Vault.DeleteDir(path); err != nil {
		apiError(w, err)
		return
	}
	for _, p := range affected {
		a.Index.Remove(p)
	}
	a.shareDropUnder(path)
	a.recordUser("delete", path, "deleted folder ("+itoa(len(affected))+" notes)")
	writeJSON(w, http.StatusOK, map[string]any{"deleted": path, "notes": len(affected)})
}

// recordUser logs an action taken through the SPA (source "user").
func (a *API) recordUser(kind, target, detail string) {
	if a.Activity == nil {
		return
	}
	a.Activity.Record(activity.Event{Source: "user", Actor: "You", Kind: kind, Target: target, Detail: detail})
}

// ---- small formatters ----

func monogram(name string) string {
	fields := strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '.' || r == '-' })
	switch {
	case len(fields) >= 2:
		return strings.ToUpper(fields[0][:1] + fields[1][:1])
	case len(fields) == 1 && len(fields[0]) >= 2:
		return strings.ToUpper(fields[0][:2])
	case len(fields) == 1:
		return strings.ToUpper(fields[0])
	default:
		return "··"
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return itoa(n) + " " + many
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// reltime renders a short "ago" label: 4s, 12m, 2h, 5d, 1w, 1y.
func reltime(d time.Duration) string {
	switch {
	case d < time.Minute:
		s := int(d.Seconds())
		if s < 1 {
			s = 1
		}
		return itoa(s) + "s"
	case d < time.Hour:
		return itoa(int(d.Minutes())) + "m"
	case d < 24*time.Hour:
		return itoa(int(d.Hours())) + "h"
	case d < 7*24*time.Hour:
		return itoa(int(d.Hours()/24)) + "d"
	case d < 365*24*time.Hour:
		return itoa(int(d.Hours()/(24*7))) + "w"
	default:
		return itoa(int(d.Hours()/(24*365))) + "y"
	}
}

// durSince renders an uptime like "2h 14m", "18m" or "8s".
func durSince(d time.Duration) string {
	if d < time.Minute {
		return itoa(int(d.Seconds())) + "s"
	}
	if d < time.Hour {
		return itoa(int(d.Minutes())) + "m"
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	mm := itoa(m)
	if m < 10 {
		mm = "0" + mm
	}
	return itoa(h) + "h " + mm + "m"
}
