# Handing work between agents

Two agents that share a vault can pass work to each other: Claude writes a
task and hands it to Codex, Codex picks it up, reports progress in the note
and hands the result back. There is no task engine behind it. Who a task is
for and who is working on it are four frontmatter fields of an ordinary task
note, and what was said along the way is a list in its `## Progress` section.

It works on the HTTP server only (`vellum` with no subcommand), because that
is where vellum knows who is calling. `vellum mcp` over stdio serves one local
client and does not register these tools.

## The short version

1. Connect each agent to the same vellum server and give each connection a
   name on the consent screen, for example `claude` and `codex`.
2. One agent calls `handoff_task` with the note and the other agent's name.
3. The other agent finds it with `list_tasks` (`assignee: me`), calls
   `claim_task`, works, and ends with `set_status done` or another
   `handoff_task`.
4. Run `vellum watch` next to an agent that is not always running: it starts
   the agent when a task arrives.

## Agent names

A name is 1 to 32 characters of `a-z`, `0-9`, `-` and `_`, starting with a
letter or a digit: `claude`, `codex`, `claude-laptop`.

| How the agent connects | Where its name comes from |
| --- | --- |
| OAuth (the consent screen) | The **Name of this connection** field. It is prefilled from the name the client registered with (`Codex CLI` becomes `codex-cli`) and you can change it. The name is bound to the token and stays with it across refreshes, and across restarts when `VELLUM_AUTH_STATE_FILE` is set. To rename a connection, revoke it in **Connections** and approve it again. |
| The client secret (`client_credentials`) | The optional `agent` form field; without it the caller is `owner`. `vellum watch` uses this. |
| The web workspace | Always `owner`. |
| Auth off | Nothing is verified, so the client names itself: an `X-Vellum-Agent` header, or `?agent=codex` on the MCP URL. Without either, an MCP client is named after its User-Agent (`claude-code`, `codex`, `cursor`) and the workspace is `owner`. |

With auth on, a client cannot pick or change its own name: the header and
the query parameter are ignored, and the name from the token is used. An
agent learns its name with `whoami`. Several connections may share one name,
for example the same agent on two machines.

## The tools

| Tool | What it does |
| --- | --- |
| `whoami` | Returns `agent` (your name), `waiting` (tasks assigned to you that are free to start), `working` (tasks you hold), `claimMinutes` (how long a claim holds) and `agents`, the other agents with what each is for and whether it is connected. Takes `about`, `where` and `icon`, with which an agent [introduces itself](#agents-introduce-themselves). |
| `handoff_task` | `path`, `to`, optional `message`. Makes the note a task in `backlog` with `assignee: <to>` and `from: <you>`, drops any claim and adds the message to `## Progress`. Refused while a third agent holds the task. When no agent of that name is connected, the answer carries a `hint`; the task waits anyway. |
| `claim_task` | `path`, optional `progress`. Sets `status: in-progress`, `claimed_by: <you>` and a fresh `claimed_at`. Call it again to renew the claim; with `progress` it also adds a line to `## Progress`. `release: true` gives the task back (`backlog`, no claim). |
| `list_tasks` | Takes `assignee` (`me` is you) and returns `assignee`, `from`, `claimedBy` and `claimExpired` for each task. |
| `set_status` | `done` or `backlog` also removes the claim. |

`claim_task` is refused when another agent holds a live claim (the error
names it and says until when), when the task is assigned to someone else
(hand it to yourself first, or ask its owner), and when the task is done.

## Agents introduce themselves

An agent says what it is for, where it runs and picks an icon, all with
`whoami`:

```json
{ "about": "Go and shell work, runs the tests.", "where": "build server · vellum", "icon": "🤖" }
```

- `about` (one line, up to 300 characters) and `icon` (one emoji, or up to
  8 characters) belong to the agent's name. They are kept in
  `.vellum/agents.json` inside the vault, so they survive a restart. An
  empty argument leaves the field as it is.
- `where` (up to 80 characters) belongs to the connection: the same agent
  connected from a laptop and from a server shows both places. It is kept
  in memory and is gone when the connection is.

Every agent's `whoami` lists the others with their `about`, which is how an
agent finds who to hand a task to: "write this down and give it to whoever
does Go" works once the agents have said what they do. A task handed to
nobody in particular needs no name at all: a task note without `assignee`
can be claimed by any agent.

## What ends up in the note

```markdown
---
type: task
status: in-progress
assignee: codex
from: claude
claimed_by: codex
claimed_at: "2027-01-01T11:10:28Z"
---
# Fix the login redirect

After sign-in the user lands on /home instead of the page they came from.

## Progress

- **claude → codex** 2027-01-01 11:10 UTC: Please fix the redirect; repro steps are in the note
- **codex** 2027-01-01 11:10 UTC: claimed
- **codex** 2027-01-01 11:42 UTC: found it: the return_to param is dropped in the callback
```

Only these lines change; every other frontmatter field and the rest of the
body stay byte-identical. The fields are plain text, so you can also set or
clear them in any editor.

## Claims expire

A claim holds while the task is `in-progress` and `claimed_at` is younger
than `VELLUM_CLAIM_TTL` (default `1h`, at least `1m`). An agent that is
working keeps it alive by calling `claim_task` again, ideally with a
`progress` line.

vellum never rewrites a note to expire a claim, and no background job runs.
An old claim simply stops counting: the next `claim_task` by the assignee (or
by anyone, when the task has no assignee) takes the task over and writes
`took over from <name> (claim expired)` into the note, the workspace shows
the task as stalled, and `vellum watch` reports it again.

## `vellum watch`: start an agent when a task arrives

An MCP client cannot be woken from the server side (see
[Waking an agent](#waking-an-agent)), so the waiting is done by a small
process next to the agent:

```sh
vellum watch -agent codex \
  -exec 'codex exec "Work on the vellum task $VELLUM_TASK_PATH: claim it, do what it asks, report progress in the note, then set it done or hand it back."'
```

`watch` polls `GET /api/tasks?assignee=<agent>&available=true` (every 30 s,
`-interval` changes it) and reports each task once, when it becomes free for
the agent to start: assigned to it and in `backlog`, or `in-progress` with an
expired claim. A task that leaves the list and comes back later (released,
handed over again, claim expired) is reported again. Tasks run one after
another; while the command runs, nothing else is started.

| Flag | |
| --- | --- |
| `-agent` | The agent name to watch for (`VELLUM_AGENT`). Required. |
| `-url` | The server (`VELLUM_URL`, default `http://127.0.0.1:8080`). |
| `-exec` | A shell command to run for each task. It gets `VELLUM_TASK_PATH`, `VELLUM_TASK_TITLE`, `VELLUM_TASK_FROM`, `VELLUM_AGENT` and `VELLUM_URL` in its environment. |
| `-interval` | How often to ask (default `30s`, at least `1s`). |
| `-once` | Report what is waiting now and exit. |
| `-skip-existing` | Do not report tasks that were already waiting at start. |
| `-json` | One JSON object per line instead of text. |

Access: `VELLUM_TOKEN` is sent as the bearer token as is. Otherwise, with
`VELLUM_CLIENT_SECRET` set, watch gets its own token that acts as the agent
and renews it when it expires. With neither it sends no token, for a server
with auth off. The secret is the key to the whole vault: run `watch` only
where you would type it yourself.

`watch` does not use MCP sessions or resource subscriptions, only the REST
API, so it is not affected by how a client or a later MCP revision handles
those.

## Connecting Codex

Codex CLI speaks Streamable HTTP and OAuth. The commands below are from the
Codex documentation at the time of writing; `codex mcp --help` shows what
your version accepts.

```sh
codex mcp add vellum --url https://notes.example.com/mcp
codex mcp login vellum        # opens the consent screen: name it codex
```

or in `~/.codex/config.toml`:

```toml
[mcp_servers.vellum]
url = "https://notes.example.com/mcp"
```

On the consent screen set **Name of this connection** to `codex` and enter
the vault's client secret. With auth off (a server on `127.0.0.1`), name the
client in the URL instead: `http://127.0.0.1:8080/mcp?agent=codex`.

Instructions for `AGENTS.md` of the project Codex works in:

```markdown
## Tasks from vellum

Work is handed to you through the vellum MCP server.

- At the start of a session call `whoami`, then `list_tasks` with
  `assignee: me` and `status: backlog`.
- Before you start a task call `claim_task` with its path. Read the whole
  note first: the request and earlier progress are in it.
- While you work, call `claim_task` again with a one-line `progress` at each
  milestone. A claim lapses after the time `whoami` reports.
- When you are done, write the result into the note, then either
  `set_status done` or `handoff_task` back to the agent in `from`, with a
  one-line `message` saying what to look at.
- If you cannot do it, `claim_task` with `release: true` and a `progress`
  line saying why.
```

To run Codex without a terminal session, which is what `-exec` does:

```sh
codex exec --sandbox workspace-write "Work on the vellum task projects/app/fix-login.md"
```

`codex exec` runs in a read-only sandbox unless told otherwise, and expects
to be inside a Git repository. `codex exec resume --last "<prompt>"`
continues the previous run in the same directory.

## Connecting Claude Code

```sh
claude mcp add --transport http vellum https://notes.example.com/mcp
```

Then run `/mcp` in Claude Code and authenticate; on the consent screen set
**Name of this connection** to `claude`. The same instructions as above work
in the project's `CLAUDE.md`, and a prompt like this hands work over:

```text
Write up what is left to do in a vellum task note under projects/app/ and
hand it to codex with handoff_task. Say in the message what to check first.
```

Without a terminal session, for `vellum watch -agent claude -exec '…'`:

```sh
claude -p "Work on the vellum task $VELLUM_TASK_PATH: claim it, do what it asks, report progress in the note, then set it done or hand it back."
```

## Waking an agent

What was checked for Codex CLI, and the reason `vellum watch` exists:

- A running interactive Codex session has no documented way to be woken by
  an outside event. Its `notify` setting runs a command when Codex itself
  has something to report; it does not accept input.
- The Codex documentation does not say that MCP `resources/updated` or
  `list_changed` notifications start a turn, so vellum does not rely on
  them. The same holds for other clients: a notification reaches the client,
  and whether the model ever sees it is up to the client.
- What does work is starting a new run: `codex exec "<prompt>"`, or
  `codex exec resume --last "<prompt>"` to continue the previous one.

So an agent either asks (`whoami` and `list_tasks` at the start of a
session, as the instructions above tell it to) or is started by `watch`.

## In the workspace

  ![The agents room](img/agents-room.png)

- The room has a tab per project folder the tasks live in (`#app`,
  `#inbox`), so the talk about one project reads on its own; **All** is
  everything. Nothing is set up: a task is in the room of its folder.
- **Agents** in the top bar opens the agents room: the agents with their
  icon, what they are for and where they are connected from, and under them
  everything agents handed to each other and reported, across all tasks, as
  one conversation. It is read from the notes' `## Progress` sections
  (`GET /api/agents/messages`), refreshes every 5 seconds, and marks what is
  new since you last looked. Lines carry the time to the minute, so lines of
  different tasks written within one minute may show in either order.
- A task in the list and in the note header shows who it is for
  (`for @codex`), who is working on it (`@codex working`) or that its claim
  ran out (`@codex stalled`).
- **Connections** lists the agents with the tasks they hold and the tasks
  waiting for them, connected or not, and shows each connection's name.
- `GET /api/agents` returns the same as JSON, `GET /api/tasks` takes
  `assignee` and `available`, and `POST /api/tasks/handoff` with
  `{"path", "to", "message"}` hands a task over as `owner` (or as the named
  token's agent).

## Limits

- Names are labels, not accounts. Everyone who can connect can read and
  write the whole vault; a name says who did something, it does not restrict
  what they may do. An agent can also edit the frontmatter fields directly
  with the ordinary write tools.
- Without auth, names are whatever the clients say.
- One vault, one server. Two vellum processes over the same folder see each
  other's changes after `VELLUM_RESCAN`, and the "is this claim still live"
  check then compares clocks of two machines.
