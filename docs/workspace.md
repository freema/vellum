# Web workspace reference

How the embedded SPA behaves: what lives in the URL, what persists
locally, how saving and vault synchronization work. Source:
`web/src/workspace/Workspace.tsx`, `web/src/lib/api.ts`.

## Routes

| Route | Meaning |
| --- | --- |
| `/` | Workspace with no note open; on a phone the folders, or with any filter below the list |
| `/n/<vault path>` | Note open in the editor — deep-linkable and refresh-safe |
| `/wl/<target>` | Wikilink resolver: finds the target note, redirects to `/n/…` |
| `/s/<token>` | Public share reader — resolved **before** the auth gate and outside the workspace router, since the visitor has no session ([sharing.md](sharing.md)) |
| `/dev/components` | Design-system gallery (development reference) |

## URL query parameters (shareable view state)

The list filters live in the query string, so a refresh keeps the view
and a filtered view can be bookmarked or shared:

| Param | Values | Effect |
| --- | --- | --- |
| `dir` | vault directory path, any depth | Tree selection; narrows the list to that folder and its subfolders |
| `tags` | comma-separated tag names | Tag AND-filter; active pills pin to the top of the tag cloud |
| `type` | `task` \| `knowledge` | Type toggle (absent = all) |
| `status` | `backlog` \| `in-progress` \| `done` | Status segmented control (absent = all) |

Example: `/n/projects/x/plan.md?dir=projects/x&tags=health,go&type=task`.

Semantics worth knowing:

- Filter changes **replace** the history entry — the Back button steps
  between notes, never through filter clicks. On a phone it also steps
  through the panes, see [Narrow screens](#narrow-screens).
- Opening, moving, renaming or deleting a note **preserves** the query
  string (`goto()` in `Workspace.tsx`).
- Deleting the selected folder removes its `dir` param in the same
  history operation that closes a note inside it.
- Unknown values are ignored (fall back to "all"), so a stale bookmark
  never breaks the view.

## Narrow screens

One set of components for every width; the rules are in
`web/src/styles/phone.css`, `usePhone()` (`web/src/lib/usePhone.ts`) covers
the few places where behaviour differs. Only the width decides, never the
user agent.

| Width | Layout |
| --- | --- |
| over 1080px | Three columns at their full width |
| 761–1080px | Tree and list shrink, the editor keeps at least 360px. Up to 900px Split is stacked |
| up to 760px | One pane at a time: Folders → Notes → Note |

On a phone the address says which pane shows, so a reload keeps it:

| Address | Pane |
| --- | --- |
| `/` | Folders, with the tag cloud |
| `/?dir=…`, or any other filter | Notes. An empty `dir=` is All notes |
| `/n/…` | Note |

- **Back** in the top bar and the phone's own Back button are the same step
  in the browser history, and the label says where it leads: the folder's
  list, Folders, or the previous note after a wikilink. Each history entry
  carries the address before it in its state (`back`).
- A direct link has nothing before it, so the workspace puts the note's
  folder and Folders into the history first. Chrome skips entries added
  without a touch on the page: Back pressed before touching anything can
  leave the app, and the control in the top bar never does.
- Search, Help, Connections, Activity and Public links fill the screen: the
  row with the title and × stays at the top, the rest scrolls under it. Menus,
  Notifications and Share are sheets at the bottom, also with × in their first
  row (`SheetClose`). The menu of the top bar hangs under ⋯, which turns into
  × while it is open. Confirmations stay in the middle.
- Whatever is open closes first on Back, and the address stays
  (`BackCloses` in `web/src/components/overlay.tsx`). It uses `CloseWatcher`;
  Safari and Firefox do not have it, there the page steps forward again. The
  one gap is Folders as the first page of the tab: with nothing before it in
  the history, Back in Safari and Firefox leaves the app.
- Back in "Note changed on disk" returns to the text undecided. The next save
  asks again, and leaving the note without a decision drops the edits and says
  so.
- A tag opens All notes filtered by it. It does not combine with a folder.
- A note opens in Preview, a new one in Edit. `vellum_editor_mode` is for the
  wider layouts only and a phone does not change it.
- Dragging a note onto a folder is off, **Move to…** does the same.
- The guided tour does not start by itself, Help offers it. It has steps of
  its own (`PHONE_TOUR`) and shows the pane each one is about without opening
  it: the address and the history stay, and closing the tour at any step
  returns to the pane it was started from.

## localStorage (personal preferences)

| Key | Content | Notes |
| --- | --- | --- |
| `vellum_theme` | `"light"` / `"dark"` | First visit follows the OS `prefers-color-scheme`. An inline script in `index.html` applies it **before first paint** — no white flash for dark users. Keep that script's key in sync. |
| `vellum_editor_mode` | `"edit"` / `"split"` / `"preview"` | Global editor view mode. The editor panel remounts per note (`key={path}`), so this also keeps the mode stable when switching notes. |
| `vellum_tree_open` | array of folder paths | Expanded folders of the tree; only Projects at first |
| `vellum_tags_expanded` | `true`/`false` | Tag cloud "Show all N" state |
| `vellum_onboarded` | `"1"` | Onboarding tour seen. Not set on a phone, where the tour starts only from Help |

All access goes through `usePersistedState` (`web/src/lib/`), which
degrades to in-memory state in private mode and falls back to the
default on a corrupted value. The auth token is **sessionStorage**, not
localStorage — it dies with the tab, matching the server's in-memory
tokens.

## Folders

The tree shows the vault's folders at any depth, including empty ones and
ones created outside vellum. Dot folders are left out, as everywhere.

- **A folder stands for everything below it.** Selecting `projects/app`
  lists the notes of `projects/app/docs/api` too, and the number on each
  row counts the same notes the list would show (`matching/total` while a
  tag filter is on).
- The caret expands and collapses, a click on the row selects. Clicking
  the selected folder again goes up to its parent.
- The tree expands down to a folder when it gets selected, when the open
  note is in it (on load too), and when a note is opened from search.
  Otherwise the tree stays as you left it: a re-scan, or going through the
  notes of one folder, does not reopen a branch you collapsed.
- ＋ in the tree header creates a folder inside the selected one; `a/b`
  creates both levels.

## Creating and naming notes

- ＋ writes an empty `untitled.md` into the current folder (inbox when no
  folder is selected) and opens it with the title **selected**, so typing
  a title is the natural next keystroke.
- The create goes out as `If-None-Match: *`. The listing the free name is
  picked from can be a second stale — an agent may be writing to the same
  inbox — so the server answers **412** on a taken name and the UI steps to
  `untitled-2.md` rather than overwriting a note it never loaded.
- Committing the title of a note that is still `untitled*.md` renames the
  file to the slug of that title (`Weekly review` → `weekly-review.md`,
  uniquified with `-2` on collision), matching what `write_note` derives
  server-side. Typing the heading straight into the body does the same when
  you leave the editor pane. Notes that already carry a name of their own are
  never renamed automatically — `Move to… → Rename file` is the manual path.
- Any change of path (naming, rename, move, drag to a folder) remounts the
  editor on the new path, so the workspace carries an unsaved draft over
  before it navigates — otherwise the pending autosave would target the path
  the note just left.

## Saving and drafts

- Edits autosave with a **1 s debounce**; ⌘S saves immediately; title,
  status and checkbox changes commit without debounce.
- Saves send `If-Match` with the note's content hash. On a concurrent
  change the server answers 409 and the UI opens the conflict dialog
  (keep mine / take theirs) — nothing is clobbered silently.
- **Page-hide flush**: a refresh or tab close inside the debounce window
  would drop the last keystrokes, so `pagehide`/`visibilitychange`
  flushes the dirty draft with a `keepalive` fetch that outlives the
  page. Browsers cap keepalive bodies at ~64 KB — larger notes fall back
  to the normal flow (worst case: the last second of typing, same as
  before). The flush dedupes the two events so it never double-PUTs with
  a stale hash.

## Copying a note

**Copy** in the note header puts the whole note on the clipboard as
Markdown: the file as it stands in the editor, frontmatter and unsaved
keystrokes included, in any of the three view modes. The clipboard API
needs a secure context (HTTPS or `localhost`); elsewhere the button says
that the copy failed instead of doing nothing.

## Vault synchronization (MCP writes show up by themselves)

- The tree and list silently re-fetch every **30 s** and on window
  focus; a manual re-scan button exists for impatient moments.
- The open note revalidates every **20 s** and on focus (cheap
  `If-None-Match` 304 when unchanged). A remote change applies only when
  the local draft is clean — a dirty draft keeps the If-Match → conflict
  path.
- A note deleted behind the SPA's back switches the editor to the
  **HTTP 410 "This note was deleted"** state; if it is recreated, the
  next revalidation restores the editor.
- A nonsense or stale deep link renders the **404 "No note lives here"**
  state (with the query string intact); a failed read offers Retry
  (500). Design reference: `design/Vellum-Error-Pages.dc.html`.
- When the server goes away (deploy restart: network error or 502–504),
  a reconnect overlay polls `/healthz` with a countdown and restores the
  session when it returns.

## Sharing

Present only when the server runs with `VELLUM_SHARING` set to `ui` or
`on`; the workspace asks `GET /api/version` once at startup and hides the
controls entirely otherwise, rather than offering a button that 404s.

- **Share** in the note header opens the popover: create a link, choose 7
  days / 30 days / no expiry, copy it, see the view count, stop sharing.
  The link is selected as soon as it exists, so copying works even where
  the clipboard API is unavailable (it needs a secure context).
- Notes with a live link carry a mark in the list.
- The top bar's **Public links** drawer lists every live link with view
  counts and a Revoke button.
- The link list rides along with the 30 s vault poll, so a link created
  by an agent over MCP — or revoked in another tab — shows up the same
  way a remote note edit does.

Semantics (a link follows a moved note, dies with a deleted one, always
serves the current version) are the server's, and are described in
[sharing.md](sharing.md).

## Keyboard

| Keys | Action |
| --- | --- |
| ⌘K | Command palette (search notes) |
| ⌘S | Save now |
| ⌘B / ⌘I | Bold / italic in the raw editor |
| Escape | Close palette, menus, overlays |
