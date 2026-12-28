package reconcile_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

var (
	v1 = repo{"web/web.container": container("app:1"), "web/conf": "1", "db/db.container": container("db:1")}
	v2 = v1.with(repo{"web/web.container": container("app:2")})
)

const hold = "on_failure = \"hold\"\n"

// confirmed returns a world in which v1 is the last good version and app:2 behaves as given.
func confirmed(t *testing.T, app2 hosttest.Behaviour) *world {
	w := newWorld(t)
	if app2 != (hosttest.Behaviour{}) {
		w.host.Behaviours["sha256:app2"] = app2
	}
	w.apply(v1)
	w.confirm(v1)
	w.expectState("web", state.Ready, "")
	return w
}

func (w *world) expectRuns(unit, text string) {
	w.Helper()
	if !w.host.Active(unit) || !strings.Contains(w.host.Running(unit), text) {
		w.Errorf("%s active: %t, runs %q, want %q", unit, w.host.Active(unit), w.host.Running(unit), text)
	}
}

func TestFailedFirstCheckRollsBackInTheSameRun(t *testing.T) {
	t.Parallel()
	const second = time.Second
	tests := map[string]struct {
		app2   hosttest.Behaviour
		image  string // extra lines for the unit
		reason string
		within time.Duration
	}{
		"crash":                        {hosttest.Behaviour{Crashes: true}, "", "web.service failed", second},
		"crash within the settle time": {hosttest.Behaviour{Crashes: true, CrashesAfter: 3 * second}, "", "web.service failed", 4 * second},
		"crash loop with a long delay": {hosttest.Behaviour{Crashes: true, Restarts: true, RestartDelay: 10 * second}, "", "restarted by systemd", second},
		"crash loop up to the limit":   {hosttest.Behaviour{Crashes: true, Restarts: true, RestartDelay: second / 10, RestartLimit: 5}, "", "web.service", 2 * second},
		"unhealthy":                    {hosttest.Behaviour{Health: host.Unhealthy, HealthAfter: 6 * second}, "HealthCmd=x", "is unhealthy", 7 * second},
		"unhealthy with Notify":        {hosttest.Behaviour{Health: host.Unhealthy, HealthAfter: 6 * second, NotifyHealthy: true}, "HealthCmd=x", "is unhealthy", 7 * second},
		"crash loop with healthcheck":  {hosttest.Behaviour{Crashes: true, Restarts: true, RestartDelay: 10 * second}, "HealthCmd=x", "not ready within 5m0s", 301 * second},
		"never starts":                 {hosttest.Behaviour{Hangs: true}, "", "not ready within 5m0s", 301 * second},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := confirmed(t, test.app2)
			begin := w.host.Now()
			w.apply(v1.with(repo{"web/web.container": container("app:2", test.image), "web/conf": "2", "db/db.container": container("db:1", "Exec=new")}))

			w.expectState("web", state.RolledBack, test.reason)
			w.expectRuns("web.service", "@sha256:app1")
			w.expectFile(w.quadletFile("web/conf"), "1")
			w.expectRuns("db.service", "Exec=new")
			// db and the rollback each take the settle time.
			if took := w.host.Now().Sub(begin) - 2*6*second; took > test.within {
				t.Errorf("the failure was noticed only after %s", took)
			}

			starts := w.host.Starts("web.service")
			w.confirm(v2.with(repo{"web/web.container": container("app:2", test.image), "web/conf": "2", "db/db.container": container("db:1", "Exec=new")}))
			w.expectStarts(map[string]int{"web.service": starts}) // not tried again
		})
	}
}

func TestHealthcheckDecidesWhenItExists(t *testing.T) {
	t.Parallel()
	slow := hosttest.Behaviour{Health: host.Healthy, HealthAfter: time.Minute}
	t.Run("in the image", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, slow)
		w.host.Healthchecks["sha256:app2"] = true
		begin := w.host.Now()
		w.apply(v2)
		w.expectState("web", state.Unconfirmed, "")
		if w.host.Now().Sub(begin) < time.Minute {
			t.Error("the run did not wait for the healthcheck")
		}
	})
	t.Run("turned off in the unit", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, hosttest.Behaviour{})
		w.host.Healthchecks["sha256:app2"] = true
		w.apply(v1.with(repo{"web/web.container": container("app:2", "HealthCmd=none")}))
		w.expectState("web", state.Unconfirmed, "")
	})
}

func TestSettings(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Hangs: true}
	r := repo{"web/web.container": container("app:1"), "web/component.toml": "[health]\nsettle = \"1s\"\ntimeout = \"20s\"\n"}
	w.apply(r)
	w.expectState("web", state.Held, "within 20s")
	w.apply(r.with(repo{"web/component.toml": "[health]\ntimeout = \"30s\"\n"}))
	w.expectState("web", state.Held, "within 20s")
	w.expectStarts(map[string]int{"web.service": 1})

	for content, reason := range map[string]string{
		"on_failur = \"hold\"":               "unknown key on_failur",
		"on_failure = \"ignore\"":            "expected rollback or hold",
		"[health]\nsettle = \"soon\"":        "component.toml",
		"[health]\nsettle = \"-1s\"":         "negative",
		"[health]\ntimeout = \"2s\"":         "longer than settle",
		"[healt]\ntimeout = \"2s\"":          "unknown key",
		"[health]\nconfirm_after = [\"1s\"]": "component.toml",
	} {
		w.apply(repo{"other/x.service": "[Service]\nExecStart=/x\n", "other/component.toml": content, "web/web.container": container("app:1")})
		w.expectState("other", state.Pending, reason)
	}
}

func TestHoldKeepsTheFailedVersion(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Health: host.Unhealthy})
	bad := v1.with(repo{"web/web.container": container("app:2", "HealthCmd=x"), "web/component.toml": hold})
	w.apply(bad)
	w.expectState("web", state.Held, "is unhealthy")
	w.expectRuns("web.service", "@sha256:app2")

	w.apply(bad.with(repo{"web/web.container": "[Container]\nNope=1\n"}))
	w.expectState("web", state.Pending, "unsupported key")
	w.apply(bad)
	w.expectState("web", state.Held, "is unhealthy")
	w.expectStarts(map[string]int{"web.service": 2})

	w.apply(v1)
	w.expectState("web", state.Ready, "")
	w.expectRuns("web.service", "@sha256:app1")
}

func TestRevertAfterRollbackNeedsNoRestart(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true})
	w.apply(v2)
	w.expectState("web", state.RolledBack, "failed")
	starts := w.host.Starts("web.service")
	w.apply(v1)
	w.expectState("web", state.Ready, "")
	w.expectStarts(map[string]int{"web.service": starts})
}

func TestFailedRollbackIsHeld(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true})
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Crashes: true}
	w.apply(v2)
	w.expectState("web", state.Held, "rollback failed: web.service failed")
	w.expectState("db", state.Ready, "")
	starts := w.host.Starts("web.service")
	w.apply(v2)
	w.expectStarts(map[string]int{"web.service": starts})

	delete(w.host.Behaviours, "sha256:app1")
	w.apply(v1)
	w.expectState("web", state.Ready, "")
	w.expectRuns("web.service", "@sha256:app1")
}

func TestRollbackRunsTheOldImageAfterItsTagMoved(t *testing.T) {
	t.Parallel()
	r := v1.with(repo{"web/web.container": container("app:1", "Exec=old")})
	for name, deleted := range map[string]bool{"image on the host": false, "image deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.host.Behaviours["Exec=bad"] = hosttest.Behaviour{Crashes: true}
			w.apply(r)
			w.confirm(r)
			w.host.Registry["reg.example/app:1"] = "sha256:moved"
			w.host.Registry["reg.example/app:old"] = "sha256:app1"
			if deleted {
				delete(w.host.Local, "reg.example/app:1")
			}
			w.apply(r.with(repo{"web/web.container": container("app:2", "Exec=bad")}))
			w.expectState("web", state.RolledBack, "failed")
			w.expectRuns("web.service", "@sha256:app1")
			if len(w.host.Pulls) != map[bool]int{false: 3, true: 4}[deleted] {
				t.Errorf("downloads: %v", w.host.Pulls)
			}
		})
	}
}

func TestStartLimitDoesNotStopUpdates(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for n := range 8 {
		w.apply(repo{"web/web.container": container("app:1", "Exec="+fmt.Sprint(n)), "web/component.toml": "[health]\nsettle = \"0s\"\n"})
		w.expectState("web", state.Unconfirmed, "")
	}
}

// A reload gives a crashed service the RestartSec of the next version, so systemd may start it before quadkeeper does.
func TestAutomaticRestartDuringAChangeIsNotBlamedOnTheNextVersion(t *testing.T) {
	t.Parallel()
	for _, crashDelay := range []time.Duration{50 * time.Millisecond, 10 * time.Second} {
		t.Run(crashDelay.String(), func(t *testing.T) {
			t.Parallel()
			for delay := time.Duration(0); delay < 400*time.Millisecond; delay += 10 * time.Millisecond {
				loop := hosttest.Behaviour{Crashes: true, CrashesAfter: 30 * time.Millisecond, Restarts: true, RestartDelay: crashDelay}
				good := hosttest.Behaviour{RestartDelay: delay}

				w := confirmed(t, loop)
				w.host.Behaviours["sha256:app1"] = good
				w.apply(v2)
				if got := w.status("web"); got.State != state.RolledBack {
					t.Errorf("rollback, delay %s: %s %s", delay, got.State, got.Reason)
				}

				w = confirmed(t, good)
				w.host.Behaviours["sha256:app1"] = loop
				w.must(w.host.Restart(t.Context(), "web.service"))
				_, err := w.host.Show(t.Context(), "web.service")
				w.must(err)
				w.host.Sleep(50 * time.Millisecond)
				w.apply(v2)
				if got := w.status("web"); got.State != state.Unconfirmed {
					t.Errorf("update, delay %s: %s %s", delay, got.State, got.Reason)
				}
			}
		})
	}
}

func TestFailedVersionThatStopsSlowlyIsStillRolledBack(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Health: host.Unhealthy, NotifyHealthy: true, StopTakes: 45 * time.Second})
	short := repo{"web/component.toml": "[health]\ntimeout = \"20s\"\n"}
	w.apply(v1.with(short).with(repo{"web/web.container": container("app:2", "HealthCmd=x")}))
	w.expectState("web", state.RolledBack, "is unhealthy")
	w.expectRuns("web.service", "@sha256:app1")

	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{StopTakes: time.Hour}
	delete(w.host.Behaviours, "sha256:app2")
	w.apply(v1.with(repo{"web/web.container": container("app:2", "Exec=new")}))
	w.expectState("web", state.Held, "did not stop within 10m0s; rollback failed: web.service did not stop within 10m0s")
}

func TestVersionThatStopsSlowlyLeavesTheNextOneItsTime(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{StopTakes: 45 * time.Second}
	w.apply(v2.with(repo{"web/component.toml": "[health]\ntimeout = \"20s\"\n"}))
	w.expectState("web", state.Unconfirmed, "")
	w.expectRuns("web.service", "@sha256:app2")
}

func TestReinstallThatFailsIsHeldAndNotRepeated(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true})
	w.apply(v2.with(repo{"web/component.toml": hold}))
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Crashes: true}
	w.apply(v1)
	w.expectState("web", state.Held, "web.service failed")
	starts := w.host.Starts("web.service")
	w.apply(v1)
	w.expectStarts(map[string]int{"web.service": starts})
}

func TestRetry(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true})
	if err := w.runner.Retry(t.Context(), "web"); err == nil {
		t.Error("a ready component was retried")
	}
	w.apply(v2)
	delete(w.host.Behaviours, "sha256:app2")
	w.apply(v2)
	w.expectState("web", state.RolledBack, "failed")
	if err := w.runner.Retry(t.Context(), "web"); err != nil {
		t.Fatal(err)
	}
	w.apply(v2)
	w.expectState("web", state.Unconfirmed, "")
	w.expectRuns("web.service", "@sha256:app2")
}

func TestRetryRestartsServicesThatRunButAreUnhealthy(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Health: host.Unhealthy})
	bad := v1.with(repo{"web/web.container": container("app:2", "HealthCmd=x"), "web/component.toml": hold})
	w.apply(bad)
	starts := w.host.Starts("web.service")
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Health: host.Healthy}
	w.must(w.runner.Retry(t.Context(), "web"))
	w.apply(bad)
	w.expectState("web", state.Unconfirmed, "")
	w.expectStarts(map[string]int{"web.service": starts + 1})
}

func TestErrorInOneComponentDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	w.breakSavedVersions("db")
	expectError := func(r repo) {
		t.Helper()
		if err := w.try(r, options{}); err == nil || !strings.Contains(err.Error(), "component db") {
			t.Errorf("got %v", err)
		}
	}
	w.must(os.Remove(w.quadletFile("web/conf")))
	expectError(v1)
	w.expectFile(w.quadletFile("web/conf"), "1")
	expectError(v2.with(repo{"db/db.container": container("db:1", "Exec=new")}))
	w.expectRuns("web.service", "@sha256:app2")
}

// tryStopped tells the run to stop at its nth change, as systemctl stop does.
func (w *world) tryStopped(n int, r repo) (finished bool) {
	w.Helper()
	ctx, stop := context.WithCancel(w.Context())
	defer stop()
	steps := 0
	step := func(string) {
		if steps == n {
			stop()
		}
		steps++
	}
	w.ctx, w.runner.Step, w.host.BeforeChange = ctx, step, step
	_ = w.try(r, options{})
	w.ctx, w.runner.Step, w.host.BeforeChange = w.Context(), nil, nil
	return steps <= n
}

func TestStoppedRepairStillRestartsTheService(t *testing.T) {
	t.Parallel()
	r := v1.with(repo{"web/web.container": container("app:1", "Volume=./conf:/c")})
	for n := 0; ; n++ {
		w := installed(t, r)
		w.must(os.WriteFile(w.quadletFile("web/conf"), []byte("edited"), 0o644))
		finished := w.tryStopped(n, r)
		w.apply(r)
		w.expectState("web", state.Ready, "")
		w.expectFile(w.quadletFile("web/conf"), "1")
		if w.host.Starts("web.service") < 2 {
			t.Errorf("stopped at change %d: web still uses the edited file", n)
		}
		if finished {
			return
		}
	}
}

func TestStoppedRunBlamesNoVersion(t *testing.T) {
	t.Parallel()
	next := v2.with(repo{"web/extra.service": "[Service]\nExecStart=/x\n[Install]\nWantedBy=default.target\n", "web/conf": "2"})
	for n := 0; ; n++ {
		w := confirmed(t, hosttest.Behaviour{})
		if finished := w.tryStopped(n, next); finished {
			break
		}
		w.apply(next)
		w.expectState("web", state.Unconfirmed, "")
		w.expectRuns("web.service", "@sha256:app2")
		if counts := w.status("web").Counts; counts.Failures+counts.Rollbacks > 0 {
			t.Fatalf("stopped at change %d: counted %+v", n, counts)
		}
	}
}
