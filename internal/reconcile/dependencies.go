package reconcile

import (
	"context"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// waitsFor returns why a component cannot be updated yet. Only what runs counts, not the state of the dependency:
// one that was rolled back is running.
func (p *run) waitsFor(ctx context.Context, facts *state.Component) (string, error) {
	for _, name := range facts.Settings.DependsOn {
		dependency := p.state.Components[name]
		if dependency == nil || dependency.Installed == nil {
			return "it depends on " + name + ", which is not installed", nil
		}
		units := managed(dependency.Installed.Units)
		statuses, health, err := p.observe(ctx, units)
		if err != nil {
			return "", err
		}
		for _, u := range units {
			if statuses[u.Name].Active != "active" {
				return "it depends on " + name + ", and " + u.Name + " is not running", nil
			}
			if health[u.Name] == host.Unhealthy {
				return "it depends on " + name + ", and " + u.Name + " is unhealthy", nil
			}
		}
	}
	return "", nil
}
