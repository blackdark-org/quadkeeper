package gitrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/plumbing/transport/ssh"
)

const (
	fetchTimeout = 2 * time.Minute
	// Every fetch adds a pack file. A new clone replaces the old one before they get so many that reading becomes slow.
	maxPacks = 50
)

// Remote is a branch of a repository on another machine.
type Remote struct {
	URL, Branch            string
	Username, PasswordFile string
	SSHKeyFile             string
	// Dir holds the local clones. Only one process may use it at a time.
	Dir string
}

// Read fetches the branch and reads its newest commit. When that is not possible it reads the last fetched commit
// and returns why in fetchError.
func (r Remote) Read(ctx context.Context, paths ...string) (tree Tree, fetchError, err error) {
	name := sha256.Sum256([]byte(r.URL))
	clone := filepath.Join(r.Dir, hex.EncodeToString(name[:8]))
	fetchError = r.update(ctx, clone)
	if ctx.Err() != nil {
		return Tree{}, nil, ctx.Err()
	}
	if tree, err = r.readClone(clone, paths); err == nil {
		return tree, fetchError, r.deleteOthers(clone)
	}
	if fetchError != nil {
		return Tree{}, nil, fmt.Errorf("fetch the repository: %w", fetchError)
	}
	// The clone is damaged, for example by a power cut.
	if err := r.replace(ctx, clone); err != nil {
		return Tree{}, nil, fmt.Errorf("clone the repository again: %w", err)
	}
	tree, err = r.readClone(clone, paths)
	return tree, nil, err
}

func (r Remote) readClone(clone string, paths []string) (Tree, error) {
	repo, err := git.PlainOpen(clone)
	if err != nil {
		return Tree{}, err
	}
	ref, err := repo.Reference(r.localRef(), true)
	if err != nil {
		return Tree{}, err
	}
	return read(repo, ref.Hash(), paths)
}

func (r Remote) localRef() plumbing.ReferenceName {
	return plumbing.NewRemoteReferenceName("origin", r.Branch)
}

func (r Remote) update(ctx context.Context, clone string) error {
	packs, err := filepath.Glob(filepath.Join(clone, "objects/pack/*.pack"))
	if err != nil {
		return err
	}
	repo, err := git.PlainOpen(clone)
	if err != nil || len(packs) >= maxPacks {
		return r.replace(ctx, clone)
	}
	return r.fetch(ctx, repo)
}

// replace makes a new clone. The old one stays until the new one is complete.
func (r Remote) replace(ctx context.Context, clone string) error {
	fresh := clone + ".new"
	if err := os.RemoveAll(fresh); err != nil {
		return err
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	repo, err := git.PlainInit(fresh, true)
	if err != nil {
		return err
	}
	if err := r.fetch(ctx, repo); err != nil {
		return err
	}
	if err := os.RemoveAll(clone); err != nil {
		return err
	}
	return os.Rename(fresh, clone)
}

func (r Remote) fetch(ctx context.Context, repo *git.Repository) error {
	auth, err := r.auth()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	remote := git.NewRemote(repo.Storer, &config.RemoteConfig{Name: "origin", URLs: []string{r.URL}})
	err = remote.FetchContext(ctx, &git.FetchOptions{
		RefSpecs: []config.RefSpec{config.RefSpec("+refs/heads/" + r.Branch + ":" + r.localRef().String())},
		Depth:    1,
		Auth:     auth,
		Tags:     git.NoTags,
		Force:    true,
	})
	if errors.Is(err, git.NoErrAlreadyUpToDate) {
		return nil
	}
	if errors.As(err, &git.NoMatchingRefSpecError{}) {
		return fmt.Errorf("the repository has no branch %s", r.Branch)
	}
	return err
}

func (r Remote) auth() (transport.AuthMethod, error) {
	switch {
	case r.PasswordFile != "":
		password, err := os.ReadFile(r.PasswordFile)
		if err != nil {
			return nil, err
		}
		username := r.Username
		if username == "" {
			username = "git"
		}
		return &http.BasicAuth{Username: username, Password: strings.TrimSpace(string(password))}, nil
	case r.SSHKeyFile != "":
		endpoint, err := transport.NewEndpoint(r.URL)
		if err != nil {
			return nil, errors.New("the address of the repository is not valid")
		}
		username := endpoint.User
		if username == "" {
			username = ssh.DefaultUsername
		}
		return ssh.NewPublicKeysFromFile(username, r.SSHKeyFile, "")
	default:
		return nil, nil
	}
}

// deleteOthers removes the clones of addresses that were used before.
func (r Remote) deleteOthers(clone string) error {
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if path := filepath.Join(r.Dir, e.Name()); path != clone {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
	}
	return nil
}
