package reconcile_test

import (
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

const socket = "[Socket]\nListenStream=80\n"

func onDemand(image string, extra ...string) repo {
	return repo{"web/web.container": container(image, extra...), "web/web.socket": socket}
}

func TestServiceOfASocketIsCheckedOnceAndThenMayStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	r := onDemand("app:1")
	w.apply(r)
	w.expectState("web", state.Unconfirmed, "")
	w.expectStarts(map[string]int{"web.service": 1, "web.socket": 1})
	w.confirm(r)
	w.expectState("web", state.Ready, "")
	w.apply(r)
	w.expectStarts(map[string]int{"web.service": 1, "web.socket": 1})
	if problems := w.status("web").Problems(); len(problems) > 0 {
		t.Errorf("a service that waits for connections is no problem: %v", problems)
	}
}

func TestServiceOfASocketThatNeverStartsIsNotGood(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	w.apply(onDemand("app:1"))
	w.confirm(onDemand("app:1"))
	w.host.Behaviours["app2"] = hosttest.Behaviour{NeverStarts: true}
	w.apply(onDemand("app:2"))
	w.expectState("web", state.RolledBack, "web.service did not start")
}

func TestServiceBesideASocketWithAcceptHasToKeepRunning(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	r := onDemand("app:1").with(repo{"web/web.socket": socket + "Accept=yes\n"})
	w.apply(r)
	w.confirm(r)
	w.expectState("web", state.Held, "web.service stopped after it had started")
}

func TestServiceOfASocketMayExitDuringItsCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Millisecond}
	w.apply(onDemand("app:1"))
	w.expectState("web", state.Unconfirmed, "")
}

func TestUpdateOfAServiceOfASocket(t *testing.T) {
	for name, isRunning := range map[string]bool{"running": true, "waiting for a connection": false} {
		for change, next := range map[string]repo{
			"service":            onDemand("app:2"),
			"socket":             onDemand("app:1").with(repo{"web/web.socket": socket + "Backlog=9\n"}),
			"service and socket": onDemand("app:2").with(repo{"web/web.socket": socket + "Backlog=9\n"}),
		} {
			t.Run(name+", "+change, func(t *testing.T) {
				t.Parallel()
				update := func(broken hosttest.Behaviour) *world {
					w := newWorld(t)
					if !isRunning {
						w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
					}
					w.host.Behaviours["app2"] = broken
					w.apply(onDemand("app:1"))
					w.confirm(onDemand("app:1"))
					w.expectState("web", state.Ready, "")
					w.apply(next)
					if !w.host.Active("web.socket") {
						t.Error("the socket does not listen")
					}
					return w
				}
				w := update(hosttest.Behaviour{})
				w.expectState("web", state.Unconfirmed, "")
				if change == "socket" {
					w.expectRuns("web.service", "app1")
					w.expectRuns("web.socket", "Backlog=9")
					return
				}
				w.expectRuns("web.service", "app2")

				w = update(hosttest.Behaviour{Crashes: true})
				w.expectState("web", state.RolledBack, "web.service failed")
				w.expectRuns("web.service", "app1")
				w.expectFile(w.unitFile("web.socket"), socket)
			})
		}
	}
}

func TestLateFailureOfAServiceOfASocketIsRolledBack(t *testing.T) {
	t.Parallel()
	for name, behaviour := range map[string]hosttest.Behaviour{
		"crash":            {Crashes: true, CrashesAfter: time.Minute},
		"crash and return": {Crashes: true, CrashesAfter: time.Minute, Restarts: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.host.Behaviours["app2"] = behaviour
			w.apply(onDemand("app:1"))
			w.confirm(onDemand("app:1"))
			w.apply(onDemand("app:2"))
			w.expectState("web", state.Unconfirmed, "")
			w.confirm(onDemand("app:2"))
			w.expectState("web", state.RolledBack, "web.service ")
			w.expectRuns("web.service", "app1")
		})
	}
}

func TestCrashCountsAlsoWhenTheServiceOfASocketStopsLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{Crashes: true, CrashesAfter: time.Minute, Restarts: true}
	w.apply(onDemand("app:1"))
	w.host.Sleep(90 * time.Second)
	w.status("web")
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	w.confirm(onDemand("app:1"))
	w.expectState("web", state.Held, "web.service crashed")
}

func TestServiceOfASocketRunsAgainAfterItsNetworkWasRecreated(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := onDemand("app:1", "Network=shared.network").with(sharedNetwork.without("web/")).with(automatic)
	w.apply(r)
	w.confirm(r)
	w.apply(r.with(repo{"net/shared.network": newSubnet["net/shared.network"]}))
	w.expectNetwork("Subnet=2")
	w.expectState("web", state.Ready, "")
	w.expectStarts(map[string]int{"web.service": 2})
}

func TestServiceOfASocketThatAlwaysRuns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := onDemand("app:1", "[Install]", "WantedBy=default.target")
	w.apply(r)
	w.confirm(r)
	w.must(w.host.Stop(t.Context(), "web.service"))
	w.apply(r)
	if !w.host.Active("web.service") {
		t.Error("a service with an [Install] section should be started again")
	}
	changed := r.with(repo{"web/web.socket": socket + "Backlog=9\n"})
	w.apply(changed)
	w.expectState("web", state.Unconfirmed, "")
	w.expectRuns("web.socket", "Backlog=9")
}

func TestOneOfTwoSocketsChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{
		"web/app.container": container("app:1"),
		"web/http.socket":   socket + "Service=app.service\n",
		"web/https.socket":  "[Socket]\nListenStream=443\nService=app.service\n",
	}
	w.apply(r)
	w.host.BeforeChange = func(change string) {
		// systemd takes the start of two sockets one after the other, so a connection in between cannot be avoided.
		if !strings.HasPrefix(change, "start ") {
			w.host.Connect("http.socket")
			w.host.Connect("https.socket")
		}
	}
	w.apply(r.with(repo{"web/https.socket": "[Socket]\nListenStream=8443\nService=app.service\n"}))
	w.expectState("web", state.Unconfirmed, "")
	w.expectRuns("https.socket", "8443")
	if !w.host.Active("http.socket") || !w.host.Active("app.service") {
		t.Error("the other socket and the service should run")
	}
}

func TestSocketThatWasStoppedIsRepaired(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := onDemand("app:1")
	w.apply(r)
	w.confirm(r)
	w.must(w.host.Stop(t.Context(), "web.socket"))
	w.apply(r)
	w.expectState("web", state.Ready, "")
	if !w.host.Active("web.socket") {
		t.Error("the socket should listen again although its service was running")
	}
}

func TestOtherChangesLeaveAServiceOfASocketAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	r := onDemand("app:1").with(repo{"web/db.container": container("db:1")})
	w.apply(r)
	w.confirm(r)
	w.apply(r.with(repo{"web/db.container": container("db:1", "Environment=A=b")}))
	w.expectState("web", state.Unconfirmed, "")
	w.expectStarts(map[string]int{"web.service": 1, "web.socket": 1, "db.service": 2})
}

func TestRebootWithAServiceOfASocket(t *testing.T) {
	t.Parallel()
	t.Run("running", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		r := onDemand("app:1", "[Install]", "WantedBy=default.target")
		w.apply(r)
		w.host.Reboot()
		w.apply(r)
		w.confirm(r)
		w.expectState("web", state.Ready, "")
		w.expectRuns("web.socket", "")
	})
	w := newWorld(t)
	w.host.Behaviours["app1"] = hosttest.Behaviour{ExitsAfter: time.Minute}
	r := onDemand("app:1")
	w.apply(r)
	w.host.Sleep(2 * time.Minute)
	w.apply(r)
	w.host.Reboot()
	w.apply(r)
	w.confirm(r)
	w.expectState("web", state.Ready, "")
	w.expectStarts(map[string]int{"web.service": 1})
}

func TestRemovesASocketBeforeItsService(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := repo{"other/db.container": container("db:1")}
	w.apply(onDemand("app:1").with(other))
	w.host.BeforeChange = func(string) { w.host.Connect("web.socket") }
	w.apply(other)
	if w.host.Active("web.socket") || w.host.Active("web.service") {
		t.Error("a connection started the service that was being removed")
	}
}

func TestDependencyWithASocket(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		later  hosttest.Behaviour
		want   state.Status
		reason string
	}{
		"waits for connections": {hosttest.Behaviour{ExitsAfter: time.Hour}, state.Unconfirmed, ""},
		"failed":                {hosttest.Behaviour{Crashes: true, CrashesAfter: time.Hour}, state.Pending, "it depends on web, and web.service failed"},
		"unhealthy":             {hosttest.Behaviour{Health: host.Unhealthy}, state.Pending, "it depends on web, and web.service is unhealthy"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.host.Behaviours["app1"] = hosttest.Behaviour{Health: host.Healthy}
			r := onDemand("app:1", "HealthCmd=true")
			w.apply(r)
			w.confirm(r)
			w.expectState("web", state.Ready, "")
			w.host.Behaviours["app1"] = c.later
			w.host.Sleep(2 * time.Hour)
			w.apply(r.with(repo{"app/component.toml": "depends_on = [\"web\"]\n", "app/db.container": container("db:1")}))
			w.expectState("app", c.want, c.reason)
		})
	}
}

func TestKilledUpdateOfASocketIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()
	next := onDemand("app:2").with(repo{"web/web.socket": socket + "Backlog=9\n"})
	for n := 0; ; n++ {
		w := newWorld(t)
		w.apply(onDemand("app:1"))
		w.confirm(onDemand("app:1"))
		w.killAt(n)
		finished := w.tryKilled(next)
		w.killAt(-1)
		w.apply(next)
		w.expectState("web", state.Unconfirmed, "")
		w.expectRuns("web.service", "app2")
		w.expectRuns("web.socket", "Backlog=9")
		if t.Failed() {
			t.Fatalf("killed before change %d", n)
		}
		if finished {
			return
		}
	}
}
