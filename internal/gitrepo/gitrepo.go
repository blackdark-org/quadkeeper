// Package gitrepo reads files from a Git repository.
package gitrepo

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type File struct {
	Path string
	Exec bool
	Data []byte
	// Irregular is set for symbolic links and submodules. They have no data.
	Irregular bool
}

// Tree is the content of one commit.
type Tree struct {
	Commit string
	Files  []File
}

// ReadLocal reads the checked out commit. Changes that are not committed do not count.
// Files are read only if they are, or are below, one of paths.
func ReadLocal(dir string, paths ...string) (Tree, error) {
	repo, err := git.PlainOpenWithOptions(dir, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
	if err != nil {
		return Tree{}, fmt.Errorf("open repository %s: %w", dir, err)
	}
	head, err := repo.Head()
	if err != nil {
		return Tree{}, fmt.Errorf("repository %s has no commit: %w", dir, err)
	}
	return read(repo, head.Hash(), paths)
}

func read(repo *git.Repository, hash plumbing.Hash, paths []string) (Tree, error) {
	commit, err := repo.CommitObject(hash)
	if err != nil {
		return Tree{}, err
	}
	root, err := commit.Tree()
	if err != nil {
		return Tree{}, err
	}
	tree := Tree{Commit: hash.String()}
	for _, path := range paths {
		entry, err := root.FindEntry(path)
		if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) {
			continue
		}
		if err != nil {
			return Tree{}, err
		}
		if entry.Mode != filemode.Dir {
			file, err := readFile(root, path, *entry)
			if err != nil {
				return Tree{}, err
			}
			tree.Files = append(tree.Files, file)
			continue
		}
		dir, err := root.Tree(path)
		if err != nil {
			return Tree{}, err
		}
		files, err := readDir(dir, path+"/")
		if err != nil {
			return Tree{}, err
		}
		tree.Files = append(tree.Files, files...)
	}
	return tree, nil
}

func readDir(dir *object.Tree, prefix string) ([]File, error) {
	var files []File
	walker := object.NewTreeWalker(dir, true, nil)
	defer walker.Close()
	for {
		path, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if entry.Mode == filemode.Dir {
			continue
		}
		file, err := readFile(dir, strings.TrimPrefix(path, "/"), entry)
		if err != nil {
			return nil, err
		}
		file.Path = prefix + file.Path
		files = append(files, file)
	}
}

func readFile(tree *object.Tree, path string, entry object.TreeEntry) (File, error) {
	switch entry.Mode {
	case filemode.Regular, filemode.Executable, filemode.Deprecated:
	default:
		return File{Path: path, Irregular: true}, nil
	}
	blob, err := tree.TreeEntryFile(&entry)
	if err != nil {
		return File{}, err
	}
	data, err := blob.Contents()
	return File{Path: path, Exec: entry.Mode == filemode.Executable, Data: []byte(data)}, err
}
