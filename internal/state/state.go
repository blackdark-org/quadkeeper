// Package state keeps what an instance knows about its components.
package state

import (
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
	// Reason is why the wanted version is pending.
	Reason string `json:"reason,omitempty"`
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
