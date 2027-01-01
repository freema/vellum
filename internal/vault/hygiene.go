package vault

import (
	"fmt"
	"hash/fnv"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Vault hygiene: what the curator finds beyond tags and links that the
// index already knows. Everything here only reads. The findings that need
// a note's text (secrets, open markers, similar notes, unlinked mentions)
// come from one scan per note, cached until the note changes, so a report
// on an unchanged vault costs no file reads.

// LineFinding points at one line of a note.
type LineFinding struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Line  int    `json:"line"`
	// Text says what was found. For a secret it names the kind and shows
	// the first characters only, never the value.
	Text string `json:"text"`
	// Count is how many such lines the note has; Line and Text are the first.
	Count int `json:"count"`
}

// BrokenLink is a link whose target is not a note in the vault.
type BrokenLink struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Link  string `json:"link"` // as written
	// Suggest is the existing note whose name is closest, "" when none is.
	Suggest string `json:"suggest,omitempty"`
}

// SimilarPair is two notes that share most of their text.
type SimilarPair struct {
	A      string `json:"a"`
	ATitle string `json:"aTitle"`
	B      string `json:"b"`
	BTitle string `json:"bTitle"`
	// Percent is the share of three-word runs the two notes have in common.
	Percent int `json:"percent"`
}

// MissingLink is a note that names another note's title without linking it.
type MissingLink struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Target      string `json:"target"`
	TargetTitle string `json:"targetTitle"`
}

// TaskFinding is a task note with something off about its state.
type TaskFinding struct {
	Path   string `json:"path"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"`
	// Detail is the agent whose claim ran out, or since when the task is done.
	Detail string `json:"detail,omitempty"`
}

// HygieneReport is everything Hygiene.Report finds. The lists are whole and
// ordered; whoever shows them decides how many to show.
type HygieneReport struct {
	Secrets       []LineFinding
	Markers       []LineFinding
	BrokenLinks   []BrokenLink
	Similar       []SimilarPair
	MissingLinks  []MissingLink
	UnknownStatus []TaskFinding
	DoneLingering []TaskFinding
	Abandoned     []TaskFinding
	// Skipped says which of the pairwise checks were left out because the
	// vault is too large for them.
	Skipped []string
}

// HygieneOptions are the knobs of a report.
type HygieneOptions struct {
	Archive      string        // archive folder; done tasks inside it are fine
	DoneAfter    time.Duration // a done task untouched this long should be archived
	SimilarAbove int           // percent of shared text that makes two notes similar
	Now          time.Time
}

const (
	hygieneMaxNoteBytes = 256 << 10 // larger notes are not scanned
	hygieneMaxPairNotes = 600       // above this the pairwise checks are skipped
	similarMinWords     = 40        // shorter notes are too short to compare
	mentionMinTitle     = 8         // shorter titles are too common to be a mention
)

// Hygiene scans notes for the curator and remembers what it found per note.
type Hygiene struct {
	mu    sync.Mutex
	notes map[string]*noteScan

	// The pairwise checks compare every note with every other, so their
	// result is kept until a note changes: pairSig is a hash of every
	// note's path, time and size at the time they ran.
	pairSig uint64
	pairOK  bool
	similar []SimilarPair
	missing []MissingLink
}

type noteScan struct {
	modNano  int64
	size     int64
	secrets  []LineFinding
	markers  []LineFinding
	shingles map[uint64]struct{}
	lower    string // lower-cased body without fenced code, for mentions
}

// NewHygiene returns an empty scanner.
func NewHygiene() *Hygiene { return &Hygiene{notes: map[string]*noteScan{}} }

var (
	secretPatterns = []struct {
		kind string
		re   *regexp.Regexp
	}{
		{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
		{"API key", regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{20,}`)},
		{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`)},
		{"Slack token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
		{"AWS key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
		{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
		{"bearer token", regexp.MustCompile(`\bBearer\s+[A-Za-z0-9._~+/-]{24,}`)},
	}
	// secretAssign is a name that says "secret" followed by a value.
	secretAssign = regexp.MustCompile("(?i)\\b(?:pass(?:word|wd)?|heslo|secret|token|api[_-]?key|client[_-]?secret)\\b[\"'`]?\\s*[:=]\\s*[\"'`]?([^\\s\"'`]{12,})")
	markerRe     = regexp.MustCompile(`(?i)\(ov[eě][rř]it\)|\b(?:TODO|FIXME)\b`)
	wordRe       = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

// looksLikeSecret tells a real value from a placeholder or a sentence: it
// has letters and digits and none of the signs of an example.
func looksLikeSecret(v string) bool {
	low := strings.ToLower(v)
	for _, p := range []string{"...", "…", "xxx", "<", ">", "$", "{", "example", "your", "changeme", "placeholder", "****", "keychain", "http"} {
		if strings.Contains(low, p) {
			return false
		}
	}
	letters, digits := false, false
	for _, r := range v {
		letters = letters || unicode.IsLetter(r)
		digits = digits || unicode.IsDigit(r)
	}
	return letters && digits
}

// maskSecret shows the start of a token of a known shape, which is its
// public prefix (sk-, ghp_, AKIA) and says what kind of key it is.
func maskSecret(v string) string {
	r := []rune(v)
	if len(r) > 4 {
		r = r[:4]
	}
	return string(r) + "…"
}

func scanNote(content string) *noteScan {
	s := &noteScan{}
	_, body := splitFrontmatter(content)

	// Secrets: the whole file, code blocks included, which is where they
	// usually are.
	for i, line := range strings.Split(content, "\n") {
		text := ""
		for _, p := range secretPatterns {
			if m := p.re.FindString(line); m != "" {
				text = p.kind + " " + maskSecret(strings.TrimPrefix(m, "Bearer "))
				break
			}
		}
		if text == "" {
			// No character of such a value is shown: the first letters of
			// a password are part of the password.
			if m := secretAssign.FindStringSubmatch(line); m != nil && looksLikeSecret(m[1]) {
				text = "a value after a name like password or token"
			}
		}
		if text != "" {
			s.secrets = append(s.secrets, LineFinding{Line: i + 1, Text: text})
		}
	}

	// Markers: prose only (no frontmatter, no code), with the line numbers
	// of the whole file.
	fenced := false
	bodyFrom := strings.Count(content[:len(content)-len(body)], "\n")
	for i, line := range strings.Split(content, "\n") {
		if i < bodyFrom {
			continue
		}
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if !fenced && markerRe.MatchString(line) {
			text := strings.TrimSpace(line)
			if r := []rune(text); len(r) > 120 {
				text = string(r[:120]) + "…"
			}
			s.markers = append(s.markers, LineFinding{Line: i + 1, Text: text})
		}
	}

	prose := stripFencedCode(body)
	words := wordRe.FindAllString(strings.ToLower(prose), -1)
	// Mentions are looked for in the text under the headings: a note titled
	// "Parser design, second draft" does not mention "Parser design".
	var text []string
	for _, line := range strings.Split(prose, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			text = append(text, line)
		}
	}
	s.lower = strings.ToLower(strings.Join(text, "\n"))
	if len(words) >= similarMinWords {
		s.shingles = make(map[uint64]struct{}, len(words))
		for i := 0; i+3 <= len(words); i++ {
			h := fnv.New64a()
			_, _ = h.Write([]byte(words[i] + " " + words[i+1] + " " + words[i+2]))
			s.shingles[h.Sum64()] = struct{}{}
		}
	}
	return s
}

// Report scans what changed since the last call and returns the findings.
func (h *Hygiene) Report(ix *Index, o HygieneOptions) HygieneReport {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.DoneAfter <= 0 {
		o.DoneAfter = 30 * 24 * time.Hour
	}
	if o.SimilarAbove <= 0 {
		o.SimilarAbove = 60
	}
	v := ix.vault
	all := ix.All()
	entries := all[:0:0]
	for _, e := range all {
		if !v.IsContextNote(e.Path) {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	h.mu.Lock()
	defer h.mu.Unlock()
	live := make(map[string]bool, len(entries))
	scans := make([]*noteScan, len(entries))
	sig := fnv.New64a()
	for i, e := range entries {
		fmt.Fprintf(sig, "%s\x00%d\x00%d\x00", e.Path, e.modNano, e.Size)
		live[e.Path] = true
		s := h.notes[e.Path]
		if s == nil || s.modNano != e.modNano || s.size != e.Size {
			s = &noteScan{}
			if e.Size <= hygieneMaxNoteBytes {
				if raw, err := v.ReadRaw(e.Path); err == nil {
					s = scanNote(raw)
				}
			}
			s.modNano, s.size = e.modNano, e.Size
			h.notes[e.Path] = s
		}
		scans[i] = s
	}
	for p := range h.notes {
		if !live[p] {
			delete(h.notes, p)
		}
	}

	var r HygieneReport
	first := func(e Entry, fs []LineFinding) LineFinding {
		f := fs[0]
		f.Path, f.Title, f.Count = e.Path, e.Title, len(fs)
		return f
	}
	for i, e := range entries {
		if s := scans[i]; len(s.secrets) > 0 {
			r.Secrets = append(r.Secrets, first(e, s.secrets))
		}
		if s := scans[i]; len(s.markers) > 0 {
			r.Markers = append(r.Markers, first(e, s.markers))
		}
	}
	r.BrokenLinks = ix.brokenLinks(entries)
	r.UnknownStatus, r.DoneLingering, r.Abandoned = taskFindings(entries, v.ClaimTTL(), o)

	if len(entries) > hygieneMaxPairNotes {
		r.Skipped = []string{"similar", "missingLinks"}
		return r
	}
	if h.pairOK && h.pairSig == sig.Sum64() {
		r.Similar = append([]SimilarPair(nil), h.similar...)
		r.MissingLinks = append([]MissingLink(nil), h.missing...)
		return r
	}
	for i := range entries {
		a := scans[i]
		if len(a.shingles) == 0 {
			continue
		}
		for j := i + 1; j < len(entries); j++ {
			b := scans[j]
			if len(b.shingles) == 0 {
				continue
			}
			small, large := a.shingles, b.shingles
			if len(small) > len(large) {
				small, large = large, small
			}
			// Jaccard can not reach the bar when the sizes are this far apart.
			if len(small)*100 < len(large)*o.SimilarAbove {
				continue
			}
			common := 0
			for k := range small {
				if _, ok := large[k]; ok {
					common++
				}
			}
			if pct := common * 100 / (len(small) + len(large) - common); pct >= o.SimilarAbove {
				r.Similar = append(r.Similar, SimilarPair{
					A: entries[i].Path, ATitle: entries[i].Title,
					B: entries[j].Path, BTitle: entries[j].Title, Percent: pct,
				})
			}
		}
	}
	sort.SliceStable(r.Similar, func(i, j int) bool { return r.Similar[i].Percent > r.Similar[j].Percent })

	// A title that appears in another note's text without a link either way.
	for i, e := range entries {
		linked := map[string]bool{e.Path: true}
		for _, p := range ix.Links(e.Path) {
			linked[p] = true
		}
		for _, p := range ix.Backlinks(e.Path) {
			linked[p] = true
		}
		for _, t := range entries {
			title := strings.ToLower(strings.TrimSpace(t.Title))
			if linked[t.Path] || len(title) < mentionMinTitle || !strings.ContainsAny(title, " -_") {
				continue
			}
			if containsPhrase(scans[i].lower, title) {
				r.MissingLinks = append(r.MissingLinks, MissingLink{Path: e.Path, Title: e.Title, Target: t.Path, TargetTitle: t.Title})
			}
		}
	}
	h.pairSig, h.pairOK = sig.Sum64(), true
	h.similar = append([]SimilarPair(nil), r.Similar...)
	h.missing = append([]MissingLink(nil), r.MissingLinks...)
	return r
}

// containsPhrase reports whether text holds phrase as whole words.
func containsPhrase(text, phrase string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], phrase)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(phrase)
		before := start == 0 || !isWordByte(text[start-1])
		after := end == len(text) || !isWordByte(text[end])
		if before && after {
			return true
		}
		from = end
	}
}

func isWordByte(b byte) bool {
	return b >= 0x80 || b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func taskFindings(entries []Entry, ttl time.Duration, o HygieneOptions) (unknown, lingering, abandoned []TaskFinding) {
	archive := strings.Trim(o.Archive, "/") + "/"
	for _, e := range entries {
		if e.Type != "task" && e.Status == "" {
			continue
		}
		switch e.Status {
		case StatusBacklog, StatusInProgress, StatusDone:
		default:
			if e.Type == "task" {
				unknown = append(unknown, TaskFinding{Path: e.Path, Title: e.Title, Status: e.Status})
			}
			continue
		}
		if e.Status == StatusDone && archive != "/" && !strings.HasPrefix(e.Path, archive) &&
			o.Now.Sub(time.Unix(e.ModTime, 0)) > o.DoneAfter {
			lingering = append(lingering, TaskFinding{
				Path: e.Path, Title: e.Title, Status: e.Status,
				Detail: "done since " + time.Unix(e.ModTime, 0).UTC().Format("2006-01-02"),
			})
		}
		if e.Status == StatusInProgress && e.ClaimedBy != "" && !e.ClaimLive(o.Now, ttl) {
			abandoned = append(abandoned, TaskFinding{Path: e.Path, Title: e.Title, Status: e.Status, Detail: e.ClaimedBy})
		}
	}
	return unknown, lingering, abandoned
}

// brokenLinks lists the links of entries that resolve to no note, each with
// the closest existing note name as a suggestion.
func (ix *Index) brokenLinks(entries []Entry) []BrokenLink {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	stems := map[string][]string{}
	for p := range ix.entries {
		stem := strings.ToLower(strings.TrimSuffix(path.Base(p), path.Ext(p)))
		stems[stem] = append(stems[stem], p)
	}
	for _, paths := range stems {
		sort.Strings(paths)
	}
	var out []BrokenLink
	for _, e := range entries {
		seen := map[string]bool{}
		for _, raw := range e.Links {
			target := raw
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target = target[:i] // a heading anchor is not part of the note's name
			}
			if strings.TrimSpace(target) == "" || seen[raw] || ix.resolveLink(e.Path, target, stems) != "" {
				continue
			}
			seen[raw] = true
			out = append(out, BrokenLink{Path: e.Path, Title: e.Title, Link: raw, Suggest: closestStem(target, stems)})
		}
	}
	return out
}

// closestStem finds the note whose file name is nearest to a broken link's:
// the same words in another case or with other separators, or one that
// contains it (or is contained), the shortest such first.
func closestStem(target string, stems map[string][]string) string {
	fold := func(s string) string {
		s = strings.ToLower(strings.TrimSuffix(path.Base(s), ".md"))
		return strings.NewReplacer("-", "", "_", "", " ", "").Replace(s)
	}
	want := fold(target)
	if len(want) < 4 {
		return ""
	}
	best, bestLen := "", 0
	for stem, paths := range stems {
		got := fold(stem)
		if got == want {
			return paths[0]
		}
		if strings.Contains(got, want) || (len(got) >= 6 && strings.Contains(want, got)) {
			if best == "" || len(got) < bestLen || (len(got) == bestLen && paths[0] < best) {
				best, bestLen = paths[0], len(got)
			}
		}
	}
	if best != "" || len(want) < 6 {
		return best
	}
	// A typo: one or two letters off, the closest name first.
	bestDist := 3
	for stem, paths := range stems {
		if d := editDistance(want, fold(stem), 2); d < bestDist || (d == bestDist && d < 3 && paths[0] < best) {
			best, bestDist = paths[0], d
		}
	}
	return best
}

// editDistance is the Levenshtein distance of a and b, or max+1 as soon as
// it is known to be larger than max.
func editDistance(a, b string, max int) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra)-len(rb) > max || len(rb)-len(ra) > max {
		return max + 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			rowMin = min(rowMin, cur[j])
		}
		if rowMin > max {
			return max + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
