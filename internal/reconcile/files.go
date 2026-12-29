package reconcile

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func (p *run) remove(ctx context.Context, name string, facts *state.Component) error {
	for _, installation := range []*state.Installation{facts.Changing, facts.Installed} {
		if installation == nil {
			continue
		}
		if err := p.retire(ctx, name, installation, state.Installation{}, nil); err != nil {
			return err
		}
	}
	return p.Systemd.Reload(ctx)
}

// retire stops the units and deletes the files of old that next does not have.
// Changed units are disabled as well, so that no link of their old [Install] section stays.
func (p *run) retire(ctx context.Context, name string, old *state.Installation, next state.Installation, changed map[string]bool) error {
	var gone, disable []string
	for _, u := range socketsFirst(old.Units) {
		if !slices.ContainsFunc(next.Units, func(n component.Unit) bool { return n.Name == u.Name }) {
			gone = append(gone, u.Name)
		}
		if u.Enable && (changed[u.Name] || !slices.Contains(next.Units, u)) {
			disable = append(disable, u.Name)
		}
	}
	loaded, err := p.loaded(ctx, append(slices.Clone(gone), disable...))
	if err != nil {
		return err
	}
	isLoaded := func(u string) bool { return loaded[u] }
	if err := p.Systemd.Stop(ctx, filter(gone, isLoaded)...); err != nil {
		return err
	}
	if err := p.Systemd.Disable(ctx, filter(disable, isLoaded)...); err != nil {
		return err
	}
	if err := p.resetFailed(ctx, gone); err != nil {
		return err
	}
	p.step("delete files")
	for _, file := range old.Files {
		if !slices.Contains(next.Files, file) {
			if err := p.deleteFile(ctx, name, file); err != nil {
				return err
			}
		}
	}
	return nil
}

// resetFailed clears the failed state, which outlives the unit file, and the count of recent starts, which makes
// systemd refuse a unit that was started too often. It has no effect on units that run.
func (p *run) resetFailed(ctx context.Context, units []string) error {
	statuses, err := p.Systemd.Show(ctx, units...)
	if err != nil {
		return err
	}
	return p.Systemd.ResetFailed(ctx, filter(units, func(u string) bool { return statuses[u].Active != "inactive" })...)
}

// loaded tells which units systemd knows. An interrupted run can leave units that are recorded but not on the host.
func (p *run) loaded(ctx context.Context, units []string) (map[string]bool, error) {
	statuses, err := p.Systemd.Show(ctx, units...)
	if err != nil {
		return nil, err
	}
	loaded := map[string]bool{}
	for unit, status := range statuses {
		loaded[unit] = status.Load != "not-found" || status.Active != "inactive"
	}
	return loaded, nil
}

func (p *run) deleteFile(ctx context.Context, name, file string) error {
	if component.Classify(file) == component.PodmanSecret {
		return p.deleteSecret(ctx, name, file)
	}
	target := p.targetPath(name, file)
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	root := p.Paths.Quadlet
	if kind := component.Classify(file); kind == component.Plain || kind == component.PlainDropIn {
		root = p.Paths.Units
	}
	for dir := filepath.Dir(target); dir != root; dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break // it still holds other files
		}
	}
	return nil
}

func (p *run) writeFiles(ctx context.Context, c component.Component) error {
	if err := os.MkdirAll(p.Paths.Quadlet, 0o700); err != nil {
		return err
	}
	var inComponent, inUnits []component.File
	for _, f := range c.Files {
		switch component.Classify(f.Path) {
		case component.PodmanSecret:
			if err := p.writeSecret(ctx, c.Name, f); err != nil {
				return err
			}
		case component.Plain, component.PlainDropIn:
			inUnits = append(inUnits, f)
		default:
			inComponent = append(inComponent, f)
		}
	}
	if len(inComponent) > 0 {
		if err := state.InstallFiles(filepath.Join(p.Paths.Quadlet, c.Name), inComponent); err != nil {
			return err
		}
	}
	if len(inUnits) == 0 {
		return nil
	}
	if err := os.MkdirAll(p.Paths.Units, 0o755); err != nil {
		return err
	}
	return state.InstallFiles(p.Paths.Units, inUnits)
}

// owned tells whether a file on the host was put there for this component.
func (p *run) owned(facts *state.Component, file string) bool {
	return slices.ContainsFunc(facts.Owned(), func(i *state.Installation) bool { return slices.Contains(i.Files, file) })
}

func (p *run) foreignFile(ctx context.Context, c component.Component) (string, error) {
	facts := p.state.Components[c.Name]
	for _, f := range c.Files {
		if component.Classify(f.Path) == component.PodmanSecret {
			isForeign, err := p.isForeignSecret(ctx, c.Name, f.Path)
			if err != nil || isForeign {
				return "Podman secret " + filepath.Base(f.Path), err
			}
			continue
		}
		target := p.targetPath(c.Name, f.Path)
		_, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) || err == nil && p.owned(facts, f.Path) {
			continue
		}
		if err != nil {
			return "", err
		}
		return target, nil
	}
	return "", nil
}

// foreignUnit finds a unit that already exists and did not come from quadkeeper, for example a Quadlet file elsewhere.
func (p *run) foreignUnit(ctx context.Context, c component.Component, units []component.Unit) (string, error) {
	facts := p.state.Components[c.Name]
	var fresh []string
	for _, u := range units {
		if !slices.ContainsFunc(facts.Owned(), func(i *state.Installation) bool {
			return slices.ContainsFunc(i.Units, func(o component.Unit) bool { return o.Name == u.Name })
		}) {
			fresh = append(fresh, u.Name)
		}
	}
	statuses, err := p.Systemd.Show(ctx, fresh...)
	if err != nil {
		return "", err
	}
	for _, name := range fresh {
		if s := statuses[name]; s.File != "" || s.Load == "masked" {
			return describeForeign(name, s), nil
		}
	}
	return "", nil
}

func describeForeign(name string, s host.UnitStatus) string {
	if s.Load == "masked" {
		return name + " is masked"
	}
	return name + " already exists: " + s.File
}

func filter(items []string, keep func(string) bool) []string {
	var kept []string
	for _, item := range items {
		if keep(item) {
			kept = append(kept, item)
		}
	}
	return kept
}
