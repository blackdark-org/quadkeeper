package metrics

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestWrite(t *testing.T) {
	status := reconcile.Status{
		User: "root", LastRun: time.Unix(1700000000, 0), Duration: 1500 * time.Millisecond, FetchError: "timeout", Unsent: 2,
		Components: []reconcile.ComponentStatus{{
			Name: "web", State: state.RolledBack, Counts: state.Counts{Updates: 3, Failures: 2, Rollbacks: 1},
			Services: []reconcile.ServiceStatus{{Name: "web.service", Running: true}, {Name: `web-a\x2db.service`, Problem: "is not running"}},
		}},
	}
	var got strings.Builder
	if err := Write(&got, status, "v1"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# HELP quadkeeper_build_info The version of quadkeeper.\n# TYPE quadkeeper_build_info gauge\n" + `quadkeeper_build_info{user="root",version="v1"} 1`,
		`quadkeeper_last_run_timestamp_seconds{user="root"} 1700000000`,
		`quadkeeper_last_run_duration_seconds{user="root"} 1.5`,
		`quadkeeper_last_run_success{user="root"} 1`,
		`quadkeeper_fetch_success{user="root"} 0`,
		`quadkeeper_notifications_pending{user="root"} 2`,
		`quadkeeper_component_state{user="root",component="web",state="ready"} 0`,
		`quadkeeper_component_state{user="root",component="web",state="rolled back"} 1`,
		`quadkeeper_service_up{user="root",component="web",service="web.service"} 1`,
		`quadkeeper_service_up{user="root",component="web",service="web-a\\x2db.service"} 0`,
		"# TYPE quadkeeper_updates_total counter\n" + `quadkeeper_updates_total{user="root",component="web"} 3`,
		`quadkeeper_update_failures_total{user="root",component="web"} 2`,
		`quadkeeper_rollbacks_total{user="root",component="web"} 1`,
	} {
		if !strings.Contains(got.String(), want+"\n") {
			t.Errorf("missing:\n%s", want)
		}
	}
	if t.Failed() {
		t.Log(got.String())
	}
}

func TestDashboardAndAlertsUseExistingMetrics(t *testing.T) {
	var written strings.Builder
	if err := Write(&written, reconcile.Status{LastRun: time.Unix(1, 0)}, "v1"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"grafana-dashboard.json", "alerts.yml"} {
		data, err := os.ReadFile(filepath.Join("../../packaging/monitoring", name))
		if err != nil {
			t.Fatal(err)
		}
		used := regexp.MustCompile(`quadkeeper_[a-z_]+`).FindAllString(string(data), -1)
		if len(used) == 0 {
			t.Errorf("%s uses no metrics", name)
		}
		for _, metric := range used {
			if !strings.Contains(written.String(), "# TYPE "+metric+" ") {
				t.Errorf("%s uses %s, which does not exist", name, metric)
			}
		}
	}
}
