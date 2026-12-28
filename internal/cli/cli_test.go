package cli

import (
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestPrintStatus(t *testing.T) {
	var out strings.Builder
	err := printStatus(&out, reconcile.Status{Components: []reconcile.ComponentStatus{
		{Name: "db", State: state.Ready, Commit: "0123456789abcdef", Services: []reconcile.ServiceStatus{{Name: "db.service", Running: true}}},
		{Name: "web", State: state.Pending, Reason: "image x: not found", Services: []reconcile.ServiceStatus{{Name: "web.service"}}},
	}})
	want := []string{
		"COMPONENT STATE COMMIT RUNNING REASON",
		"db ready 01234567 1/1",
		"web pending 0/1 image x: not found",
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if err != nil || len(lines) != len(want) {
		t.Fatalf("got %q, %v", out.String(), err)
	}
	for i := range want {
		if got := strings.Join(strings.Fields(lines[i]), " "); got != want[i] {
			t.Errorf("got %q, want %q", got, want[i])
		}
	}
}

func TestWrongUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"run"}, {"run", "--nope"}, {"status", "extra"}} {
		var stderr strings.Builder
		if code := Main(t.Context(), args, &strings.Builder{}, &stderr); code != exitUsage || stderr.Len() == 0 {
			t.Errorf("%q: exit code %d, message %q", args, code, stderr.String())
		}
	}
}
