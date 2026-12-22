# E2E scenarios (Chrome DevTools MCP)

Continuous testing discipline (PHY-129): the MCP layer is covered by Go
integration tests in CI (`internal/mcpserver/http_test.go` — real HTTP,
OAuth flow, every tool, traversal attempts, auth rejection). The UI is
driven by Claude through Chrome DevTools MCP against a local compose stack.

## Setup

```sh
task e2e            # fixture vault -> ./vault, builds and starts compose
```

The stack runs on http://localhost:8090 (override `VELLUM_PORT` in `.env`)
with the deterministic fixture from `testdata/vault/`: 8 notes — tags,
wikilinks, tasks in all three states, an untagged orphan, an ~11 KB note,
and nested folders: `projects/demo/docs` holds only folders, `docs/api`
one note, `docs/drafts` nothing.
Auth is off by default locally. To include the OAuth scenarios, put
`AUTH_ENABLED=true` and a throwaway `VELLUM_CLIENT_SECRET` (at least 32
characters) in `.env` before `task e2e`; an exported variable does not reach
the container.

## Checklist (extend with every feature)

Core:

- [ ] SPA loads at `/`, wordmark + fonts render (serif Newsreader)
- [ ] Tree shows Inbox (badge), Projects with `demo` child, Archive, TAGS cloud
- [ ] Selecting a folder narrows the list; breadcrumb follows
- [ ] Open `Roadmap`-style note: title serif 30px, meta row (type, status,
      tags, modified), split view raw|preview
- [ ] Edit in the textarea → autosave (status meta flips unsaved → modified)
- [ ] ⌘S saves immediately
- [ ] Create note via ＋ (lands in current folder / inbox), then delete it
      via MCP/REST and confirm it leaves the list
- [ ] ＋ opens the new note with its title selected; typing a title and
      blurring renames the file (`inbox/untitled.md` → `inbox/<slug>.md`,
      status bar + URL follow), while retitling an already-named note
      leaves its filename alone
- [ ] Write `inbox/untitled.md` via MCP, then ＋ in the UI without a
      re-scan → the new note takes `untitled-2.md` and the MCP note is
      untouched
- [ ] ＋, then type `# Heading` in the body without touching the title
      field and click away → the file is named after the heading
- [ ] Type into the body right after committing a title (inside the rename
      window) → the text lands in the renamed file, no `untitled.md` is left
      behind
- [ ] Rename a note to `.private` → refused with a toast; rename
      `notes.md` → `Notes.md` (case only) → succeeds
- [ ] ⌘K palette: type a word from one note (`SEARCH-NEEDLE-ALPHA`),
      snippet shows with the match highlighted, ↑↓ + ↵ opens
- [ ] Tag filter: click a tag in the TAGS cloud → list narrows; active tag
      chip appears in the top bar with ×
- [ ] Type toggle Tasks/Knowledge and status segmented control filter the
      list (fixture has one task per state)
- [ ] Set a task status via MCP `set_status` → list dot color updates
      after refresh
- [ ] Conflict: modify the open note on disk, then edit in the UI →
      "Note changed on disk" dialog; verify both buttons
- [ ] Deep link `/n/projects/demo/deep-dive.md` renders after reload
      (SPA fallback)

Nested folders (see [workspace.md](workspace.md#folders)):

- [ ] `demo` and `docs` have a caret; expanding them shows `api` (1) and the
      empty `drafts` (0). The caret only expands, a click on the row selects
- [ ] Select `projects`, `demo`, `docs`, `api` in turn → the count on the row
      equals the number of notes in the list every time (a folder includes
      its subfolders); breadcrumb and status bar show the full path
- [ ] Select `docs`, add a folder with the ＋ in the tree header → it is
      created in `docs`, selected and visible. `a/b` creates both levels;
      `.x` and `../x` are refused with a toast and nothing is written
- [ ] ⋯ on the new folder → New note here; then move another note into it
      with Move to… and a third by dragging it onto the row
- [ ] Create folders on disk (`mkdir -p vault/areas/home/garden
      vault/inbox/2026`) and re-scan → they appear with a caret, the branches
      that were open stay open. The same after switching notes
- [ ] Collapse Projects, open `endpoints` from ⌘K → the tree expands down to
      `api`. Reload `/n/projects/demo/docs/api/endpoints.md` in a new private
      window → same
- [ ] ⋯ → Delete folder… on a nested folder → the dialog names the full path
      and the number of subfolders and notes; its siblings stay
- [ ] A long folder name or a branch 8 levels deep: names end in an ellipsis,
      the count stays on the row, the tooltip has the full path
- [ ] On a touch screen the ⋯ of a folder shows without hovering, and a tap
      on it opens the menu
- [ ] The API takes folder paths literally. Each of these answers 400 and
      `ls -A vault vault/projects` shows nothing missing or new:
      `curl -X DELETE localhost:8090/api/folders/projects%2Fdemo%2F..`, the
      same with `.git` (after `mkdir vault/.git`) and with `%2Fprojects`;
      `curl localhost:8090/api/folders -d '{"path":"projects/demo/../x"}'`

Phone (see [workspace.md](workspace.md#narrow-screens)). Emulate 360x740 and
412x915 with touch, DPR 2.6; before a release also on a real phone:

- [ ] In every pane, menu and dialog
      `document.documentElement.scrollWidth === screen.width` (`innerWidth`
      grows with a page that is too wide)
- [ ] `/` shows Folders. The caret of `demo` only expands, a tap on the row
      opens Notes with "‹ Folders" at the left of the top bar
- [ ] Type and status filters work; a tag from Folders opens All notes with
      the tag as a chip, × removes it and the list stays open
- [ ] A note opens in Preview, "‹ demo" leads back to its list. Edit shows the
      text only, typing goes Saving… → Saved ✓
- [ ] Toolbar: Bold, then scroll the row and use Link a note. The keyboard
      stays open and the row stays in view in a long note
- [ ] Change the status, add a tag in the frontmatter (its chip appears after
      the save), Move to… another folder: the note stays open
- [ ] ＋ opens a new note in Edit with the title selected. Type a title, tap
      into the text and keep typing through the rename: nothing is lost and
      the keyboard stays open
- [ ] ＋, type a title and press the phone's Back without leaving the field →
      the note is in the list under that title
- [ ] Search from Folders, open a result → Back goes to its folder's list,
      then to Folders
- [ ] Open `/n/projects/demo/docs/api/endpoints.md` in a new tab, tap
      anywhere, then Back twice → `api` list, Folders. A reload in between
      changes nothing
- [ ] Follow a wikilink → Back returns to the note it was in
- [ ] Open each of these. Swipe up and down on it, then press Back: the page
      behind does not move or reload, Back closes only what is on top and the
      address stays. Search, Help, the tour, Connections, Activity, Public
      links, Notifications, ⋯ in the top bar and on a folder, delete folder,
      status, Move to…, Share, delete note. In DevTools Esc stands in for Back
- [ ] The same with `delete window.CloseWatcher` run before the page loads
      (Safari, Firefox), starting from Notes
- [ ] Each of them also closes with something you can see, at least 40x40px and
      not dimmed: × in the first row of a sheet or panel, ⋯ turned into × for
      the top bar menu, Skip in the tour, Cancel in a confirmation. A tap on
      it changes nothing else
- [ ] Search, Help, Connections, Activity and Public links fill the screen, ×
      stays in place while the content scrolls. An address or a command longer
      than its box scrolls sideways and Copy stays visible
- [ ] Activity → Errors: the message is not cut at the sides, the opened row
      has Export and Fix with Claude Code. Only a panic on the server makes an
      error, so mock `/api/activity`
- [ ] Copy a public link in Share, then in Public links: the message is above
      the Share sheet, over the panel, and never over the top bar or Edit /
      Preview
- [ ] Move to… → tap the file name: the field stays above the keyboard
- [ ] Conflict dialog, then Back: the text stays, a message says it is not
      saved, the next edit asks again. Leave the note without deciding → a
      message says the last edits were not applied
- [ ] 404, 410 (delete the open note over the API) and 500 in the note pane,
      and the card shown while the server is down: centred, buttons 40px high
- [ ] The public page of a note with a long URL, a code block, a wide table
      and nested checkboxes: only the block and the table scroll sideways.
      Download and light or dark work. Then a revoked link and
      `/some/missing.png`
- [ ] With auth on: the connect screen (wrong secret, all four client tabs)
      and `/authorize`. The authorize page opens at the top, with the name of
      the client, where access goes, the secret and both buttons before the
      list of tools
- [ ] ⋯ in the top bar has Connections, Light or dark, Notifications, Public
      links, Activity, Help and Star on GitHub, and each works
- [ ] First run (cleared localStorage): the guided tour does not start by
      itself. It still does in the first wide window
- [ ] ⋯ → Help → Take the guided tour, from each of the three panes: 8 steps
      through Folders, Notes and Note, every tip inside the screen, a tap
      beside it does nothing. Done, Skip and the phone's Back in the middle
      all return to the pane it was started from, with the address unchanged
- [ ] With the keyboard up: the toolbar is under the top bar, the status bar
      above the keyboard. Tap a line in the lower half of a long note in Edit
      → the keyboard opens and the line is in view above it. Real phone only:
      Chrome scrolls to the caret when the keyboard opens, and shrinking an
      emulated viewport does not do that
- [ ] Landscape 740x360 and 915x412: the text of a note can be read and
      edited, search results scroll
- [ ] 768x1024: three columns, the editor at least 360px wide, Split stacked.
      The tour stays inside the screen
- [ ] 1280x800 and 1440x900 look the same as before the change

Persistence & sync (see [workspace.md](workspace.md)):

- [ ] Click a tag + folder + type/status filters → URL gains
      `?tags=…&dir=…&type=…&status=…`; hard reload keeps the whole view
- [ ] Open a note from the filtered list → `/n/…?tags=…` (query preserved);
      Back steps to the previous note, not through filter clicks
- [ ] Delete the selected folder via ⋯ → `dir` disappears from the URL,
      other params stay
- [ ] Toggle theme, reload → theme sticks (and no white flash in dark);
      switch editor to Preview, reload and switch notes → mode sticks
- [ ] Type into a note and reload within 1 s → the text survives
      (pagehide keepalive flush)
- [ ] Append to the open note via MCP, focus the window → content updates
      without a reload; delete it via MCP → 410 state; recreate → editor
      recovers

MCP resources & annotations (see [mcp.md](mcp.md)):

- [ ] Inspector: tools show titles + read-only/destructive annotations;
      `initialize` carries instructions, no `logging` capability
- [ ] Resources tab lists the vault notes; reading one returns raw
      markdown; a bogus URI answers `-32002`
- [ ] Subscribe to a note, edit it in the web UI → the SSE stream gets
      `notifications/resources/updated`; `list_changed` fires only on
      create/delete/title change, not on autosaves

OAuth (auth enabled):

- [ ] Fresh load shows the connect card (artboard 1a)
- [ ] Wrong secret → inline error; correct secret → workspace loads
- [ ] `/mcp` without a token → 401 with `WWW-Authenticate` challenge
- [ ] `claude mcp add --transport http vellum http://localhost:8090/mcp`
      completes the browser consent (artboard 1b) and tools work

Visual (per PHY-130/115 — pixel-faithful):

- [ ] Side-by-side against `design/Vellum-Workspace.dc.html`
- [ ] `/dev/components` against `design/Vellum-Design-System.dc.html`,
      light and dark (⚙ toggles the theme)

## After every release

Run the smoke subset on <your-server> — see `docs/deployment.md`.
