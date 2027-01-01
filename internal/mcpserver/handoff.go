package mcpserver

import (
	"context"
	"sort"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/freema/vellum/internal/agent"
	"github.com/freema/vellum/internal/vault"
)

// Handing work between agents (M9): whoami, handoff_task and claim_task.
// They exist only on the HTTP server (Deps.Handoff), where every request
// carries the caller's agent name; over stdio there is one local client and
// nobody to hand work to. Three tools cost context in every session, so
// their descriptions are kept to what a model cannot guess.

const handoffInstruction = "\n- Work is handed between agents in task notes. whoami gives your name (on first use pass about, where and icon, so others know what you are for and where you run); list_tasks with assignee: me shows what waits for you. " +
	"Call claim_task before you start and again with progress as you go (a claim expires without it), set_status done when finished, handoff_task to pass the task on."

// callerOf reads the agent name the HTTP layer resolved for the request
// (agent.Header). It is never empty on the HTTP server; elsewhere (tests
// over an in-memory transport) the caller is the owner.
func callerOf(req *mcp.CallToolRequest) string {
	if req != nil && req.Extra != nil {
		if name := req.Extra.Header.Get(agent.Header); agent.Valid(name) {
			return name
		}
	}
	return agent.Owner
}

type whoamiIn struct {
	About string `json:"about,omitempty" jsonschema:"set once: what you are good for, one line, shown to the owner and other agents"`
	Where string `json:"where,omitempty" jsonschema:"set once per session: where you run, e.g. machine and project"`
	Icon  string `json:"icon,omitempty" jsonschema:"set once: one emoji as your avatar"`
}

type otherAgent struct {
	Name      string `json:"name"`
	About     string `json:"about,omitempty"`
	Connected bool   `json:"connected"`
}

// maxOtherAgents caps the list whoami returns.
const maxOtherAgents = 20

// otherAgents lists everyone but me: the connected first, then by name.
func otherAgents(d Deps, me string) []otherAgent {
	byName := map[string]*otherAgent{}
	if d.Connected != nil {
		for _, n := range d.Connected() {
			byName[n] = &otherAgent{Name: n, Connected: true}
		}
	}
	for _, p := range d.Profiles.All() {
		if byName[p.Name] == nil {
			byName[p.Name] = &otherAgent{Name: p.Name}
		}
		byName[p.Name].About = p.About
	}
	delete(byName, me)
	delete(byName, agent.Owner)
	out := make([]otherAgent, 0, len(byName))
	for _, a := range byName {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connected != out[j].Connected {
			return out[i].Connected
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxOtherAgents {
		out = out[:maxOtherAgents]
	}
	return out
}

type whoamiOut struct {
	Agent string `json:"agent"`
	Icon  string `json:"icon,omitempty"`
	About string `json:"about,omitempty"`
	// Agents are the other agents: connected now, or known from what they
	// said about themselves. Pick a name from here for handoff_task.
	Agents []otherAgent `json:"agents,omitempty"`
	// Waiting counts tasks assigned to the caller that are free to start,
	// Working the ones it holds.
	Waiting int `json:"waiting"`
	Working int `json:"working"`
	// ClaimMinutes is how long a claim holds without another claim_task.
	ClaimMinutes int `json:"claimMinutes"`
}

type handoffIn struct {
	Path         string `json:"path" jsonschema:"task note to hand over"`
	To           string `json:"to" jsonschema:"agent name to give it to, as that agent's whoami reports it"`
	Message      string `json:"message,omitempty" jsonschema:"what to do or what was done, one line; kept in the note's Progress section"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional concurrency guard"`
}
type handoffOut struct {
	Path     string `json:"path"`
	Assignee string `json:"assignee"`
	From     string `json:"from"`
	Status   string `json:"status"`
	Hash     string `json:"hash"`
	Hint     string `json:"hint,omitempty"`
}

type claimIn struct {
	Path         string `json:"path" jsonschema:"task note to work on"`
	Progress     string `json:"progress,omitempty" jsonschema:"one line on how the work stands; kept in the note's Progress section"`
	Release      bool   `json:"release,omitempty" jsonschema:"give the task back instead: status backlog, no claim"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional concurrency guard"`
}
type claimOut struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	ClaimedBy string `json:"claimedBy,omitempty"`
	// Expires is when the claim lapses unless claim_task is called again.
	Expires string `json:"expires,omitempty"`
	Hash    string `json:"hash"`
}

func registerHandoffTools(s *mcp.Server, d Deps) {
	// Not a read tool: with about, where or icon it changes what the agent
	// says about itself. Never a note.
	mcp.AddTool(s, editTool("whoami", "Who am I",
		"Your agent name, your tasks, and the other agents with what each is for (pick one for handoff_task). Pass about, where and icon to introduce yourself.",
		false, true,
	), func(ctx context.Context, req *mcp.CallToolRequest, in whoamiIn) (*mcp.CallToolResult, whoamiOut, error) {
		me := callerOf(req)
		now, ttl := time.Now(), d.Vault.ClaimTTL()
		out := whoamiOut{Agent: me, ClaimMinutes: int(ttl / time.Minute)}
		profile, err := d.Profiles.Set(me, in.Icon, in.About)
		if err != nil {
			return nil, whoamiOut{}, err
		}
		out.Icon, out.About = profile.Icon, profile.About
		out.Agents = otherAgents(d, me)
		if where := agent.OneLine(in.Where, agent.MaxWhereRunes); where != "" && d.SetWhere != nil && req != nil && req.Extra != nil {
			d.SetWhere(req.Extra.Header.Get(agent.SessionHeader), where)
		}
		out.Waiting = len(d.Index.Tasks(vault.TaskFilter{Assignee: me, Available: true, Now: now, TTL: ttl}))
		for _, e := range d.Index.Tasks(vault.TaskFilter{Status: vault.StatusInProgress}) {
			if e.ClaimedBy == me && e.ClaimLive(now, ttl) {
				out.Working++
			}
		}
		return nil, out, nil
	})

	mcp.AddTool(s, editTool("handoff_task", "Hand over task",
		"Give a task note to another agent: sets assignee and from, status backlog, and logs message in the note's Progress section. Refused while a third agent holds the task.",
		false, false, // adds a Progress line each time
	), func(ctx context.Context, req *mcp.CallToolRequest, in handoffIn) (*mcp.CallToolResult, handoffOut, error) {
		state, err := d.Vault.Handoff(in.Path, vault.HandoffOptions{
			From: callerOf(req), To: in.To, Message: in.Message, ExpectedHash: in.ExpectedHash,
		})
		if err != nil {
			return nil, handoffOut{}, err
		}
		_ = d.Index.Update(state.Path)
		out := handoffOut{
			Path: state.Path, Assignee: state.Assignee, From: state.From,
			Status: state.Status, Hash: state.Hash,
		}
		if d.AgentSeen != nil && !d.AgentSeen(state.Assignee) {
			out.Hint = "no agent named " + state.Assignee + " is connected right now; the task waits in its backlog"
		}
		return nil, out, nil
	})

	mcp.AddTool(s, editTool("claim_task", "Claim task",
		"Start or continue work on a task: status in-progress, claimed by you. Call it again with progress to log a line and renew the claim, which otherwise expires (whoami says after how long) and frees the task for others. release: true gives it back. Refused when another agent holds the task or it is assigned to someone else.",
		false, false,
	), func(ctx context.Context, req *mcp.CallToolRequest, in claimIn) (*mcp.CallToolResult, claimOut, error) {
		state, err := d.Vault.Claim(in.Path, callerOf(req), vault.ClaimOptions{
			Progress: in.Progress, Release: in.Release, ExpectedHash: in.ExpectedHash,
		})
		if err != nil {
			return nil, claimOut{}, err
		}
		_ = d.Index.Update(state.Path)
		out := claimOut{Path: state.Path, Status: state.Status, ClaimedBy: state.ClaimedBy, Hash: state.Hash}
		if !state.ClaimedAt.IsZero() {
			out.Expires = state.ClaimedAt.Add(d.Vault.ClaimTTL()).UTC().Format(time.RFC3339)
		}
		return nil, out, nil
	})
}
