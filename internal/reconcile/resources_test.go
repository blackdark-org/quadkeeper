package reconcile_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// Two components share a network that belongs to net.
var (
	sharedNetwork = repo{
		"net/shared.network":  "[Network]\nSubnet=1\n",
		"net/proxy.container": container("db:1", "Network=shared.network"),
		"web/web.container":   container("app:1", "Network=shared.network"),
		"web/tool.service":    "[Service]\nExecStart=/x\n",
	}
	newSubnet = sharedNetwork.with(repo{"net/shared.network": "[Network]\nSubnet=2\n"})
	automatic = repo{"net/component.toml": "recreate_networks = true\n"}
)

func installed(t *testing.T, r repo) *world {
	w := newWorld(t)
	w.apply(r)
	w.confirm(r)
	return w
}

func (w *world) expectNetwork(want string) {
	w.Helper()
	if got := w.host.Networks["systemd-shared"]; !strings.Contains(got, want) {
		w.Errorf("the network is %q, want %q", got, want)
	}
}

func TestChangedNetworkWaitsForPermission(t *testing.T) {
	t.Parallel()
	w := installed(t, sharedNetwork)
	if err := w.runner.Recreate(t.Context(), "net"); err == nil {
		t.Error("a ready component was accepted")
	}
	w.apply(newSubnet)
	w.expectState("net", state.Pending, "quadkeeper recreate net")
	w.expectNetwork("Subnet=1")
	w.expectStarts(map[string]int{"proxy.service": 1, "web.service": 1})

	w.must(w.runner.Recreate(t.Context(), "net"))
	w.apply(newSubnet)
	w.expectState("net", state.Unconfirmed, "")
	w.expectState("web", state.Ready, "")
	w.expectNetwork("Subnet=2")
	w.expectStarts(map[string]int{"proxy.service": 2, "web.service": 2, "tool.service": 1})
	w.expectRuns("web.service", "@sha256:app1")

	w.confirm(newSubnet)
	w.apply(sharedNetwork)
	w.expectState("net", state.Pending, "quadkeeper recreate net") // the permission was for one update
}

func TestNetworkIsRecreatedAutomatically(t *testing.T) {
	t.Parallel()
	t.Run("setting", func(t *testing.T) {
		t.Parallel()
		w := installed(t, sharedNetwork)
		w.apply(newSubnet.with(automatic))
		w.expectNetwork("Subnet=2")
		w.expectRuns("web.service", "@sha256:app1")
	})
	t.Run("network with a name of its own", func(t *testing.T) {
		t.Parallel()
		named := repo{"net/shared.network": "[Network]\nSubnet=1\nNetworkName=lan\n"}
		w := installed(t, sharedNetwork.with(named))
		w.apply(sharedNetwork.with(automatic).with(repo{"net/shared.network": "[Network]\nSubnet=2\nNetworkName=lan\n"}))
		if got := w.host.Networks["lan"]; !strings.Contains(got, "Subnet=2") {
			t.Errorf("the network is %q", got)
		}
		w.expectRuns("web.service", "@sha256:app1")
	})
	t.Run("rollback", func(t *testing.T) {
		t.Parallel()
		w := installed(t, sharedNetwork)
		w.host.Behaviours["Exec=bad"] = hosttest.Behaviour{Crashes: true}
		w.apply(newSubnet.with(automatic).with(repo{"net/proxy.container": container("db:1", "Network=shared.network", "Exec=bad")}))
		w.expectState("net", state.RolledBack, "proxy.service failed")
		w.expectNetwork("Subnet=1")
		w.expectRuns("web.service", "@sha256:app1")
	})
	t.Run("never worked", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.host.Behaviours["Exec=bad"] = hosttest.Behaviour{Crashes: true}
		w.apply(sharedNetwork.with(repo{"net/proxy.container": container("db:1", "Network=shared.network", "Exec=bad")}))
		w.expectState("net", state.Held, "failed")
		w.apply(newSubnet)
		w.expectState("net", state.Unconfirmed, "")
		w.expectNetwork("Subnet=2")
	})
	t.Run("suspended neighbour", func(t *testing.T) {
		t.Parallel()
		w := installed(t, sharedNetwork)
		w.must(w.runner.Suspend(t.Context(), "web"))
		w.apply(newSubnet.with(automatic))
		w.expectRuns("web.service", "@sha256:app1")
	})
	t.Run("unconfirmed neighbour is checked again", func(t *testing.T) {
		t.Parallel()
		w := installed(t, sharedNetwork)
		newWeb := repo{"web/web.container": container("app:2", "Network=shared.network")}
		w.apply(sharedNetwork.with(newWeb))
		w.apply(newSubnet.with(newWeb).with(automatic))
		w.confirm(newSubnet.with(newWeb).with(automatic))
		w.expectState("web", state.Unconfirmed, "")
		w.confirm(newSubnet.with(newWeb).with(automatic))
		w.expectState("web", state.Ready, "")
	})
	t.Run("container of someone else", func(t *testing.T) {
		t.Parallel()
		w := installed(t, sharedNetwork)
		w.host.NetworkGuests["systemd-shared"] = "container mine"
		w.apply(newSubnet.with(automatic))
		w.expectState("net", state.Pending, "container mine uses the network")
		w.expectStarts(map[string]int{"proxy.service": 1, "web.service": 1})
	})
}

func TestKilledNetworkUpdateIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()
	for name, exec := range map[string]string{"update": "", "rollback": "Exec=bad"} {
		next := newSubnet.with(automatic).with(repo{"net/proxy.container": container("db:1", "Network=shared.network", exec)})
		for step := 0; ; step++ {
			w := installed(t, sharedNetwork)
			w.host.Behaviours["Exec=bad"] = hosttest.Behaviour{Crashes: true}
			w.must(w.runner.Suspend(t.Context(), "web"))
			w.killAt(step)
			finished := w.tryKilled(next)
			w.killAt(-1)
			w.apply(next)
			w.expectNetwork(map[string]string{"update": "Subnet=2", "rollback": "Subnet=1"}[name])
			w.expectRuns("web.service", "@sha256:app1")
			w.expectRuns("proxy.service", "@sha256:db1")
			if t.Failed() {
				t.Fatalf("%s, killed at step %d", name, step)
			}
			if finished {
				break
			}
		}
	}
}

func TestChangedVolumeIsNeverDeleted(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{"systemd-data": "", "own-name": "VolumeName=own-name\n"} {
		r := v1.with(repo{"web/data.volume": "[Volume]\nLabel=1\n" + line})
		changed := v1.with(repo{"web/data.volume": "[Volume]\nLabel=2\n" + line})
		w := installed(t, r)
		w.apply(changed)
		w.expectState("web", state.Pending, "podman volume rm "+name)

		delete(w.host.Volumes, name)
		w.apply(changed)
		w.expectState("web", state.Unconfirmed, "")
		if got := w.host.Volumes[name]; !strings.Contains(got, "Label=2") {
			t.Errorf("got %q", got)
		}
	}
}

func TestRollbackWorksAfterThePruneOfAllImages(t *testing.T) {
	t.Parallel()
	w := confirmed(t, hosttest.Behaviour{Crashes: true, CrashesAfter: 60e9})
	w.apply(v2)
	w.expectState("web", state.Unconfirmed, "")
	w.host.Prune()
	w.confirm(v2)
	w.expectState("web", state.RolledBack, "failed after")
	w.expectRuns("web.service", "@sha256:app1")
	if len(w.host.Kept) != 0 {
		t.Errorf("still protected: %v", w.host.Kept)
	}
}

func TestProtectedImagesAreReleased(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]repo{"confirmed": v2, "reverted": v1, "removed": v1.without("web/")} {
		for step := 0; ; step++ {
			w := confirmed(t, hosttest.Behaviour{})
			w.killAt(step)
			finished := w.tryKilled(v2)
			w.killAt(-1)
			w.apply(end)
			w.confirm(end)
			w.confirm(end)
			if len(w.host.Kept) != 0 {
				t.Fatalf("%s, killed at step %d: still protected: %v", name, step, fmt.Sprint(w.host.Kept))
			}
			if finished {
				break
			}
		}
	}
}

// systemd does not know that such containers need the unit of the network.
func TestContainersOnANetworkByItsPodmanName(t *testing.T) {
	t.Parallel()
	r := repo{
		"net/component.toml": "recreate_networks = true\n", "net/shared.network": "[Network]\n", "net/proxy.container": container("db:1"),
		"web/web.container": container("app:1", "Network=systemd-shared"),
	}
	w := newWorld(t)
	w.apply(r)
	r = r.with(repo{"net/proxy.container": container("db:1", "Network=systemd-shared")})
	w.apply(r)
	w.confirm(r)
	proxy, web := w.host.Starts("proxy.service"), w.host.Starts("web.service")
	w.apply(r.with(repo{"net/shared.network": "[Network]\nSubnet=2\n"}))
	w.expectState("net", state.Unconfirmed, "")
	w.expectNetwork("Subnet=2")
	w.expectRuns("web.service", "@sha256:app1")
	w.expectRuns("proxy.service", "@sha256:db1")
	w.expectStarts(map[string]int{"proxy.service": proxy + 1, "web.service": web + 1})
}
