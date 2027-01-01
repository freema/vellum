package vault

import (
	"fmt"
	"strings"
	"time"
)

// CuratorSample is how many notes, folders or tags a report names per
// finding; Count is always the whole number.
const CuratorSample = 8

// CuratorNote names a note in a report.
type CuratorNote struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

// Finding is one kind of thing the curator found: how many, and the first
// few.
type Finding[T any] struct {
	Count  int `json:"count"`
	Sample []T `json:"sample"`
}

func finding[T any](all []T) Finding[T] {
	f := Finding[T]{Count: len(all), Sample: []T{}}
	f.Sample = append(f.Sample, all[:min(len(all), CuratorSample)]...)
	return f
}

// CuratorReport is what the curator found in the vault. It is read from the
// index and a cached scan of the notes; nothing in the vault changes.
type CuratorReport struct {
	Notes int `json:"notes"`

	Untagged           Finding[CuratorNote] `json:"untagged"`
	Orphans            Finding[CuratorNote] `json:"orphans"`
	StaleInbox         Finding[CuratorNote] `json:"staleInbox"`
	UndescribedFolders Finding[CuratorNote] `json:"undescribedFolders"`

	Secrets       Finding[LineFinding] `json:"secrets"`
	Markers       Finding[LineFinding] `json:"markers"`
	BrokenLinks   Finding[BrokenLink]  `json:"brokenLinks"`
	Similar       Finding[SimilarPair] `json:"similar"`
	MissingLinks  Finding[MissingLink] `json:"missingLinks"`
	UnknownStatus Finding[TaskFinding] `json:"unknownStatus"`
	DoneLingering Finding[TaskFinding] `json:"doneLingering"`
	Abandoned     Finding[TaskFinding] `json:"abandoned"`

	Tags struct {
		Total int `json:"total"`
		// UsedOnce are tags on a single note; Once names some of them.
		UsedOnce int      `json:"usedOnce"`
		Once     []string `json:"once"`
		// Variants are groups of tags that look like one tag written in
		// several ways, the most used spelling first.
		Variants [][]TagCount `json:"variants"`
	} `json:"tags"`

	// Skipped names the checks left out because the vault is too large.
	Skipped []string `json:"skipped,omitempty"`
	// Findings is the number of things to look at, for a one-line summary.
	// Tags used once are not counted: that is a fact about the vault, not
	// a fault.
	Findings int `json:"findings"`

	tagGroups int // all of them; Tags.Variants holds the first few
}

// BuildCuratorReport puts the whole report together.
func BuildCuratorReport(ix *Index, h *Hygiene, s Structure, now time.Time) CuratorReport {
	notes := func(entries []Entry) Finding[CuratorNote] {
		out := make([]CuratorNote, len(entries))
		for i, e := range entries {
			out[i] = CuratorNote{Path: e.Path, Title: e.Title}
		}
		return finding(out)
	}
	r := CuratorReport{Notes: ix.Len()}
	r.Untagged = notes(ix.FindUntagged())
	r.Orphans = notes(ix.FindOrphans())
	r.StaleInbox = notes(ix.FindInboxStale(s.Inbox, 14*24*time.Hour))
	var folders []CuratorNote
	for _, f := range ix.FindUndescribedFolders(5) {
		folders = append(folders, CuratorNote{Path: f.Path, Title: f.Dir})
	}
	r.UndescribedFolders = finding(folders)

	hy := h.Report(ix, HygieneOptions{Archive: s.Archive, Now: now})
	r.Secrets = finding(hy.Secrets)
	r.Markers = finding(hy.Markers)
	r.BrokenLinks = finding(hy.BrokenLinks)
	r.Similar = finding(hy.Similar)
	r.MissingLinks = finding(hy.MissingLinks)
	r.UnknownStatus = finding(hy.UnknownStatus)
	r.DoneLingering = finding(hy.DoneLingering)
	r.Abandoned = finding(hy.Abandoned)
	r.Skipped = hy.Skipped

	tags := ix.Tags()
	r.Tags.Total = len(tags)
	r.Tags.Once = []string{}
	for _, t := range tags {
		if t.Count == 1 {
			r.Tags.UsedOnce++
			if len(r.Tags.Once) < 3*CuratorSample {
				r.Tags.Once = append(r.Tags.Once, t.Tag)
			}
		}
	}
	r.Tags.Variants = ix.TagVariants()
	if r.Tags.Variants == nil {
		r.Tags.Variants = [][]TagCount{}
	}
	variants := len(r.Tags.Variants)
	r.tagGroups = variants
	if variants > CuratorSample {
		r.Tags.Variants = r.Tags.Variants[:CuratorSample]
	}
	r.Findings = r.Untagged.Count + r.Orphans.Count + r.StaleInbox.Count + r.UndescribedFolders.Count +
		r.Secrets.Count + r.Markers.Count + r.BrokenLinks.Count + r.Similar.Count + r.MissingLinks.Count +
		r.UnknownStatus.Count + r.DoneLingering.Count + r.Abandoned.Count + variants
	return r
}

// Summary is the report in one line: the number of things to look at and
// what they are, the kinds that found nothing left out. It names no note,
// so it can go where the vault's content should not, like an e-mail.
func (r CuratorReport) Summary() string {
	if r.Findings == 0 {
		return "nothing to tidy"
	}
	var parts []string
	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(r.Secrets.Count, "note that may hold a secret", "notes that may hold a secret")
	add(r.BrokenLinks.Count, "broken link", "broken links")
	add(r.UnknownStatus.Count, "task with an unknown status", "tasks with an unknown status")
	add(r.Abandoned.Count, "task an agent left behind", "tasks agents left behind")
	add(r.DoneLingering.Count, "done task to archive", "done tasks to archive")
	add(r.Similar.Count, "pair of similar notes", "pairs of similar notes")
	add(r.MissingLinks.Count, "mention without a link", "mentions without a link")
	add(r.Markers.Count, "note with an open question", "notes with an open question")
	add(r.StaleInbox.Count, "stale inbox note", "stale inbox notes")
	add(r.Untagged.Count, "note without a tag", "notes without a tag")
	add(r.Orphans.Count, "note without links", "notes without links")
	add(r.UndescribedFolders.Count, "folder without a description", "folders without a description")
	add(r.tagGroups, "tag written several ways", "tags written several ways")
	things := "things"
	if r.Findings == 1 {
		things = "thing"
	}
	return fmt.Sprintf("%d %s to look at: %s", r.Findings, things, strings.Join(parts, ", "))
}
