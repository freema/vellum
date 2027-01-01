# Curator

The curator finds what needs tidying in the vault. It is off by default;
`VELLUM_CURATOR=on` turns it on.

![The curator report with a fix on each finding](img/curator.png)

It reads and reports. **It never changes a note on its own**: there is no
timer behind it that edits, moves or deletes anything. A change happens
when the owner clicks a fix in the workspace, or when an agent acts on the
report with the ordinary write tools. vellum calls no LLM, so every check
is a fixed rule.

## Where the report shows

- **Workspace**: the Curator card in the Activity panel. It is computed
  when the panel opens and again on **Check now**.
- **Agents**: the `curator_report` tool (read-only).
- **E-mail digest**: with `VELLUM_NOTIFY=on` the digest carries one line
  with the counts, for example "Curator: 5 things to look at: 1 note that
  may hold a secret, 4 broken links." It names no note.

Each kind of finding comes with its count and the first 8.

## What it checks

| Finding | Rule |
| --- | --- |
| Notes that may hold a secret | A line with a private key header, a known token shape (`sk-…`, `ghp_…`, `github_pat_…`, `xox?-…`, `AKIA…`, `AIza…`, `Bearer …`), or a name like `password`, `heslo`, `secret`, `token`, `api_key` followed by a value of 12 or more characters that has both letters and digits and does not look like a placeholder. Code blocks are included. The report gives the line number and the first four characters, never the value. |
| Links to notes that do not exist | A `[[wikilink]]` or a link to a `.md` file that resolves to no note. When a note with a close name exists (other case or separators, a longer or shorter name, one or two letters off), it is offered as the target. |
| Tasks with an unknown status | `type: task` with a `status` other than `backlog`, `in-progress`, `done`. Such a task is in no task filter. |
| Work an agent left behind | `in-progress` with a claim older than `VELLUM_CLAIM_TTL`. |
| Done tasks not archived | `done`, not under the archive folder, unchanged for 30 days. |
| Notes that say nearly the same | Two notes of 40 or more words that share at least 60 % of their three-word runs. This finds copies and drafts of one text, not two notes about one subject in different words. |
| Notes that name another without linking it | The title of another note (8 or more characters, more than one word) appears in the text under the headings, and neither note links the other. |
| Notes with an open question | `TODO`, `FIXME` or `(ověřit)` in the text, outside code blocks. |
| Notes without a tag, notes with no links, stale inbox notes, folders without a description | As the `find_*` tools report them. |
| Tags written several ways | Tags that are equal once case, `-`, `_` and a trailing `s` are ignored: `open-source` and `opensource`, `game` and `games`. |
| Tags on one note only | A count, not a fault. |

Folder description notes (`_index.md`) are left out of all of them. Notes
over 256 KB are not scanned for secrets, markers, similarity and mentions.
In a vault of more than 600 notes the two pairwise checks (similar notes,
unlinked mentions) are skipped and the report says so.

## Fixes in the workspace

Each is one edit, made with the same operations the editor uses and
recorded in Activity.

| Button | What it does |
| --- | --- |
| **Point to …** | Rewrites the broken link to the offered note and keeps its text. |
| **Remove link** | Takes the link out and leaves its text: `[[x|the plan]]` becomes "the plan". |
| **Add link** | Adds `- [[note|Title]]` under a `## Related` heading, which it starts at the end of the note when there is none. |
| **Set backlog / in-progress / done**, **Back to backlog** | Sets the task's status. |
| **Archive** | Moves the done task into the archive folder. |
| **Merge into #tag** | Retags the frontmatter of every note that has one of the other spellings. A `#hashtag` in the text is content and stays; the result says how many notes keep one. |
| **Hand to @agent** | Writes a task note in the inbox that describes the finding and links the notes, and hands it to the agent ([handoff.md](handoff.md)). A finding already handed over and not done is not handed again. |

Nothing here deletes a note.

`POST /api/curator/fix` is the endpoint behind the buttons; it takes
`{"action": …}` with one of `fix-link`, `remove-link`, `add-link`,
`set-status`, `archive`, `merge-tags`, `handoff`.

## What it does not do

- It does not delete, merge or rewrite notes by itself.
- It does not understand meaning: no embeddings, no model.
- It is not a secret scanner to rely on. It catches the common shapes; a
  secret written as a plain sentence passes.
