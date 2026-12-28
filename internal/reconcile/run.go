// Package reconcile brings the components on a host in line with Git.
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

type Systemd interface {
	Reload(ctx context.Context) error
	// Start and Restart return before the units have started.
	Start(ctx context.Context, units ...string) error
	Restart(ctx context.Context, units ...string) error
	Stop(ctx context.Context, units ...string) error
	Enable(ctx context.Context, units ...string) error
	Disable(ctx context.Context, units ...string) error
	ResetFailed(ctx context.Context, units ...string) error
	Show(ctx context.Context, units ...string) (map[string]host.UnitStatus, error)
}

type Podman interface {
	Exists(ctx context.Context, reference string) (bool, error)
	Pull(ctx context.Context, image component.Image, reference string) error
	Digest(ctx context.Context, reference string) (string, error)
}

type Quadlet interface {
	Generate(ctx context.Context, dir, out string) (map[string]component.GeneratedUnit, error)
	Problems(ctx context.Context, dir string) (map[string]string, error)
	Verify(ctx context.Context, dir string, units []string) (map[string]string, error)
}

type Runner struct {
	Systemd Systemd
	Podman  Podman
	Quadlet Quadlet
	Paths   host.Paths
	User    string
	// StartTimeout is how long the services of a component may take to start.
	StartTimeout time.Duration
	Now          func() time.Time
	Sleep        func(time.Duration)
	Log          func(format string, args ...any)
}

type Options struct{ AllowEmpty bool }

var ErrWouldRemoveAll = errors.New("Git has no components for this instance, but some are installed; use --allow-empty to remove them all")

// run holds what one pass over all components works with.
type run struct {
	*Runner
	store  state.Store
	state  *state.State
	commit string
	wanted []component.Component
	units  map[string][]component.Unit
}

func (r *Runner) Run(ctx context.Context, snapshot gitrepo.Snapshot, options Options) error {
	unlock, err := host.Lock(r.Paths.Runtime)
	if err != nil {
		return err
	}
	defer unlock()

	store := state.Store{Dir: r.Paths.State}
	st, err := store.Load(r.User)
	if err != nil {
		return err
	}
	if len(snapshot.Components) == 0 && len(st.Components) > 0 && !options.AllowEmpty {
		return ErrWouldRemoveAll
	}

	p := &run{Runner: r, store: store, state: st, commit: snapshot.Commit, wanted: snapshot.Components}
	for _, c := range p.wanted {
		if st.Components[c.Name] == nil {
			st.Components[c.Name] = &state.Component{}
		}
		st.Components[c.Name].Want(c.Version(st.VersionKey))
	}
	if err := p.removeGone(ctx); err != nil {
		return err
	}
	if err := p.update(ctx); err != nil {
		return err
	}
	st.Commit = snapshot.Commit
	st.LastRun = r.Now()
	return store.Save(st)
}

func (p *run) update(ctx context.Context) error {
	pending := p.pending()
	if len(pending) == 0 {
		return nil
	}
	reasons, err := p.validate(ctx, pending)
	if err != nil {
		return err
	}
	for _, c := range pending {
		facts := p.state.Components[c.Name]
		reason, blocked := reasons[c.Name]
		if !blocked {
			reason, err = p.install(ctx, c)
			if err != nil {
				return fmt.Errorf("component %s: %w", c.Name, err)
			}
		}
		facts.Reason = reason
		if err := p.store.Save(p.state); err != nil {
			return err
		}
		if err := p.store.Clean(c.Name, facts); err != nil {
			return err
		}
		if reason == "" {
			p.Log("%s: installed", c.Name)
		} else {
			p.Log("%s: %s: %s", c.Name, facts.Status(), reason)
		}
	}
	return nil
}

func (p *run) pending() []component.Component {
	var pending []component.Component
	for _, c := range p.wanted {
		if p.state.Components[c.Name].Status() == state.Pending {
			pending = append(pending, c)
		}
	}
	return pending
}

func (p *run) removeGone(ctx context.Context) error {
	for _, name := range slices.Sorted(maps.Keys(p.state.Components)) {
		facts := p.state.Components[name]
		isWanted := slices.ContainsFunc(p.wanted, func(c component.Component) bool { return c.Name == name })
		if isWanted || facts.Suspended {
			continue
		}
		if err := p.remove(ctx, name, facts); err != nil {
			return fmt.Errorf("remove component %s: %w", name, err)
		}
		delete(p.state.Components, name)
		if err := p.store.Save(p.state); err != nil {
			return err
		}
		if err := p.store.Clean(name, nil); err != nil {
			return err
		}
		p.Log("%s: removed", name)
	}
	return nil
}

func (p *run) targetPath(name, file string) string {
	switch component.Classify(file) {
	case component.Plain, component.PlainDropIn:
		return filepath.Join(p.Paths.Units, file)
	default:
		return filepath.Join(p.Paths.Quadlet, name, file)
	}
}
