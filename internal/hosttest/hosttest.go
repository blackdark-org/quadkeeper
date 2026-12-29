// Package hosttest simulates systemd and Podman for tests. It works on real files in the instance's paths.
// The end-to-end tests check that the real tools behave the same way.
package hosttest

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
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
	// ExitsAfter ends the process without an error that long after its start.
	ExitsAfter time.Duration
	// NeverStarts makes systemd skip the start, as a failed Condition= does.
	NeverStarts bool
	// CrashesDuringBoot is how often the process crashes at first after a reboot.
	CrashesDuringBoot int
	// Health is the result of the healthcheck, available HealthAfter the start.
	Health      host.Health
	HealthAfter time.Duration
	// NotifyHealthy keeps the unit activating until the container is healthy.
	NotifyHealthy bool
}

func New(t testing.TB) *Host {
	root := t.TempDir()
	return &Host{
		Paths: host.Paths{
			Home:    root,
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

// Connect is a client that connects to a socket, which starts its service.
func (h *Host) Connect(socket string) {
	name := h.activates(socket)
	if u := h.unit(name); h.Active(socket) && u.Down() && u.Load == "loaded" {
		h.launch(name, u, h.clock)
	}
}

// activates returns the service that a socket starts, or nothing for other units.
func (h *Host) activates(name string) string {
	base, isSocket := strings.CutSuffix(name, ".socket")
	if !isSocket || strings.Contains(h.unit(name).text, "Accept=yes\n") {
		return ""
	}
	for line := range strings.Lines(h.unit(name).text) {
		if service, ok := strings.CutPrefix(strings.TrimSpace(line), "Service="); ok {
			return service
		}
	}
	return base + ".service"
}

// Running returns the unit text that the current process was started with.
func (h *Host) Running(name string) string { return h.unit(name).running }

func (h *Host) unit(name string) *unit {
	if h.units[name] == nil {
		h.units[name] = &unit{UnitStatus: host.UnitStatus{Load: "not-found", Active: "inactive", Sub: "dead"}}
	}
	return h.units[name]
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
