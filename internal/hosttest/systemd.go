package hosttest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
)

type unit struct {
	host.UnitStatus
	text    string
	running string
	starts  int
	// since is when the current process started or, between restarts, when it crashed.
	since       time.Time
	bootCrashes int
	// stopped is when a queued restart is done with the old process.
	stopped time.Time
	// between is true once the old process is gone and the queued start has not begun.
	between bool
	// stops makes the queued job a stop instead of a restart.
	stops bool
	// recent are the starts that count towards systemd's start limit.
	recent []time.Time
}

func (h *Host) Reload(ctx context.Context) error {
	if err := h.change(ctx, "reload"); err != nil {
		return err
	}
	out, err := os.MkdirTemp("", "hosttest")
	if err != nil {
		return err
	}
	defer os.RemoveAll(out)
	for _, u := range h.units {
		u.Load, u.File, u.text = "not-found", "", ""
	}
	quadlets := filepath.Dir(h.Paths.Quadlet)
	generated, err := h.Generate(ctx, quadlets, out)
	if err != nil {
		return err
	}
	for source, g := range generated {
		u := h.unit(g.Name)
		u.Load, u.File, u.text = "loaded", filepath.Join(quadlets, source), string(g.Text)
	}
	entries, _ := os.ReadDir(h.Paths.Units)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if target, _ := os.Readlink(filepath.Join(h.Paths.Units, e.Name())); target == os.DevNull {
			h.unit(e.Name()).Load, h.unit(e.Name()).File = "masked", ""
			continue
		}
		data, err := os.ReadFile(filepath.Join(h.Paths.Units, e.Name()))
		if err != nil {
			return err
		}
		u := h.unit(e.Name())
		u.Load, u.File, u.text = "loaded", filepath.Join(h.Paths.Units, e.Name()), string(data)
	}
	return nil
}

func (h *Host) Start(ctx context.Context, names ...string) error {
	return h.queue(ctx, names, false)
}

func (h *Host) Restart(ctx context.Context, names ...string) error {
	return h.queue(ctx, names, true)
}

// queue hands over one unit after the other, as systemctl does. systemd works on the earlier ones in the meantime.
func (h *Host) queue(ctx context.Context, names []string, restart bool) error {
	for _, name := range names {
		if h.unit(name).Load != "loaded" {
			return fmt.Errorf("unit %s not found", name)
		}
	}
	for _, name := range names {
		if err := h.change(ctx, "start "+name); err != nil {
			return err
		}
		h.advance(name, h.unit(name))
		if u := h.unit(name); u.Active != "active" || restart {
			for _, other := range h.requiredBy(name) {
				h.enqueue(h.unit(other), false)
			}
			h.enqueue(u, false)
			h.advance(name, u)
			h.advance(name, u)
		}
	}
	return nil
}

// requiredBy returns the units that run and that systemd stops or restarts together with name.
func (h *Host) requiredBy(name string) []string {
	var found []string
	for other, u := range h.units {
		if (u.Active == "active" || u.Active == "activating") && strings.Contains(u.running, "Requires="+name+"\n") {
			found = append(append(found, other), h.requiredBy(other)...)
		}
	}
	return found
}

func (h *Host) QueueStop(ctx context.Context, names ...string) error {
	for _, name := range names {
		for _, other := range h.requiredBy(name) {
			h.enqueue(h.unit(other), true)
		}
		if err := h.change(ctx, "stop "+name); err != nil {
			return err
		}
		u := h.unit(name)
		h.advance(name, u)
		h.enqueue(u, true)
	}
	return nil
}

func (h *Host) enqueue(u *unit, stops bool) {
	u.Queued, u.stops = true, stops
	switch {
	case u.Active == "active" || u.Sub == "start":
		u.stopped = h.clock.Add(h.behaviour(u).StopTakes)
	case u.Active != "deactivating":
		u.stopped = h.clock
	}
}

// changeTakes is how long each command to systemd or Podman takes, so that things happen between two of them.
const changeTakes = 20 * time.Millisecond

// change returns an error when the run was told to stop, as a killed command would.
func (h *Host) change(ctx context.Context, name string) error {
	if h.BeforeChange != nil {
		h.BeforeChange(name)
	}
	h.Sleep(changeTakes)
	return ctx.Err()
}

// systemd refuses more than this many starts within this time, unless the unit is reset.
const (
	startLimitBurst    = 5
	startLimitInterval = 10 * time.Second
)

func (h *Host) launch(name string, u *unit, at time.Time) {
	if service := h.activates(name); service != "" && h.unit(service).Active != "inactive" && h.unit(service).Active != "failed" {
		u.Active, u.Sub = "inactive", "dead" // systemd: "Socket service already active, refusing."
		return
	}
	if h.behaviourOf(u.text).NeverStarts {
		u.Active, u.Sub, u.Result = "inactive", "dead", "success"
		return
	}
	u.recent = slices.DeleteFunc(u.recent, func(t time.Time) bool { return at.Sub(t) >= startLimitInterval })
	if len(u.recent) >= startLimitBurst {
		u.Active, u.Sub, u.Result = "failed", "failed", "start-limit-hit"
		return
	}
	for line := range strings.Lines(u.text) {
		required, isRequirement := strings.CutPrefix(strings.TrimSpace(line), "Requires=")
		if other := h.units[required]; isRequirement && other != nil && other.Down() && other.Load == "loaded" {
			h.launch(required, other, at)
		}
	}
	u.recent = append(u.recent, at)
	u.starts++
	u.running = u.text
	h.createResource(u.text)
	if h.missesNetwork(u.text) {
		u.Invocation = fmt.Sprintf("%s-%d", name, u.starts)
		u.Active, u.Sub, u.Result = "failed", "failed", "exit-code"
		return
	}
	u.Invocation = fmt.Sprintf("%s-%d", name, u.starts)
	u.since = at
	b := h.behaviour(u)
	u.Active, u.Sub, u.Result = "active", "running", "success"
	switch {
	case b.Hangs || b.NotifyHealthy || b.Crashes && isInactiveAfterSuccess(u.text):
		u.Active, u.Sub = "activating", "start"
	case isInactiveAfterSuccess(u.text):
		u.forget()
	}
}

func (u *unit) forget() {
	u.Active, u.Sub, u.Invocation = "inactive", "dead", ""
}

func isInactiveAfterSuccess(text string) bool {
	return strings.Contains(text, "Type=oneshot\n") && !strings.Contains(text, "RemainAfterExit=yes\n")
}

// advance brings a unit to the current time.
func (h *Host) advance(name string, u *unit) {
	if u.Queued {
		if h.clock.Before(u.stopped) {
			u.Active, u.Sub = "deactivating", "stop-sigterm"
			return
		}
		if u.stops {
			h.stop(u)
			return
		}
		if wasRunning := u.Active == "active" || u.Active == "activating" || u.Active == "deactivating"; wasRunning && !u.between {
			u.Active, u.Sub, u.Result, u.between = "failed", "failed", "signal", true
			return
		}
		u.Queued, u.Restarts, u.between = false, 0, false
		h.launch(name, u, h.clock)
	}
	for {
		b := h.behaviour(u)
		// systemd takes the delay from the unit file that it loaded last, also for a restart that is already waiting.
		restartAt := u.since.Add(max(h.behaviourOf(u.text).RestartDelay, time.Millisecond))
		isRunning := u.Active == "active" || u.Sub == "start"
		crashes, after := b.Crashes, b.CrashesAfter
		if u.bootCrashes > 0 {
			crashes, after = true, 0
		}
		switch {
		case isRunning && b.ExitsAfter > 0 && !h.clock.Before(u.since.Add(b.ExitsAfter)):
			u.Active, u.Sub, u.Result = "inactive", "dead", "success"
			return
		case isRunning && crashes && !h.clock.Before(u.since.Add(after)):
			u.since = u.since.Add(after)
			u.Active, u.Sub, u.Result = "activating", "auto-restart", "exit-code"
			if !b.Restarts || b.RestartLimit > 0 && u.Restarts >= b.RestartLimit {
				u.Active, u.Sub = "failed", "failed"
			}
		case u.Sub == "auto-restart" && !h.clock.Before(restartAt):
			h.launch(name, u, restartAt)
			if u.Active == "failed" {
				return
			}
			u.Restarts++
			u.bootCrashes = max(0, u.bootCrashes-1)
		default:
			if b.NotifyHealthy && u.Sub == "start" && h.health(u) == host.Healthy {
				u.Active, u.Sub = "active", "running"
			}
			return
		}
	}
}

// Reboot starts everything anew, as a restart of the machine does.
func (h *Host) Reboot() {
	_ = os.RemoveAll(h.Paths.Runtime)
	running := map[string]bool{}
	for name, u := range h.units {
		running[name] = u.Load == "loaded" && (u.Active == "active" || u.Active == "activating")
		u.Active, u.Sub, u.Queued, u.Restarts, u.Invocation, u.recent = "inactive", "dead", false, 0, "", nil
	}
	// Sockets come first, as systemd orders them.
	names := slices.SortedFunc(maps.Keys(h.units), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(h.activates(b)), 0)-cmp.Compare(len(h.activates(a)), 0), cmp.Compare(a, b))
	})
	for _, name := range names {
		if u := h.units[name]; running[name] {
			h.launch(name, u, h.clock)
			u.bootCrashes = h.behaviour(u).CrashesDuringBoot
		}
	}
}

// Stop leaves containers in the state failed, as systemd does for a process that ends with an error on SIGTERM.
func (h *Host) Stop(ctx context.Context, names ...string) error {
	for _, name := range names {
		if err := h.change(ctx, "stop "+name); err != nil {
			return err
		}
		for _, other := range h.requiredBy(name) {
			h.stop(h.unit(other))
		}
		h.stop(h.unit(name))
	}
	return nil
}

func (h *Host) stop(u *unit) {
	wasRunning := u.Active == "active" || u.Active == "deactivating"
	u.Active, u.Sub, u.Queued = "inactive", "dead", false
	if wasRunning && strings.Contains(u.running, "[Container]") {
		u.Active, u.Sub, u.Result = "failed", "failed", "exit-code"
	}
}

func (h *Host) Enable(ctx context.Context, names ...string) error {
	for _, name := range names {
		if err := h.change(ctx, "enable "+name); err != nil {
			return err
		}
		h.enabled[name] = true
	}
	return nil
}

func (h *Host) Disable(ctx context.Context, names ...string) error {
	for _, name := range names {
		if err := h.change(ctx, "disable "+name); err != nil {
			return err
		}
		delete(h.enabled, name)
	}
	return nil
}

// ResetFailed refuses units that are not in memory. systemd may drop every unit that is neither running nor failed.
func (h *Host) ResetFailed(_ context.Context, names ...string) error {
	for _, name := range names {
		u := h.unit(name)
		if u.Active == "inactive" {
			return fmt.Errorf("unit %s not loaded", name)
		}
		u.recent = nil
		if u.Active == "failed" {
			u.Active, u.Sub = "inactive", "dead"
		}
	}
	return nil
}

// Show reports the state before systemd worked on its queue. So a caller sees the old process once after a restart.
func (h *Host) Show(_ context.Context, names ...string) (map[string]host.UnitStatus, error) {
	statuses := map[string]host.UnitStatus{}
	if len(names) == 0 {
		return statuses, nil
	}
	for _, name := range names {
		u := h.unit(name)
		if !u.Queued {
			h.advance(name, u)
		}
		status := u.UnitStatus
		status.Disabled = !h.enabled[name] && filepath.Dir(u.File) == h.Paths.Units && strings.Contains(u.text, "[Install]")
		statuses[name] = status
	}
	// In a fixed order, so that a test that depends on the order fails every time.
	for _, name := range slices.Sorted(maps.Keys(h.units)) {
		if u := h.units[name]; u.Queued {
			h.advance(name, u)
		}
	}
	return statuses, nil
}
