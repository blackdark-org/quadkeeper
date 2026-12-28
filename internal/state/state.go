// Package state keeps what an instance knows about its components.
package state

import "github.com/blackdark-org/quadkeeper/internal/component"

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
}

// Component holds the facts its status follows from.
type Component struct {
	Wanted    string        `json:"wanted"`
	Installed *Installation `json:"installed,omitempty"`
	LastGood  *Installation `json:"last_good,omitempty"`
	Failed    string        `json:"failed,omitempty"`
	Suspended bool          `json:"suspended,omitempty"`
	// Changing is the version that a run is installing. It is still set when that run was interrupted.
	Changing *Installation `json:"changing,omitempty"`
	// Reason explains a status that needs attention.
	Reason string `json:"reason,omitempty"`
}

// Status follows the table in docs/design.md, "Component states".
func (c Component) Status() Status {
	installed := c.Installed != nil && c.Installed.Passed
	lastGood := installed && c.LastGood != nil && c.Installed.Version == c.LastGood.Version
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
	if s := c.Status(); s == Ready || s == Unconfirmed {
		c.Failed = ""
		c.Reason = ""
	}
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
