package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// What an agent says about itself: an icon and a line on what it is good
// for, shown next to its name in the workspace. An agent sets them with
// whoami. They belong to the name, not to one connection, and live in
// `.vellum/agents.json` inside the vault, next to the share links: they
// survive a restart, travel with the vault, and no note path reaches them.

const (
	stateDir     = ".vellum" // as share.StateDir
	profilesFile = "agents.json"

	// MaxIconRunes and MaxIconBytes fit one emoji, also a joined one, or a
	// couple of letters. MaxAboutRunes and MaxWhereRunes keep the lines short
	// enough for a list.
	MaxIconRunes  = 8
	MaxIconBytes  = 40
	MaxAboutRunes = 300
	MaxWhereRunes = 80

	// maxProfiles bounds the file: without auth a client picks its own name.
	maxProfiles = 200
)

// ErrBadIcon reports an icon that is not one emoji or a few characters.
var ErrBadIcon = errors.New("icon must be one emoji or up to 8 characters, without spaces")

// Profile is what one agent said about itself.
type Profile struct {
	Name    string    `json:"name"`
	Icon    string    `json:"icon,omitempty"`
	About   string    `json:"about,omitempty"`
	Updated time.Time `json:"updated"`
}

// Profiles is the store of agent profiles. The zero value is not usable;
// a nil *Profiles is: it holds nothing and refuses nothing.
type Profiles struct {
	mu     sync.Mutex
	file   string
	byName map[string]Profile
	now    func() time.Time
}

type profilesFormat struct {
	Version int       `json:"version"`
	Agents  []Profile `json:"agents"`
}

// OpenProfiles loads the profiles kept in the vault at vaultRoot. A missing
// file is an empty store.
func OpenProfiles(vaultRoot string) (*Profiles, error) {
	dir := filepath.Join(vaultRoot, stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	p := &Profiles{file: filepath.Join(dir, profilesFile), byName: map[string]Profile{}, now: time.Now}
	data, err := os.ReadFile(p.file)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p.file, err)
	}
	var f profilesFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p.file, err)
	}
	for _, a := range f.Agents {
		if Valid(a.Name) {
			p.byName[a.Name] = a
		}
	}
	return p, nil
}

// Get returns the profile of name; the zero Profile (with the name) when it
// has none.
func (p *Profiles) Get(name string) Profile {
	if p == nil {
		return Profile{Name: name}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if a, ok := p.byName[name]; ok {
		return a
	}
	return Profile{Name: name}
}

// All returns every profile, by name.
func (p *Profiles) All() []Profile {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Profile, 0, len(p.byName))
	for _, a := range p.byName {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Set changes the icon and the about line of name; an empty argument leaves
// that field as it is. It returns the resulting profile.
func (p *Profiles) Set(name, icon, about string) (Profile, error) {
	if p == nil || (icon == "" && about == "") {
		return p.Get(name), nil
	}
	if !Valid(name) {
		return Profile{}, fmt.Errorf("invalid agent name %q", name)
	}
	if icon != "" {
		icon = strings.TrimSpace(icon)
		if !validIcon(icon) {
			return Profile{}, ErrBadIcon
		}
	}
	about = OneLine(about, MaxAboutRunes)

	p.mu.Lock()
	defer p.mu.Unlock()
	cur, known := p.byName[name]
	if !known && len(p.byName) >= maxProfiles {
		oldest := ""
		for n, a := range p.byName {
			if oldest == "" || a.Updated.Before(p.byName[oldest].Updated) {
				oldest = n
			}
		}
		delete(p.byName, oldest)
	}
	cur.Name = name
	if icon != "" {
		cur.Icon = icon
	}
	if about != "" {
		cur.About = about
	}
	cur.Updated = p.now().UTC().Truncate(time.Second)
	p.byName[name] = cur
	if err := p.saveLocked(); err != nil {
		return Profile{}, err
	}
	return cur, nil
}

func validIcon(s string) bool {
	if s == "" || len(s) > MaxIconBytes || !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxIconRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// OneLine makes free text fit one line of at most max runes.
func OneLine(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max])) + "…"
	}
	return s
}

// saveLocked writes the file atomically: a temp file in the same directory,
// then a rename over the old one.
func (p *Profiles) saveLocked() error {
	list := make([]Profile, 0, len(p.byName))
	for _, a := range p.byName {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	data, err := json.MarshalIndent(profilesFormat{Version: 1, Agents: list}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.file), ".agents-*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", p.file, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }() // no-op once renamed
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", p.file, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", p.file, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", p.file, err)
	}
	if err := os.Rename(name, p.file); err != nil {
		return fmt.Errorf("write %s: %w", p.file, err)
	}
	return nil
}
