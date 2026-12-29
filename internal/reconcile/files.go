package reconcile

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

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
		i := slices.IndexFunc(next.Units, func(n component.Unit) bool { return n.Name == u.Name })
		if i < 0 {
			gone = append(gone, u.Name)
		}
		if u.Enable && (changed[u.Name] || i < 0 || !next.Units[i].Enable) {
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
	dir := p.targetDir(name, file)
	if err := state.DeleteFile(dir, file); err != nil {
		return err
	}
	if dir != p.Paths.Units {
		_ = syscall.Rmdir(dir) // fails while it holds other files, or when someone replaced it
	}
	return nil
}

func (p *run) writeFiles(ctx context.Context, c component.Component) error {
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
		dir := filepath.Join(p.Paths.Quadlet, c.Name)
		if err := errors.Join(state.PrivateDir(p.Paths.Quadlet), state.PrivateDir(dir)); err != nil {
			return err
		}
		if err := state.InstallFiles(dir, inComponent); err != nil {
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
		if foreign, err := p.inTheWay(c.Name, facts, f.Path); err != nil || foreign != "" {
			return foreign, err
		}
	}
	return "", nil
}

// inTheWay finds what keeps a file from being installed: a file in its place or in place of one of its directories, or a
// directory in its place. What the component owns is not in the way, because it goes before the file is written.
func (p *run) inTheWay(name string, facts *state.Component, file string) (string, error) {
	root := p.targetDir(name, file)
	isOwned := func(target string) bool {
		relative, err := filepath.Rel(root, target)
		return err == nil && p.targetDir(name, relative) == root && p.owned(facts, relative)
	}
	target := filepath.Join(root, file)
	info, err := os.Lstat(target)
	for errors.Is(err, syscall.ENOTDIR) {
		target = filepath.Dir(target)
		info, err = os.Lstat(target)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	case !info.IsDir():
		if isOwned(target) {
			return "", nil
		}
		return target, nil
	}
	foreign := ""
	err = filepath.WalkDir(target, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		isForeign := !entry.IsDir() && !isOwned(path)
		if entry.IsDir() {
			// Nothing would delete a directory that is empty already.
			content, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			isForeign = len(content) == 0
		}
		if isForeign {
			foreign = path
			return filepath.SkipAll
		}
		return nil
	})
	return foreign, err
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
