package reconcile

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

const (
	pollInterval = 200 * time.Millisecond
	// stopLimit bounds the wait for old processes. systemd kills them after TimeoutStopSec, which is up to the unit.
	stopLimit = 10 * time.Minute
)

// check is the first check of a set of units.
type check struct {
	units []component.Unit
	// started are the units that were just told to start. Until they have a new process, systemd describes the old one.
	started []string
	before  map[string]host.UnitStatus
	settle  time.Duration
	timeout time.Duration
	// afterBoot accepts restarts, because services often wait for each other that way during a boot.
	afterBoot bool
	// upSince is when each unit was first seen active.
	upSince map[string]time.Time
}

// launch says what start has to do.
type launch struct {
	units    []component.Unit
	affected map[string]bool
	settings component.Settings
	// afterBoot accepts restarts, see check.
	afterBoot bool
	// others are units of other components that are started if they do not run, but not checked.
	others []string
}

// start restarts the affected units, starts those that do not run, and checks all of them.
// It returns why the check failed, if it did.
func (p *run) start(ctx context.Context, l launch) (string, error) {
	var enable, restart, start []string
	c := check{settle: l.settings.Settle, timeout: l.settings.Timeout, afterBoot: l.afterBoot, upSince: map[string]time.Time{}}
	for _, u := range l.units {
		if u.Enable && l.affected[u.Name] {
			enable = append(enable, u.Name)
		}
		if u.Run {
			c.units = append(c.units, u)
		}
	}
	if err := p.Systemd.Enable(ctx, enable...); err != nil {
		return refusal(ctx, err)
	}
	var err error
	if c.before, err = p.Systemd.Show(ctx, names(c.units)...); err != nil {
		return "", err
	}
	for _, name := range names(c.units) {
		switch s := c.before[name]; {
		// systemctl restarts one unit after the other. A restart would interrupt what an earlier unit has just pulled in.
		case s.Down():
			start = append(start, name)
		case l.affected[name]:
			restart = append(restart, name)
		}
	}
	c.started = append(slices.Clone(restart), start...)
	if err := p.resetFailed(ctx, c.started); err != nil {
		return "", err
	}
	if err := p.Systemd.Restart(ctx, restart...); err != nil {
		return refusal(ctx, err)
	}
	if err := p.Systemd.Start(ctx, start...); err != nil {
		return refusal(ctx, err)
	}
	if err := p.startOthers(ctx, l.others); err != nil {
		return "", err
	}
	return p.wait(ctx, c)
}

// refusal turns the error of a command into a failed check, unless the command failed because the run was told to stop.
func refusal(ctx context.Context, err error) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return err.Error(), nil
}

func (p *run) startOthers(ctx context.Context, units []string) error {
	statuses, err := p.Systemd.Show(ctx, units...)
	if err != nil {
		return err
	}
	down := filter(units, func(name string) bool { return statuses[name].Down() })
	if err := p.resetFailed(ctx, down); err != nil {
		return err
	}
	return p.Systemd.Start(ctx, down...)
}

// stopUnstable stops the affected units that systemd may be about to restart by itself. A reload gives a waiting restart
// the RestartSec of the next version, so systemd could start that version before quadkeeper does, and its restart
// counter would then speak against the next version. It returns why a unit did not stop.
func (p *run) stopUnstable(ctx context.Context, installed *state.Installation, units []component.Unit, affected map[string]bool) (string, error) {
	statuses, err := p.Systemd.Show(ctx, names(managed(units))...)
	if err != nil {
		return "", err
	}
	unstable := filter(names(managed(units)), func(name string) bool {
		s := statuses[name]
		isSteady := s.Active == "active" && installed != nil && installed.Passed && s.Restarts == installed.Restarts[name]
		return affected[name] && !isSteady && !s.Down()
	})
	if err := p.Systemd.QueueStop(ctx, unstable...); err != nil {
		return "", err
	}
	for begin := p.Now(); ; p.Sleep(pollInterval) {
		if statuses, err = p.Systemd.Show(ctx, unstable...); err != nil {
			return "", err
		}
		stopping := filter(unstable, func(name string) bool { return !statuses[name].Down() })
		if len(stopping) == 0 {
			return "", nil
		}
		if p.Now().Sub(begin) >= stopLimit {
			return fmt.Sprintf("%s did not stop within %s", stopping[0], stopLimit), nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
}

func (p *run) wait(ctx context.Context, c check) (string, error) {
	begin := p.Now()
	stopped := begin
	for {
		now, health, err := p.observe(ctx, c.units)
		if err != nil {
			return "", err
		}
		waiting, isStopping := "", ""
		for _, u := range c.units {
			done, problem := c.judge(u, now[u.Name], health[u.Name], p.Now())
			if problem != "" {
				return u.Name + " " + problem, nil
			}
			if !done {
				waiting = u.Name
			}
			if c.isOld(u, now[u.Name]) && now[u.Name].Active == "deactivating" {
				isStopping = u.Name
			}
		}
		if waiting == "" {
			return "", nil
		}
		if isStopping != "" {
			// A version that stops slowly must not use up the time of the next one.
			stopped = p.Now()
			if stopped.Sub(begin) >= stopLimit {
				return fmt.Sprintf("%s did not stop within %s", isStopping, stopLimit), nil
			}
		}
		if p.Now().Sub(stopped) >= c.timeout {
			return fmt.Sprintf("%s was not ready within %s", waiting, c.timeout), nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		p.Sleep(pollInterval)
	}
}

// judge follows the table in docs/design.md, "Health".
func (c check) judge(u component.Unit, s host.UnitStatus, health host.Health, now time.Time) (done bool, problem string) {
	if c.isOld(u, s) {
		if s.Down() {
			return false, "did not start (" + s.Result + ")"
		}
		return false, ""
	}
	restarts := s.Restarts
	if !slices.Contains(c.started, u.Name) {
		restarts -= c.before[u.Name].Restarts
	}
	switch {
	case s.Active == "failed" && s.Queued:
		return false, "" // stopped by a restart that is still under way
	case s.Active == "failed":
		return false, "failed (" + s.Result + ")"
	case s.Active == "inactive" && !s.Queued:
		return false, "did not keep running"
	case health == host.Unhealthy:
		return false, "is unhealthy"
	case u.Settles() && !c.afterBoot && (restarts > 0 || s.Sub == "auto-restart"):
		return false, "stopped and was restarted by systemd"
	case s.Active != "active":
		delete(c.upSince, u.Name)
		return false, ""
	case u.Healthcheck:
		return health == host.Healthy, ""
	case !u.Settles():
		return true, ""
	}
	if _, isUp := c.upSince[u.Name]; !isUp {
		c.upSince[u.Name] = now
	}
	return now.Sub(c.upSince[u.Name]) >= c.settle, ""
}

// isOld tells whether systemd still describes the process from before the start.
func (c check) isOld(u component.Unit, s host.UnitStatus) bool {
	return slices.Contains(c.started, u.Name) && s.Invocation == c.before[u.Name].Invocation
}

func (r *Runner) observe(ctx context.Context, units []component.Unit) (map[string]host.UnitStatus, map[string]host.Health, error) {
	statuses, err := r.Systemd.Show(ctx, names(units)...)
	if err != nil || !slices.ContainsFunc(units, func(u component.Unit) bool { return u.Healthcheck }) {
		return statuses, nil, err
	}
	health, err := r.Podman.Health(ctx)
	return statuses, health, err
}

func names(units []component.Unit) []string {
	names := make([]string, len(units))
	for i, u := range units {
		names[i] = u.Name
	}
	return names
}

func managed(units []component.Unit) []component.Unit {
	return slices.DeleteFunc(slices.Clone(units), func(u component.Unit) bool { return !u.Run })
}
