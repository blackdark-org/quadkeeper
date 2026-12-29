//go:build e2e

package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func image(registry string) string {
	return "[Image]\nImage=" + registry + "/app:1\nTLSVerify=false\n"
}

// container stops at once when it is told to; a plain sleep would ignore the signal.
const container = "[Container]\nImage=e2e.image\nExec=sh -c 'trap \"exit 0\" TERM; sleep infinity & wait'\n"

func TestInstallUpdateRemove(t *testing.T) {
	i := newInstance(t)
	registry, stopRegistry := startRegistry(t)
	files := map[string]string{
		"app/component.toml":             quick,
		"app/e2e.image":                  image(registry),
		"app/e2e-web.container":          container + "ContainerName=e2e-custom\nHealthCmd=true\nHealthInterval=500ms\nUser=1234\nVolume=./conf:/conf:ro\nVolume=e2e-data.volume:/data\nNetwork=e2e-net.network\n",
		"app/e2e-web.container.d/x.conf": "[Container]\nEnvironment=FROM_DROP_IN=yes\n",
		"app/conf/a/b":                   "one",
		"app/e2e-worker.container":       container + "Pod=e2e-pod.pod\nHealthCmd=true\nHealthInterval=500ms\n",
		"app/e2e-pod.pod":                "[Pod]\n",
		"app/e2e-net.network":            "[Network]\n",
		"app/e2e-data.volume":            "[Volume]\n",
		"app/e2e-unused.volume":          "[Volume]\n",
		"app/e2e-job.service":            "[Service]\nType=oneshot\nExecStart=/usr/bin/false\n",
		"app/e2e-job.timer":              "[Timer]\nOnCalendar=yearly\n[Install]\nWantedBy=timers.target\n",
	}
	i.commit(files)
	i.mustRun()

	i.expect("mounted config and drop-in", i.command("podman", "exec", "e2e-custom", "sh", "-c", "cat /conf/a/b; echo $FROM_DROP_IN"), "oneyes")
	i.expect("timer", i.property("e2e-job.timer", "ActiveState")+" "+i.property("e2e-job.timer", "UnitFileState"), "active enabled")
	i.expect("job", i.property("e2e-job.service", "ActiveState"), "inactive")
	i.expectContains("image", i.property("e2e-web.service", "ExecStart"), registry+"/app@sha256:")

	// From here on nothing may need the registry.
	stopRegistry()
	web, worker := i.property("e2e-web.service", "InvocationID"), i.property("e2e-worker.service", "InvocationID")
	i.mustRun()
	i.expect("web after a run without changes", i.property("e2e-web.service", "InvocationID"), web)

	i.command("systemctl", i.user("disable", "e2e-job.timer")...)
	i.mustRun()
	i.expect("timer that was disabled by hand", i.property("e2e-job.timer", "UnitFileState"), "enabled")

	files["app/conf/a/b"] = "two"
	i.commit(files)
	i.mustRun()
	i.expect("changed config", i.command("podman", "exec", "e2e-custom", "cat", "/conf/a/b"), "two")
	i.expect("worker after a change that is not its own", i.property("e2e-worker.service", "InvocationID"), worker)

	files["app/e2e-pod.pod"] = "[Pod]\nPodName=e2e-renamed\n"
	i.commit(files)
	i.mustRun()
	if i.property("e2e-worker.service", "InvocationID") == worker {
		t.Error("the container did not restart with its pod")
	}

	i.commit(map[string]string{"other/e2e-other.service": sleeper, "other/component.toml": quick})
	i.mustRun()
	i.expect("removed service", i.property("e2e-web.service", "LoadState"), "not-found")
	i.expect("removed timer", i.property("e2e-job.timer", "LoadState")+i.property("e2e-job.timer", "ActiveState"), "not-foundinactive")
	i.expect("volume and network of the removed component", i.command("podman", "volume", "ls", "-q", "--filter=name=e2e-data")+" "+i.command("podman", "network", "ls", "-q", "--filter=name=e2e-net"), "systemd-e2e-data systemd-e2e-net")
	i.expect("new service", i.property("e2e-other.service", "ActiveState"), "active")
}

func TestServiceOfASocket(t *testing.T) {
	i := newInstance(t)
	// The program tells whether systemd handed it the socket.
	service := func(command string) string {
		return "[Service]\nExecStart=/bin/sh -c 'test \"$$LISTEN_FDS\" = 1 && " + command + "'\n"
	}
	listen := func(port string) string {
		return "[Socket]\nListenStream=127.0.0.1:" + port + "\n[Install]\nWantedBy=sockets.target\n"
	}
	port := freePort(t)
	files := map[string]string{
		"app/component.toml":     quick,
		"app/e2e-demand.service": service("true"),
		"app/e2e-demand.socket":  listen(port),
	}
	i.commit(files)
	i.waitFor("app", "ready") // although the program ends at once

	files["app/e2e-demand.service"] = service("exec sleep 1000")
	i.commit(files)
	i.waitFor("app", "ready")
	first := i.property("e2e-demand.service", "InvocationID")

	files["app/e2e-demand.service"] = service("exec sleep 2000")
	i.commit(files)
	i.mustRun()
	if i.property("e2e-demand.service", "InvocationID") == first {
		t.Error("the running service was not updated")
	}
	i.waitFor("app", "ready")

	port = freePort(t)
	files["app/e2e-demand.socket"] = listen(port)
	i.commit(files)
	i.waitFor("app", "ready")
	i.expect("the service of a changed socket", i.property("e2e-demand.service", "ActiveState"), "active")
	i.expectContains("changed socket", i.property("e2e-demand.socket", "Listen"), port)

	files["app/e2e-demand.service"] = service("exit 3")
	files["app/e2e-demand.socket"] = listen(freePort(t))
	i.commit(files)
	i.waitFor("app", "rolled back")
	i.expectContains("command after the rollback", i.property("e2e-demand.service", "ExecStart"), "sleep 2000")
	i.expectContains("socket after the rollback", i.property("e2e-demand.socket", "Listen"), port)

	// Once it is confirmed, it may stop, and a connection starts it again.
	files["app/e2e-demand.service"] = service("sleep 1")
	files["app/e2e-demand.socket"] = listen(port)
	i.commit(files)
	i.mustRun()
	time.Sleep(1200 * time.Millisecond) // longer than the program runs after the first check
	i.waitFor("app", "ready")
	i.expect("service without connections", i.property("e2e-demand.service", "ActiveState"), "inactive")
	connection, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	i.mustBeActive("e2e-demand.service")
}

func TestSecretsAndValidation(t *testing.T) {
	t.Setenv("SOPS_AGE_KEY_FILE", "/usr/local/bin/testdata/age.key")
	secrets, err := os.ReadFile("/usr/local/bin/testdata/secrets.yaml")
	if err != nil {
		t.Fatal(err)
	}
	i := newInstance(t)
	registry, _ := startRegistry(t)
	i.command("podman", "secret", "create", "e2e of others", "/etc/hostname")
	t.Cleanup(func() { i.command("podman", "secret", "rm", "e2e of others") })
	i.expectContains("secret of someone else", i.command("podman", "secret", "ls", "--format={{.Name}}"), "e2e of others")
	unit := "[Container]\nImage=e2e.image\nHealthCmd=true\nHealthInterval=500ms\nEnvironmentFile=./app.env\nSecret=e2e-db,type=env,target=DB\nVolume=./app.env:/app.env\nUser=1234\nExec=sh -c 'trap \"exit 0\" TERM; sleep infinity & wait'\n"
	files := map[string]string{
		"/secrets/shared.yaml":  string(secrets),
		"/values/e2e.toml":      "name = \"from values\"\n",
		"app/component.toml":    quick + "[podman_secrets]\ne2e-db = \"paperless.db_password\"\n",
		"app/e2e.image":         image(registry),
		"app/e2e-app.container": unit,
		"app/app.env.gotmpl":    "PORT={{.secrets.paperless.port}}\nNAME={{.values.name}}\n",
	}
	show := func() string {
		return i.command("podman", "exec", "systemd-e2e-app", "sh", "-c", "echo $DB $PORT $NAME")
	}
	i.commit(files)
	i.expectContains("valid repository", i.command("quadkeeper", "validate", "--repo", i.repo), "0 errors, 0 warnings")
	i.waitFor("app", "ready")
	i.expect("secrets", show(), "hunter2-secret 5432 from values")

	i.command("podman", "secret", "rm", "e2e-db")
	i.mustRun()
	i.expect("restored secret", show(), "hunter2-secret 5432 from values")

	files["app/component.toml"] = quick + "[podman_secrets]\ne2e-db = \"paperless.port\"\n"
	files["app/e2e-app.container"] = strings.Replace(unit, "sh -c '", "sh -c '[ $$DB = 5432 ] && exit 1; ", 1)
	i.commit(files)
	i.run()
	i.expectContains("bad secret", i.status("app"), "rolled back: ")
	i.expect("secrets after the rollback", show(), "hunter2-secret 5432 from values")

	i.commit(map[string]string{
		"app/e2e-warn.service": "[Service]\nExecStart=/nope/tool\n",
		"bad/e2e-bad.service":  "[Unit]\nRequires=e2e-nope.service\n[Service]\nExecStart=/nope/tool\n",
	})
	out := i.command("quadkeeper", "validate", "--repo", i.repo)
	i.expectContains("missing program", out, ": app: e2e-warn.service: Command /nope/tool is not executable")
	i.expectContains("missing unit", out, ": bad: e2e-bad.service: ")
	i.expectContains("summary", out, "1 errors, 2 warnings")
	i.run()
	i.expect("removed secret", i.command("podman", "secret", "ls", "--filter=name=e2e-db", "--format={{.Name}}"), "e2e-db") // app is invalid on the host and stays
}

func TestRejectedComponents(t *testing.T) {
	i := newInstance(t)
	quadlets := "/etc/containers/systemd"
	if !isRoot {
		quadlets = filepath.Join(os.Getenv("HOME"), ".config/containers/systemd")
	}
	foreign := filepath.Join(quadlets, "e2e-others/e2e-foreign.container")
	if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(foreign)) })
	if err := errors.Join(os.WriteFile(foreign, []byte("[Container]\nImage=localhost/x:1\n"), 0o644),
		os.WriteFile(filepath.Join(filepath.Dir(foreign), "e2e-others.network"), []byte("[Network]\n"), 0o644),
		os.WriteFile(filepath.Join(filepath.Dir(foreign), "e2e-others.volume"), []byte("[Volume]\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	i.command("systemctl", i.user("daemon-reload")...)

	broken := map[string]string{
		"key/e2e-key.container":         "[Container]\nImagee=x\n",
		"network/e2e-network.container": "[Container]\nImage=localhost/x:1\nNetwork=nope.network\n",
		"plain/e2e-plain.service":       "[Service]\nType=simple\n",
		"timer/e2e-timer.timer":         "[Timer]\nOnCalendar=bogus\n",
		"image/e2e-image.container":     "[Container]\nImage=localhost:1/x:1\nNetwork=e2e-others.network\nVolume=e2e-others.volume:/data\n",
		"foreign/e2e-foreign.container": "[Container]\nImage=localhost/x:1\n",
		"foreign/e2e-foreign2.service":  sleeper,
		"escape/e2e-escape.container":   "[Container]\nImage=localhost/x:1\nServiceName=../../e2e-escape\n",
		"line/e2e-line.container":       "[Container]\nImage=localhost/x:1\n[Service]\n[a]b=c\n",
	}
	files := maps.Clone(broken)
	files["good/component.toml"] = quick
	files["good/e2e-good.service"] = "[Service]\nTimeoutStopSec=1\nExecStart=" + quadlets + "/quadkeeper/good/sleep.sh\n"
	files["good/sleep.sh"] = "#!/bin/sh\nexec sleep infinity\n"
	i.commit(files)
	if _, ok := i.run(); ok {
		t.Error("the run did not report a problem")
	}

	i.expect("good", i.status("good"), "unconfirmed: ")
	i.expect("good", i.property("e2e-good.service", "ActiveState"), "active")
	for name, reason := range map[string]string{
		"key":     "pending: e2e-key.container: unsupported key 'Imagee'",
		"network": "pending: e2e-network.container: ",
		"plain":   "pending: e2e-plain.service: ",
		"timer":   "pending: e2e-timer.timer: ",
		"image":   "pending: image localhost:1/x:1: ",
		"escape":  "pending: e2e-escape.container: ServiceName has to be a name",
		"line":    "pending: e2e-line.container: Podman does not accept this file",
		"foreign": "pending: e2e-foreign.service already exists: " + foreign,
	} {
		i.expectContains(name, i.status(name), reason)
	}
}

// quick makes a component pass its checks fast.
const quick = "[health]\nsettle = \"500ms\"\ntimeout = \"20s\"\nconfirm_after = \"100ms\"\n"

const sleeper = "[Service]\nTimeoutStopSec=1\nExecStart=/usr/bin/sleep infinity\n"

func TestFailedUpdateIsRolledBack(t *testing.T) {
	i := newInstance(t)
	registry, _ := startRegistry(t)
	good := map[string]string{"app/component.toml": quick, "app/e2e.image": image(registry), "app/e2e-app.container": container, "app/conf": "good"}
	i.commit(good)
	i.waitFor("app", "ready")

	for name, test := range map[string]struct{ unit, reason string }{
		"crash":          {"[Container]\nImage=e2e.image\nExec=false\n", "failed (exit-code)"},
		"long delay":     {"[Container]\nImage=e2e.image\nExec=false\n[Service]\nRestart=always\nRestartSec=10\n", "restarted by systemd"},
		"start limit":    {"[Container]\nImage=e2e.image\nExec=false\nHealthCmd=true\n[Service]\nRestart=always\nRestartSec=100ms\n", "failed ("},
		"unhealthy":      {container + "HealthCmd=false\nHealthInterval=300ms\nHealthRetries=2\n", "is unhealthy"},
		"Notify=healthy": {container + "HealthCmd=false\nHealthInterval=300ms\nHealthRetries=2\nNotify=healthy\n", "is unhealthy"},
	} {
		bad := maps.Clone(good)
		bad["app/e2e-app.container"], bad["app/conf"] = test.unit, "bad"
		i.commit(bad)
		begin := time.Now()
		i.run()
		if took := time.Since(begin); took > 15*time.Second {
			t.Errorf("%s: took %s", name, took)
		}
		i.expectContains(name, i.status("app"), "rolled back: e2e-app.service ")
		i.expectContains(name, i.status("app"), test.reason)
		i.expect(name, i.property("e2e-app.service", "ActiveState"), "active")
		i.commit(good)
		invocation := i.property("e2e-app.service", "InvocationID")
		i.mustRun()
		i.expect(name+" after the revert", i.status("app")+i.property("e2e-app.service", "InvocationID"), "ready: "+invocation)
	}
}

func TestCrashBeforeConfirmationIsRolledBack(t *testing.T) {
	i := newInstance(t)
	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": sleeper})
	i.waitFor("app", "ready")
	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": "[Service]\nExecStart=/usr/bin/sleep 1.5\nRestart=always\nRestartSec=100ms\n"})
	i.mustRun()
	i.expect("after the first check", i.status("app"), "unconfirmed: ")
	time.Sleep(1500 * time.Millisecond)
	i.run()
	i.expectContains("after the crash", i.status("app"), "rolled back: e2e-app.service crashed")
	i.expectContains("the old version", i.property("e2e-app.service", "ExecStart"), "sleep infinity")
}

func TestKilledRunIsFinishedByTheNext(t *testing.T) {
	i := newInstance(t)
	for n, delay := range []time.Duration{20, 60, 120, 250, 500} {
		text := fmt.Sprintf("[Service]\nTimeoutStopSec=1\nExecStart=/usr/bin/sleep %d\n", 1000+n)
		i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": text})
		run := i.runCommand()
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(delay * time.Millisecond)
		_ = run.Process.Kill()
		_ = run.Wait()
		i.waitFor("app", "ready")
		i.expectContains(fmt.Sprintf("killed after %d ms", delay), i.property("e2e-app.service", "ExecStart"), fmt.Sprintf("sleep %d", 1000+n))
	}
}

func TestServiceWhoseDependencyFailsIsHeld(t *testing.T) {
	i := newInstance(t)
	files := map[string]string{"app/component.toml": "on_failure = \"hold\"\n" + quick, "app/e2e-app.service": sleeper}
	i.commit(files)
	i.mustRun()
	files["app/e2e-app.service"] = "[Unit]\nRequires=e2e-dep.service\nAfter=e2e-dep.service\n[Service]\nExecStart=/usr/bin/sleep infinity\n"
	files["app/e2e-dep.service"] = "[Service]\nType=notify\nExecStart=/usr/bin/false\n"
	i.commit(files)
	begin := time.Now()
	i.run()
	if took := time.Since(begin); took > 15*time.Second {
		t.Errorf("took %s", took)
	}
	i.expectContains("app", i.status("app"), "held: e2e-")
}

func TestChangedNetwork(t *testing.T) {
	i := newInstance(t)
	// quadkeeper keeps networks, so an earlier run of this test leaves its own behind.
	_ = exec.Command("podman", "network", "rm", "--force", "systemd-e2e-shared").Run()
	prefix := "10.98." // both modes run at the same time on one machine
	if !isRoot {
		prefix = "10.97."
	}
	registry, _ := startRegistry(t)
	files := map[string]string{
		"net/component.toml":      quick,
		"net/e2e.image":           image(registry),
		"net/e2e-shared.network":  "[Network]\nSubnet=" + prefix + "1.0/24\n",
		"net/e2e-proxy.container": container + "Network=e2e-shared.network\n",
		"web/component.toml":      "depends_on = [\"net\"]\n" + quick,
		"web/e2e-web.container":   container + "Network=e2e-shared.network\n",
		"web/e2e-named.container": container + "Network=systemd-e2e-shared\n",
	}
	subnet := func() string {
		return i.command("podman", "network", "inspect", "systemd-e2e-shared", "--format={{range .Subnets}}{{.Subnet}}{{end}}")
	}
	i.commit(files)
	i.waitFor("net", "ready")
	i.waitFor("web", "ready")

	files["net/e2e-shared.network"] = "[Network]\nSubnet=" + prefix + "2.0/24\n"
	i.commit(files)
	i.run()
	i.expectContains("without permission", i.status("net"), "pending: e2e-shared.network changed")
	i.expect("network without permission", subnet(), prefix+"1.0/24")

	i.command("podman", "run", "--detach", "--name=e2e-guest", "--network=systemd-e2e-shared", "--stop-timeout=0", registry+"/app:1", "sleep", "100")
	t.Cleanup(func() { i.command("podman", "rm", "--force", "--time=0", "e2e-guest") })
	i.command("quadkeeper", "recreate", "net")
	i.run()
	i.expectContains("with a guest", i.status("net"), "container e2e-guest uses the network")
	i.command("podman", "rm", "--force", "--time=0", "e2e-guest")

	i.mustRun()
	i.expect("net", i.status("net"), "unconfirmed: ")
	i.expect("network", subnet(), prefix+"2.0/24")
	i.expect("service of another component", i.property("e2e-web.service", "ActiveState"), "active")
	i.mustBeActive("e2e-named.service")

	// A gateway outside the subnet makes Podman refuse the network, so the old one has to come back.
	i.waitFor("net", "ready")
	files["net/e2e-shared.network"] = "[Network]\nSubnet=" + prefix + "3.0/24\nGateway=10.99.0.1\n"
	files["net/component.toml"] = "recreate_networks = true\n" + quick
	i.commit(files)
	i.run()
	i.expectContains("broken network", i.status("net"), "rolled back: ")
	i.expect("network after the rollback", subnet(), prefix+"2.0/24")
	i.mustBeActive("e2e-web.service")
}

func TestRollbackAfterPruneWithoutRegistry(t *testing.T) {
	i := newInstance(t)
	registry, stopRegistry := startRegistry(t)
	files := map[string]string{"app/component.toml": quick, "app/e2e.image": image(registry), "app/e2e-app.container": container}
	i.commit(files)
	i.waitFor("app", "ready")
	keepers := func() string { return i.command("podman", "ps", "--all", "--quiet", "--filter=label=quadkeeper.keep") }
	i.expect("protected images of a ready component", keepers(), "")

	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": "[Service]\nExecStart=/usr/bin/sleep 2\n"})
	i.mustRun()
	stopRegistry()
	i.command("podman", "image", "prune", "--all", "--force")
	time.Sleep(2 * time.Second)
	i.run()
	i.expectContains("app", i.status("app"), "rolled back: ")
	i.expectContains("app", i.property("e2e-app.service", "ExecStart"), "podman")
	i.expect("protected images after the rollback", keepers(), "")
}

// installPackaged installs units from packaging with a settings file.
func (i *instance) installPackaged(settings string, names ...string) {
	units, config, packaged := "/etc/systemd/system/", "/etc/quadkeeper", "/usr/local/bin/systemd/system/"
	if !isRoot {
		units, config = os.Getenv("HOME")+"/.config/systemd/user/", os.Getenv("HOME")+"/.config/quadkeeper"
		packaged = "/usr/local/bin/systemd/user/"
	}
	i.command("mkdir", "-p", units, config)
	settings = "repository = \"" + i.repo + "\"\nbranch = \"master\"\nhost = \"e2e\"\n" + settings
	if err := os.WriteFile(config+"/config.toml", []byte(settings), 0o600); err != nil {
		i.Fatal(err)
	}
	for _, name := range names {
		i.command("cp", packaged+name, units)
	}
	i.command("systemctl", i.user("daemon-reload")...)
	i.Cleanup(func() {
		for _, name := range names {
			i.command("systemctl", i.user("disable", "--now", name)...)
			i.command("rm", units+name)
		}
		i.command("rm", "-r", config)
	})
}

// The units in packaging run quadkeeper with a settings file and a repository that has to be fetched.
func TestTimer(t *testing.T) {
	i := newInstance(t)
	metrics := t.TempDir() + "/quadkeeper.prom"
	i.installPackaged("[metrics]\nfile = \""+metrics+"\"\n", "quadkeeper.service", "quadkeeper.timer")
	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": sleeper})
	i.command("systemctl", i.user("enable", "--now", "quadkeeper.timer")...)
	i.command("systemctl", i.user("start", "quadkeeper.service")...)
	i.expect("app", i.status("app"), "unconfirmed: ")
	i.expect("service", i.property("e2e-app.service", "ActiveState"), "active")
	i.expect("timer", i.property("quadkeeper.timer", "ActiveState"), "active")
	i.expect("result", i.property("quadkeeper.service", "Result"), "success")
	i.expectContains("metrics", i.command("cat", metrics), `component="app",state="unconfirmed"} 1`)
}

func TestServe(t *testing.T) {
	i := newInstance(t)
	messages := make(chan string, 10)
	apprise := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		messages <- string(body)
	}))
	defer apprise.Close()
	expectMessage := func(want string) {
		t.Helper()
		select {
		case got := <-messages:
			i.expectContains("message", got, want)
		case <-time.After(20 * time.Second):
			t.Fatalf("no message about %q", want)
		}
	}
	address := "127.0.0.1:9853"
	if !isRoot {
		address = "127.0.0.1:9854"
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	i.installPackaged(fmt.Sprintf("[notifications]\nurl = %q\n[serve]\nlisten = %q\ninterval = \"1h\"\nwebhook_secret_file = %q\n", apprise.URL, address, secret), "quadkeeper-serve.service")
	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": sleeper})
	i.command("systemctl", i.user("enable", "--now", "quadkeeper-serve.service")...)
	expectMessage("app unconfirmed")

	i.commit(map[string]string{"app/component.toml": quick, "app/e2e-app.service": sleeper, "bad/e2e-bad.kube": ""})
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte("{}"))
	request, _ := http.NewRequest(http.MethodPost, "http://"+address+"/webhook", strings.NewReader("{}"))
	request.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusAccepted {
		t.Fatalf("webhook: %v, %v", response, err)
	}
	_ = response.Body.Close()
	expectMessage("**bad** pending")
	i.expectContains("metrics", i.command("curl", "-s", "http://"+address+"/metrics"), `component="bad",state="pending"} 1`)
	journal := i.command("journalctl", i.user("--no-pager", "--output=cat", "--unit=quadkeeper-serve.service")...)
	i.expectContains("journal", journal, `"msg":"state changed","component":"bad","state":"pending"`)
	i.command("systemctl", i.user("stop", "quadkeeper-serve.service")...)
	i.expect("result", i.property("quadkeeper-serve.service", "Result"), "success")
	i.expect("app after the end", i.property("e2e-app.service", "ActiveState"), "active")
}

func rebootRepository() string { return filepath.Join(os.Getenv("HOME"), "reboot-test") }

// TestBeforeReboot has to stay the last test that runs before the reboot. TestAfterReboot continues once the host is up again.
func TestBeforeReboot(t *testing.T) {
	i := openInstance(t, rebootRepository(), false)
	i.commit(map[string]string{
		"app/component.toml": "[health]\nsettle = \"500ms\"\ntimeout = \"30s\"\nconfirm_after = \"3s\"\n",
		// Fails until it has been tried three times since the boot, like a service that waits for its database.
		"app/e2e-app.service": "[Service]\nType=exec\nExecStart=/bin/sh -c 'echo >> %t/e2e-tries; [ $(wc -l < %t/e2e-tries) -gt 3 ] && exec sleep infinity'\nRestart=always\nRestartSec=1\nTimeoutStopSec=1\n[Install]\nWantedBy=default.target\n",
	})
	tries := "/run/e2e-tries"
	if !isRoot {
		tries = os.Getenv("XDG_RUNTIME_DIR") + "/e2e-tries"
	}
	if err := os.WriteFile(tries, []byte("\n\n\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	i.mustRun()
	i.expect("before the reboot", i.status("app"), "unconfirmed: ")
}

func TestAfterReboot(t *testing.T) {
	i := openInstance(t, rebootRepository(), true)
	i.mustRun()
	i.expect("after the reboot", i.status("app"), "unconfirmed: ")
	i.expect("restarts during the boot", i.property("e2e-app.service", "NRestarts"), "3")
	i.waitFor("app", "ready")
}

func BenchmarkRunWithoutChanges(b *testing.B) {
	i := newInstance(b)
	registry, _ := startRegistry(b)
	files := map[string]string{"image/e2e.image": image(registry)}
	for n := range 50 {
		files[fmt.Sprintf("c%d/e2e-%d.container", n, n)] = container
		files[fmt.Sprintf("c%d/component.toml", n)] = quick
	}
	i.commit(files)
	i.mustRun()
	for b.Loop() {
		i.mustRun()
	}
}
