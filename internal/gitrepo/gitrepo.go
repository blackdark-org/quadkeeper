// Package gitrepo reads components from a Git repository.
package gitrepo

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

type Snapshot struct {
	Commit     string
	Components []component.Component
}

// ReadLocal reads the checked out commit. Changes that are not committed do not count.
func ReadLocal(path string) (Snapshot, error) {
	repo, err := git.PlainOpenWithOptions(path, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("open repository %s: %w", path, err)
	}
	head, err := repo.Head()
	if err != nil {
		return Snapshot{}, fmt.Errorf("repository %s has no commit: %w", path, err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return Snapshot{}, err
	}
	snapshot := Snapshot{Commit: commit.Hash.String()}
	root, err := commit.Tree()
	if err != nil {
		return Snapshot{}, err
	}
	components, err := root.Tree("components")
	if errors.Is(err, object.ErrDirectoryNotFound) {
		return snapshot, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	for _, entry := range components.Entries {
		if entry.Mode != filemode.Dir {
			continue
		}
		tree, err := components.Tree(entry.Name)
		if err != nil {
			return Snapshot{}, err
		}
		c, err := readComponent(entry.Name, tree)
		if err != nil {
			return Snapshot{}, fmt.Errorf("component %s: %w", entry.Name, err)
		}
		snapshot.Components = append(snapshot.Components, c)
	}
	return snapshot, nil
}

func readComponent(name string, tree *object.Tree) (component.Component, error) {
	var files []component.File
	problem := ""
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		path, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return component.New(name, files, problem), nil
		}
		if err != nil {
			return component.Component{}, err
		}
		switch entry.Mode {
		case filemode.Dir:
			continue
		case filemode.Regular, filemode.Executable, filemode.Deprecated:
		default:
			problem = path + ": symbolic links and submodules are not supported"
			continue
		}
		file, err := tree.TreeEntryFile(&entry)
		if err != nil {
			return component.Component{}, err
		}
		data, err := file.Contents()
		if err != nil {
			return component.Component{}, err
		}
		files = append(files, component.File{Path: strings.TrimPrefix(path, "/"), Exec: entry.Mode == filemode.Executable, Data: []byte(data)})
	}
}
