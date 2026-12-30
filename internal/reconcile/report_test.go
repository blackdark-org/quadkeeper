package reconcile_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/notify"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

type inbox struct {
	world *world
	got   []string
	fail  error
}

func (w *world) subscribe() *inbox {
	i := &inbox{world: w}
	w.runner.Notify = func(_ context.Context, changes []state.Change) error {
		for _, c := range changes {
			previous := ""
			if c.Previous != nil {
				previous = string(c.Previous.Status)
			}
			i.got = append(i.got, c.Component+": "+previous+" > "+string(c.Now.Status))
		}
		return i.fail
	}
	return i
}

func (i *inbox) expect(want ...string) {
	i.world.Helper()
	if !slices.Equal(i.got, want) {
		i.world.Errorf("sent %q, want %q", i.got, want)
	}
	i.got = nil
}

func TestEveryChangeIsReportedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inbox := w.subscribe()
	good := repo{"web/web.container": container("app:1")}
	w.apply(good)
	inbox.expect("web:  > unconfirmed")
	w.apply(good)
	inbox.expect()
	w.confirm(good)
	inbox.expect("web: unconfirmed > ready")

	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
	bad := good.with(repo{"web/web.container": container("app:2")})
	w.apply(bad)
	inbox.expect("web: ready > rolled back")
	w.apply(bad)
	inbox.expect()

	w.must(w.runner.Suspend(t.Context(), "web"))
	w.apply(bad)
	inbox.expect("web: rolled back > suspended")
	w.must(w.runner.Resume(t.Context(), "web"))
	w.apply(good)
	inbox.expect("web: suspended > ready")
	w.must(w.try(repo{}, options{AllowEmpty: true}))
	inbox.expect("web: ready > removed")
}

func TestServiceThatFailsLaterIsReported(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Health: host.Healthy}
	r := repo{"web/web.container": container("app:1", "HealthCmd=x"), "web/web-job.service": "[Service]\nType=oneshot\nExecStart=/bin/true\n"}
	w.apply(r)
	w.confirm(r)
	inbox := w.subscribe()

	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Health: host.Unhealthy}
	w.apply(r)
	w.apply(r)
	inbox.expect("web: ready > ready")
	w.expectState("web", state.Ready, "")
	if problems := w.status("web").Problems(); !slices.Equal(problems, []string{"web.service is unhealthy"}) {
		t.Errorf("got %q", problems)
	}
	if !w.status("web").NeedsAttention() {
		t.Error("it needs no attention")
	}

	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Crashes: true}
	w.must(w.host.Stop(t.Context(), "web.service"))
	w.apply(r)
	if problems := w.status("web").Problems(); !slices.Equal(problems, []string{"web.service failed (exit-code)"}) {
		t.Errorf("got %q", problems)
	}
	inbox.expect("web: ready > ready")
}

func TestNextVersionThatFailsIsReportedAsWell(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/web.container": container("app:1")}
	w.apply(r)
	w.confirm(r)
	inbox := w.subscribe()
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
	w.apply(repo{"web/web.container": container("app:2")})
	w.apply(repo{"web/web.container": container("app:2", "Exec=other")})
	inbox.expect("web: ready > rolled back", "web: rolled back > rolled back")
}

func TestUnsentChangesAreKept(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inbox := w.subscribe()
	r := repo{"web/web.container": container("app:1")}

	inbox.fail = errors.New("no route to host")
	w.apply(r)
	w.apply(r)
	w.apply(r)
	w.apply(r)
	inbox.expect("web:  > unconfirmed", "web:  > unconfirmed", "web:  > unconfirmed", "web:  > unconfirmed")
	inbox.fail = nil
	w.confirm(r)
	inbox.expect("web:  > ready")

	// A receiver that is broken for good must not repeat the message for the others forever.
	inbox.fail = notify.ErrPartly
	w.must(w.runner.Suspend(t.Context(), "web"))
	for range 5 {
		w.apply(r)
	}
	inbox.expect("web: ready > suspended", "web: ready > suspended", "web: ready > suspended")
}

func TestOnlyTheLatestStateOfAComponentWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	good := repo{"db/db.container": container("db:1"), "web/web.container": container("app:1")}
	w.apply(good)
	w.confirm(good)
	inbox := w.subscribe()
	inbox.fail = errors.New("no route to host")
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
	w.apply(good.with(repo{"web/web.container": container("app:2")}))
	fixed := good.with(repo{"web/web.container": container("app:1", "Exec=other")})
	w.apply(fixed)
	w.must(w.runner.Suspend(t.Context(), "db"))
	inbox.got, inbox.fail = nil, nil

	w.confirm(fixed)

	inbox.expect("db: ready > suspended", "web: rolled back > ready")
}

func TestFailingRunsAreReported(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inbox := w.subscribe()
	r := repo{"web/web.container": container("app:1")}
	w.apply(r)
	inbox.expect("web:  > unconfirmed")

	for range 2 {
		if err := w.try(repo{}, options{}); !errors.Is(err, reconcile.ErrWouldRemoveAll) {
			t.Fatalf("got %v", err)
		}
	}
	inbox.expect(": runs work > runs fail")
	status, err := w.runner.Status(t.Context())
	if err != nil || len(status.Errors) != 1 || !status.NeedsAttention() {
		t.Errorf("got %+v, %v", status, err)
	}
	w.apply(r)
	inbox.expect(": runs fail > runs work")
}

type brokenQuadlet struct{ reconcile.Quadlet }

func (brokenQuadlet) Generate(context.Context, string, string) (map[string]component.GeneratedUnit, error) {
	return nil, errors.New("no generator")
}

func TestAbortedRunChangesNothingButItsErrors(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	w.runner.Quadlet = brokenQuadlet{w.host}
	if err := w.try(v2, options{}); err == nil || !strings.Contains(err.Error(), "no generator") {
		t.Errorf("got %v", err)
	}
	w.expectState("web", state.Ready, "")
	if status, err := w.runner.Status(t.Context()); err != nil || len(status.Errors) != 1 {
		t.Errorf("got %+v, %v", status, err)
	}
	w.runner.Quadlet = w.host
	w.apply(v2)
	w.expectState("web", state.Unconfirmed, "")
}

func TestFailedRunReportsWhatItRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	broken := errors.New("broken configuration")
	for _, step := range []struct {
		name       string
		read       reconcile.Snapshot
		err        error
		commit     string
		fetchError string
	}{
		{"fetch fails", reconcile.Snapshot{Commit: "old", FetchError: "no route"}, nil, "old", "no route"},
		{"new commit is broken", reconcile.Snapshot{Commit: "new"}, broken, "new", ""},
		{"fetch fails, last commit is broken", reconcile.Snapshot{Commit: "new", FetchError: "no route"}, broken, "new", "no route"},
		{"no commit can be read", reconcile.Snapshot{}, broken, "new", ""},
	} {
		err := w.runner.Run(t.Context(), func(context.Context) (reconcile.Snapshot, error) { return step.read, step.err }, options{AllowEmpty: true})
		if !errors.Is(err, step.err) {
			t.Errorf("%s: got %v", step.name, err)
		}
		status, err := w.runner.Status(t.Context())
		if err != nil || status.Commit != step.commit || status.FetchError != step.fetchError {
			t.Errorf("%s: got commit %q, fetch error %q, %v", step.name, status.Commit, status.FetchError, err)
		}
	}
}

func TestKilledRunKeepsTheReportOfTheLastOne(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{})
	broken := errors.New("broken configuration")
	err := w.runner.Run(t.Context(), func(context.Context) (reconcile.Snapshot, error) {
		return reconcile.Snapshot{Commit: "old", FetchError: "no route"}, broken
	}, options{})
	if !errors.Is(err, broken) {
		t.Fatalf("got %v", err)
	}
	saves := 0
	w.runner.Step = func(name string) {
		if name != "save state" {
			return
		}
		if saves == 1 {
			panic(killed{})
		}
		saves++
	}
	if w.tryKilled(v2) {
		t.Fatal("the run was not killed")
	}
	status, err := w.runner.Status(t.Context())
	if err != nil || status.Commit != "old" || status.FetchError != "no route" || len(status.Errors) != 1 {
		t.Errorf("got commit %q, fetch error %q, errors %q, %v", status.Commit, status.FetchError, status.Errors, err)
	}
}

func TestFailingFetchIsReportedAfterAWhile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inbox := w.subscribe()
	fetch := func(problem string) {
		w.Helper()
		w.must(w.runner.Run(t.Context(), func(context.Context) (reconcile.Snapshot, error) {
			return reconcile.Snapshot{Commit: "c0ffee", FetchError: problem}, nil
		}, options{}))
	}
	fetch("timeout")
	fetch("")
	w.host.Sleep(2 * time.Hour)
	fetch("timeout")
	w.host.Sleep(30 * time.Minute)
	fetch("timeout")
	inbox.expect()
	w.host.Sleep(31 * time.Minute)
	fetch("timeout")
	fetch("timeout")
	inbox.expect(": runs work > runs fail")
	fetch("")
	inbox.expect(": runs fail > runs work")
}

func TestHistory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
	good := repo{"db/db.container": container("db:1"), "web/web.container": container("app:1")}
	w.apply(good)
	w.confirm(good)
	w.apply(good.with(repo{"web/web.container": container("app:2")}))

	history, err := w.runner.History("web")
	w.must(err)
	var got []string
	for _, h := range history {
		got = append(got, string(h.Result))
	}
	if want := "installed, confirmed, failed, rolled back"; strings.Join(got, ", ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if failed := history[2]; !strings.Contains(failed.Reason, "web.service") || failed.Version == history[3].Version {
		t.Errorf("got %+v", failed)
	}
	if counts := w.status("web").Counts; counts != (state.Counts{Updates: 1, Failures: 1, Rollbacks: 1}) {
		t.Errorf("counted %+v", counts)
	}
	if all, err := w.runner.History(""); err != nil || len(all) != 6 {
		t.Errorf("got %d records, %v", len(all), err)
	}
	if _, err := w.runner.History("wbe"); err == nil {
		t.Error("a component that does not exist was accepted")
	}
}

func TestRollbackCountsAsOneAlsoWhenGitHasMovedOn(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true, CrashesAfter: 20 * time.Second})
	w.apply(v2)
	w.host.Sleep(time.Minute)
	w.apply(v2.with(repo{"web/web.container": "[Container]\nImagee=x\n"}))
	w.expectRuns("web.service", "@sha256:app1")
	if counts := w.status("web").Counts; counts != (state.Counts{Updates: 2, Failures: 1, Rollbacks: 1}) {
		t.Errorf("counted %+v", counts)
	}
}
