package vault

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// The folder tree of the web UI is built from ListDirs (issue #16), so it
// has to name every folder at any depth: empty ones, ones that only hold
// other folders, and ones made outside vellum.
func TestListDirsNested(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "projects/app/docs/api/note.md", "# Note")
	if err := v.CreateDir("projects/app/docs/drafts/old"); err != nil {
		t.Fatal(err)
	}
	mkdirs(t, v.Root(), "areas/home/garden", "inbox/2026", ".git/objects", "projects/app/.obsidian/plugins")

	got, err := v.ListDirs()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"areas", "areas/home", "areas/home/garden",
		"inbox", "inbox/2026",
		"projects", "projects/app", "projects/app/docs", "projects/app/docs/api",
		"projects/app/docs/drafts", "projects/app/docs/drafts/old",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListDirs = %v, want %v", got, want)
	}
}

// One folder vellum cannot read must not take the rest of the tree with it.
func TestListDirsUnreadableFolder(t *testing.T) {
	v := newTestVault(t)
	mkdirs(t, v.Root(), "areas/home", "locked/inner", "projects/app/docs")
	locked := filepath.Join(v.Root(), "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("permissions are not enforced for this user")
	}

	got, err := v.ListDirs()
	if err != nil {
		t.Fatalf("ListDirs with an unreadable folder: %v", err)
	}
	want := []string{"areas", "areas/home", "locked", "projects", "projects/app", "projects/app/docs"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListDirs = %v, want %v", got, want)
	}
}

// The path checks hold below the first level too.
func TestNestedDirSafety(t *testing.T) {
	v := newTestVault(t)
	mkdirs(t, v.Root(), "projects/app/docs")
	mustWrite(t, v, "inbox/n.md", "x")
	for _, dir := range []string{
		"projects/app/docs/../../../../out",
		"projects/app/docs/.hidden",
		"projects/app/.hidden/docs",
		"projects/app/docs/nul\x00byte",
	} {
		if err := v.CreateDir(dir); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("CreateDir(%q) = %v, want ErrInvalidPath", dir, err)
		}
		if err := v.Move("inbox/n.md", dir+"/n.md"); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Move into %q = %v, want ErrInvalidPath", dir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(v.Root()), "out")); !os.IsNotExist(err) {
		t.Errorf("a folder was created outside the vault: %v", err)
	}
}

// A folder path is taken literally. Resolving ".." or dropping a leading
// slash would make a create, a move or, worst, a recursive delete act on
// another folder than the one named: deleting "zz/sub/.." removed all of zz.
func TestDirPathsAreLiteral(t *testing.T) {
	v := newTestVault(t)
	mustWrite(t, v, "zz/keep/n.md", "keep")
	mkdirs(t, v.Root(), "zz/sub", "etc")

	for _, dir := range []string{
		"zz/sub/..", "zz/sub/../", "zz/sub/../keep", "zz/../zz/sub", "zz/..", "..", "../zz",
		"/etc", "/zz/sub", "//zz", "/", "",
	} {
		if err := v.DeleteDir(dir); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("DeleteDir(%q) = %v, want ErrInvalidPath", dir, err)
		}
		if err := v.CreateDir(dir); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("CreateDir(%q) = %v, want ErrInvalidPath", dir, err)
		}
	}
	for _, to := range []string{"zz/sub/../x.md", "zz/keep/../../x.md", "/zz/x.md", "zz/sub/.."} {
		if err := v.Move("zz/keep/n.md", to); !errors.Is(err, ErrInvalidPath) && !errors.Is(err, ErrNotMarkdown) {
			t.Errorf("Move to %q = %v, want ErrInvalidPath", to, err)
		}
	}
	if err := v.Move("zz/sub/../keep/n.md", "zz/x.md"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("Move from a path with .. = %v, want ErrInvalidPath", err)
	}

	got, err := v.ListDirs()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"etc", "zz", "zz/keep", "zz/sub"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListDirs = %v, want %v", got, want)
	}
	if _, err := v.Read("zz/keep/n.md"); err != nil {
		t.Errorf("the note did not stay in place: %v", err)
	}

	// Two dots inside a name are part of the name, and a trailing slash is fine.
	if err := v.CreateDir("zz/v1..v2/"); err != nil {
		t.Errorf("CreateDir with dots inside the name: %v", err)
	}
	if err := v.DeleteDir("zz/v1..v2/"); err != nil {
		t.Errorf("DeleteDir with dots inside the name: %v", err)
	}
}

// A dot folder (.git, .vellum, .obsidian) is not part of the vault, so it
// cannot be deleted through it either, by name or through a symlink.
func TestDeleteDirHidden(t *testing.T) {
	v := newTestVault(t)
	mkdirs(t, v.Root(), ".git/objects", "projects/app/.obsidian/plugins", "projects/app/docs")
	dirs := []string{".git", ".git/objects", "projects/app/.obsidian", "projects/app/.obsidian/plugins"}
	if err := os.Symlink(filepath.Join(v.Root(), ".git"), filepath.Join(v.Root(), "visible")); err == nil {
		dirs = append(dirs, "visible/objects")
	}
	for _, dir := range dirs {
		if err := v.DeleteDir(dir); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("DeleteDir(%q) = %v, want ErrInvalidPath", dir, err)
		}
	}
	for _, dir := range []string{".git/objects", "projects/app/.obsidian/plugins"} {
		if _, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(dir))); err != nil {
			t.Errorf("%s is gone: %v", dir, err)
		}
	}
	// A visible folder still goes with everything in it.
	if err := v.DeleteDir("projects/app"); err != nil {
		t.Errorf("DeleteDir of a folder that holds a dot folder: %v", err)
	}
}
