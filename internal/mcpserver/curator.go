package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/freema/vellum/internal/vault"
)

// Curator tools (PHY-113) — registered only when VELLUM_CURATOR=on.
// They return structured context; the agent decides, vellum never calls
// an LLM. Any resulting move goes through the regular move_note tool
// (human-in-the-loop).

type suggestLocationIn struct {
	Content string `json:"content" jsonschema:"markdown content of the note to place"`
}
type suggestLocationOut struct {
	Suggestions []vault.LocationSuggestion `json:"suggestions"`
}

type notePathIn struct {
	Path string `json:"path" jsonschema:"vault-relative note path"`
}

type suggestLinksOut struct {
	Candidates []vault.LinkCandidate `json:"candidates"`
}

type findOut struct {
	Notes []noteRef `json:"notes"`
}
type noteRef struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

type undescribedIn struct {
	MinNotes int `json:"min_notes,omitempty" jsonschema:"only folders with at least this many notes of their own (default 5)"`
}
type undescribedOut struct {
	Folders   []vault.UndescribedFolder `json:"folders"`
	Total     int                       `json:"total"`     // undescribed folders in all
	Truncated bool                      `json:"truncated"` // more follow the first 20
}

// undescribedDefaultMin and undescribedMax bound find_undescribed_folders:
// folders of fewer notes rarely need a description, and an agent writes a
// few descriptions per session, not hundreds.
const (
	undescribedDefaultMin = 5
	undescribedMax        = 20
)

type inboxStaleIn struct {
	Days int `json:"days,omitempty" jsonschema:"minimum age in days (default 14)"`
}

func registerCuratorTools(s *mcp.Server, d Deps) {
	hygiene := d.Hygiene
	if hygiene == nil {
		hygiene = vault.NewHygiene()
	}
	mcp.AddTool(s, readTool("curator_report", "Curator report",
		"What needs tidying in the vault, counted, with the first few of each: possible secrets, broken links, similar notes, notes that name another without linking it, tasks with an odd status or an expired claim, done tasks not archived, open TODO and (ověřit) markers, untagged and unlinked notes, tags written several ways. Nothing is changed; fix what you can with the write tools.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, vault.CuratorReport, error) {
		return nil, vault.BuildCuratorReport(d.Index, hygiene, d.Structure, time.Now()), nil
	})

	mcp.AddTool(s, readTool("suggest_location", "Suggest location",
		"Rank existing vault folders for new content by tag overlap and by words shared with the folder description. Returns candidates with reasons and descriptions; the agent decides.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in suggestLocationIn) (*mcp.CallToolResult, suggestLocationOut, error) {
		return nil, suggestLocationOut{Suggestions: d.Index.SuggestLocation(in.Content, d.Structure)}, nil
	})

	mcp.AddTool(s, readTool("suggest_tags", "Suggest tags",
		"Context for tagging a note: excerpt, current tags, the vault tag vocabulary and tags of linked notes.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in notePathIn) (*mcp.CallToolResult, *vault.TagsContext, error) {
		tc, err := d.Index.SuggestTags(d.Vault, in.Path)
		if err != nil {
			return nil, nil, err
		}
		return textResult(tagsContextText(tc)), tc, nil
	})

	mcp.AddTool(s, readTool("suggest_links", "Suggest links",
		"Link candidates for a note: unreciprocated backlinks, title mentions, shared tags — each with a reason.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in notePathIn) (*mcp.CallToolResult, suggestLinksOut, error) {
		cands, err := d.Index.SuggestLinks(d.Vault, in.Path)
		if err != nil {
			return nil, suggestLinksOut{}, err
		}
		return textResult(linksText(cands)), suggestLinksOut{Candidates: cands}, nil
	})

	mcp.AddTool(s, readTool("find_untagged", "Find untagged notes",
		"Notes without any tags (from the metadata index).",
	), func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, findOut, error) {
		return nil, toFindOut(d.Index.FindUntagged()), nil
	})

	mcp.AddTool(s, readTool("find_orphans", "Find orphan notes",
		"Notes with no links in either direction (from the link graph).",
	), func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, findOut, error) {
		return nil, toFindOut(d.Index.FindOrphans()), nil
	})

	mcp.AddTool(s, readTool("find_inbox_stale", "Find stale inbox notes",
		"Inbox notes that have been sitting untouched (default 14 days), oldest first.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in inboxStaleIn) (*mcp.CallToolResult, findOut, error) {
		days := in.Days
		if days <= 0 {
			days = 14
		}
		stale := d.Index.FindInboxStale(d.Structure.Inbox, time.Duration(days)*24*time.Hour)
		return nil, toFindOut(stale), nil
	})

	mcp.AddTool(s, readTool("find_undescribed_folders", "Find undescribed folders",
		"Folders with at least min_notes notes (default 5) but no description note, most notes first, each with sample titles and its most used tags, to propose a description from. Writes nothing.",
	), func(ctx context.Context, req *mcp.CallToolRequest, in undescribedIn) (*mcp.CallToolResult, undescribedOut, error) {
		minNotes := in.MinNotes
		if minNotes <= 0 {
			minNotes = undescribedDefaultMin
		}
		all := d.Index.FindUndescribedFolders(minNotes)
		out := undescribedOut{Folders: all, Total: len(all)}
		if len(all) > undescribedMax {
			out.Folders, out.Truncated = all[:undescribedMax], true
		}
		if out.Folders == nil {
			out.Folders = []vault.UndescribedFolder{}
		}
		return nil, out, nil
	})
}

func toFindOut(entries []vault.Entry) findOut {
	notes := make([]noteRef, len(entries))
	for i, e := range entries {
		notes[i] = noteRef{Path: e.Path, Title: e.Title}
	}
	return findOut{Notes: notes}
}
