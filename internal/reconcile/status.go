package reconcile

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

type Status struct {
	User string `json:"user"`
	// Commit is empty before the first run.
	Commit     string        `json:"commit"`
	FetchError string        `json:"fetch_error,omitempty"`
	LastRun    time.Time     `json:"last_run,omitzero"`
	Duration   time.Duration `json:"duration_ns"`
	// Errors are problems of the last run besides the states of components.
	Errors     []string          `json:"errors,omitempty"`
	Unsent     int               `json:"unsent_notifications"`
	Components []ComponentStatus `json:"components"`
}

type ComponentStatus struct {
	Name     string          `json:"name"`
	State    state.Status    `json:"state"`
	Version  string          `json:"version,omitempty"`
	Commit   string          `json:"commit,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Services []ServiceStatus `json:"services"`
	Counts   state.Counts    `json:"counts"`
}

type ServiceStatus struct {
	Name string `json:"name"`
	// IsJob is set for what only runs from time to time, for example a backup that a timer starts.
	IsJob   bool        `json:"job,omitempty"`
	Running bool        `json:"running"`
	Health  host.Health `json:"health,omitempty"`
	// Problem says what is wrong with the service, for example "is unhealthy".
	Problem string `json:"problem,omitempty"`
}

// Problems lists the services that do not work.
func (c ComponentStatus) Problems() []string {
	var problems []string
	for _, s := range c.Services {
		if s.Problem != "" {
			problems = append(problems, s.Name+" "+s.Problem)
		}
	}
	return problems
}

func (c ComponentStatus) NeedsAttention() bool {
	return state.Condition{Status: c.State, Problems: c.Problems()}.NeedsAttention()
}

// NeedsAttention tells whether something is not as Git describes it.
func (s Status) NeedsAttention() bool {
	return s.FetchError != "" || len(s.Errors) > 0 || slices.ContainsFunc(s.Components, ComponentStatus.NeedsAttention)
}

func (r *Runner) Status(ctx context.Context) (Status, error) {
	st, err := state.Store{Dir: r.Paths.State}.Load(r.User)
	if err != nil {
		return Status{}, err
	}
	return r.describe(ctx, st)
}

func (r *Runner) describe(ctx context.Context, st *state.State) (Status, error) {
	status := Status{
		User: st.User, Commit: st.Commit, FetchError: st.FetchError, LastRun: st.LastRun, Duration: st.Duration,
		Errors: st.Errors, Unsent: len(st.Unsent), Components: []ComponentStatus{},
	}
	var units []component.Unit
	for _, facts := range st.Components {
		if facts.Installed != nil {
			units = append(units, facts.Installed.Units...)
		}
	}
	statuses, health, err := r.observe(ctx, units)
	if err != nil {
		return Status{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(st.Components)) {
		facts := st.Components[name]
		c := ComponentStatus{Name: name, State: facts.Status(), Reason: facts.Explain(), Services: []ServiceStatus{}, Counts: facts.Counts}
		if facts.Installed != nil {
			c.Version, c.Commit = facts.Installed.Version, facts.Installed.Commit
			for _, u := range facts.Installed.Units {
				if !u.IsImage() {
					c.Services = append(c.Services, describeService(u, statuses[u.Name], health[u.Name]))
				}
			}
		}
		status.Components = append(status.Components, c)
	}
	return status, nil
}

func describeService(u component.Unit, s host.UnitStatus, health host.Health) ServiceStatus {
	service := ServiceStatus{Name: u.Name, IsJob: !u.Run, Running: s.Active == "active", Health: health}
	switch {
	case s.Active == "failed":
		service.Problem = "failed (" + s.Result + ")"
	case u.Run && !service.Running:
		service.Problem = "is not running"
	case health == host.Unhealthy:
		service.Problem = "is unhealthy"
	}
	return service
}
