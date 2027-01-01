package auth

import (
	"html/template"
	"net/http"
	"net/url"
)

// consentTool is one row of the tool list on the consent screen.
type consentTool struct {
	Name string
	Kind string // read | write | delete
	Desc string
}

// consentTools mirrors the MCP tool surface (PHY-111), grouped by scope kind.
// TestConsentToolsMatchServer in internal/mcpserver keeps it in step with the
// tools the server registers.
var consentTools = []consentTool{
	{"read_note", "read", "Read any note in the vault"},
	{"read_notes", "read", "Read several notes in one call"},
	{"search_notes", "read", "Fulltext + tag search across the vault"},
	{"list_notes", "read", "List folders and note metadata"},
	{"list_tags", "read", "List all tags with counts"},
	{"get_backlinks", "read", "Show connections between notes"},
	{"list_tasks", "read", "List task notes and their states"},
	{"whoami", "write", "Tell the agent its name and tasks; let it describe itself"},
	{"write_note", "write", "Create and edit notes"},
	{"patch_note", "write", "Replace a single note section"},
	{"replace_in_note", "write", "Replace exact text in a note"},
	{"append_to_note", "write", "Append to a note"},
	{"prepend_to_note", "write", "Prepend to a note"},
	{"add_tags", "write", "Add frontmatter tags"},
	{"remove_tags", "write", "Remove frontmatter tags"},
	{"set_status", "write", "Set task status"},
	{"handoff_task", "write", "Hand a task to another agent"},
	{"claim_task", "write", "Mark a task as being worked on"},
	{"move_note", "write", "Move notes between folders"},
	{"delete_note", "delete", "Permanently remove a note"},
}

// curatorConsentTools are listed when VELLUM_CURATOR is on.
var curatorConsentTools = []consentTool{
	{"suggest_tags", "read", "Suggest tags for a note"},
	{"suggest_links", "read", "Suggest notes to link"},
	{"suggest_location", "read", "Suggest a folder for a note"},
	{"find_orphans", "read", "Find notes nothing links to"},
	{"find_untagged", "read", "Find notes without tags"},
	{"find_inbox_stale", "read", "Find old notes left in the inbox"},
	{"find_undescribed_folders", "read", "Find folders without a description"},
	{"curator_report", "read", "Report what needs tidying in the vault"},
}

// shareConsentTools are listed when VELLUM_SHARING=on gives agents the share
// tools. A share link is readable by anyone who has it, hence "write".
var shareConsentTools = []consentTool{
	{"share_note", "write", "Publish a note at a public link"},
	{"unshare_note", "write", "Revoke a note's public link"},
}

// ConsentToolNames returns the tool names the consent screen lists for the
// given optional tool groups.
func ConsentToolNames(curator, shareTools bool) []string {
	var names []string
	for _, t := range consentToolsFor(curator, shareTools) {
		names = append(names, t.Name)
	}
	return names
}

func consentToolsFor(curator, shareTools bool) []consentTool {
	tools := append([]consentTool(nil), consentTools...)
	if curator {
		tools = append(tools, curatorConsentTools...)
	}
	if shareTools {
		tools = append(tools, shareConsentTools...)
	}
	return tools
}

// Design tokens from DESIGN.md / design/Vellum-Auth.dc.html (artboard 1b).
// Fonts fall back to system faces until the self-hosted webfonts land with
// the embedded SPA (PHY-116/130) — no CDN fonts, per project rules.
var consentTmpl = template.Must(template.New("consent").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Authorize · vellum</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; }
  body {
    background: #E7E1D6;
    font-family: 'Inter', system-ui, -apple-system, sans-serif;
    color: #2A2622;
    -webkit-font-smoothing: antialiased;
    display: flex; justify-content: center; align-items: flex-start;
    padding: 52px 20px;
  }
  ::selection { background: #F1EAE0; color: #2A2622; }
  .serif { font-family: 'Newsreader', Georgia, 'Times New Roman', serif; }
  .mono { font-family: 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, monospace; }
  .card { width: 520px; background: #FAF7F2; border: 1px solid #E0D9CD; border-radius: 12px; overflow: hidden; }
  .header { padding: 30px 34px 22px; border-bottom: 1px solid #EDE6DB; }
  .marks { display: flex; align-items: center; justify-content: center; gap: 16px; margin-bottom: 22px; }
  .vmark { position: relative; width: 40px; height: 40px; }
  .vmark .tile { position: absolute; inset: 0; background: #8B6F47; border-radius: 8px; }
  .vmark .foldbg { position: absolute; top: 0; right: 0; width: 14px; height: 14px; background: #FAF7F2; border-bottom-left-radius: 5px; }
  .vmark .fold { position: absolute; top: 0; right: 0; width: 14px; height: 14px; background: #6F5836; clip-path: polygon(0 0, 100% 100%, 0 100%); }
  .vmark .v { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; padding-top: 4px; font-size: 23px; font-weight: 500; color: #FBF7F0; line-height: 1; }
  .arrow { color: #CFC6B7; font-size: 14px; }
  .agent { width: 40px; height: 40px; border-radius: 8px; background: #FFFFFF; border: 1px solid #E0D9CD; display: flex; align-items: center; justify-content: center; font-size: 20px; color: #7A7266; }
  h1 { text-align: center; font-size: 21px; font-weight: 500; line-height: 1.3; margin: 0; }
  h1 em { font-style: italic; }
  .signed { text-align: center; font-size: 13px; color: #7A7266; margin-top: 6px; }
  .signed .host { font-size: 12px; color: #8B6F47; }
  .dest { margin: 18px 0 0; padding: 12px 14px; border: 1px solid #E0D4C1; background: #FFFFFF; border-radius: 8px; text-align: center; }
  .dest-label { font-size: 12px; color: #7A7266; }
  .dest-host { display: block; margin-top: 4px; font-size: 16px; font-weight: 600; color: #2A2622; word-break: break-all; }
  .dest-warn { font-size: 11.5px; color: #8A3E29; line-height: 1.5; margin-top: 8px; }
  .dest-note { font-size: 11.5px; color: #9A938A; line-height: 1.5; margin-top: 8px; }
  .tools { padding: 22px 34px 8px; }
  .tools-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 4px; }
  .tools-title { font-size: 13px; font-weight: 600; }
  .tools-count { font-size: 11px; color: #9A938A; }
  .tools-sub { font-size: 12px; color: #7A7266; margin-bottom: 16px; line-height: 1.5; }
  .tool { display: flex; align-items: center; gap: 13px; padding: 11px 12px; border: 1px solid #E0D4C1; background: #FFFFFF; border-radius: 8px; margin-bottom: 8px; }
  .check { width: 18px; height: 18px; border-radius: 5px; border: 1.5px solid #8B6F47; background: #8B6F47; color: #FFFFFF; display: inline-flex; align-items: center; justify-content: center; font-size: 11px; flex: none; }
  .tool-main { flex: 1; min-width: 0; }
  .tool-row { display: flex; align-items: center; gap: 9px; }
  .tool-name { font-size: 13px; color: #2A2622; }
  .kind { font-size: 9.5px; border-radius: 4px; padding: 1px 6px; text-transform: uppercase; letter-spacing: 0.04em; }
  .kind-read { color: #4A714A; background: #E9F0E7; }
  .kind-write { color: #976A28; background: #F7EEDD; }
  .kind-delete { color: #8A3E29; background: #F7ECE8; }
  .tool-desc { font-size: 12px; color: #7A7266; margin-top: 3px; }
  .owner { padding: 4px 34px 22px; }
  .owner-name { padding-bottom: 14px; }
  .owner-label { display: block; font-size: 12px; color: #7A7266; margin-bottom: 8px; }
  .owner-field { display: flex; align-items: center; gap: 8px; background: #FFFFFF; border: 1px solid #E0D9CD; border-radius: 8px; padding: 11px 13px; }
  .owner-field.invalid { border-color: #8A3E29; }
  .owner-icon { color: #9A938A; font-size: 13px; flex: none; }
  .owner-input { flex: 1; min-width: 0; border: none; outline: none; background: transparent; font-size: 13.5px; color: #2A2622; letter-spacing: 0.04em; }
  .owner-sub { font-size: 11.5px; color: #9A938A; line-height: 1.5; margin-top: 8px; }
  .owner-error { font-size: 12px; color: #8A3E29; margin-top: 8px; }
  .scopes { padding: 6px 34px 20px; display: flex; align-items: center; gap: 8px; font-size: 11px; color: #9A938A; }
  .scopes .on { color: #8B6F47; }
  .actions { display: flex; gap: 12px; padding: 18px 34px; border-top: 1px solid #EDE6DB; background: #F6F1E8; }
  button { font-family: inherit; cursor: pointer; }
  .deny { flex: none; font-size: 13.5px; font-weight: 500; color: #7A7266; background: transparent; border: 1px solid #E0D9CD; border-radius: 7px; padding: 10px 18px; }
  .deny:hover { background: #EEE7DC; }
  .approve { flex: 1; font-size: 13.5px; font-weight: 500; color: #FFFFFF; background: #8B6F47; border: 1px solid #8B6F47; border-radius: 7px; padding: 10px 0; }
  .approve:hover { background: #7A6039; border-color: #7A6039; }
  /* On a phone the secret field is focused far below the fold, past the tool
     list, and the page would open there: who is asking and where access goes
     would be out of sight. So the list goes last. */
  @media (max-width: 760px) {
    body { padding: 12px; }
    .card { display: flex; flex-direction: column; width: 100%; max-width: 520px; }
    .header { padding: 20px 18px 18px; }
    .marks { margin-bottom: 14px; }
    .signed, .dest-label, .tools-sub, .tool-desc { font-size: 13px; }
    .dest { margin-top: 14px; }
    .dest-warn, .dest-note, .owner-label, .owner-sub, .owner-error { font-size: 12.5px; }
    .owner { padding: 18px 18px 14px; }
    .owner-field { padding: 0 13px; }
    .owner-input { height: 44px; font-size: 16px; }
    .scopes { flex-wrap: wrap; padding: 4px 18px 16px; }
    .tools + .scopes { padding-top: 16px; }
    .actions { padding: 14px 18px; border-bottom: 1px solid #EDE6DB; }
    .deny, .approve { min-height: 44px; font-size: 14px; }
    .tools { order: 1; padding: 20px 18px 10px; }
    .tool-row { flex-wrap: wrap; gap: 4px 9px; }
  }
</style>
</head>
<body>
<form class="card" method="post" action="/authorize">
  <input type="hidden" name="client_id" value="{{.ClientID}}">
  <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
  <input type="hidden" name="state" value="{{.State}}">
  <input type="hidden" name="scope" value="{{.Scope}}">
  <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
  <input type="hidden" name="code_challenge_method" value="{{.CodeChallengeMethod}}">
  <input type="hidden" name="resource" value="{{.Resource}}">

  <div class="header">
    <div class="marks">
      <div class="vmark">
        <div class="tile"></div><div class="foldbg"></div><div class="fold"></div>
        <div class="v serif">v</div>
      </div>
      <span class="arrow mono">&#8592;&#8594;</span>
      <div class="agent serif">&#10035;</div>
    </div>
    <h1 class="serif">Authorize <em>{{.ClientName}}</em> to connect</h1>
    <div class="signed">Vault at <span class="host mono">{{.Host}}</span></div>
    <div class="dest">
      <span class="dest-label">After you approve, access to this vault is sent to</span>
      <span class="dest-host mono" id="redirect-host">{{.RedirectHost}}</span>
      {{if .RedirectLocal}}<div class="dest-note">An app on this device.</div>
      {{else}}<div class="dest-warn">Another site. Approve only if you started this connection there yourself.</div>{{end}}
      {{if .NameUnverified}}<div class="dest-note">The name &ldquo;{{.ClientName}}&rdquo; is what the app calls itself; vellum cannot verify it.</div>{{end}}
    </div>
  </div>

  <div class="tools">
    <div class="tools-head">
      <div class="tools-title">Tools for this session</div>
      <div class="tools-count mono">{{.ToolCount}} of {{.ToolCount}}</div>
    </div>
    <div class="tools-sub">This connection may call the following vault tools. Deny if you did not initiate it.</div>
    {{range .Tools}}
    <div class="tool">
      <span class="check">&#10003;</span>
      <div class="tool-main">
        <div class="tool-row">
          <span class="tool-name mono">{{.Name}}</span>
          <span class="kind kind-{{.Kind}} mono">{{.Kind}}</span>
        </div>
        <div class="tool-desc">{{.Desc}}</div>
      </div>
    </div>
    {{end}}
  </div>

  {{if .NeedsSecret}}
  <div class="owner owner-name">
    <label class="owner-label" for="agent">Name of this connection</label>
    <div class="owner-field{{if .AgentError}} invalid{{end}}">
      <span class="owner-icon">@</span>
      <input id="agent" class="owner-input mono" type="text" name="agent" value="{{.Agent}}" placeholder="codex" maxlength="32" autocomplete="off" autocapitalize="none" spellcheck="false">
    </div>
    {{if .AgentError}}<div class="owner-error" role="alert">{{.AgentError}}</div>{{end}}
    <div class="owner-sub">Tasks are handed to the agent by this name, and the workspace shows it as the one working on them.</div>
  </div>
  <div class="owner">
    <label class="owner-label" for="secret">Client secret</label>
    <div class="owner-field{{if .Error}} invalid{{end}}">
      <span class="owner-icon">&#9919;</span>
      <input id="secret" class="owner-input mono" type="password" name="secret" placeholder="paste your secret" autocomplete="current-password" required autofocus>
    </div>
    {{if .Error}}<div class="owner-error" role="alert">{{.Error}}</div>{{end}}
    <div class="owner-sub">Only the owner of this vault can approve a connection: enter the <span class="mono">VELLUM_CLIENT_SECRET</span> it runs with.</div>
  </div>
  {{end}}

  <div class="scopes mono">
    <span>scope:</span>
    <span class="on">vault.read</span>
    <span class="on">vault.write</span>
    <span class="on">vault.delete</span>
  </div>

  <div class="actions">
    <button class="deny" type="submit" name="decision" value="deny" formnovalidate>Deny</button>
    <button class="approve" type="submit" name="decision" value="approve">Authorize {{.ToolCount}} tools &middot; start session</button>
  </div>
</form>
</body>
</html>
`))

type consentData struct {
	ClientID            string
	ClientName          string
	RedirectURI         string
	State               string
	Scope               string
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string
	Host                string
	RedirectHost        string // where the code goes: scheme://host of the redirect URI
	RedirectLocal       bool   // loopback redirect: an app on this device
	NameUnverified      bool   // ClientName is self-declared (dynamic registration)
	Tools               []consentTool
	ToolCount           int
	NeedsSecret         bool   // public client: approving requires the owner's secret
	Error               string // shown under the secret field after a failed attempt
	Agent               string // the name field's value
	AgentError          string // shown under the name field when the name was refused
}

// renderConsent serves the authorize consent screen (design artboard 1b,
// static variant: all tools listed and granted; per-tool selection is a
// possible follow-up, PHY-112 marks it nice-to-have).
//
// For a public (dynamically-registered) client the screen also asks for the
// vault's client secret, because for those clients approving here is the only
// authorization gate — see handleAuthorizePost. errMsg is set when a previous
// attempt was rejected; status is the HTTP status to answer with.
func (p *Provider) renderConsent(w http.ResponseWriter, status int, params authorizeParams, errMsg, agentErr string) {
	host := p.issuer
	if u, err := url.Parse(p.issuer); err == nil && u.Host != "" {
		host = u.Host
	}
	reg, _ := p.lookupClient(params.clientID)
	// The page names the client by what it registered as, never by a fixed
	// brand: anyone can register a client, so a hard-coded "Claude" would vouch
	// for whoever sent the link. The redirect destination is the fact the owner
	// can actually check, so it is shown prominently.
	name, unverified := "this app", false
	if reg != nil {
		switch {
		case !reg.public:
			name = reg.id
		case reg.name != "":
			name, unverified = reg.name, true
		}
	}
	redirectHost, redirectLocal := params.redirectURI, false
	if u, err := url.Parse(params.redirectURI); err == nil && u.Host != "" {
		redirectHost = u.Scheme + "://" + u.Host
		redirectLocal = isLoopback(u.Hostname())
	}
	// The name field starts with what the owner typed before (a failed
	// attempt), else with the slug of the client's own name.
	agentName := params.agent
	if agentName == "" && reg != nil && reg.public {
		agentName, _ = consentAgent(reg, "")
	}
	tools := consentToolsFor(p.cfg.Curator, p.cfg.ShareTools)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	// The page asks for the vault secret, so no other site may frame it and
	// overlay its own UI on the field (clickjacking).
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = consentTmpl.Execute(w, consentData{
		ClientID:            params.clientID,
		ClientName:          name,
		RedirectURI:         params.redirectURI,
		State:               params.state,
		Scope:               params.scope,
		CodeChallenge:       params.codeChallenge,
		CodeChallengeMethod: params.codeChallengeMethod,
		Resource:            params.resource,
		Host:                host,
		RedirectHost:        redirectHost,
		RedirectLocal:       redirectLocal,
		NameUnverified:      unverified,
		Tools:               tools,
		ToolCount:           len(tools),
		NeedsSecret:         reg != nil && reg.public,
		Error:               errMsg,
		Agent:               agentName,
		AgentError:          agentErr,
	})
}
