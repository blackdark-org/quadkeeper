package reconcile

import (
	"context"
	"maps"
	"slices"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// repair undoes manual changes: it restores files of the installed versions and starts services that do not run.
func (p *run) repair(ctx context.Context) error {
	var units []component.Unit
	for _, name := range p.active() {
		if facts := p.state.Components[name]; facts.Installed != nil {
			units = append(units, facts.Installed.Units...)
		}
	}
	statuses, err := p.Systemd.Show(ctx, names(units)...)
	if err != nil {
		return err
	}
	return p.each(ctx, func(name string, facts *state.Component) error {
		// What did not pass its check is not a state worth restoring.
		if facts.Installed == nil || !facts.Installed.Passed {
			return nil
		}
		var down []string
		for _, u := range facts.Installed.Units {
			if u.Run && statuses[u.Name].Down() && !volumeFinished(u, statuses[u.Name]) {
				down = append(down, u.Name)
			}
		}
		if err := p.repairComponent(ctx, name, down); err != nil {
			return err
		}
		return p.enable(ctx, name, facts.Installed.Units, statuses) // after the files, which say for which target
	})
}

func (p *run) enable(ctx context.Context, name string, units []component.Unit, statuses map[string]host.UnitStatus) error {
	var disabled []string
	for _, u := range units {
		if u.Enable && statuses[u.Name].Disabled {
			disabled = append(disabled, u.Name)
		}
	}
	if len(disabled) == 0 {
		return nil
	}
	p.log(name, "enabling disabled units", "units", disabled)
	return p.Systemd.Enable(ctx, disabled...)
}

func (p *run) repairComponent(ctx context.Context, name string, down []string) error {
	facts := p.state.Components[name]
	saved, err := p.store.LoadVersion(name, facts.Installed)
	if err != nil {
		return err
	}
	onHost, err := p.unchangedFiles(ctx, saved)
	if err != nil {
		return err
	}
	changed := len(onHost.Files) < len(saved.Files)
	if !changed && len(down) == 0 && len(facts.Restarting) == 0 {
		return nil
	}

	affected := map[string]bool{}
	if changed {
		affected = saved.Affected(onHost, facts.Installed.Units, facts.Settings.RestartOn, p.directoryNames(name))
	}
	for _, unit := range facts.Restarting {
		affected[unit] = true
	}
	facts.Restarting = slices.Sorted(maps.Keys(affected))
	if !facts.Confirmed() {
		facts.Installed.Boot = "" // a kill from here on must not leave the old check in place
	}
	if err := p.save(); err != nil {
		return err
	}
	if changed {
		if err := p.restoreFiles(ctx, saved); err != nil {
			return err
		}
	}
	if len(down) > 0 {
		p.log(name, "starting stopped services", "services", down)
	}
	concerned := maps.Clone(affected)
	for _, unit := range down {
		concerned[unit] = true
	}
	component.WithSockets(facts.Installed.Units, concerned)
	touched := slices.DeleteFunc(slices.Clone(facts.Installed.Units), func(u component.Unit) bool { return !concerned[u.Name] })
	reason, err := p.start(ctx, launch{units: touched, affected: affected, settings: facts.Settings})
	if err != nil {
		return err
	}
	facts.Restarting = nil
	switch {
	case facts.Confirmed():
		if reason != "" {
			p.log(name, "a service does not work", "reason", reason)
		}
		return p.save()
	case reason != "":
		return p.fail(ctx, name, reason)
	default:
		return p.passed(ctx, facts)
	}
}

func (p *run) restoreFiles(ctx context.Context, saved component.Component) error {
	p.log(saved.Name, "restoring changed files")
	p.step("restore files")
	if err := p.writeFiles(ctx, saved); err != nil {
		return err
	}
	return p.Systemd.Reload(ctx)
}

// unchangedFiles returns the files of saved that are on the host as they were installed.
func (p *run) unchangedFiles(ctx context.Context, saved component.Component) (component.Component, error) {
	onHost := component.Component{Name: saved.Name}
	for _, f := range saved.Files {
		var isCurrent bool
		var err error
		if component.Classify(f.Path) == component.PodmanSecret {
			isCurrent, err = p.secretIsCurrent(ctx, saved.Name, f)
		} else {
			isCurrent, err = state.IsInstalled(p.targetDir(saved.Name, f.Path), f)
		}
		if err != nil {
			return onHost, err
		}
		if isCurrent {
			onHost.Files = append(onHost.Files, f)
		}
	}
	return onHost, nil
}
