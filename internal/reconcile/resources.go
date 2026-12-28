package reconcile

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// checkResources tells why a changed network or volume keeps c from being installed.
func (p *run) checkResources(ctx context.Context, c, installed component.Component) (string, error) {
	facts := p.state.Components[c.Name]
	neverWorked := facts.LastGood == nil && (facts.Installed == nil || !facts.Installed.Passed)
	for _, file := range c.ChangedResources(installed) {
		name := installed.ResourceName(file)
		exists, err := p.Podman.ResourceExists(ctx, component.IsNetwork(file), name)
		if err != nil {
			return "", err
		}
		switch {
		case !exists:
		case !component.IsNetwork(file):
			return file + " changed, and Podman would have to delete the volume with its data; do that yourself with: podman volume rm " + name, nil
		case !neverWorked && !facts.Recreate && !c.Settings.RecreateNetworks:
			return file + " changed, and recreating the network stops everything on it; start that with: quadkeeper recreate " + c.Name, nil
		default:
			if other, err := p.foreignNetworkUser(ctx, name); err != nil || other != "" {
				return file + " changed, but " + other + " uses the network and does not belong to quadkeeper", err
			}
		}
	}
	return "", nil
}

func (p *run) foreignNetworkUser(ctx context.Context, network string) (string, error) {
	users, err := p.Podman.NetworkUsers(ctx, network)
	if err != nil {
		return "", err
	}
	for _, user := range users {
		if !p.ownsUnit(user) {
			return user, nil
		}
	}
	return "", nil
}

func (p *run) ownsUnit(name string) bool {
	for _, facts := range p.state.Components {
		for _, installation := range facts.Owned() {
			if slices.ContainsFunc(installation.Units, func(u component.Unit) bool { return u.Name == name }) {
				return true
			}
		}
	}
	return false
}

// changedNetworks returns the networks of old that have to go before next can be started.
func changedNetworks(old, next component.Component) []string {
	return slices.DeleteFunc(next.ChangedResources(old), func(file string) bool { return !component.IsNetwork(file) })
}

// noteDisplaced remembers what runs in other components, because deleting a network may stop some of it.
func (p *run) noteDisplaced(ctx context.Context, name string) error {
	facts := p.state.Components[name]
	for other, f := range p.state.Components {
		if other == name || f.Installed == nil {
			continue
		}
		units := managed(f.Installed.Units)
		statuses, err := p.Systemd.Show(ctx, names(units)...)
		if err != nil {
			return err
		}
		for _, u := range units {
			if !statuses[u.Name].Down() && !slices.Contains(facts.Displaced, u.Name) {
				facts.Displaced = append(facts.Displaced, u.Name)
			}
		}
		if !f.Confirmed() {
			f.Installed.Boot = "" // its first check has to be repeated
		}
	}
	slices.Sort(facts.Displaced)
	return nil
}

// removeNetworks stops everything on the networks and deletes them. It returns why that failed.
func (p *run) removeNetworks(ctx context.Context, old component.Component, installed *state.Installation, files []string) (string, error) {
	for _, file := range files {
		for _, u := range installed.Units {
			if u.Source != file {
				continue
			}
			if err := p.Systemd.Stop(ctx, u.Name); err != nil {
				return "", err
			}
		}
		name := old.ResourceName(file)
		p.log(old.Name, "recreating a network", "network", name)
		// Containers that name the network as Podman does have no dependency on its unit.
		users, err := p.Podman.NetworkUsers(ctx, name)
		if err != nil {
			return "", err
		}
		if err := p.Systemd.Stop(ctx, slices.DeleteFunc(users, func(user string) bool { return !p.ownsUnit(user) })...); err != nil {
			return "", err
		}
		if err := p.Podman.DeleteNetwork(ctx, name); err != nil {
			return fmt.Sprintf("the network %s cannot be deleted: %v", name, err), nil
		}
	}
	return "", nil
}

// createNetworks starts the units of the deleted networks and waits for them. systemd does not know that containers
// which name a network as Podman does need its unit, so it would start both at the same time.
func (p *run) createNetworks(ctx context.Context, c change, settings component.Settings) (string, error) {
	units := slices.DeleteFunc(slices.Clone(c.next.Units), func(u component.Unit) bool { return !slices.Contains(c.networks, u.Source) })
	reason, err := p.start(ctx, launch{units: units, affected: c.affected, settings: settings})
	for _, u := range units {
		delete(c.affected, u.Name)
	}
	return reason, err
}

// keepImages protects the images a rollback needs from being pruned, and stops protecting those that are not needed any
// more. updating names a component that is about to change.
func (p *run) keepImages(ctx context.Context, updating string) error {
	needed := map[string]bool{}
	for name, facts := range p.state.Components {
		if facts.LastGood == nil || facts.Confirmed() && facts.Changing == nil && name != updating {
			continue
		}
		for _, image := range facts.LastGood.Images {
			needed[image] = true
		}
	}
	if len(needed) == 0 && !p.state.KeepsImages {
		return nil
	}
	if !p.state.KeepsImages {
		p.state.KeepsImages = true // saved first, so that nothing is left behind after a kill
		if err := p.save(); err != nil {
			return err
		}
	}
	kept, err := p.Podman.KeptImages(ctx)
	if err != nil {
		return err
	}
	var problems []string
	for image := range needed {
		if !kept[image] {
			if err := p.Podman.KeepImage(ctx, image); err != nil {
				problems = append(problems, err.Error())
			}
		}
	}
	if len(problems) > 0 {
		// The update can go on: a rollback would only have to download the image again.
		p.log(updating, "old images are not protected from pruning", "reason", strings.Join(problems, "; "))
	}
	for image := range kept {
		if !needed[image] {
			if err := p.Podman.ReleaseImage(ctx, image); err != nil {
				return err
			}
		}
	}
	if len(needed) == 0 {
		p.state.KeepsImages = false
	}
	return nil
}
