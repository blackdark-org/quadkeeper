package state

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

const schema = 1

type State struct {
	Schema int    `json:"schema"`
	User   string `json:"user"`
	// VersionKey keys the version hashes, see component.Version.
	VersionKey []byte `json:"version_key"`
	Commit     string `json:"commit,omitempty"`
	// FetchError is why Commit may not be the newest one.
	FetchError string    `json:"fetch_error,omitempty"`
	LastRun    time.Time `json:"last_run,omitzero"`
	// Duration is how long the last run took, and Errors are problems it had besides the states of components.
	Duration time.Duration `json:"duration,omitempty"`
	Errors   []string      `json:"errors,omitempty"`
	// FetchFailsSince is zero while fetching works.
	FetchFailsSince time.Time `json:"fetch_fails_since,omitzero"`
	// RunsFail is set once it was reported that something is wrong with the runs themselves.
	RunsFail bool `json:"runs_fail,omitempty"`
	// Unsent are changes that still have to be sent as notifications, and Refusals counts how often that was refused.
	Unsent   []Change `json:"unsent,omitempty"`
	Refusals int      `json:"refusals,omitempty"`
	// KeepsImages is set while there may be containers that keep images from being pruned.
	KeepsImages bool                  `json:"keeps_images,omitempty"`
	Components  map[string]*Component `json:"components"`
}

// Store keeps the state file and a full copy of every version that is still needed.
type Store struct{ Dir string }

func (s Store) file() string { return filepath.Join(s.Dir, "state.json") }

// Load never falls back to an empty state for a file it cannot read: that would lose every last good version.
func (s Store) Load(user string) (*State, error) {
	data, err := os.ReadFile(s.file())
	if errors.Is(err, fs.ErrNotExist) {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		return &State{Schema: schema, User: user, VersionKey: key, Components: map[string]*Component{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("state file %s is damaged: %w", s.file(), err)
	}
	if st.Schema != schema {
		return nil, fmt.Errorf("state file %s has format %d, this version of quadkeeper needs %d", s.file(), st.Schema, schema)
	}
	if st.User != user {
		return nil, fmt.Errorf("state file %s belongs to user %s, not %s", s.file(), st.User, user)
	}
	if len(st.VersionKey) == 0 || st.Components == nil {
		return nil, fmt.Errorf("state file %s is damaged: fields are missing", s.file())
	}
	return &st, nil
}

func (s Store) Save(st *State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return WriteFile(s.file(), data, 0o600)
}

func (s Store) versionDir(name, version string) string {
	return filepath.Join(s.Dir, "versions", name, version)
}

// SaveVersion keeps a copy of c. A directory with the name of a version is always complete, even after a kill.
func (s Store) SaveVersion(version string, c component.Component) error {
	dir := s.versionDir(c.Name, version)
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	tmp := s.versionDir(c.Name, "incomplete")
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := writeFiles(tmp, c.Files); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}

func (s Store) LoadVersion(name string, i *Installation) (component.Component, error) {
	c := component.Component{Name: name}
	if i == nil {
		return c, nil
	}
	dir := s.versionDir(name, i.Version)
	for _, p := range i.Files {
		data, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			return c, fmt.Errorf("saved version of %s: %w", name, err)
		}
		info, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			return c, err
		}
		c.Files = append(c.Files, component.File{Path: p, Exec: info.Mode()&0o100 != 0, Data: data})
	}
	return c, nil
}

// Clean deletes saved versions that c no longer needs. A nil c needs none.
func (s Store) Clean(name string, c *Component) error {
	dir := filepath.Join(s.Dir, "versions", name)
	if c == nil {
		return os.RemoveAll(dir)
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.ContainsFunc(c.Owned(), func(i *Installation) bool { return i.Version == e.Name() }) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
