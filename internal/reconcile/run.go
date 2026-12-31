package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

type Systemd interface {
	Reload(ctx context.Context) error
	// Start, Restart and QueueStop return before systemd is done.
	Start(ctx context.Context, units ...string) error
	Restart(ctx context.Context, units ...string) error
	QueueStop(ctx context.Context, units ...string) error
	Stop(ctx context.Context, units ...string) error
	Enable(ctx context.Context, units ...string) error
	Disable(ctx context.Context, units ...string) error
	ResetFailed(ctx context.Context, units ...string) error
	Show(ctx context.Context, units ...string) (map[string]host.UnitStatus, error)
}

type Podman interface {
	Exists(ctx context.Context, reference string) (bool, error)
	Pull(ctx context.Context, image component.Image, reference string) error
	Inspect(ctx context.Context, reference string) (host.Image, error)
	Health(ctx context.Context) (map[string]host.Health, error)
	Secrets(ctx context.Context) (map[string]host.Secret, error)
	SaveSecret(ctx context.Context, name string, secret host.Secret, value []byte) error
	DeleteSecret(ctx context.Context, name string) error
	ResourceExists(ctx context.Context, isNetwork bool, name string) (bool, error)
	NetworkUsers(ctx context.Context, name string) ([]string, error)
	DeleteNetwork(ctx context.Context, name string) error
	KeepImage(ctx context.Context, image string) error
	ReleaseImage(ctx context.Context, image string) error
	KeptImages(ctx context.Context) (map[string]bool, error)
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
	Now     func() time.Time
	Sleep   func(time.Duration)
	Log     *slog.Logger
	Notify  func(ctx context.Context, changes []state.Change) error
	Step    func(name string)
}

type Snapshot struct {
	Commit     string
	Components []component.Component
	FetchError string
}

type Source func(ctx context.Context) (Snapshot, error)

type Options struct{ AllowEmpty bool }

var ErrWouldRemoveAll = errors.New("Git has no components for this instance, but some are installed; use --allow-empty to remove them all")

type run struct {
	*Runner
	store      state.Store
	state      *state.State
	commit     string
	fetchError string
	wanted     []component.Component
	boot       string
	errs       map[string]error
	units      map[string][]component.Unit
	secrets    map[string]host.Secret
}

func (r *Runner) Run(ctx context.Context, source Source, options Options) error {
	unlock, err := host.WaitForLock(ctx, r.Paths.Runtime)
	if err != nil {
		return err
	}
	defer unlock()

	begin := r.Now()
	p := &run{Runner: r, store: state.Store{Dir: r.Paths.State}, errs: map[string]error{}}
	if err := os.RemoveAll(p.staging()); err != nil { // a killed run can leave secret values there
		return err
	}
	if p.state, err = p.store.Load(r.User); err != nil {
		return err
	}
	if err := p.pass(ctx, source, options); err != nil {
		if ctx.Err() != nil {
			return err
		}
		p.errs[""] = err
		// What this run still has in memory may not describe the host.
		if p.state, err = p.store.Load(r.User); err != nil {
			return err
		}
	}
	return p.finish(ctx, begin)
}

func (p *run) pass(ctx context.Context, source Source, options Options) (err error) {
	snapshot, err := source(ctx)
	p.commit, p.fetchError = snapshot.Commit, snapshot.FetchError
	if err != nil {
		return err
	}
	if snapshot.FetchError != "" {
		p.Log.Warn("fetching failed, using the last fetched commit", "commit", snapshot.Commit, "reason", snapshot.FetchError)
	}
	if len(snapshot.Components) == 0 && len(p.state.Components) > 0 && !options.AllowEmpty {
		return ErrWouldRemoveAll
	}
	if p.boot, err = host.Boot(p.Paths.Runtime); err != nil {
		return err
	}
	if err := state.PrivateDir(p.Paths.Quadlet); err != nil {
		return err
	}
	p.wanted = snapshot.Components
	for _, c := range p.wanted {
		p.want(c)
	}
	// The order matters, see "A run" in docs/design.md.
	for _, step := range []func(context.Context) error{p.finishInterrupted, p.removeGone, p.confirm, p.update, p.repair} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	if err := p.keepImages(ctx, ""); err != nil {
		return err
	}
	for name, facts := range p.state.Components {
		if err := p.store.Clean(name, facts); err != nil {
			return err
		}
	}
	return p.reportComponents(ctx)
}

func (p *run) finish(ctx context.Context, begin time.Time) error {
	var errs []error
	p.state.Errors = nil
	for _, name := range slices.Sorted(maps.Keys(p.errs)) {
		errs = append(errs, p.errs[name])
		p.state.Errors = append(p.state.Errors, p.errs[name].Error())
	}
	if p.commit != "" {
		p.state.Commit = p.commit
	}
	p.state.FetchError = p.fetchError
	p.state.LastRun = p.Now()
	p.state.Duration = p.state.LastRun.Sub(begin)
	p.reportRuns()
	if err := p.save(); err != nil {
		return err
	}
	return errors.Join(append(errs, p.notify(ctx))...)
}

func (p *run) active() []string {
	ordered := component.Order(slices.Collect(maps.Keys(p.state.Components)), func(name string) []string {
		if facts := p.state.Components[name]; facts != nil {
			return facts.Settings.DependsOn
		}
		return nil
	})
	return slices.DeleteFunc(ordered, func(name string) bool {
		return p.state.Components[name].Suspended || p.errs[name] != nil
	})
}

func (p *run) each(ctx context.Context, do func(name string, facts *state.Component) error) error {
	for _, name := range p.active() {
		if err := do(name, p.state.Components[name]); err != nil {
			if ctx.Err() != nil {
				return err
			}
			p.errs[name] = fmt.Errorf("component %s: %w", name, err)
		}
	}
	return nil
}

func (p *run) step(name string) {
	if p.Step != nil {
		p.Step(name)
	}
}

func (p *run) save() error {
	p.step("save state")
	return p.store.Save(p.state)
}

func (p *run) want(c component.Component) {
	facts := p.state.Components[c.Name]
	if facts == nil {
		facts = &state.Component{Settings: component.DefaultSettings}
		p.state.Components[c.Name] = facts
	}
	if c.Problem == "" {
		facts.Settings = c.Settings
	}
	facts.Want(c.Version(p.state.VersionKey))
}

func (p *run) find(name string) (component.Component, bool) {
	i := slices.IndexFunc(p.wanted, func(c component.Component) bool { return c.Name == name })
	if i < 0 {
		return component.Component{}, false
	}
	return p.wanted[i], true
}

func (p *run) isWanted(name string) bool {
	_, ok := p.find(name)
	return ok
}

func (p *run) update(ctx context.Context) error {
	pending := slices.DeleteFunc(slices.Clone(p.wanted), func(c component.Component) bool {
		return p.errs[c.Name] != nil || p.state.Components[c.Name].Status() != state.Pending
	})
	if len(pending) == 0 {
		return nil
	}
	reasons, err := p.validate(ctx, pending)
	if err != nil {
		return err
	}
	return p.each(ctx, func(name string, facts *state.Component) error {
		c, _ := p.find(name)
		if !slices.ContainsFunc(pending, func(c component.Component) bool { return c.Name == name }) {
			return nil
		}
		reason, isRejected := reasons[name]
		if !isRejected {
			var err error
			if reason, err = p.waitsFor(ctx, facts); err != nil {
				return err
			}
		}
		if reason != "" {
			facts.Reason = reason
		} else if err := p.install(ctx, c, p.units[name]); err != nil {
			return err
		}
		return p.save()
	})
}

func (p *run) removeGone(ctx context.Context) error {
	return p.each(ctx, func(name string, facts *state.Component) error {
		if p.isWanted(name) {
			return nil
		}
		facts.Removing = true
		if err := p.save(); err != nil {
			return err
		}
		return p.removeComponent(ctx, name)
	})
}

func (p *run) removeComponent(ctx context.Context, name string) error {
	if err := p.remove(ctx, name, p.state.Components[name]); err != nil {
		return fmt.Errorf("remove: %w", err)
	}
	p.reportRemoval(name)
	delete(p.state.Components, name)
	if err := p.save(); err != nil {
		return err
	}
	p.step("delete saved versions")
	if err := p.store.Clean(name, nil); err != nil {
		return err
	}
	p.log(name, "removed")
	return nil
}

func (p *run) staging() string { return filepath.Join(p.Paths.Runtime, "staging") }

func (p *run) targetDir(name, file string) string {
	switch component.Classify(file) {
	case component.Plain, component.PlainDropIn:
		return p.Paths.Units
	default:
		return filepath.Join(p.Paths.Quadlet, name)
	}
}

func (p *run) directoryNames(name string) []string {
	dir := filepath.Join(p.Paths.Quadlet, name)
	names := []string{dir}
	if relative, ok := strings.CutPrefix(dir, p.Paths.Home+"/"); ok {
		names = append(names, "%h/"+relative)
	}
	return names
}
