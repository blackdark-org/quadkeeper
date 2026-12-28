package state

import (
	"reflect"
	"testing"
)

func TestStatus(t *testing.T) {
	passed := func(v string) *Installation { return &Installation{Version: v, Passed: true} }
	broken := func(v string) *Installation { return &Installation{Version: v} }
	tests := map[string]struct {
		facts Component
		want  Status
	}{
		"first install not done yet":     {Component{Wanted: "1"}, Pending},
		"first install failed":           {Component{Wanted: "1", Installed: broken("1"), Failed: "1"}, Held},
		"first check passed":             {Component{Wanted: "1", Installed: passed("1")}, Unconfirmed},
		"confirmed":                      {Component{Wanted: "1", Installed: passed("1"), LastGood: passed("1")}, Ready},
		"new commit":                     {Component{Wanted: "2", Installed: passed("1"), LastGood: passed("1")}, Pending},
		"update passed":                  {Component{Wanted: "2", Installed: passed("2"), LastGood: passed("1")}, Unconfirmed},
		"rolled back":                    {Component{Wanted: "2", Installed: passed("1"), LastGood: passed("1"), Failed: "2"}, RolledBack},
		"held":                           {Component{Wanted: "2", Installed: broken("2"), LastGood: passed("1"), Failed: "2"}, Held},
		"rollback failed":                {Component{Wanted: "2", Installed: broken("1"), LastGood: passed("1"), Failed: "2"}, Held},
		"reverted after rollback":        {Component{Wanted: "1", Installed: passed("1"), LastGood: passed("1"), Failed: "2"}, Ready},
		"reverted after hold":            {Component{Wanted: "1", Installed: broken("2"), LastGood: passed("1"), Failed: "2"}, Pending},
		"reverted after failed rollback": {Component{Wanted: "1", Installed: broken("1"), LastGood: passed("1"), Failed: "2"}, Pending},
		"invalid commit on held":         {Component{Wanted: "3", Installed: broken("2"), LastGood: passed("1"), Failed: "2"}, Pending},
		"last good version failed when reinstalled": {Component{Wanted: "1", Installed: broken("1"), LastGood: passed("1"), Failed: "1"}, Held},
		"suspended wins": {Component{Wanted: "2", Installed: broken("2"), Failed: "2", Suspended: true}, Suspended},
		"interrupted reinstall of the same version": {Component{Wanted: "1", Installed: passed("1"), LastGood: passed("1"), Changing: passed("1")}, Pending},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := test.facts.Status(); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestFailedVersionIsForgottenOnceAnotherOneWorks(t *testing.T) {
	good := &Installation{Version: "1", Passed: true}
	c := Component{Wanted: "2", Installed: good, LastGood: good, Failed: "2"}

	c.Want("invalid")
	c.Want("2")
	if got := c.Status(); got != RolledBack {
		t.Errorf("an invalid commit in between led to %q, want %q", got, RolledBack)
	}

	c.Want("1")
	c.Want("2")
	if got := c.Status(); got != Pending {
		t.Errorf("after a working version in between: %q, want %q", got, Pending)
	}
}

func TestHistoryIsLimited(t *testing.T) {
	var c Component
	for range maxHistory + 5 {
		c.Record(Record{Result: Installed})
	}
	c.Record(Record{Result: Failed})
	if len(c.History) != maxHistory || c.History[maxHistory-1].Result != Failed || c.Counts.Updates != maxHistory+5 {
		t.Errorf("got %d records and %+v", len(c.History), c.Counts)
	}
}

// Version 0.2.0 saved every change of a component.
func TestQueueReplacesAllEarlierChangesOfAComponent(t *testing.T) {
	unconfirmed, rolledBack, ready := Condition{Status: Unconfirmed}, Condition{Status: RolledBack}, Condition{Status: Ready}
	db := Change{Component: "db", Now: ready}
	waiting := []Change{
		{Component: "web", Now: unconfirmed},
		{Component: "web", Previous: &unconfirmed, Now: rolledBack},
		db,
		{Component: "web", Previous: &rolledBack, Now: unconfirmed},
	}

	got := Queue(waiting, Change{Component: "web", Previous: &unconfirmed, Now: ready})

	if want := []Change{db, {Component: "web", Previous: &rolledBack, Now: ready}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
