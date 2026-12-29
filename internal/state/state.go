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

	Removed  Status = "removed"
	RunsFail Status = "runs fail"
	RunsWork Status = "runs work"
)

type Installation struct {
	Version   string            `json:"version"`
	Commit    string            `json:"commit"`
	Passed    bool              `json:"passed"`
	Files     []string          `json:"files"`
	Units     []component.Unit  `json:"units"`
	Images    map[string]string `json:"images,omitempty"`
	CheckedAt time.Time         `json:"checked_at,omitzero"`
	Boot      string            `json:"boot,omitempty"`
	Restarts  map[string]int    `json:"restarts,omitempty"`
}

func (i *Installation) RepeatFirstCheck() { i.Boot = "" }

type Component struct {
	Wanted     string             `json:"wanted"`
	Settings   component.Settings `json:"settings"`
	Installed  *Installation      `json:"installed,omitempty"`
	LastGood   *Installation      `json:"last_good,omitempty"`
	Failed     string             `json:"failed,omitempty"`
	Failure    string             `json:"failure,omitempty"`
	Suspended  bool               `json:"suspended,omitempty"`
	Changing   *Installation      `json:"changing,omitempty"`
	Removing   bool               `json:"removing,omitempty"`
	Restarting []string           `json:"restarting,omitempty"`
	Displaced  []string           `json:"displaced,omitempty"`
	Recreate   bool               `json:"recreate,omitempty"`
	History    []Record           `json:"history,omitempty"`
	Counts     Counts             `json:"counts"`
	Reported   *Condition         `json:"reported,omitempty"`
	Reason     string             `json:"reason,omitempty"`
}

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

type Condition struct {
	Status   Status   `json:"state"`
	Wanted   string   `json:"wanted"`
	Commit   string   `json:"commit"`
	Reason   string   `json:"reason,omitempty"`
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

type Change struct {
	Time      time.Time  `json:"time"`
	Component string     `json:"component,omitempty"`
	Previous  *Condition `json:"previous,omitempty"`
	Now       Condition  `json:"now"`
}

func (c Change) IsRecovery() bool {
	return c.Previous != nil && c.Previous.NeedsAttention() && !c.Now.NeedsAttention()
}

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

func (c *Component) Want(version string) {
	c.Wanted = version
	c.Reason = ""
	c.ForgetFailure()
}

func (c *Component) ForgetFailure() {
	if s := c.Status(); s == Ready || s == Unconfirmed {
		c.Failed, c.Failure = "", ""
	}
}

func (c Component) Explain() string {
	if s := c.Status(); s == RolledBack || s == Held {
		return c.Failure
	}
	return c.Reason
}

func (c Component) Confirmed() bool {
	return c.Installed != nil && c.LastGood != nil && c.Installed.Version == c.LastGood.Version
}

func (c Component) Owned() []*Installation {
	all := []*Installation{c.Installed, c.LastGood, c.Changing}
	return slices.DeleteFunc(all, func(i *Installation) bool { return i == nil })
}
