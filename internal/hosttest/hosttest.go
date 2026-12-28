// Package hosttest simulates systemd and Podman for tests. It works on real files in the instance's paths.
// The end-to-end tests check that the real tools behave the same way.
package hosttest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

type Host struct {
	Paths host.Paths
	// Registry maps image references to digests. Pulls of anything else fail.
	Registry map[string]string
	// Local holds the images on the host.
	Local map[string]string
	// Healthchecks holds the digests of images that bring a healthcheck.
	Healthchecks map[string]bool
	// PodmanSecrets and SecretValues describe the Podman secrets by name.
	PodmanSecrets map[string]host.Secret
	SecretValues  map[string]string
	// Networks and Volumes hold the text of the unit that created them, by name.
	Networks, Volumes map[string]string
	// NetworkGuests are containers without a unit by the network they are on.
	NetworkGuests map[string]string
	// Kept are the images that are protected from Prune.
	Kept map[string]bool
	// Behaviours says how processes behave whose unit contains the key, for example an image digest.
	Behaviours map[string]Behaviour
	// BeforeChange is called before every change to systemd or Podman.
	BeforeChange func(name string)
	// MissingPrograms is the start of command lines whose program does not exist.
	MissingPrograms string
	// Pulls lists all downloads.
	Pulls []string

	units   map[string]*unit
	clock   time.Time
	enabled map[string]bool
}

// Behaviour of a process. The zero value starts at once and runs forever.
type Behaviour struct {
	// Hangs keeps the unit from finishing its start.
	Hangs bool
	// CrashesAfter ends the process with an error that long after its start.
	CrashesAfter time.Duration
	Crashes      bool
	// Restarts makes systemd start the process again RestartDelay after a crash, at most RestartLimit times if that is set.
	Restarts     bool
	RestartDelay time.Duration
	RestartLimit int
	// StopTakes is how long the process ignores the signal to stop.
	StopTakes time.Duration
	// CrashesDuringBoot is how often the process crashes at first after a reboot.
	CrashesDuringBoot int
	// Health is the result of the healthcheck, available HealthAfter the start.
	Health      host.Health
	HealthAfter time.Duration
	// NotifyHealthy keeps the unit activating until the container is healthy.
	NotifyHealthy bool
}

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
	// stops makes the queued job a stop instead of a restart.
	stops bool
	// recent are the starts that count towards systemd's start limit.
	recent []time.Time
}

func New(t testing.TB) *Host {
	root := t.TempDir()
	return &Host{
		Paths: host.Paths{
			Quadlet: filepath.Join(root, "quadlet/quadkeeper"),
			Units:   filepath.Join(root, "units"),
			State:   filepath.Join(root, "state"),
			Runtime: filepath.Join(root, "run"),
		},
		Registry: map[string]string{}, Local: map[string]string{},
		Networks: map[string]string{}, Volumes: map[string]string{}, NetworkGuests: map[string]string{}, Kept: map[string]bool{},
		PodmanSecrets: map[string]host.Secret{}, SecretValues: map[string]string{},
		Healthchecks: map[string]bool{}, Behaviours: map[string]Behaviour{},
		units: map[string]*unit{}, enabled: map[string]bool{},
		clock: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func (h *Host) Now() time.Time        { return h.clock }
func (h *Host) Sleep(d time.Duration) { h.clock = h.clock.Add(d) }

// Starts tells how often a unit was started, restarts included.
func (h *Host) Starts(name string) int { return h.unit(name).starts }
func (h *Host) Active(name string) bool {
	return h.unit(name).Active == "active"
}
func (h *Host) Enabled(name string) bool { return h.enabled[name] }

// Running returns the unit text that the current process was started with.
func (h *Host) Running(name string) string { return h.unit(name).running }

func (h *Host) unit(name string) *unit {
	if h.units[name] == nil {
		h.units[name] = &unit{UnitStatus: host.UnitStatus{Load: "not-found", Active: "inactive", Sub: "dead"}}
	}
	return h.units[name]
}

func (h *Host) Reload(ctx context.Context) error {
	h.change("reload")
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
		data, err := os.ReadFile(filepath.Join(h.Paths.Units, e.Name()))
		if err != nil {
			return err
		}
		u := h.unit(e.Name())
		u.Load, u.File, u.text = "loaded", filepath.Join(h.Paths.Units, e.Name()), string(data)
	}
	return nil
}

func (h *Host) Start(_ context.Context, names ...string) error { return h.queue(names, false) }

func (h *Host) Restart(_ context.Context, names ...string) error { return h.queue(names, true) }

func (h *Host) queue(names []string, restart bool) error {
	for _, name := range names {
		if h.unit(name).Load != "loaded" {
			return fmt.Errorf("unit %s not found", name)
		}
	}
	for _, name := range names {
		h.change("start " + name)
		h.advance(name, h.unit(name))
		if u := h.unit(name); u.Active != "active" || restart {
			for _, other := range h.requiredBy(name) {
				h.enqueue(h.unit(other), false)
			}
			h.enqueue(u, false)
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

func (h *Host) QueueStop(_ context.Context, names ...string) error {
	for _, name := range names {
		for _, other := range h.requiredBy(name) {
			h.enqueue(h.unit(other), true)
		}
		h.change("stop " + name)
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

func (h *Host) change(name string) {
	if h.BeforeChange != nil {
		h.BeforeChange(name)
	}
	h.Sleep(changeTakes)
}

// systemd refuses more than this many starts within this time, unless the unit is reset.
const (
	startLimitBurst    = 5
	startLimitInterval = 10 * time.Second
)

func (h *Host) launch(name string, u *unit, at time.Time) {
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
	u.Invocation = fmt.Sprintf("%s-%d", name, u.starts)
	u.since = at
	u.Active, u.Sub, u.Result = "active", "running", "success"
	if b := h.behaviour(u); b.Hangs || b.NotifyHealthy {
		u.Active, u.Sub = "activating", "start"
	}
}

// createResource does what a network or volume unit does: it leaves one that already exists as it is.
func (h *Host) createResource(text string) {
	unit, _ := unitfile.Parse([]byte(text))
	file := path.Base(unit.Last("Unit", "SourcePath"))
	resources := map[string]map[string]string{".network": h.Networks, ".volume": h.Volumes}[path.Ext(file)]
	name := "systemd-" + strings.TrimSuffix(file, path.Ext(file))
	if _, exists := resources[name]; resources != nil && !exists {
		resources[name] = text
	}
}

func (h *Host) ResourceExists(_ context.Context, isNetwork bool, name string) (bool, error) {
	resources := h.Volumes
	if isNetwork {
		resources = h.Networks
	}
	_, exists := resources[name]
	return exists, nil
}

func (h *Host) NetworkUsers(_ context.Context, name string) ([]string, error) {
	users := h.requiredBy(strings.TrimPrefix(name, "systemd-") + "-network.service")
	if guest := h.NetworkGuests[name]; guest != "" {
		users = append(users, guest)
	}
	return users, nil
}

func (h *Host) DeleteNetwork(ctx context.Context, name string) error {
	h.change("delete network " + name)
	if users, _ := h.NetworkUsers(ctx, name); len(users) > 0 {
		return errors.New("network is being used")
	}
	delete(h.Networks, name)
	return nil
}

func (h *Host) KeepImage(_ context.Context, image string) error {
	h.change("keep image " + image)
	h.Kept[image] = true
	return nil
}

func (h *Host) ReleaseImage(_ context.Context, image string) error {
	h.change("release image " + image)
	delete(h.Kept, image)
	return nil
}

func (h *Host) KeptImages(context.Context) (map[string]bool, error) { return maps.Clone(h.Kept), nil }

// Prune deletes all images that no container uses and makes the registry unreachable.
func (h *Host) Prune() {
	maps.DeleteFunc(h.Local, func(name, digest string) bool {
		for _, u := range h.units {
			if u.Active == "active" && strings.Contains(u.running, digest) {
				return false
			}
		}
		return !h.Kept[pin(name, digest)]
	})
	clear(h.Registry)
}

func (h *Host) behaviour(u *unit) Behaviour { return h.behaviourOf(u.running) }

func (h *Host) behaviourOf(text string) Behaviour {
	var found []Behaviour
	for key, b := range h.Behaviours {
		if strings.Contains(text, key) {
			found = append(found, b)
		}
	}
	switch len(found) {
	case 0:
		return Behaviour{}
	case 1:
		return found[0]
	default:
		panic("hosttest: several behaviours match\n" + text)
	}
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
		u.Queued, u.Restarts = false, 0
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

func (h *Host) health(u *unit) host.Health {
	b := h.behaviour(u)
	isRunning := u.Active == "active" || u.Sub == "start"
	switch {
	case !isRunning || b.Health == "":
		return ""
	case h.clock.Before(u.since.Add(b.HealthAfter)):
		return host.Starting
	default:
		return b.Health
	}
}

// Reboot starts everything anew, as a restart of the machine does.
func (h *Host) Reboot() {
	_ = os.RemoveAll(h.Paths.Runtime)
	for name, u := range h.units {
		wasRunning := u.Active == "active" || u.Active == "activating"
		u.Active, u.Sub, u.Queued, u.Restarts, u.Invocation, u.recent = "inactive", "dead", false, 0, "", nil
		if wasRunning && u.Load == "loaded" {
			h.launch(name, u, h.clock)
			u.bootCrashes = h.behaviour(u).CrashesDuringBoot
		}
	}
}

// Stop leaves containers in the state failed, as systemd does for a process that ends with an error on SIGTERM.
func (h *Host) Stop(_ context.Context, names ...string) error {
	for _, name := range names {
		h.change("stop " + name)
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

func (h *Host) Enable(_ context.Context, names ...string) error {
	for _, name := range names {
		h.change("enable " + name)
		h.enabled[name] = true
	}
	return nil
}

func (h *Host) Disable(_ context.Context, names ...string) error {
	for _, name := range names {
		h.change("disable " + name)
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
	for _, name := range names {
		u := h.unit(name)
		if !u.Queued {
			h.advance(name, u)
		}
		statuses[name] = u.UnitStatus
	}
	for name, u := range h.units {
		if u.Queued {
			h.advance(name, u)
		}
	}
	return statuses, nil
}

func (h *Host) Health(context.Context) (map[string]host.Health, error) {
	health := map[string]host.Health{}
	for name, u := range h.units {
		if result := h.health(u); result != "" {
			health[name] = result
		}
	}
	return health, nil
}

func (h *Host) Secrets(context.Context) (map[string]host.Secret, error) {
	return maps.Clone(h.PodmanSecrets), nil
}

func (h *Host) SaveSecret(_ context.Context, name string, secret host.Secret, value []byte) error {
	h.change("save secret " + name)
	h.PodmanSecrets[name], h.SecretValues[name] = secret, string(value)
	return nil
}

func (h *Host) DeleteSecret(_ context.Context, name string) error {
	h.change("delete secret " + name)
	delete(h.PodmanSecrets, name)
	delete(h.SecretValues, name)
	return nil
}

func (h *Host) Exists(_ context.Context, reference string) (bool, error) {
	if h.Local[reference] != "" {
		return true, nil
	}
	for name, digest := range h.Local {
		if pin(name, digest) == reference {
			return true, nil
		}
	}
	return false, nil
}

func (h *Host) Pull(_ context.Context, _ component.Image, reference string) error {
	h.change("pull " + reference)
	h.Pulls = append(h.Pulls, reference)
	for name, digest := range h.Registry {
		if name == reference || pin(name, digest) == reference {
			h.Local[name] = digest
			return nil
		}
	}
	return errors.New("manifest unknown")
}

func (h *Host) Inspect(_ context.Context, reference string) (host.Image, error) {
	for name, digest := range h.Local {
		if name == reference || pin(name, digest) == reference {
			return host.Image{Digest: pin(name, digest), Healthcheck: h.Healthchecks[digest]}, nil
		}
	}
	return host.Image{}, errors.New("no such image")
}

func pin(reference, digest string) string {
	return reference[:strings.LastIndexByte(reference, ':')] + "@" + digest
}

var containerKeys = []string{"Image", "Exec", "Volume", "Network", "Pod", "EnvironmentFile", "Environment", "ContainerName", "ServiceName", "Pull", "HealthCmd", "Secret"}

var unitSuffix = map[string]string{".container": "", ".pod": "-pod", ".network": "-network", ".volume": "-volume", ".image": "-image"}

// Generate is a small version of Podman's generator.
func (h *Host) Generate(_ context.Context, dir, out string) (map[string]component.GeneratedUnit, error) {
	units := map[string]component.GeneratedUnit{}
	err := h.walk(dir, func(source string, merged unitfile.File, problem string) error {
		if problem != "" {
			return nil
		}
		ext := path.Ext(source)
		name := strings.TrimSuffix(path.Base(source), ext) + unitSuffix[ext] + ".service"
		if custom := merged.Last("Container", "ServiceName"); custom != "" {
			name = custom + ".service"
		}
		text := "[Unit]\nSourcePath=" + filepath.Join(dir, source) + "\n"
		if network, ok := strings.CutSuffix(merged.Last("Container", "Network"), ".network"); ok {
			text += "Requires=" + network + "-network.service\n"
		}
		for _, e := range merged {
			text += "[" + e.Section + "]\n" + e.Key + "=" + e.Value + "\n"
		}
		if ext == ".network" || ext == ".volume" || ext == ".image" {
			text += "[Service]\nType=oneshot\n"
		}
		units[source] = component.GeneratedUnit{Name: name, Text: []byte(text)}
		return os.WriteFile(filepath.Join(out, name), []byte(text), 0o600)
	})
	return units, err
}

func (h *Host) Problems(_ context.Context, dir string) (map[string]string, error) {
	problems := map[string]string{}
	err := h.walk(dir, func(source string, _ unitfile.File, problem string) error {
		if problem != "" {
			problems[path.Base(source)] = problem
		}
		return nil
	})
	return problems, err
}

func (h *Host) walk(dir string, visit func(source string, merged unitfile.File, problem string) error) error {
	var sources []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if _, isQuadlet := unitSuffix[filepath.Ext(p)]; err == nil && isQuadlet && !d.IsDir() {
			relative, _ := filepath.Rel(dir, p)
			sources = append(sources, relative)
		}
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, source := range sources {
		data, err := os.ReadFile(filepath.Join(dir, source))
		if err != nil {
			return err
		}
		dropIns, _ := filepath.Glob(filepath.Join(dir, source+".d", "*.conf"))
		for _, dropIn := range dropIns {
			more, err := os.ReadFile(dropIn)
			if err != nil {
				return err
			}
			data = append(append(data, '\n'), more...)
		}
		merged, err := unitfile.Parse(data)
		problem := ""
		if err != nil {
			problem = err.Error()
		}
		for _, e := range merged {
			if e.Section == "Container" && !slices.Contains(containerKeys, e.Key) {
				problem = fmt.Sprintf("unsupported key '%s'", e.Key)
			}
		}
		if network := merged.Last("Container", "Network"); strings.HasSuffix(network, ".network") &&
			!slices.ContainsFunc(sources, func(s string) bool { return path.Base(s) == network }) {
			problem = "requested Quadlet " + network + " was not found"
		}
		if err := visit(source, merged, problem); err != nil {
			return err
		}
	}
	return nil
}

func (h *Host) Verify(_ context.Context, dir string, units []string) (map[string]string, error) {
	problems := map[string]string{}
	for _, name := range units {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		unit, err := unitfile.Parse(data)
		if err != nil {
			problems[name] = err.Error()
		} else if path.Ext(name) == ".service" && unit.Last("Service", "ExecStart") == "" {
			problems[name] = "Service has no ExecStart="
		} else if command := unit.Last("Service", "ExecStart"); h.MissingPrograms != "" && strings.HasPrefix(command, h.MissingPrograms) {
			problems[name] = name + ": Command " + command + " is not executable: No such file or directory"
		}
	}
	return problems, nil
}
