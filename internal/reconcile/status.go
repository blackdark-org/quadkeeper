package reconcile

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/state"
)

type Status struct {
	User       string            `json:"user"`
	Commit     string            `json:"commit"`
	FetchError string            `json:"fetch_error,omitempty"`
	LastRun    time.Time         `json:"last_run,omitzero"`
	Components []ComponentStatus `json:"components"`
}

type ComponentStatus struct {
	Name     string          `json:"name"`
	State    state.Status    `json:"state"`
	Version  string          `json:"version,omitempty"`
	Commit   string          `json:"commit,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Services []ServiceStatus `json:"services"`
}

type ServiceStatus struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

// NeedsAttention tells whether something is not as Git describes it.
func (s Status) NeedsAttention() bool {
	return s.FetchError != "" || slices.ContainsFunc(s.Components, func(c ComponentStatus) bool {
		if c.State == state.Suspended {
			return false
		}
		return c.State != state.Ready && c.State != state.Unconfirmed ||
			slices.ContainsFunc(c.Services, func(s ServiceStatus) bool { return !s.Running })
	})
}

func (r *Runner) Status(ctx context.Context) (Status, error) {
	st, err := state.Store{Dir: r.Paths.State}.Load(r.User)
	if err != nil {
		return Status{}, err
	}
	status := Status{User: st.User, Commit: st.Commit, FetchError: st.FetchError, LastRun: st.LastRun, Components: []ComponentStatus{}}
	var names []string
	for _, facts := range st.Components {
		if facts.Installed == nil {
			continue
		}
		for _, u := range facts.Installed.Units {
			if u.Run {
				names = append(names, u.Name)
			}
		}
	}
	units, err := r.Systemd.Show(ctx, names...)
	if err != nil {
		return Status{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(st.Components)) {
		facts := st.Components[name]
		c := ComponentStatus{Name: name, State: facts.Status(), Reason: facts.Explain(), Services: []ServiceStatus{}}
		if facts.Installed != nil {
			c.Version, c.Commit = facts.Installed.Version, facts.Installed.Commit
			for _, u := range facts.Installed.Units {
				if u.Run {
					c.Services = append(c.Services, ServiceStatus{u.Name, units[u.Name].Active == "active"})
				}
			}
		}
		status.Components = append(status.Components, c)
	}
	return status, nil
}
