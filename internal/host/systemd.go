package host

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type Systemd struct{ User User }

// UnitStatus is what systemd reports about a unit.
type UnitStatus struct {
	Load       string
	Active     string
	Sub        string
	Result     string
	Invocation string
	// Restarts counts automatic restarts since the unit was last started by someone.
	Restarts int
	// Queued is true while systemd still has to act on the unit.
	Queued bool
	// Disabled is true for a unit with an [Install] section that is not enabled.
	Disabled bool
	// File is where the unit comes from. For Quadlet it is the Quadlet file.
	File string
}

// Down is true for a unit that does not run and that systemd is not about to start.
func (s UnitStatus) Down() bool {
	return (s.Active == "inactive" || s.Active == "failed") && !s.Queued
}

func (s Systemd) systemctl(ctx context.Context, args ...string) (output, error) {
	if !s.User.Root {
		args = append([]string{args[0], "--user"}, args[1:]...)
	}
	return run(ctx, nil, "systemctl", args...)
}

func (s Systemd) units(ctx context.Context, verb []string, units []string) error {
	if len(units) == 0 {
		return nil
	}
	_, err := s.systemctl(ctx, append(append(verb, "--"), units...)...)
	return err
}

func (s Systemd) Reload(ctx context.Context) error {
	_, err := s.systemctl(ctx, "daemon-reload")
	return err
}

func (s Systemd) Start(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"start", "--no-block"}, units)
}

func (s Systemd) Restart(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"restart", "--no-block"}, units)
}

func (s Systemd) Stop(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"stop"}, units)
}

// QueueStop returns before the units have stopped.
func (s Systemd) QueueStop(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"stop", "--no-block"}, units)
}

func (s Systemd) Enable(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"enable", "--quiet"}, units)
}

func (s Systemd) Disable(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"disable", "--quiet"}, units)
}

func (s Systemd) ResetFailed(ctx context.Context, units ...string) error {
	return s.units(ctx, []string{"reset-failed"}, units)
}

func (s Systemd) Show(ctx context.Context, units ...string) (map[string]UnitStatus, error) {
	if len(units) == 0 {
		return nil, nil
	}
	args := []string{"show", "--property=LoadState,ActiveState,SubState,Result,InvocationID,NRestarts,Job,UnitFileState,FragmentPath,SourcePath", "--"}
	out, err := s.systemctl(ctx, append(args, units...)...)
	if err != nil {
		return nil, err
	}
	return parseShow(out.stdout, units)
}

func parseShow(text string, units []string) (map[string]UnitStatus, error) {
	// systemctl prints one block per argument, in order. The Id in a block can differ from the argument for aliases.
	blocks := strings.Split(strings.Trim(text, "\n"), "\n\n")
	if len(blocks) != len(units) {
		return nil, fmt.Errorf("systemctl show described %d units instead of %d", len(blocks), len(units))
	}
	statuses := make(map[string]UnitStatus, len(units))
	for i, block := range blocks {
		var status UnitStatus
		for line := range strings.Lines(block) {
			key, value, _ := strings.Cut(strings.TrimRight(line, "\n"), "=")
			switch key {
			case "LoadState":
				status.Load = value
			case "ActiveState":
				status.Active = value
			case "SubState":
				status.Sub = value
			case "Result":
				status.Result = value
			case "InvocationID":
				status.Invocation = value
			case "NRestarts":
				status.Restarts, _ = strconv.Atoi(value) // empty for units without processes
			case "Job":
				status.Queued = value != "" && value != "0"
			case "UnitFileState":
				status.Disabled = value == "disabled"
			case "FragmentPath":
				if status.File == "" {
					status.File = value
				}
			case "SourcePath":
				if value != "" {
					status.File = value
				}
			}
		}
		statuses[units[i]] = status
	}
	return statuses, nil
}
