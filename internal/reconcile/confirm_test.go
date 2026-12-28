package reconcile_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestConfirmation(t *testing.T) {
	t.Parallel()
	const minute = time.Minute
	late := func(restarts bool) hosttest.Behaviour {
		return hosttest.Behaviour{Crashes: true, CrashesAfter: 20 * time.Second, Restarts: restarts}
	}
	tests := map[string]struct {
		app2   hosttest.Behaviour
		wait   time.Duration
		want   state.Status
		reason string
	}{
		"too early":              {hosttest.Behaviour{}, 9 * minute, state.Unconfirmed, ""},
		"old enough":             {hosttest.Behaviour{}, 10 * minute, state.Ready, ""},
		"crashed":                {late(false), minute, state.RolledBack, "web.service failed after"},
		"crashed and came back":  {late(true), minute, state.RolledBack, "web.service crashed after"},
		"crashed later than all": {late(true), 20 * minute, state.RolledBack, "web.service crashed after"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := confirmed(t, test.app2)
			w.apply(v2)
			w.expectState("web", state.Unconfirmed, "")
			w.host.Sleep(test.wait)
			w.apply(v2)
			w.expectState("web", test.want, test.reason)
			if test.want == state.RolledBack {
				w.expectRuns("web.service", "@sha256:app1")
			}
		})
	}
}

func TestBecomingUnhealthyRejects(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Health: host.Healthy})
	r := v1.with(repo{"web/web.container": container("app:2", "HealthCmd=x")})
	w.apply(r)
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Health: host.Unhealthy}
	w.apply(r)
	w.expectState("web", state.RolledBack, "became unhealthy")
}

func TestVersionIsNotConfirmedWhileItsHealthcheckIsStarting(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Health: host.Healthy, HealthAfter: time.Minute})
	r := v1.with(repo{"web/web.container": container("app:2", "HealthCmd=x")})
	w.apply(r)
	w.host.Sleep(10 * time.Minute)
	w.must(w.host.Restart(t.Context(), "web.service"))
	w.apply(r)
	w.expectState("web", state.Unconfirmed, "")
	w.host.Sleep(time.Minute)
	w.apply(r)
	w.expectState("web", state.Ready, "")
}

func TestNewCommitBeforeConfirmationKeepsTheLastGoodVersion(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	w.host.Behaviours["Exec=bad"] = hosttest.Behaviour{Crashes: true}
	w.apply(v2)
	w.apply(v1.with(repo{"web/web.container": container("app:2", "Exec=bad")}))
	w.expectState("web", state.RolledBack, "failed")
	w.expectRuns("web.service", "@sha256:app1")
}

func TestInstalledVersionIsJudgedWhileANewerOneIsPending(t *testing.T) {
	t.Parallel()
	newer := v2.with(repo{"web/x.kube": ""})
	t.Run("confirmed", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, hosttest.Behaviour{})
		w.apply(v2)
		w.confirm(newer)
		w.expectState("web", state.Pending, ".kube")
		w.apply(v2)
		w.expectState("web", state.Ready, "")
	})
	t.Run("rejected", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, hosttest.Behaviour{Crashes: true, CrashesAfter: 20 * time.Second})
		w.apply(v2)
		w.confirm(newer)
		w.expectState("web", state.Pending, ".kube")
		w.expectRuns("web.service", "@sha256:app1")
		w.apply(v2)
		w.expectState("web", state.RolledBack, "failed after")
	})
}

func TestFailureAfterConfirmationIsOnlyReported(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true, CrashesAfter: time.Hour})
	w.apply(v2)
	w.confirm(v2)
	w.host.Sleep(time.Hour)
	w.apply(v2)
	w.expectState("web", state.Ready, "")
	w.expectRuns("web.service", "@sha256:app2")
	w.expectStarts(map[string]int{"web.service": 3}) // v1, v2, and started once more after the crash
}

func TestRebootBeforeConfirmation(t *testing.T) {
	t.Parallel()
	for name, app2 := range map[string]hosttest.Behaviour{
		"services start normally":          {Restarts: true},
		"services restart during the boot": {Restarts: true, RestartDelay: 2 * time.Second, CrashesDuringBoot: 3},
		"services take long":               {Health: host.Healthy, HealthAfter: 2 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := confirmed(t, app2)
			w.host.Healthchecks["sha256:app2"] = app2.Health != ""
			w.apply(v2)
			w.host.Reboot()
			w.host.Sleep(time.Second)

			w.apply(v2)
			w.expectState("web", state.Unconfirmed, "")
			w.host.Reboot()
			w.killAt(0) // a run that is killed must not hide the reboot
			_ = w.tryKilled(v2)
			w.killAt(-1)
			w.confirm(v2)
			w.expectState("web", state.Unconfirmed, "") // the time counts from the reboot
			w.confirm(v2)
			w.expectState("web", state.Ready, "")
			w.expectRuns("web.service", "@sha256:app2")
		})
	}
	t.Run("broken after the reboot", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, hosttest.Behaviour{})
		w.apply(v2)
		w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
		w.host.Reboot()
		w.apply(v2)
		w.expectState("web", state.RolledBack, "failed")
	})
}

// A run is killed before every single change it makes. The next run has to reach the same result as an undisturbed one.
func TestKilledRunIsFinishedByTheNext(t *testing.T) {
	t.Parallel()
	changed := v2.with(repo{"web/conf": "2", "web/new.service": "[Service]\nExecStart=/x\n[Install]\nWantedBy=default.target\n"}).without("web/old")
	before := v1.with(repo{"web/old.container": container("app:1"), "web/old.timer": "[Timer]\nOnCalendar=daily\n[Install]\nWantedBy=timers.target\n"})
	bad := hosttest.Behaviour{Crashes: true}
	scenarios := map[string]struct {
		app2  hosttest.Behaviour
		after repo
		state state.Status
		runs  string
		conf  string
	}{
		"update":   {hosttest.Behaviour{}, changed, state.Unconfirmed, "@sha256:app2", "2"},
		"rollback": {bad, changed, state.RolledBack, "@sha256:app1", "1"},
		"hold":     {bad, changed.with(repo{"web/component.toml": hold}), state.Held, "", "2"},
		"removal":  {hosttest.Behaviour{}, before.without("web/"), "", "", ""},
	}
	for name, s := range scenarios {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for step := 0; ; step++ {
				finished := false
				t.Run(fmt.Sprint(step), func(t *testing.T) {
					w := newWorld(t)
					w.host.Behaviours["sha256:app2"] = s.app2
					w.apply(before)
					w.confirm(before)
					w.killAt(step)
					finished = w.tryKilled(s.after)
					w.killAt(-1)
					w.apply(s.after)

					if got := w.status("web").State; got != s.state {
						t.Errorf("state %q, want %q", got, s.state)
					}
					if s.runs != "" {
						w.expectRuns("web.service", s.runs)
					}
					w.expectFile(w.quadletFile("web/conf"), s.conf)
					isRolledBack := s.state == state.RolledBack
					if w.host.Active("old.timer") != isRolledBack || w.host.Enabled("old.timer") != isRolledBack || w.exists(w.unitFile("old.timer")) != isRolledBack {
						t.Error("the old timer is in the wrong state")
					}
					if isNew := s.conf == "2"; w.host.Enabled("new.service") != isNew || w.exists(w.unitFile("new.service")) != isNew {
						t.Error("the new service is in the wrong state")
					}
					w.expectStarts(map[string]int{"db.service": 1})
				})
				if finished {
					if step < 10 {
						t.Errorf("only %d steps", step)
					}
					return
				}
			}
		})
	}
}

func TestRemovalThatWasInterruptedAndReverted(t *testing.T) {
	t.Parallel()
	for step := 0; ; step++ {
		w := newWorld(t)
		w.apply(v1)
		w.killAt(step)
		finished := w.tryKilled(v1.without("web/"))
		w.killAt(-1)
		w.apply(v1)
		w.expectState("web", state.Unconfirmed, "")
		w.expectRuns("web.service", "@sha256:app1")
		w.expectFile(w.quadletFile("web/conf"), "1")
		if finished {
			return
		}
	}
}

func TestManualChangesAreUndone(t *testing.T) {
	t.Parallel()
	refd := repo{"web/web.container": container("app:1", "Volume=./conf:/c"), "web/tool.service": "[Service]\nExecStart=/x\n", "web/job.service": "[Service]\nType=oneshot\nExecStart=/x\n"}
	base := v1.with(refd)
	bad := base.with(repo{"web/web.container": container("app:2", "Volume=./conf:/c"), "web/conf": "2"})
	edit := func(w *world) {
		if err := os.WriteFile(w.quadletFile("web/conf"), []byte("edited"), 0o644); err != nil {
			w.Fatal(err)
		}
		if err := os.Remove(w.unitFile("tool.service")); err != nil {
			w.Fatal(err)
		}
		_ = w.host.Reload(w.Context())
	}
	tests := map[string]struct {
		prepare  func(w *world)
		wanted   repo
		state    state.Status
		conf     string
		restarts int
	}{
		"ready":              {func(*world) {}, base, state.Ready, "1", 1},
		"rolled back":        {func(w *world) { w.apply(bad) }, bad, state.RolledBack, "1", 1},
		"pending":            {func(*world) {}, base.with(repo{"web/x.kube": ""}), state.Pending, "1", 1},
		"unconfirmed":        {func(w *world) { w.apply(base.with(repo{"web/x": ""})) }, base.with(repo{"web/x": ""}), state.Unconfirmed, "1", 1},
		"held":               {func(w *world) { w.apply(bad.with(repo{"web/component.toml": hold})) }, bad.with(repo{"web/component.toml": hold}), state.Held, "edited", 0},
		"held, then invalid": {func(w *world) { w.apply(bad.with(repo{"web/component.toml": hold})) }, bad.with(repo{"web/component.toml": hold, "web/x.kube": ""}), state.Pending, "edited", 0},
		"suspended":          {func(w *world) { w.must(w.runner.Suspend(w.Context(), "web")) }, base, state.Suspended, "edited", 0},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
			w.apply(base)
			w.confirm(base)
			test.prepare(w)
			starts := w.host.Starts("web.service")
			edit(w)
			w.apply(test.wanted)
			w.apply(test.wanted)
			if got := w.status("web").State; got != test.state {
				t.Errorf("state %q, want %q", got, test.state)
			}
			w.expectFile(w.quadletFile("web/conf"), test.conf)
			if got := w.exists(w.unitFile("tool.service")); got != (test.restarts > 0) {
				t.Errorf("deleted unit file exists: %t", got)
			}
			w.expectStarts(map[string]int{"web.service": starts + test.restarts, "job.service": 0})
		})
	}
}

func TestStoppedServices(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	_ = w.host.Stop(t.Context(), "web.service")
	w.apply(v1)
	w.expectState("web", state.Ready, "")
	w.expectRuns("web.service", "@sha256:app1")

	w.apply(v2)
	_ = w.host.Stop(t.Context(), "web.service")
	w.apply(v2)
	w.expectState("web", state.RolledBack, "failed after")
}

func TestRepairOfAnUnconfirmedVersionStartsItsClockAgain(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	r := v2.with(repo{"web/web.container": container("app:2", "Volume=./conf:/c")})
	w.apply(r)
	w.host.Sleep(9 * time.Minute)
	if err := os.Remove(w.quadletFile("web/conf")); err != nil {
		t.Fatal(err)
	}
	w.apply(r)
	w.host.Sleep(2 * time.Minute)
	w.apply(r)
	w.expectState("web", state.Unconfirmed, "")
	w.confirm(r)
	w.expectState("web", state.Ready, "")
}

func TestUnconfirmedVersionThatFailsAfterARepairIsRolledBack(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	r := v2.with(repo{"web/web.container": container("app:2", "Volume=./conf:/c")})
	w.apply(r)
	w.must(os.Remove(w.quadletFile("web/conf")))
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Hangs: true}
	w.apply(r)
	w.expectState("web", state.RolledBack, "was not ready within 5m0s")
	w.expectRuns("web.service", "@sha256:app1")
}

func TestKilledRepairDoesNotLeadToAnEarlyConfirmation(t *testing.T) {
	t.Parallel()
	r := v1.with(repo{"web/web.container": container("app:1", "Volume=./conf:/c")})
	for step := 0; ; step++ {
		w := newWorld(t)
		w.apply(r)
		w.host.Sleep(9 * time.Minute)
		w.must(os.WriteFile(w.quadletFile("web/conf"), []byte("edited"), 0o644))
		w.killAt(step)
		finished := w.tryKilled(r)
		w.killAt(-1)
		wasRestarted := w.host.Starts("web.service") > 1
		w.host.Sleep(2 * time.Minute)
		w.apply(r)
		if got := w.status("web").State; wasRestarted && got != state.Unconfirmed {
			t.Errorf("killed at step %d: %q", step, got)
		}
		if finished {
			return
		}
	}
}

func TestKilledRepairStillRestartsTheService(t *testing.T) {
	t.Parallel()
	r := v1.with(repo{"web/web.container": container("app:1", "Volume=./conf:/c")})
	for step := 0; ; step++ {
		w := newWorld(t)
		w.apply(r)
		w.confirm(r)
		if err := os.WriteFile(w.quadletFile("web/conf"), []byte("edited"), 0o644); err != nil {
			t.Fatal(err)
		}
		w.killAt(step)
		finished := w.tryKilled(r)
		w.killAt(-1)
		w.apply(r)
		w.expectState("web", state.Ready, "")
		w.expectFile(w.quadletFile("web/conf"), "1")
		if w.host.Starts("web.service") < 2 {
			t.Errorf("killed at step %d: web still uses the edited file", step)
		}
		if finished {
			return
		}
	}
}

func TestSuspend(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]repo{"update": v2, "invalid commit": v1.with(repo{"web/x.kube": ""}), "removal": v1.without("web/")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := confirmed(t, hosttest.Behaviour{})
			w.must(w.runner.Suspend(t.Context(), "web"))
			w.apply(change)
			w.expectState("web", state.Suspended, "")
			w.expectRuns("web.service", "@sha256:app1")
			w.expectStarts(map[string]int{"web.service": 1})
			w.must(w.runner.Resume(t.Context(), "web"))
			w.apply(change)
			if got := w.status("web").State; got == state.Suspended || got == state.Ready {
				t.Errorf("after resume: %q", got)
			}
		})
	}
	t.Run("does not retry a failed version", func(t *testing.T) {
		t.Parallel()
		w := confirmed(t, hosttest.Behaviour{Crashes: true})
		w.apply(v2)
		starts := w.host.Starts("web.service")
		w.must(w.runner.Suspend(t.Context(), "web"))
		w.must(w.runner.Resume(t.Context(), "web"))
		w.apply(v2)
		w.expectState("web", state.RolledBack, "failed")
		w.expectStarts(map[string]int{"web.service": starts})
	})
	if err := newWorld(t).runner.Suspend(t.Context(), "nope"); err == nil {
		t.Error("an unknown component was suspended")
	}
}
