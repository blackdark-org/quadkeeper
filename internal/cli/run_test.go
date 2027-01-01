package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/settings"
)

func TestSourceNamesTheCommitOfABrokenConfiguration(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte("not toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.AddGlob("."); err != nil {
		t.Fatal(err)
	}
	commit, err := tree.Commit("x", &git.CommitOptions{Author: &object.Signature{Name: "t"}})
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := source(settings.Settings{}, dir, &reconcile.Runner{})(t.Context())
	if err == nil || snapshot.Commit != commit.String() {
		t.Errorf("got commit %q, %v, want %s and an error", snapshot.Commit, err, commit)
	}
}

func TestSourceReportsAFailedFirstFetch(t *testing.T) {
	config := settings.Settings{Repository: "http://127.0.0.1:1/x", Branch: "main"}
	runner := &reconcile.Runner{Paths: host.Paths{State: t.TempDir()}}
	snapshot, err := source(config, "", runner)(t.Context())
	if err == nil || snapshot.FetchError == "" {
		t.Errorf("got fetch error %q, %v, want both", snapshot.FetchError, err)
	}
}
