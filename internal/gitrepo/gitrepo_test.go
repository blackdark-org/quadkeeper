package gitrepo

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func commit(t *testing.T, change func(dir string)) string {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	change(dir)
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.AddGlob("."); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Commit("x", &git.CommitOptions{Author: &object.Signature{Name: "t"}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestReadLocal(t *testing.T) {
	dir := commit(t, func(dir string) {
		write(t, filepath.Join(dir, "README.md"), "", 0o644)
		write(t, filepath.Join(dir, "hosts.toml"), "hosts", 0o644)
		write(t, filepath.Join(dir, "components/web/web.container"), "unit", 0o644)
		write(t, filepath.Join(dir, "components/web/bin/run.sh"), "script", 0o755)
		if err := os.Symlink("/etc/passwd", filepath.Join(dir, "components/web/link")); err != nil {
			t.Fatal(err)
		}
	})
	write(t, filepath.Join(dir, "components/web/web.container"), "not committed", 0o644)

	got, err := ReadLocal(dir, "hosts.toml", "values", "components")
	if err != nil {
		t.Fatal(err)
	}
	want := []File{
		{Path: "hosts.toml", Data: []byte("hosts")},
		{Path: "components/web/bin/run.sh", Exec: true, Data: []byte("script")},
		{Path: "components/web/link", Irregular: true},
		{Path: "components/web/web.container", Data: []byte("unit")},
	}
	if len(got.Commit) != 40 || len(got.Files) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if g := got.Files[i]; g.Path != w.Path || g.Exec != w.Exec || g.Irregular != w.Irregular || string(g.Data) != string(w.Data) {
			t.Errorf("got %+v, want %+v", g, w)
		}
	}
	if _, err := ReadLocal(t.TempDir()); err == nil {
		t.Error("a folder without a repository was accepted")
	}
}
