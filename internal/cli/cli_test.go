package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestPrintStatus(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	lastRun := now.Add(-5 * time.Minute)
	components := []reconcile.ComponentStatus{
		{Name: "db", State: state.Ready, Commit: "fedcba9876543210", Services: []reconcile.ServiceStatus{{Name: "db.service", Running: true}}},
		{Name: "web", State: state.Pending, Reason: "image x: not found", Services: []reconcile.ServiceStatus{{Name: "web.service"}}},
	}
	table := `
COMPONENT  STATE    RUNNING  REASON
db         ready    1/1      
web        pending  0/1      image x: not found
`
	for name, test := range map[string]struct {
		status reconcile.Status
		want   string
	}{
		"components": {
			reconcile.Status{LastRun: lastRun, Commit: "0123456789abcdef", Components: components},
			"Last run:         5 minutes ago\nLast commit seen: 01234567\n" + table,
		},
		"errors": {
			reconcile.Status{LastRun: lastRun, Commit: "0123456789abcdef", FetchError: "no route", Errors: []string{"a", "b"}, Components: components},
			"Last run:         5 minutes ago\nLast commit seen: 01234567\nThe repository could not be fetched: no route\n" +
				"The last run had an error: a\nThe last run had an error: b\n" + table,
		},
		"no commit": {
			reconcile.Status{LastRun: lastRun, Errors: []string{"a"}},
			"Last run:         5 minutes ago\nThe last run had an error: a\n\nno components\n",
		},
		"before the first run": {reconcile.Status{}, "No run has finished yet\n"},
		"during the first run": {reconcile.Status{Commit: "0123456789abcdef", Components: components}, "No run has finished yet\n" + table},
	} {
		var out strings.Builder
		if err := printStatus(&out, test.status, now); err != nil || out.String() != test.want {
			t.Errorf("%s: got %v\n%s\nwant\n%s", name, err, out.String(), test.want)
		}
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Hour:          "just now",
		59 * time.Second:    "just now",
		time.Minute:         "1 minute ago",
		59 * time.Minute:    "59 minutes ago",
		time.Hour:           "1 hour ago",
		23 * time.Hour:      "23 hours ago",
		24 * time.Hour:      "1 day ago",
		21 * 24 * time.Hour: "21 days ago",
	} {
		if got := age(d); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}

func TestWrongUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"run", "--nope"}, {"status", "extra"}} {
		var stderr strings.Builder
		if code := Main(t.Context(), args, &strings.Builder{}, &stderr); code != exitUsage || stderr.Len() == 0 {
			t.Errorf("%q: exit code %d, message %q", args, code, stderr.String())
		}
	}
}
