package reconcile

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/notify"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// maxUnsent bounds the changes that wait for a notification service that does not answer.
const maxUnsent = 100

// maxRefusals is how often changes are sent when only some of the receivers get them. Every attempt repeats the
// message for the others.
const maxRefusals = 3

// fetchPatience is how long fetching may fail before that is worth a message.
const fetchPatience = time.Hour

func (p *run) log(name, message string, details ...any) {
	if name != "" {
		details = append([]any{"component", name}, details...)
	}
	p.Log.Info(message, details...)
}

// record notes what happened to a version. The caller saves the state.
func (p *run) record(name string, result state.Result, i *state.Installation, reason string) {
	p.state.Components[name].Record(state.Record{Time: p.Now(), Result: result, Version: i.Version, Commit: i.Commit, Reason: reason})
	details := []any{"version", i.Version, "commit", i.Commit}
	if reason != "" {
		details = append(details, "reason", reason)
	}
	p.log(name, string(result), details...)
}

// reportComponents announces every component whose condition is not what the last run found.
func (p *run) reportComponents(ctx context.Context) error {
	status, err := p.describe(ctx, p.state)
	if err != nil {
		return err
	}
	for _, c := range status.Components {
		facts := p.state.Components[c.Name]
		now := state.Condition{Status: c.State, Wanted: facts.Wanted, Commit: p.commit, Reason: c.Reason, Problems: c.Problems()}
		if facts.Reported != nil && facts.Reported.Same(now) {
			continue
		}
		p.announce(state.Change{Time: p.Now(), Component: c.Name, Previous: facts.Reported, Now: now})
		facts.Reported = &now
	}
	return nil
}

func (p *run) reportRemoval(name string) {
	p.announce(state.Change{
		Time: p.Now(), Component: name, Previous: p.state.Components[name].Reported,
		Now: state.Condition{Status: state.Removed, Commit: p.commit},
	})
}

// reportRuns announces when runs begin to fail and when they work again.
func (p *run) reportRuns() {
	reason := strings.Join(p.state.Errors, "; ")
	switch {
	case p.state.FetchError == "":
		p.state.FetchFailsSince = time.Time{}
	case p.state.FetchFailsSince.IsZero():
		p.state.FetchFailsSince = p.Now()
	case reason == "" && p.Now().Sub(p.state.FetchFailsSince) >= fetchPatience:
		reason = "the repository cannot be fetched: " + p.state.FetchError
	}
	fails := reason != ""
	if fails == p.state.RunsFail {
		return
	}
	p.state.RunsFail = fails
	works, broken := state.Condition{Status: state.RunsWork}, state.Condition{Status: state.RunsFail, Reason: reason}
	if fails {
		p.announce(state.Change{Time: p.Now(), Previous: &works, Now: broken})
	} else {
		p.announce(state.Change{Time: p.Now(), Previous: &broken, Now: works})
	}
}

func (p *run) announce(change state.Change) {
	details := []any{"state", change.Now.Status}
	if change.Previous != nil {
		details = append(details, "previous", change.Previous.Status)
	}
	if change.Now.Commit != "" {
		details = append(details, "commit", change.Now.Commit)
	}
	if change.Now.Reason != "" {
		details = append(details, "reason", change.Now.Reason)
	}
	if len(change.Now.Problems) > 0 {
		details = append(details, "problems", change.Now.Problems)
	}
	p.log(change.Component, "state changed", details...)
	if p.Notify != nil {
		p.state.Unsent = append(p.state.Unsent, change)
		p.state.Unsent = p.state.Unsent[max(0, len(p.state.Unsent)-maxUnsent):]
	}
}

// notify sends what is waiting. It runs after everything is saved, so a problem here only delays the message.
func (p *run) notify(ctx context.Context) error {
	if p.Notify == nil || len(p.state.Unsent) == 0 {
		return nil
	}
	err := p.Notify(ctx, p.state.Unsent)
	if errors.Is(err, notify.ErrPartly) {
		p.state.Refusals++
	}
	switch {
	case err != nil && p.state.Refusals < maxRefusals:
		p.Log.Warn("notification not sent, the next run tries again", "reason", err.Error())
	case err != nil:
		p.Log.Error("notification given up", "reason", err.Error())
		p.state.Unsent, p.state.Refusals = nil, 0
	default:
		p.state.Unsent, p.state.Refusals = nil, 0
	}
	return p.save()
}

// History is the record of one component.
type History struct {
	Component string `json:"component"`
	state.Record
}

// History returns the recent updates of one component, or of all if name is empty, oldest first.
func (r *Runner) History(name string) ([]History, error) {
	st, err := state.Store{Dir: r.Paths.State}.Load(r.User)
	if err != nil {
		return nil, err
	}
	all := []History{}
	for _, component := range slices.Sorted(maps.Keys(st.Components)) {
		if name != "" && component != name {
			continue
		}
		for _, record := range st.Components[component].History {
			all = append(all, History{component, record})
		}
	}
	slices.SortStableFunc(all, func(a, b History) int { return a.Time.Compare(b.Time) })
	return all, nil
}
