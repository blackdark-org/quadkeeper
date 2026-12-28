// Package hosttest simulates systemd and Podman for tests. It works on real files in the instance's paths.
// The end-to-end tests check that the real tools behave the same way.
package hosttest

import (
	"context"
	"errors"
	"fmt"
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
	// Broken names units that fail when they start.
	Broken map[string]bool
	// Hanging names units that never finish starting.
	Hanging map[string]bool
	// Pulls lists all downloads.
	Pulls []string

	units   map[string]*unit
	clock   time.Time
	enabled map[string]bool
}

type unit struct {
	host.UnitStatus
	text    string
	running string
	starts  int
	// next is what the queued job does once systemd gets to it.
	next func()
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
		Broken: map[string]bool{}, Hanging: map[string]bool{},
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
		u := h.unit(name)
		if u.Active == "active" && !restart {
			continue
		}
		u.Queued = true
		u.next = func() {
			u.starts++
			u.running = u.text
			u.Invocation = fmt.Sprintf("%s-%d", name, u.starts)
			switch {
			case h.Broken[name]:
				u.Active, u.Sub, u.Result = "failed", "failed", "exit-code"
			case h.Hanging[name]:
				u.Active, u.Sub = "activating", "start"
			default:
				u.Active, u.Sub, u.Result = "active", "running", "success"
			}
		}
	}
	return nil
}

// Stop leaves containers in the state failed, as systemd does for a process that ends with an error on SIGTERM.
func (h *Host) Stop(_ context.Context, names ...string) error {
	for _, name := range names {
		u := h.unit(name)
		wasRunning := u.Active == "active"
		u.Active, u.Sub, u.Queued, u.next = "inactive", "dead", false, nil
		if wasRunning && strings.Contains(u.running, "[Container]") {
			u.Active, u.Sub, u.Result = "failed", "failed", "exit-code"
		}
	}
	return nil
}

func (h *Host) Enable(_ context.Context, names ...string) error {
	for _, name := range names {
		h.enabled[name] = true
	}
	return nil
}

func (h *Host) Disable(_ context.Context, names ...string) error {
	for _, name := range names {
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
		statuses[name] = h.unit(name).UnitStatus
	}
	for _, u := range h.units {
		if u.next != nil {
			next := u.next
			u.next, u.Queued = nil, false
			next()
		}
	}
	return statuses, nil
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
	h.Pulls = append(h.Pulls, reference)
	for name, digest := range h.Registry {
		if name == reference || pin(name, digest) == reference {
			h.Local[name] = digest
			return nil
		}
	}
	return errors.New("manifest unknown")
}

func (h *Host) Digest(_ context.Context, reference string) (string, error) {
	if h.Local[reference] == "" {
		return "", errors.New("no such image")
	}
	return pin(reference, h.Local[reference]), nil
}

func pin(reference, digest string) string {
	return reference[:strings.LastIndexByte(reference, ':')] + "@" + digest
}

var containerKeys = []string{"Image", "Exec", "Volume", "Network", "Pod", "EnvironmentFile", "Environment", "ContainerName", "ServiceName", "Pull"}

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
		}
	}
	return problems, nil
}
