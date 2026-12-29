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

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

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
		if ext == ".network" {
			text += "RemainAfterExit=yes\n"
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
