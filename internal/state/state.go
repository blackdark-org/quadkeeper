// Package state keeps what an instance knows about its components.
package state

import (
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

type Status string

const (
	Ready       Status = "ready"
	Unconfirmed Status = "unconfirmed"
	Pending     Status = "pending"
	RolledBack  Status = "rolled back"
	Held        Status = "held"
	Suspended   Status = "suspended"

	// Removed, RunsFail and RunsWork only appear in a Change.
	Removed  Status = "removed"
	RunsFail Status = "runs fail"
	RunsWork Status = "runs work"
)

// Installation is a version that was put on the host.
type Installation struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	// Passed is the result of the last check.
	Passed bool `json:"passed"`
	// Files are the paths inside the component, including the drop-ins that pin images.
	Files  []string          `json:"files"`
	Units  []component.Unit  `json:"units"`
	Images map[string]string `json:"images,omitempty"`
	// CheckedAt is when the first check passed, Boot identifies the boot it passed in, and Restarts holds systemd's
	// restart counters at that time.
	CheckedAt time.Time      `json:"checked_at,omitzero"`
	Boot      string         `json:"boot,omitempty"`
	Restarts  map[string]int `json:"restarts,omitempty"`
}

// Component holds the facts its status follows from.
type Component struct {
	Wanted    string             `json:"wanted"`
	Settings  component.Settings `json:"settings"`
	Installed *Installation      `json:"installed,omitempty"`
	LastGood  *Installation      `json:"last_good,omitempty"`
	Failed    string             `json:"failed,omitempty"`
	// Failure is why the failed version failed.
	Failure   string `json:"failure,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
	// Changing, Removing and Restarting say what a run is doing. They are still set when that run was interrupted.
	Changing   *Installation `json:"changing,omitempty"`
	Removing   bool          `json:"removing,omitempty"`
	Restarting []string      `json:"restarting,omitempty"`
	// Displaced are units of other components that ran before this change and may be stopped by it.
	Displaced []string `json:"displaced,omitempty"`
	// Recreate is set when someone allowed this update to replace networks.
	Recreate bool `json:"recreate,omitempty"`
	// History holds the latest updates, oldest first, and Counts all of them.
	History []Record `json:"history,omitempty"`
	Counts  Counts   `json:"counts"`
	// Reported is what the last run found.
	Reported *Condition `json:"reported,omitempty"`
	// Reason is why the wanted version is pending.
	Reason string `json:"reason,omitempty"`
}

// Result is what happened to a version.
type Result string

const (
	Installed      Result = "installed"
	Confirmed      Result = "confirmed"
	Failed         Result = "failed"
	WentBack       Result = "rolled back"
	RollbackFailed Result = "rollback failed"
)

type Record struct {
	Time    time.Time `json:"time"`
	Result  Result    `json:"result"`
	Version string    `json:"version"`
	Commit  string    `json:"commit"`
	Reason  string    `json:"reason,omitempty"`
}

type Counts struct {
	Updates   int `json:"updates"`
	Failures  int `json:"failures"`
	Rollbacks int `json:"rollbacks"`
}

const maxHistory = 20

func (c *Component) Record(r Record) {
	c.History = append(c.History, r)
	c.History = c.History[max(0, len(c.History)-maxHistory):]
	switch r.Result {
	case Installed:
		c.Counts.Updates++
	case Failed:
		c.Counts.Failures++
	case WentBack, RollbackFailed:
		c.Counts.Rollbacks++
	}
}

// Condition is what someone who looks after the host wants to know about a component.
type Condition struct {
	Status Status `json:"state"`
	// Wanted and Commit say which version the status is about.
	Wanted string `json:"wanted"`
	Commit string `json:"commit"`
	Reason string `json:"reason,omitempty"`
	// Problems are services that do not work, whatever the status is.
	Problems []string `json:"problems,omitempty"`
}

// Same ignores the reason, because messages of other programs can differ every time, and the commit, because most
// commits do not change the component.
func (c Condition) Same(other Condition) bool {
	return c.Status == other.Status && c.Wanted == other.Wanted && slices.Equal(c.Problems, other.Problems)
}

func (c Condition) NeedsAttention() bool {
	switch c.Status {
	case Pending, RolledBack, Held, RunsFail:
		return true
	case Suspended:
		return false
	default:
		return len(c.Problems) > 0
	}
}

// Change is a new condition of a component, or of the runs themselves if Component is empty.
type Change struct {
	Time      time.Time `json:"time"`
	Component string    `json:"component,omitempty"`
	// Previous is nil for a new component.
	Previous *Condition `json:"previous,omitempty"`
	Now      Condition  `json:"now"`
}

func (c Change) IsRecovery() bool {
	return c.Previous != nil && c.Previous.NeedsAttention() && !c.Now.NeedsAttention()
}

// Queue adds a change to those that wait to be sent. It replaces the earlier ones of the same component.
func Queue(waiting []Change, change Change) []Change {
	waiting = slices.Clone(waiting)
	for i := len(waiting) - 1; i >= 0; i-- {
		if waiting[i].Component != change.Component {
			continue
		}
		// Trouble that is over must stay visible, or nobody learns about the recovery.
		if change.Previous == nil || !change.Previous.NeedsAttention() {
			change.Previous = waiting[i].Previous
		}
		waiting = slices.Delete(waiting, i, i+1)
	}
	return append(waiting, change)
}

// Status follows the table in docs/design.md, "Component states".
func (c Component) Status() Status {
	installed := c.Installed != nil && c.Installed.Passed
	lastGood := installed && c.Confirmed()
	switch {
	case c.Suspended:
		return Suspended
	case c.Failed != "" && c.Wanted == c.Failed && lastGood && c.Installed.Version != c.Failed:
		return RolledBack
	case c.Failed != "" && c.Wanted == c.Failed:
		return Held
	case c.Changing != nil:
		return Pending
	case installed && c.Wanted == c.Installed.Version && lastGood:
		return Ready
	case installed && c.Wanted == c.Installed.Version:
		return Unconfirmed
	default:
		return Pending
	}
}

// Want records the version Git describes now.
func (c *Component) Want(version string) {
	c.Wanted = version
	c.Reason = ""
	c.ForgetFailure()
}

// ForgetFailure clears what is left of a failed version once another one works.
func (c *Component) ForgetFailure() {
	if s := c.Status(); s == Ready || s == Unconfirmed {
		c.Failed, c.Failure = "", ""
	}
}

// Explain returns why the component needs attention, if it does.
func (c Component) Explain() string {
	if s := c.Status(); s == RolledBack || s == Held {
		return c.Failure
	}
	return c.Reason
}

// Confirmed tells whether the installed version is the last good one.
func (c Component) Confirmed() bool {
	return c.Installed != nil && c.LastGood != nil && c.Installed.Version == c.LastGood.Version
}

// Owned returns every version that may still have files on the host or be needed for a rollback.
func (c Component) Owned() []*Installation {
	var owned []*Installation
	for _, i := range []*Installation{c.Installed, c.LastGood, c.Changing} {
		if i != nil {
			owned = append(owned, i)
		}
	}
	return owned
}
