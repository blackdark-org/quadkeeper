package reconcile_test

import (
	"os"
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func TestInstallsAndLeavesUnchangedComponentsAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/web.container": container("app:1", "Volume=./conf:/conf"), "web/conf/a": "x", "db/db.container": container("db:1")}

	w.apply(r)
	w.apply(r)

	w.expectState("web", state.Unconfirmed, "")
	w.expectState("db", state.Unconfirmed, "")
	w.expectStarts(map[string]int{"web.service": 1, "db.service": 1})
	if data, err := os.ReadFile(w.quadletFile("web/conf/a")); err != nil || string(data) != "x" {
		t.Errorf("config file: %q, %v", data, err)
	}
}

func TestRestartsOnlyWhatAChangeAffects(t *testing.T) {
	t.Parallel()
	base := repo{
		"web/web.container":     container("app:1", "Volume=./conf:/conf:ro", "Pod=web.pod"),
		"web/web.pod":           "[Pod]\n",
		"web/worker.container":  container("app:1", "EnvironmentFile=./worker.env"),
		"web/worker.env":        "A=1",
		"web/conf/nginx/a.conf": "1",
		"web/confidential":      "1",
		"web/tool.conf":         "1",
		"web/home.conf":         "1",
		"web/optional.env":      "1",
	}
	units := []string{"web.service", "web-pod.service", "worker.service", "tool.service"}
	tests := map[string]struct {
		change   repo
		restarts []string
	}{
		"the unit itself":              {repo{"web/worker.container": container("app:2")}, []string{"worker.service"}},
		"a file in a mounted folder":   {repo{"web/conf/nginx/a.conf": "2"}, []string{"web.service"}},
		"a new file in that folder":    {repo{"web/conf/new": "2"}, []string{"web.service"}},
		"a file with a similar name":   {repo{"web/confidential": "2"}, nil},
		"an env file":                  {repo{"web/worker.env": "A=2"}, []string{"worker.service"}},
		"a Quadlet drop-in":            {repo{"web/worker.container.d/x.conf": "[Container]\nExec=y\n"}, []string{"worker.service"}},
		"a systemd drop-in":            {repo{"web/worker.service.d/x.conf": "[Service]\nNice=5\n"}, []string{"worker.service"}},
		"a plain unit":                 {repo{"web/tool.service": "[Service]\nExecStart=/bin/tool2\n"}, []string{"tool.service"}},
		"a file with an absolute path": {repo{"web/tool.conf": "2"}, []string{"tool.service"}},
		"a file below %h":              {repo{"web/home.conf": "2"}, []string{"tool.service"}},
		"an optional env file":         {repo{"web/optional.env": "2"}, []string{"tool.service"}},
		"a pod and with it its member": {repo{"web/web.pod": "[Pod]\nPodName=x\n"}, []string{"web-pod.service", "web.service"}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			base := base.with(repo{"web/tool.service": "[Service]\nExecStart=/bin/tool --config=" + w.quadletFile("web/tool.conf") + " --home=%h/quadlet/quadkeeper/web/home.conf\nEnvironmentFile=-" + w.quadletFile("web/optional.env") + "\n"})
			w.apply(base)
			w.apply(base.with(test.change))
			want := map[string]int{}
			for _, unit := range units {
				want[unit] = 1
			}
			for _, unit := range test.restarts {
				want[unit] = 2
			}
			w.expectStarts(want)
			w.expectState("web", state.Unconfirmed, "")
		})
	}
}

// systemd restarts the first service a second time when it restarts the one it requires.
func TestUpdateOfServicesThatRequireEachOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	at := func(version string) repo {
		return repo{
			"web/a.service": "[Unit]\nRequires=b.service\n[Service]\nExecStart=/bin/a " + version + "\n",
			"web/b.service": "[Service]\nExecStart=/bin/b " + version + "\n",
		}
	}
	w.apply(at("1"))
	w.apply(at("2"))
	w.expectState("web", state.Unconfirmed, "")
	w.expectRuns("a.service", "/bin/a 2")
	w.expectRuns("b.service", "/bin/b 2")
}

func TestJobsAreInstalledButNotRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{
		"jobs/backup.container":  container("app:1"),
		"jobs/backup.timer":      "[Timer]\nOnCalendar=daily\n[Install]\nWantedBy=timers.target\n",
		"jobs/migrate.container": container("app:1", "[Service]", "Type=oneshot"),
		"jobs/once.service":      "[Service]\nType=oneshot\nExecStart=/bin/x\n",
		"jobs/other.service":     "[Service]\nExecStart=/bin/x\n",
		"jobs/nightly.timer":     "[Timer]\nOnCalendar=daily\nUnit=other.service\n",
		"jobs/inbox.service":     "[Service]\nExecStart=/bin/x\n",
		"jobs/inbox.path":        "[Path]\nPathExists=/x\n",
		"jobs/answer.service":    "[Service]\nType=oneshot\nExecStart=/bin/x\n",
		"jobs/web.socket":        "[Socket]\nListenStream=1\nService=answer.service\n",
	})
	w.expectState("jobs", state.Unconfirmed, "")
	w.expectStarts(map[string]int{
		"backup.timer": 1, "nightly.timer": 1, "inbox.path": 1, "web.socket": 1,
		"backup.service": 0, "migrate.service": 0, "once.service": 0, "other.service": 0, "inbox.service": 0, "answer.service": 0,
	})
	if !w.host.Enabled("backup.timer") || w.host.Enabled("nightly.timer") {
		t.Error("only the timer with an [Install] section should be enabled")
	}
}

func TestStartsNetworksAndVolumesButNotImages(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"shared/n.network": "[Network]\n", "shared/v.volume": "[Volume]\n", "shared/app.image": "[Image]\nImage=reg.example/app:1\n"}
	w.apply(r)
	w.confirm(r)
	w.expectState("shared", state.Ready, "")
	w.expectStarts(map[string]int{"n-network.service": 1, "v-volume.service": 1, "app-image.service": 0})
	if problems := w.status("shared").Problems(); len(problems) != 0 {
		t.Errorf("status problems %q", problems)
	}
}

func TestVolumeUnitOfPodman5StaysActive(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{"shared/v.volume": "[Volume]\n[Service]\nRemainAfterExit=yes\n"})
	w.expectState("shared", state.Unconfirmed, "")
	if !w.host.Active("v-volume.service") {
		t.Error("v-volume.service is not active")
	}
}

func TestVolumeThatCannotBeCreated(t *testing.T) {
	t.Parallel()
	for reason, behaviour := range map[string]hosttest.Behaviour{
		"was not ready within 5m0s": {Hangs: true},
		"v-volume.service failed":   {Crashes: true},
	} {
		w := newWorld(t)
		w.host.Behaviours["v.volume"] = behaviour
		w.apply(repo{"shared/v.volume": "[Volume]\n"})
		w.expectState("shared", state.Held, reason)
	}
}

func TestPinsImagesByDigest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{
		"web/web.container":   container("app:1"),
		"web/via.container":   "[Container]\nImage=shared.image\n",
		"web/env":             "1",
		"images/shared.image": "[Image]\nImage=reg.example/db:1\n",
	}
	w.apply(r)
	if got := w.host.Running("web.service"); !strings.Contains(got, "Image=reg.example/app@sha256:app1") {
		t.Errorf("web runs %s", got)
	}
	if got := w.host.Running("via.service"); !strings.Contains(got, "Image=reg.example/db@sha256:db1") {
		t.Errorf("via runs %s", got)
	}

	w.host.Registry["reg.example/app:1"] = "sha256:moved"
	w.host.Local["reg.example/app:1"] = "sha256:moved"
	w.host.Registry["reg.example/app:2"] = "sha256:app1" // the old image stays available by digest
	w.host.Local["reg.example/app:2"] = "sha256:app1"
	pulls := len(w.host.Pulls)
	w.apply(r.with(repo{"web/env": "2"}))
	w.expectStarts(map[string]int{"web.service": 1})
	if len(w.host.Pulls) != pulls {
		t.Errorf("an unrelated change downloaded %v", w.host.Pulls[pulls:])
	}
}

func TestMissingImageChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/web.container": container("app:1"), "db/db.container": container("db:1")}
	w.apply(r)
	w.apply(r.with(repo{"web/web.container": container("gone:1"), "db/db.container": container("db:1", "Exec=new")}))
	w.expectState("web", state.Pending, "reg.example/gone:1: manifest unknown")
	w.expectState("db", state.Unconfirmed, "")
	w.expectStarts(map[string]int{"web.service": 1, "db.service": 2})

	w.host.Registry["reg.example/gone:1"] = "sha256:back"
	w.apply(r.with(repo{"web/web.container": container("gone:1")}))
	w.expectState("web", state.Unconfirmed, "")
}

func TestServiceThatDoesNotStartIsHeldAndNotRetried(t *testing.T) {
	t.Parallel()
	for name, breakIt := range map[string]func(*world){
		"failed (exit-code)":        func(w *world) { w.host.Behaviours["app1"] = hosttest.Behaviour{Crashes: true} },
		"was not ready within 5m0s": func(w *world) { w.host.Behaviours["app1"] = hosttest.Behaviour{Hangs: true} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			breakIt(w)
			r := repo{"web/web.container": container("app:1")}
			w.apply(r)
			w.apply(r)
			w.expectState("web", state.Held, name)
			w.expectStarts(map[string]int{"web.service": 1})
		})
	}
}

func TestUnitsWithInstallSectionFollowTheirChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/a.service": "[Service]\nExecStart=/bin/a\n[Install]\nWantedBy=default.target\n"}
	w.apply(r)
	if !w.host.Enabled("a.service") {
		t.Error("not enabled")
	}
	w.apply(repo{"web/a.service": "[Service]\nExecStart=/bin/a\n"})
	if w.host.Enabled("a.service") {
		t.Error("still enabled without an [Install] section")
	}
}

func TestUnitWithInstallSectionStaysEnabled(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	const install = "\n[Install]\nWantedBy=default.target\n"
	job := repo{"web/job.service": "[Service]\nExecStart=/bin/job" + install}
	w.apply(job.with(repo{"web/job.timer": "[Timer]\nOnCalendar=daily" + install}))
	w.host.BeforeChange = func(name string) {
		if name == "disable job.service" {
			t.Error("disabled together with its timer")
		}
	}
	w.apply(job)
	w.host.BeforeChange = nil

	w.must(w.host.Disable(t.Context(), "job.service"))
	w.apply(job)
	if !w.host.Enabled("job.service") {
		t.Error("not enabled again after someone disabled it")
	}
	w.expectStarts(map[string]int{"job.service": 1})
}

func TestBrokenUpdateIsNotMistakenForTheOldService(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/web.container": container("app:1"), "web/component.toml": "[health]\nsettle = \"0s\"\n"}
	w.apply(r)
	w.host.Behaviours["app2"] = hosttest.Behaviour{Crashes: true}
	w.apply(r.with(repo{"web/web.container": container("app:2")}))
	w.expectState("web", state.Held, "web.service failed") // nothing was confirmed yet
	if counts := w.status("web").Counts; counts != (state.Counts{Updates: 1, Failures: 1}) {
		t.Errorf("counted %+v", counts)
	}
}

func TestNewTagIsDownloadedEvenIfAnOldCopyIsOnTheHost(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.host.Local["reg.example/app:1"] = "sha256:stale"
	w.apply(repo{"web/web.container": container("app:1")})
	if got := w.host.Running("web.service"); !strings.Contains(got, "@sha256:app1") {
		t.Errorf("web runs %s", got)
	}
}

func TestPullNeverUsesOnlyLocalImages(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{"web/web.container": container("app:1", "Pull=never")}
	w.apply(r)
	w.expectState("web", state.Pending, "Pull=never")
	w.host.Local["reg.example/app:1"] = "sha256:local"
	w.apply(r)
	w.expectState("web", state.Unconfirmed, "")
	if len(w.host.Pulls) > 0 {
		t.Errorf("downloaded %v", w.host.Pulls)
	}
}

func TestStoppedServiceNeedsAttention(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(repo{"web/web.service": "[Service]\nExecStart=/x\n"})
	expect := func(name string, want bool) {
		t.Helper()
		status, err := w.runner.Status(t.Context())
		if err != nil || status.NeedsAttention() != want {
			t.Errorf("%s: needs attention: %t, %v", name, status.NeedsAttention(), err)
		}
	}
	expect("running", false)
	_ = w.host.Stop(t.Context(), "web.service")
	expect("stopped", true)
	w.must(w.runner.Suspend(t.Context(), "web"))
	expect("suspended", false)
}

func TestImageFileWithADigest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	at := func(digest string) repo {
		return repo{"web/web.container": "[Container]\nImage=app.image\n", "web/app.image": "[Image]\nImage=reg.example/app@" + digest + "\n"}
	}
	for _, digest := range []string{"sha256:app1", "sha256:app2"} {
		w.apply(at(digest))
		w.expectRuns("web.service", "Image=reg.example/app@"+digest)
	}
	w.expectStarts(map[string]int{"web.service": 2})
}
