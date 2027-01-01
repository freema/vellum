package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/freema/vellum/internal/activity"
	"github.com/freema/vellum/internal/agent"
	"github.com/freema/vellum/internal/vault"
)

// The curator's fixes. The curator finds; the owner decides and clicks.
// Each call here is one small edit the report proposed, done with the
// vault's ordinary operations and logged in Activity. Nothing here is
// called by a timer.

// curatorAgent is the name the curator hands tasks over under.
const curatorAgent = "curator"

type curatorFixRequest struct {
	Action string `json:"action"`
	Path   string `json:"path"`
	// fix-link, remove-link: the link as written, and for fix-link the note
	// it should point at.
	Link string `json:"link"`
	To   string `json:"to"`
	// add-link: the note to link.
	Target string `json:"target"`
	// set-status.
	Status string `json:"status"`
	// merge-tags: the spellings to drop and the one to keep.
	From []string `json:"from"`
	Tag  string   `json:"tag"`
	// handoff: the agent, and what the task is about.
	Agent  string   `json:"agent"`
	Title  string   `json:"title"`
	Detail string   `json:"detail"`
	Paths  []string `json:"paths"`
}

func (a *API) handleCuratorFix(w http.ResponseWriter, r *http.Request) {
	var req curatorFixRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	done := func(kind, target, detail string, out map[string]any) {
		if a.Activity != nil {
			a.Activity.Record(activity.Event{Source: "user", Actor: "You", Kind: kind, Target: target, Detail: detail})
		}
		if out == nil {
			out = map[string]any{}
		}
		out["ok"] = true
		writeJSON(w, http.StatusOK, out)
	}
	switch req.Action {
	case "fix-link", "remove-link":
		to := req.To
		if req.Action == "remove-link" {
			to = ""
		} else if _, ok := a.Index.Get(to); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the note to link does not exist"})
			return
		}
		n, _, err := a.Vault.RewriteLink(req.Path, req.Link, to, "")
		if err != nil {
			apiError(w, err)
			return
		}
		_ = a.Index.Update(req.Path)
		detail := fmt.Sprintf("removed %d broken link(s) to %s", n, req.Link)
		if to != "" {
			detail = fmt.Sprintf("pointed %d link(s) from %s to %s", n, req.Link, to)
		}
		done("link", req.Path, detail, map[string]any{"changed": n})

	case "add-link":
		t, ok := a.Index.Get(req.Target)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the note to link does not exist"})
			return
		}
		added, _, err := a.Vault.AddRelatedLink(req.Path, req.Target, t.Title, "")
		if err != nil {
			apiError(w, err)
			return
		}
		_ = a.Index.Update(req.Path)
		done("link", req.Path, "linked "+req.Target+" under Related", map[string]any{"changed": added})

	case "set-status":
		if err := a.Vault.SetStatus(req.Path, req.Status, ""); err != nil {
			apiError(w, err)
			return
		}
		_ = a.Index.Update(req.Path)
		done("organize", req.Path, "status set to "+req.Status, nil)

	case "archive":
		archive := strings.Trim(a.Structure.Archive, "/")
		if archive == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "this vault has no archive folder"})
			return
		}
		to := archive + "/" + path.Base(req.Path)
		if err := a.Vault.Move(req.Path, to); err != nil {
			apiError(w, err)
			return
		}
		_ = a.Index.Rename(req.Path, to)
		a.shareFollow(req.Path, to)
		done("archive", to, "moved from "+req.Path, map[string]any{"to": to})

	case "merge-tags":
		res, err := a.Vault.MergeTags(a.Index, req.From, req.Tag)
		if err != nil {
			apiError(w, err)
			return
		}
		done("tag", "#"+strings.ToLower(req.Tag),
			fmt.Sprintf("merged %s into it on %d note(s)", strings.Join(req.From, ", "), len(res.Changed)),
			map[string]any{"changed": len(res.Changed), "inline": res.Inline})

	case "handoff":
		a.curatorHandoff(w, req, done)

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
	}
}

// curatorHandoff turns a finding into a task note in the inbox and hands it
// to an agent, for the findings that need reading and judgement: two notes
// to merge, a secret to move out, an open question to settle.
func (a *API) curatorHandoff(w http.ResponseWriter, req curatorFixRequest, done func(kind, target, detail string, out map[string]any)) {
	to := agent.Slug(req.Agent)
	title := agent.OneLine(req.Title, 120)
	if !agent.Valid(to) || title == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a task needs an agent and a title"})
		return
	}
	// The finding stays in the report until the agent has dealt with it: a
	// second click finds the task that is already open and makes no other.
	for _, e := range a.Index.All() {
		if e.Type == "task" && e.From == curatorAgent && e.Status != vault.StatusDone && e.Title == title {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": e.Path, "assignee": e.Assignee, "existing": true})
			return
		}
	}
	var b strings.Builder
	b.WriteString("---\ntype: task\nstatus: backlog\ntags: [curator]\n---\n# " + title + "\n\n")
	if d := strings.TrimSpace(req.Detail); d != "" {
		b.WriteString(d + "\n\n")
	}
	if len(req.Paths) > 0 {
		b.WriteString("Notes:\n\n")
		for _, p := range req.Paths {
			if _, ok := a.Index.Get(p); ok {
				b.WriteString("- [[" + strings.TrimSuffix(p, ".md") + "]]\n")
			}
		}
	}
	notePath, err := a.Vault.ResolveWritePath("", b.String(), a.Structure)
	if err != nil {
		apiError(w, err)
		return
	}
	if err := a.Vault.Write(notePath, b.String(), vault.WriteOptions{}); err != nil {
		apiError(w, err)
		return
	}
	if _, err := a.Vault.Handoff(notePath, vault.HandoffOptions{From: curatorAgent, To: to, Message: title}); err != nil {
		apiError(w, err)
		return
	}
	_ = a.Index.Update(notePath)
	done("handoff", notePath, "handed to "+to, map[string]any{"path": notePath, "assignee": to})
}
