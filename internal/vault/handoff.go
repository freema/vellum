package vault

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/freema/vellum/internal/agent"
)

// Handing work between agents (M9).
//
// There is still no task engine: who a task is for and who is working on it
// are plain frontmatter fields of the task note, next to type and status.
//
//	assignee    the agent the task is for
//	from        the agent that handed it over
//	claimed_by  the agent working on it
//	claimed_at  when that agent last confirmed it is still working
//
// A claim holds while the status is in-progress and claimed_at is younger
// than the claim TTL. Nothing in the server ever rewrites a note to expire a
// claim: an old claim is simply no longer in the way of the next one, so the
// rule "no background worker touches notes" stays true. What was handed over
// and how the work went is written into the note's Progress section, where
// the next agent (and the owner) can read it.

// Frontmatter fields of a handed-over task.
const (
	FieldAssignee  = "assignee"
	FieldFrom      = "from"
	FieldClaimedBy = "claimed_by"
	FieldClaimedAt = "claimed_at"
)

// ProgressHeading is the section handoff messages and progress lines go to.
const ProgressHeading = "Progress"

// DefaultClaimTTL is how long a claim holds without being renewed.
const DefaultClaimTTL = time.Hour

// maxLogMessage caps one line of the Progress section, in characters.
const maxLogMessage = 500

var (
	// ErrInvalidAgent rejects an agent name that is not a short slug.
	ErrInvalidAgent = errors.New("invalid agent name")
	// ErrClaimed means another agent holds a live claim on the task.
	ErrClaimed = errors.New("task is claimed")
	// ErrAssigned means the task is assigned to another agent.
	ErrAssigned = errors.New("task is assigned to another agent")
	// ErrTaskDone rejects claiming a task whose status is done.
	ErrTaskDone = errors.New("task is done")
	// ErrNotClaimed rejects releasing a task the caller does not hold.
	ErrNotClaimed = errors.New("task is not claimed by you")
)

// ValidAgentName reports whether s can name an agent (see agent.Valid).
func ValidAgentName(s string) bool { return agent.Valid(s) }

// AgentName turns free text into a valid agent name, or "" (see agent.Slug).
func AgentName(s string) string { return agent.Slug(s) }

// TaskState is what a task note says about who it is for and who works on
// it, as Handoff and Claim leave it.
type TaskState struct {
	Path      string
	Hash      string // the note's content hash after the edit
	Status    string
	Assignee  string
	From      string
	ClaimedBy string
	// ClaimedAt is zero when nobody holds the task.
	ClaimedAt time.Time
}

// taskFields reads the handoff fields of a parsed frontmatter.
func taskFields(fm map[string]any) TaskState {
	s := TaskState{
		Assignee:  fmString(fm, FieldAssignee),
		From:      fmString(fm, FieldFrom),
		ClaimedBy: fmString(fm, FieldClaimedBy),
		ClaimedAt: fmTime(fm, FieldClaimedAt),
	}
	s.Status, _ = fm["status"].(string)
	return s
}

func fmString(fm map[string]any, key string) string {
	s, _ := fm[key].(string)
	return strings.TrimSpace(s)
}

// fmTime reads a timestamp field. Handoff and Claim write it quoted, so it
// arrives as a string; written by hand without quotes, YAML hands over a
// time.Time.
func fmTime(fm map[string]any, key string) time.Time {
	switch t := fm[key].(type) {
	case time.Time:
		return t
	case string:
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(t)); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

// claimLive reports whether the state describes a claim that still holds.
func (s TaskState) claimLive(now time.Time, ttl time.Duration) bool {
	return claimLive(s.Status, s.ClaimedBy, s.ClaimedAt, now, ttl)
}

func claimLive(status, by string, at, now time.Time, ttl time.Duration) bool {
	return status == StatusInProgress && by != "" && !at.IsZero() && now.Before(at.Add(ttl))
}

// HandoffOptions are the inputs of Handoff.
type HandoffOptions struct {
	From         string // the agent handing over; "" leaves no from field
	To           string // the agent the task is for
	Message      string // optional, written into the Progress section
	ExpectedHash string
	Now          time.Time // zero means time.Now()
}

// Handoff gives the task at path to another agent: the note becomes a task
// in backlog with assignee and from set, any claim is dropped, and the
// message (or a bare "handed over" line) goes into the Progress section.
// It fails with ErrClaimed while a third agent holds a live claim, so work
// is not pulled from under someone who is still on it.
func (v *Vault) Handoff(path string, o HandoffOptions) (*TaskState, error) {
	if !ValidAgentName(o.To) {
		return nil, fmt.Errorf("%w %q: use 1-32 characters of a-z, 0-9, - and _", ErrInvalidAgent, o.To)
	}
	if o.From != "" && !ValidAgentName(o.From) {
		return nil, fmt.Errorf("%w %q", ErrInvalidAgent, o.From)
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	return v.editTask(path, o.ExpectedHash, func(cur TaskState) (taskEdit, error) {
		if cur.claimLive(now, v.claimTTL) && cur.ClaimedBy != o.From {
			return taskEdit{}, fmt.Errorf("%w by %s until %s: %s", ErrClaimed, cur.ClaimedBy,
				cur.ClaimedAt.Add(v.claimTTL).UTC().Format(time.RFC3339), path)
		}
		who := o.To
		if o.From != "" {
			who = o.From + " → " + o.To
		}
		msg := cleanLogMessage(o.Message)
		if msg == "" {
			msg = "handed over"
		}
		return taskEdit{
			status: StatusBacklog,
			set:    []fmField{{FieldAssignee, o.To}, {FieldFrom, o.From}},
			remove: []string{FieldClaimedBy, FieldClaimedAt},
			log:    logLine(who, now, msg),
		}, nil
	})
}

// ClaimOptions are the inputs of Claim.
type ClaimOptions struct {
	// Progress is an optional line for the note's Progress section.
	Progress string
	// Release gives the task back instead of taking it: status backlog, no
	// claim.
	Release      bool
	ExpectedHash string
	Now          time.Time // zero means time.Now()
}

// Claim marks the task at path as being worked on by agent: status
// in-progress with claimed_by and a fresh claimed_at. Called again by the
// same agent it renews the claim, and with Progress set it also adds a line
// to the Progress section. It fails with ErrClaimed while another agent
// holds a live claim, with ErrAssigned when the task is assigned to someone
// else, and with ErrTaskDone for a finished task. A claim older than the
// TTL no longer counts, so a task whose agent went away can be taken over.
func (v *Vault) Claim(path, agent string, o ClaimOptions) (*TaskState, error) {
	if !ValidAgentName(agent) {
		return nil, fmt.Errorf("%w %q: use 1-32 characters of a-z, 0-9, - and _", ErrInvalidAgent, agent)
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	progress := cleanLogMessage(o.Progress)
	return v.editTask(path, o.ExpectedHash, func(cur TaskState) (taskEdit, error) {
		live := cur.claimLive(now, v.claimTTL)
		if o.Release {
			if cur.ClaimedBy != agent || cur.Status != StatusInProgress {
				return taskEdit{}, fmt.Errorf("%w: %s", ErrNotClaimed, path)
			}
			msg := "released"
			if progress != "" {
				msg += ": " + progress
			}
			return taskEdit{
				status: StatusBacklog,
				remove: []string{FieldClaimedBy, FieldClaimedAt},
				log:    logLine(agent, now, msg),
			}, nil
		}
		switch {
		case cur.Status == StatusDone:
			return taskEdit{}, fmt.Errorf("%w: %s (set_status backlog reopens it)", ErrTaskDone, path)
		case live && cur.ClaimedBy != agent:
			return taskEdit{}, fmt.Errorf("%w by %s until %s: %s", ErrClaimed, cur.ClaimedBy,
				cur.ClaimedAt.Add(v.claimTTL).UTC().Format(time.RFC3339), path)
		case cur.Assignee != "" && cur.Assignee != agent:
			return taskEdit{}, fmt.Errorf("%w (%s): %s", ErrAssigned, cur.Assignee, path)
		}
		var msg string
		switch {
		case cur.Status == StatusInProgress && cur.ClaimedBy == agent:
			msg = progress // a renewal: a line only when there is something to say
		case cur.Status == StatusInProgress && cur.ClaimedBy != "":
			msg = "took over from " + cur.ClaimedBy + " (claim expired)"
			if progress != "" {
				msg += ": " + progress
			}
		default:
			msg = "claimed"
			if progress != "" {
				msg += ": " + progress
			}
		}
		edit := taskEdit{
			status: StatusInProgress,
			set: []fmField{
				{FieldClaimedBy, agent},
				{FieldClaimedAt, `"` + now.UTC().Format(time.RFC3339) + `"`},
			},
		}
		if msg != "" {
			edit.log = logLine(agent, now, msg)
		}
		return edit, nil
	})
}

// taskEdit is what editTask applies to a task note.
type taskEdit struct {
	status string    // the new status; the note becomes a task
	set    []fmField // fields to write; an empty value removes the field
	remove []string
	log    string // a line for the Progress section, "" for none
}

// editTask is the read–check–decide–write cycle shared by Handoff and Claim.
// decide sees the note's current state and says what to change, or refuses.
func (v *Vault) editTask(path, expectedHash string, decide func(TaskState) (taskEdit, error)) (*TaskState, error) {
	abs, err := v.resolveNote(path)
	if err != nil {
		return nil, err
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	note, err := v.readAbs(abs)
	if err != nil {
		return nil, err
	}
	if expectedHash != "" && note.Hash != expectedHash {
		return nil, fmt.Errorf("%w: %s", ErrConflict, path)
	}
	edit, err := decide(taskFields(note.Frontmatter))
	if err != nil {
		return nil, err
	}

	block := note.Content[:len(note.Content)-len(note.Body)]
	if block == "" {
		block = "---\n---\n"
	}
	block = patchFrontmatterBlock(block, edit.status)
	for _, f := range edit.set {
		if f.value == "" {
			edit.remove = append(edit.remove, f.key)
		}
	}
	block = setFrontmatterFields(block, edit.set, edit.remove)
	body := note.Body
	if edit.log != "" {
		body = appendProgress(body, edit.log)
	}
	data := block + body
	if int64(len(data)) > v.maxSize {
		return nil, fmt.Errorf("%w: %s (%d bytes)", ErrTooLarge, path, len(data))
	}
	if err := v.writeAtomic(abs, []byte(data)); err != nil {
		return nil, err
	}
	rawYAML, _ := splitFrontmatter(data)
	state := taskFields(parseFrontmatter(rawYAML))
	state.Path = note.Path
	state.Hash = hashOf([]byte(data))
	return &state, nil
}

// fmField is one scalar frontmatter field as written: key: value.
type fmField struct{ key, value string }

// setFrontmatterFields writes scalar fields into a raw frontmatter block
// (fences included) and removes others, touching no other line: a field
// that exists is rewritten in place, a new one goes before the closing
// fence. Fields with an empty value are skipped here (the caller lists
// them in remove).
func setFrontmatterFields(block string, set []fmField, remove []string) string {
	lines := strings.SplitAfter(block, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	closing := -1
	for i := len(lines) - 1; i > 0; i-- {
		if strings.TrimRight(lines[i], "\r\n") == "---" {
			closing = i
			break
		}
	}
	if closing < 0 {
		return block // not a frontmatter block; leave it alone
	}
	eol := "\n"
	if strings.HasSuffix(lines[0], "\r\n") {
		eol = "\r\n"
	}
	find := func(key string) int {
		for i := 1; i < closing; i++ {
			rest, ok := strings.CutPrefix(lines[i], key)
			if ok && strings.HasPrefix(strings.TrimLeft(rest, " \t"), ":") {
				return i
			}
		}
		return -1
	}
	for _, key := range remove {
		if i := find(key); i >= 0 {
			lines = append(lines[:i], lines[i+1:]...)
			closing--
		}
	}
	for _, f := range set {
		if f.value == "" {
			continue
		}
		line := f.key + ": " + f.value + eol
		if i := find(f.key); i >= 0 {
			lines[i] = line
			continue
		}
		lines = append(lines[:closing], append([]string{line}, lines[closing:]...)...)
		closing++
	}
	return strings.Join(lines, "")
}

// logLine formats one entry of the Progress section.
func logLine(who string, at time.Time, msg string) string {
	return "- **" + who + "** " + at.UTC().Format("2006-01-02 15:04") + " UTC: " + msg
}

// cleanLogMessage makes a message fit one list item: one line, trimmed and
// capped.
func cleanLogMessage(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxLogMessage {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:maxLogMessage])) + "…"
	}
	return s
}

// appendProgress adds line at the end of the body's Progress section, or
// starts that section at the end of the note when there is none. With
// several such headings the last one is used.
func appendProgress(body, line string) string {
	return appendToSection(body, ProgressHeading, line)
}

// appendToSection adds line at the end of the section named heading, or
// starts that section at the end of the note when there is none.
func appendToSection(body, heading, line string) string {
	lines := strings.SplitAfter(body, "\n")
	hs := scanHeadings(lines)
	for i := len(hs) - 1; i >= 0; i-- {
		if !strings.EqualFold(strings.TrimSpace(hs[i].text), heading) {
			continue
		}
		end := len(lines)
		for _, h := range hs[i+1:] {
			if h.level <= hs[i].level {
				end = h.idx
				break
			}
		}
		out, _, _ := insertIntoSection(lines, hs[i].idx, end, PatchAppend, line)
		return out
	}
	base := body
	if base != "" && !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	if strings.TrimSpace(base) != "" && !strings.HasSuffix(base, "\n\n") {
		base += "\n"
	}
	return base + "## " + heading + "\n\n" + line + "\n"
}

// ClaimTTL is how long a claim holds without being renewed.
func (v *Vault) ClaimTTL() time.Duration { return v.claimTTL }

// WithClaimTTL overrides the claim TTL; zero or a negative value keeps the
// default.
func WithClaimTTL(d time.Duration) Option {
	return func(v *Vault) {
		if d > 0 {
			v.claimTTL = d
		}
	}
}

// ClaimLive reports whether the entry's claim still holds at now.
func (e Entry) ClaimLive(now time.Time, ttl time.Duration) bool {
	return e.ClaimedAt != 0 && claimLive(e.Status, e.ClaimedBy, time.Unix(e.ClaimedAt, 0), now, ttl)
}

// TaskFilter narrows Index.Tasks. Empty fields do not filter.
type TaskFilter struct {
	Status   string
	Project  string // a folder under projects/
	Assignee string
	// Available keeps only tasks an agent could start now: in backlog, or
	// in-progress with a claim that has expired (or none at all).
	Available bool
	Now       time.Time     // for Available; zero means time.Now()
	TTL       time.Duration // for Available; zero means DefaultClaimTTL
}

// Tasks returns the task entries matching f, in the index's path order.
func (ix *Index) Tasks(f TaskFilter) []Entry {
	now, ttl := f.Now, f.TTL
	if now.IsZero() {
		now = time.Now()
	}
	if ttl <= 0 {
		ttl = DefaultClaimTTL
	}
	var out []Entry
	for _, e := range ix.ListTasks(f.Status, f.Project) {
		if f.Assignee != "" && e.Assignee != f.Assignee {
			continue
		}
		if f.Available {
			switch e.Status {
			case StatusBacklog:
			case StatusInProgress:
				if e.ClaimLive(now, ttl) {
					continue
				}
			default:
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// ProgressEntry is one line of a task's Progress section, as Handoff and
// Claim write them.
type ProgressEntry struct {
	Agent   string    // who wrote it
	To      string    // the agent the task was handed to; empty for a progress line
	At      time.Time // to the minute, UTC
	Message string
}

// progressLine matches what logLine writes.
var progressLine = regexp.MustCompile(`^- \*\*([a-z0-9][a-z0-9_-]{0,31})(?: → ([a-z0-9][a-z0-9_-]{0,31}))?\*\* (\d{4}-\d{2}-\d{2} \d{2}:\d{2}) UTC: (.*)$`)

// ParseProgress returns the handoff and progress lines of a note, in the
// order they were written. Only lines in the exact form vellum writes are
// taken, wherever in the note they stand: a section moved or renamed by hand
// keeps its history.
func ParseProgress(content string) []ProgressEntry {
	var out []ProgressEntry
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "- **") {
			continue
		}
		m := progressLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", m[3], time.UTC)
		if err != nil {
			continue
		}
		out = append(out, ProgressEntry{Agent: m[1], To: m[2], At: at, Message: m[4]})
	}
	return out
}
