package reconcile

import (
	"context"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// finishInterrupted repeats what a killed run was doing.
func (p *run) finishInterrupted(ctx context.Context) error {
	return p.each(ctx, func(name string, facts *state.Component) error {
		switch {
		case facts.Removing:
			p.log(name, "continuing an interrupted removal")
			if err := p.removeComponent(ctx, name); err != nil {
				return err
			}
			if c, ok := p.find(name); ok {
				p.want(c)
			}
		case facts.Changing != nil && p.isWanted(name):
			p.log(name, "continuing an interrupted change")
			if err := p.apply(ctx, name, facts.Changing); err != nil {
				return err
			}
		}
		return nil
	})
}

// confirm decides about installed versions that only passed their first check.
func (p *run) confirm(ctx context.Context) error {
	return p.each(ctx, func(name string, facts *state.Component) error {
		if facts.Installed == nil || !facts.Installed.Passed || facts.Confirmed() {
			return nil
		}
		if facts.Installed.Boot != p.boot {
			return p.checkAgain(ctx, name)
		}
		units := checked(facts.Installed.Units)
		statuses, health, err := p.observe(ctx, units)
		if err != nil {
			return err
		}
		ready, problem := judgeLater(facts.Installed, units, statuses, health)
		if problem != "" {
			return p.fail(ctx, name, problem)
		}
		if !ready || p.Now().Sub(facts.Installed.CheckedAt) < facts.Settings.ConfirmAfter {
			return nil
		}
		facts.LastGood = facts.Installed
		p.record(name, state.Confirmed, facts.Installed, "")
		return p.save()
	})
}

// checkAgain repeats the first check after the services were started for another reason than an update.
func (p *run) checkAgain(ctx context.Context, name string) error {
	facts := p.state.Components[name]
	reason, err := p.start(ctx, launch{units: facts.Installed.Units, settings: facts.Settings, afterBoot: true})
	if err != nil {
		return err
	}
	if reason != "" {
		return p.fail(ctx, name, reason)
	}
	return p.passed(ctx, facts)
}

func judgeLater(installed *state.Installation, units []component.Unit, statuses map[string]host.UnitStatus, health map[string]host.Health) (ready bool, problem string) {
	ready = true
	for _, u := range units {
		s, h := statuses[u.Name], health[u.Name]
		switch {
		case s.Active == "failed":
			return false, u.Name + " failed after it had started (" + s.Result + ")"
		case volumeFinished(u, s):
		case s.Active == "inactive" && !u.OnDemand:
			return false, u.Name + " stopped after it had started"
		case s.Restarts > installed.Restarts[u.Name] || s.Sub == "auto-restart":
			return false, u.Name + " crashed after it had started"
		case h == host.Unhealthy:
			return false, u.Name + " became unhealthy"
		case s.Active == "inactive": // it waits for a connection
		case s.Active != "active" || u.Healthcheck && h != host.Healthy:
			ready = false
		}
	}
	return ready, ""
}
