//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func image(registry string) string {
	return "[Image]\nImage=" + registry + "/app:1\nTLSVerify=false\n"
}

const container = "[Container]\nImage=e2e.image\nExec=sleep infinity\nStopTimeout=1\n"

func TestInstallUpdateRemove(t *testing.T) {
	i := newInstance(t)
	registry, stopRegistry := startRegistry(t)
	files := map[string]string{
		"app/e2e.image":                  image(registry),
		"app/e2e-web.container":          container + "ContainerName=e2e-custom\nUser=1234\nVolume=./conf:/conf:ro\nVolume=e2e-data.volume:/data\nNetwork=e2e-net.network\n",
		"app/e2e-web.container.d/x.conf": "[Container]\nEnvironment=FROM_DROP_IN=yes\n",
		"app/conf/a/b":                   "one",
		"app/e2e-worker.container":       container + "Pod=e2e-pod.pod\n",
		"app/e2e-pod.pod":                "[Pod]\n",
		"app/e2e-net.network":            "[Network]\n",
		"app/e2e-data.volume":            "[Volume]\n",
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

	i.commit(map[string]string{"other/e2e-other.service": "[Service]\nExecStart=/usr/bin/sleep infinity\n"})
	i.mustRun()
	i.expect("removed service", i.property("e2e-web.service", "LoadState"), "not-found")
	i.expect("removed timer", i.property("e2e-job.timer", "LoadState")+i.property("e2e-job.timer", "ActiveState"), "not-foundinactive")
	i.expect("volume and network of the removed component", i.command("podman", "volume", "ls", "-q", "--filter=name=e2e-data")+" "+i.command("podman", "network", "ls", "-q", "--filter=name=e2e-net"), "systemd-e2e-data systemd-e2e-net")
	i.expect("new service", i.property("e2e-other.service", "ActiveState"), "active")
}

func TestRejectedComponents(t *testing.T) {
	i := newInstance(t)
	foreign := "/etc/containers/systemd/e2e-foreign.container"
	if !isRoot {
		foreign = filepath.Join(os.Getenv("HOME"), ".config/containers/systemd/e2e-foreign.container")
	}
	if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, []byte("[Container]\nImage=localhost/x:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(foreign) })
	i.command("systemctl", i.user("daemon-reload")...)

	service := "[Service]\nExecStart=/usr/bin/sleep infinity\n"
	broken := map[string]string{
		"key/e2e-key.container":         "[Container]\nImagee=x\n",
		"network/e2e-network.container": "[Container]\nImage=localhost/x:1\nNetwork=nope.network\n",
		"plain/e2e-plain.service":       "[Service]\nType=simple\n",
		"timer/e2e-timer.timer":         "[Timer]\nOnCalendar=bogus\n",
		"image/e2e-image.container":     "[Container]\nImage=localhost:1/x:1\n",
		"foreign/e2e-foreign.container": "[Container]\nImage=localhost/x:1\n",
		"foreign/e2e-foreign2.service":  service,
	}
	files := maps.Clone(broken)
	files["good/e2e-good.service"] = service
	i.commit(files)
	if _, ok := i.run(); ok {
		t.Error("the run did not report a problem")
	}

	i.expect("good", i.reason("good"), "ready: ")
	i.expect("good", i.property("e2e-good.service", "ActiveState"), "active")
	for name, reason := range map[string]string{
		"key":     "pending: e2e-key.container: unsupported key 'Imagee'",
		"network": "pending: e2e-network.container: ",
		"plain":   "pending: e2e-plain.service: ",
		"timer":   "pending: e2e-timer.timer: ",
		"image":   "pending: image localhost:1/x:1: ",
		"foreign": "pending: e2e-foreign.service already exists: " + foreign,
	} {
		i.expectContains(name, i.reason(name), reason)
	}
}

func TestServiceThatFailsIsHeld(t *testing.T) {
	i := newInstance(t)
	files := map[string]string{"app/e2e-app.service": "[Service]\nExecStart=/usr/bin/sleep infinity\n"}
	i.commit(files)
	i.mustRun()
	files["app/e2e-app.service"] = "[Unit]\nRequires=e2e-dep.service\nAfter=e2e-dep.service\n[Service]\nExecStart=/usr/bin/sleep infinity\n"
	files["app/e2e-dep.service"] = "[Service]\nType=notify\nExecStart=/usr/bin/false\n"
	i.commit(files)
	i.run()
	i.expectContains("app", i.reason("app"), "held: ")
}

func BenchmarkRunWithoutChanges(b *testing.B) {
	i := newInstance(b)
	registry, _ := startRegistry(b)
	files := map[string]string{"image/e2e.image": image(registry)}
	for n := range 50 {
		files[fmt.Sprintf("c%d/e2e-%d.container", n, n)] = container
	}
	i.commit(files)
	i.mustRun()
	for b.Loop() {
		i.mustRun()
	}
}
