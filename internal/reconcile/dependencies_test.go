package reconcile_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// app needs web, although its name comes first.
var dependent = v1.with(repo{"app/app.service": "[Service]\nExecStart=/x\n", "app/component.toml": "depends_on = [\"web\"]"})

func TestDependenciesAreUpdatedFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var started []string
	w.host.BeforeChange = func(name string) {
		if name == "start web.service" || name == "start app.service" {
			started = append(started, name)
		}
	}
	w.apply(dependent)
	if len(started) != 2 || started[0] != "start web.service" {
		t.Errorf("got %q", started)
	}
}

func TestComponentWaitsOnlyWhileADependencyIsDown(t *testing.T) {
	t.Parallel()
	newApp := repo{"app/app.service": "[Service]\nExecStart=/y\n"}
	bad := repo{"web/web.container": container("app:2")}
	t.Run("not installed", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.apply(dependent.with(repo{"web/web.container": container("gone:1")}))
		w.expectState("app", state.Pending, "depends on web, which is not installed")
		w.apply(dependent)
		w.expectState("app", state.Unconfirmed, "")
	})
	t.Run("held", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
		w.apply(dependent)
		w.confirm(dependent)
		w.apply(dependent.with(newApp).with(bad).with(repo{"web/component.toml": hold}))
		w.expectState("app", state.Pending, "web.service is not running")
	})
	t.Run("unhealthy", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		checked := dependent.with(repo{"web/web.container": container("app:1", "HealthCmd=x")})
		w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Health: host.Healthy}
		w.apply(checked)
		w.confirm(checked)
		w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Health: host.Unhealthy}
		w.apply(checked.with(newApp))
		w.expectState("app", state.Pending, "web.service is unhealthy")
	})
	t.Run("finished volume", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.apply(dependent.with(repo{"web/v.volume": "[Volume]\n"}).without("web/web.container"))
		w.expectState("app", state.Unconfirmed, "")
	})
	t.Run("rolled back", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true}
		w.apply(dependent)
		w.confirm(dependent)
		w.apply(dependent.with(newApp).with(bad))
		w.expectState("web", state.RolledBack, "failed")
		w.expectState("app", state.Unconfirmed, "")
	})
}

func TestImpossibleDependencies(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{
		"a/a.service": "[Service]\nExecStart=/x\n", "a/component.toml": "depends_on = [\"b\"]",
		"b/b.service": "[Service]\nExecStart=/x\n", "b/component.toml": "depends_on = [\"c\"]",
		"c/c.service": "[Service]\nExecStart=/x\n", "c/component.toml": "depends_on = [\"b\"]",
		"d/d.service": "[Service]\nExecStart=/x\n", "d/component.toml": "depends_on = [\"nope\"]",
		"e/e.service": "[Service]\nExecStart=/x\n",
	})
	w.expectState("a", state.Pending, "b, which is not installed")
	w.expectState("b", state.Pending, "b needs c needs b")
	w.expectState("c", state.Pending, "c needs b needs c")
	w.expectState("d", state.Pending, "no component nope")
	w.expectState("e", state.Unconfirmed, "")
}

// A rollback stops the broken service first, and systemd then stops what requires it.
func TestServiceThatAnotherUpdateTookDownRunsAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["sha256:app2"] = hosttest.Behaviour{Crashes: true, Restarts: true, RestartDelay: 10 * time.Second}
	r := v1.with(repo{"app/app.service": "[Unit]\nRequires=web.service\n[Service]\nExecStart=/x\n"})
	w.apply(r)
	w.confirm(r)
	w.apply(r.with(repo{"web/web.container": container("app:2")}))
	w.expectState("web", state.RolledBack, "restarted by systemd")
	w.expectRuns("app.service", "/x")
	w.expectState("app", state.Ready, "")
}

func TestUnreachableRepositoryIsReported(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	run := func(snapshot reconcile.Snapshot, err error) error {
		return w.runner.Run(t.Context(), func(context.Context) (reconcile.Snapshot, error) { return snapshot, err }, options{})
	}
	w.must(run(reconcile.Snapshot{Commit: "c0ffee", FetchError: "no route"}, nil))
	if s, err := w.runner.Status(t.Context()); err != nil || s.FetchError != "no route" || !s.NeedsAttention() {
		t.Errorf("got %+v, %v", s, err)
	}
	w.must(run(reconcile.Snapshot{Commit: "c0ffee"}, nil))
	if s, _ := w.runner.Status(t.Context()); s.NeedsAttention() {
		t.Errorf("got %+v", s)
	}
	if err := run(reconcile.Snapshot{}, errors.New("broken")); err == nil {
		t.Error("a repository that cannot be read was accepted")
	}
}
