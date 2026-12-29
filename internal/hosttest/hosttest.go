package hosttest

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
)

type Host struct {
	Paths             host.Paths
	Registry          map[string]string
	Local             map[string]string
	Healthchecks      map[string]bool
	PodmanSecrets     map[string]host.Secret
	SecretValues      map[string]string
	Networks, Volumes map[string]string
	NetworkGuests     map[string]string
	Kept              map[string]bool
	// Behaviours says how processes behave whose unit contains the key, for example an image digest.
	Behaviours      map[string]Behaviour
	BeforeChange    func(name string)
	MissingPrograms string
	Pulls           []string

	units   map[string]*unit
	clock   time.Time
	enabled map[string]bool
}

// The zero value starts at once and runs forever.
type Behaviour struct {
	Hangs             bool
	CrashesAfter      time.Duration
	Crashes           bool
	Restarts          bool
	RestartDelay      time.Duration
	RestartLimit      int
	StopTakes         time.Duration
	ExitsAfter        time.Duration
	NeverStarts       bool
	CrashesDuringBoot int
	Health            host.Health
	HealthAfter       time.Duration
	NotifyHealthy     bool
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

func (h *Host) Starts(name string) int { return h.unit(name).starts }
func (h *Host) Active(name string) bool {
	return h.unit(name).Active == "active"
}
func (h *Host) Enabled(name string) bool { return h.enabled[name] }

func (h *Host) Connect(socket string) {
	name := h.activates(socket)
	if u := h.unit(name); h.Active(socket) && u.Down() && u.Load == "loaded" {
		h.launch(name, u, h.clock)
	}
}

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
