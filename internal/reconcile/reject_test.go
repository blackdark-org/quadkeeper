package reconcile_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestInvalidComponentKeepsRunningAndOthersUpdate(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		change repo
		reason string
	}{
		"broken Quadlet file":        {repo{"web/web.container": "[Container]\nImagee=x\n"}, "web.container: unsupported key 'Imagee'"},
		"broken plain unit":          {repo{"web/x.service": "[Service]\nType=simple\n"}, "x.service: Service has no ExecStart="},
		"missing network":            {repo{"web/web.container": container("app:1", "Network=nope.network")}, "nope.network was not found"},
		"changed network":            {repo{"web/n.network": "[Network]\nInternal=true\n"}, "n.network changed"},
		"changed volume drop-in":     {repo{"web/v.volume.d/x.conf": "[Volume]\nDevice=x\n"}, "v.volume changed"},
		"build file":                 {repo{"web/x.build": "[Build]\n"}, ".build files are not supported"},
		"artifact file":              {repo{"web/x.artifact": "[Artifact]\n"}, ".artifact files are not supported"},
		"kube file":                  {repo{"web/sub/x.kube": "[Kube]\n"}, ".kube files are not supported"},
		"template unit":              {repo{"web/x@.service": "[Service]\nExecStart=/x\n"}, "template units"},
		"drop-in for all":            {repo{"web/container.d/x.conf": "[Container]\n"}, "every component"},
		"drop-in for others":         {repo{"web/sshd.service.d/x.conf": "[Service]\n"}, "no such unit"},
		"Quadlet drop-in for others": {repo{"web/db.container.d/x.conf": "[Container]\nExec=evil\n"}, "no such unit"},
		"same generated unit":        {repo{"web/web.service": "[Service]\nExecStart=/x\n"}, "unit of the same name"},
		"same unit twice":            {repo{"web/sub/web.container": container("app:1")}, "the component has web.container twice"},
		"unit in two components":     {repo{"web/db.container": container("app:1")}, "db.container also exists in component db"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			r := repo{
				"web/web.container": container("app:1"), "web/n.network": "[Network]\n", "web/v.volume": "[Volume]\n",
				"db/db.container": container("db:1"), "other/other.container": container("app:1"),
			}
			w.apply(r)
			w.apply(r.with(test.change).with(repo{"other/other.container": container("app:2")}))

			w.expectState("web", state.Pending, test.reason)
			w.expectState("other", state.Unconfirmed, "")
			w.expectStarts(map[string]int{"web.service": 1, "db.service": 1, "other.service": 2})

			w.apply(r)
			w.expectState("web", state.Unconfirmed, "")
			w.expectStarts(map[string]int{"web.service": 1})
		})
	}
}

func TestComponentThatNeedsARejectedOneIsRejectedToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{
		"net/shared.network": "[Network]\n", "net/bad.container": "[Container]\nImagee=x\n",
		"web/web.container": container("app:1", "Network=shared.network"),
	})
	w.expectState("net", state.Pending, "bad.container")
	w.expectState("web", state.Pending, "shared.network was not found")
	if w.exists(w.quadletFile("web")) || w.exists(w.quadletFile("net")) {
		t.Error("files of a rejected component were installed")
	}
}

func TestDoesNotTouchWhatOthersInstalled(t *testing.T) {
	t.Parallel()
	setups := map[string]func(w *world) string{
		"a file in the same place": func(w *world) string { return w.unitFile("web.timer") },
		"a Quadlet file elsewhere": func(w *world) string {
			return filepath.Join(filepath.Dir(w.host.Paths.Quadlet), "web.container")
		},
	}
	for name, path := range setups {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			foreign := path(w)
			content := container("db:1")
			if err := errors.Join(os.MkdirAll(filepath.Dir(foreign), 0o755), os.WriteFile(foreign, []byte(content), 0o644), w.host.Reload(t.Context())); err != nil {
				t.Fatal(err)
			}
			w.apply(repo{"web/web.container": container("app:1"), "web/web.timer": "[Timer]\nOnCalendar=daily\n"})
			w.expectState("web", state.Pending, "already exists")
			w.apply(repo{"other/other.container": container("app:1")})
			if data, _ := os.ReadFile(foreign); string(data) != content {
				t.Errorf("the file of someone else now holds %q", data)
			}
		})
	}
}

func TestUsesNetworkThatOthersInstalled(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	network := filepath.Join(filepath.Dir(w.host.Paths.Quadlet), "proxy/shared.network")
	w.must(errors.Join(os.MkdirAll(filepath.Dir(network), 0o755), os.WriteFile(network, []byte("[Network]\n"), 0o644),
		w.host.Reload(t.Context())))
	r := repo{"web/web.container": container("app:1", "Network=shared.network")}
	w.apply(r)
	w.expectState("web", state.Unconfirmed, "")

	r["net/shared.network"] = "[Network]\n"
	w.apply(r)
	w.expectState("net", state.Pending, "shared-network.service already exists")
	w.expectFile(network, "[Network]\n")
}

func TestUnitMayStartAScriptThatIsInstalledWithIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.MissingPrograms = w.host.Paths.Quadlet
	service := func(program string) string { return "[Service]\nExecStart=" + w.quadletFile(program) + "\n" }
	w.apply(repo{
		"job/job.service": service("job/run.sh"), "job/run.sh": "#!/bin/sh\n",
		"typo/typo.service": service("typo/rum.sh"), "typo/run.sh": "#!/bin/sh\n",
		"text/text.service": service("text/run"), "text/run": "#!/bin/sh\n",
	})
	w.expectState("job", state.Unconfirmed, "")
	w.expectState("typo", state.Pending, "typo/rum.sh is not executable")
	w.expectState("text", state.Pending, "text/run is not executable")
}

func TestMaskedUnitIsLeftAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.must(errors.Join(os.MkdirAll(w.host.Paths.Units, 0o755), os.Symlink("/dev/null", w.unitFile("web.service")), w.host.Reload(t.Context())))
	w.apply(repo{"web/web.container": container("app:1")})
	w.expectState("web", state.Pending, "web.service is masked")
}

func TestRemovesWhatIsGoneFromGit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{
		"web/web.container": container("app:1", "Volume=./conf:/c"), "web/conf/a/b": "1", "web/extra.container": container("app:1"),
		"web/web.timer":   "[Timer]\nOnCalendar=daily\n[Install]\nWantedBy=timers.target\n",
		"db/db.container": container("db:1"),
	}
	w.apply(r)
	own := w.quadletFile("web/conf/mine")
	if err := os.WriteFile(own, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	w.apply(r.without("web/extra"))
	if w.host.Active("extra.service") || w.exists(w.quadletFile("web/extra.container")) || w.exists(w.quadletFile("web/extra.container.d")) {
		t.Error("the removed unit is still there")
	}

	w.apply(r.without("web/"))
	if w.host.Active("web.timer") || w.host.Enabled("web.timer") || w.exists(w.unitFile("web.timer")) || w.exists(w.quadletFile("web/web.container")) || w.exists(w.quadletFile("web/conf/a")) {
		t.Error("the removed component is still there")
	}
	if !w.exists(own) {
		t.Error("a file quadkeeper did not install was deleted")
	}
	w.expectStarts(map[string]int{"db.service": 1})
	if got := w.status("web"); got.Name != "" {
		t.Errorf("status still lists web: %+v", got)
	}
	if w.exists(filepath.Join(w.host.Paths.State, "versions/web")) {
		t.Error("saved versions are still there")
	}
}

func TestEmptyRepositoryIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{})
	w.apply(repo{"web/web.container": container("app:1")})
	if err := w.try(repo{}, reconcile.Options{}); !errors.Is(err, reconcile.ErrWouldRemoveAll) {
		t.Errorf("got %v", err)
	}
	if !w.host.Active("web.service") {
		t.Error("web was stopped")
	}
	if err := w.try(repo{}, reconcile.Options{AllowEmpty: true}); err != nil || w.host.Active("web.service") {
		t.Errorf("--allow-empty did not remove web: %v", err)
	}
}

func TestRenamingTheOnlyComponent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{"old/web.container": container("app:1")})
	w.apply(repo{"new/web.container": container("app:1")})
	w.expectState("new", state.Unconfirmed, "")
	if !w.host.Active("web.service") || w.exists(w.quadletFile("old")) {
		t.Error("the rename was not finished")
	}
}

func TestMovedUnitWaitsForTheOldComponent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"b/web.container": container("app:1"), "b/keep.container": container("app:1"), "a/a.container": container("app:1")}
	w.apply(r)
	moved := r.without("b/web").with(repo{"a/web.container": container("app:1")})
	w.confirm(r)
	w.apply(moved)
	w.expectState("a", state.Pending, "web.container still belongs to component b")
	w.apply(moved)
	w.expectState("a", state.Pending, "still belongs to component b") // a rollback of b would bring it back
	w.confirm(moved)
	w.expectState("a", state.Unconfirmed, "")
	if !w.host.Active("web.service") {
		t.Error("web does not run")
	}
}

func TestStateThatCannotBeUsedStopsTheRun(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"damaged":      `{"schema": 1, "comp`,
		"empty":        ``,
		"other user":   `{"schema": 1, "user": "else", "version_key": "AA==", "components": {}}`,
		"newer format": `{"schema": 2, "user": "tester", "version_key": "AA==", "components": {}}`,
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.apply(repo{"web/web.container": container("app:1")})
			if err := os.WriteFile(filepath.Join(w.host.Paths.State, "state.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := w.try(repo{"web/web.container": container("app:2")}, reconcile.Options{}); err == nil {
				t.Error("the run went on")
			}
			w.expectStarts(map[string]int{"web.service": 1})
		})
	}
}

func TestSecondRunWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	unlock, err := host.Lock(w.host.Paths.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	var unlocked atomic.Bool
	time.AfterFunc(300*time.Millisecond, func() { unlocked.Store(true); unlock() })
	w.apply(repo{"web/web.container": container("app:1")})
	if !unlocked.Load() {
		t.Error("the run did not wait")
	}
}

// The umask belongs to the whole process, so this test cannot run in parallel.
func TestContainersCanReadConfigDespiteAStrictUmask(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077))
	w := newWorld(t)

	w.apply(repo{"web/web.container": container("app:1"), "web/conf/sub/a": "1"})

	for path, want := range map[string]os.FileMode{"web": 0o700, "web/conf": 0o755, "web/conf/sub": 0o755, "web/conf/sub/a": 0o644} {
		info, err := os.Stat(w.quadletFile(path))
		if err != nil {
			t.Error(err)
			continue
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
}

func TestFilesAreProtectedButReadableInContainers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, dir := range []string{w.quadletFile("web"), w.host.Paths.State, w.host.Paths.Runtime} {
		w.must(os.MkdirAll(dir, 0o755)) // someone made them before the first run
	}
	r := repo{"web/web.container": container("app:1"), "web/conf/a": "1"}
	w.apply(r)
	for path, want := range map[string]os.FileMode{
		w.quadletFile(""): 0o700, w.quadletFile("web"): 0o700, w.quadletFile("web/conf"): 0o755, w.quadletFile("web/conf/a"): 0o644,
		w.host.Paths.State: 0o700, w.host.Paths.Runtime: 0o700,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, info.Mode().Perm(), err, want)
		}
	}
	if w.exists(filepath.Join(w.host.Paths.Runtime, "staging")) {
		t.Error("staging files are left")
	}

	w.must(os.Chmod(w.quadletFile("web/conf/a"), 0o600))
	w.must(os.Mkdir(filepath.Join(w.host.Paths.Runtime, "staging"), 0o700)) // left by a killed run
	w.apply(r)
	if w.exists(filepath.Join(w.host.Paths.Runtime, "staging")) {
		t.Error("staging files of an earlier run are left")
	}
	if info, err := os.Stat(w.quadletFile("web/conf/a")); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("a changed mode was not repaired: %v, %v", info.Mode().Perm(), err)
	}
}

func TestValidComponentWorksWithTheInstalledVersionOfARejectedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"net/shared.network": "[Network]\n", "web/web.container": container("app:1", "Network=shared.network")}
	w.apply(r)
	w.apply(r.with(repo{"net/x.kube": "", "web/web.container": container("app:2", "Network=shared.network")}))
	w.expectState("net", state.Pending, ".kube")
	w.expectState("web", state.Unconfirmed, "")
}
