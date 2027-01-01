package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestProfilesSetGetAndReload(t *testing.T) {
	root := t.TempDir()
	p, err := OpenProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Get("codex"); got.Name != "codex" || got.Icon != "" {
		t.Fatalf("unknown agent: %+v", got)
	}
	if _, err := p.Set("codex", "🤖", "Go and shell.\nRuns on the build\tserver."); err != nil {
		t.Fatal(err)
	}
	// An empty argument keeps the field.
	got, err := p.Set("codex", "", "Go, shell and Docker.")
	if err != nil || got.Icon != "🤖" || got.About != "Go, shell and Docker." {
		t.Fatalf("after second set: %+v %v", got, err)
	}
	if got, _ := p.Set("claude", "👩‍💻", ""); got.Icon != "👩‍💻" {
		t.Errorf("joined emoji refused: %+v", got)
	}

	for _, bad := range []string{"two words", "waytoolongicon", "a\x00b", strings.Repeat("🤖", 9)} {
		if _, err := p.Set("codex", bad, ""); !errors.Is(err, ErrBadIcon) {
			t.Errorf("icon %q: err = %v", bad, err)
		}
	}
	if _, err := p.Set("Not A Name", "x", ""); err == nil {
		t.Error("invalid name accepted")
	}
	long, _ := p.Set("codex", "", strings.Repeat("x", 500))
	if n := len([]rune(long.About)); n != MaxAboutRunes+1 {
		t.Errorf("about is %d runes", n)
	}

	again, err := OpenProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get("claude"); got.Icon != "👩‍💻" {
		t.Errorf("after reload: %+v", got)
	}

	// A nil store holds nothing and refuses nothing.
	var none *Profiles
	if got, err := none.Set("codex", "x", "y"); err != nil || got.Icon != "" || got.Name != "codex" {
		t.Errorf("nil store: %+v %v", got, err)
	}
}
