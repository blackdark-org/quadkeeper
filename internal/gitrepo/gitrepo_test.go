package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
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
		write(t, filepath.Join(dir, "components/note.txt"), "", 0o644)
		write(t, filepath.Join(dir, "components/web/component.toml"), "", 0o644)
		write(t, filepath.Join(dir, "components/web/web.container"), "unit", 0o644)
		write(t, filepath.Join(dir, "components/web/bin/run.sh"), "script", 0o755)
	})
	write(t, filepath.Join(dir, "components/web/web.container"), "not committed", 0o644)

	got, err := ReadLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Commit) != 40 || len(got.Components) != 1 || got.Components[0].Name != "web" || got.Components[0].Problem != "" {
		t.Fatalf("got %+v", got)
	}
	files := got.Components[0].Files
	if len(files) != 2 || files[0].Path != "bin/run.sh" || !files[0].Exec || files[1].Path != "web.container" || files[1].Exec || string(files[1].Data) != "unit" {
		t.Errorf("got files %+v", files)
	}
}

func TestSymbolicLinkMakesOnlyItsComponentInvalid(t *testing.T) {
	dir := commit(t, func(dir string) {
		write(t, filepath.Join(dir, "components/ok/a.container"), "", 0o644)
		write(t, filepath.Join(dir, "components/web/web.container"), "", 0o644)
		if err := os.Symlink("/etc/passwd", filepath.Join(dir, "components/web/link")); err != nil {
			t.Fatal(err)
		}
	})
	got, err := ReadLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Components[0].Problem != "" || !strings.Contains(got.Components[1].Problem, "link: symbolic links") {
		t.Errorf("got %+v", got.Components)
	}
}

func TestRepositoryWithoutComponents(t *testing.T) {
	dir := commit(t, func(dir string) { write(t, filepath.Join(dir, "README.md"), "", 0o644) })
	if got, err := ReadLocal(dir); err != nil || len(got.Components) != 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := ReadLocal(t.TempDir()); err == nil {
		t.Error("a folder without a repository was accepted")
	}
}
