package reconcile_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

var withSecret = repo{
	"web/web.container":  container("app:1", "Secret=web-db,type=env"),
	"web/other.service":  "[Service]\nExecStart=/web-db\n",
	"web/component.toml": "podman_secrets = {web-db = \"db\"}\n",
	"db/db.container":    container("db:1"),
}

func (w *world) expectSecret(name, want string) {
	w.Helper()
	if got := w.host.SecretValues[name]; got != want {
		w.Errorf("Podman secret %s is %q, want %q", name, got, want)
	}
}

func TestChangedSecretRestartsItsUsersAndIsRolledBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.secrets["db"] = "one"
	w.apply(withSecret)
	w.confirm(withSecret)
	w.expectSecret("web-db", "one")

	w.secrets["db"] = "two"
	w.apply(withSecret)
	w.confirm(withSecret)
	w.expectSecret("web-db", "two")
	w.expectStarts(map[string]int{"web.service": 2, "other.service": 1, "db.service": 1})

	w.secrets["db"] = "three"
	w.host.Behaviours["sha256:app1"] = hosttest.Behaviour{Crashes: true}
	w.apply(withSecret)
	w.expectState("web", state.Held, "rollback failed")
	w.expectSecret("web-db", "two")

	w.apply(withSecret.without("web/"))
	w.expectSecret("web-db", "")
}

func TestSecretsAreRepairedAndNeverShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var log strings.Builder
	w.runner.Log = func(format string, args ...any) { fmt.Fprintf(&log, format, args...) }
	w.secrets["db"] = "hunter2"
	w.apply(withSecret)
	delete(w.host.PodmanSecrets, "web-db")
	delete(w.host.SecretValues, "web-db")
	w.apply(withSecret)
	w.expectSecret("web-db", "hunter2")
	w.expectStarts(map[string]int{"web.service": 2})

	status, err := json.Marshal(w.status("web"))
	w.must(err)
	for _, secret := range w.host.PodmanSecrets {
		log.WriteString(secret.Hash)
	}
	if strings.Contains(string(status)+log.String(), "hunter2") {
		t.Error("a secret value is visible")
	}
}

func TestSecretsOfOthersAreLeftAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.secrets["db"] = "one"
	w.host.PodmanSecrets["web-db"], w.host.SecretValues["web-db"] = host.Secret{}, "foreign"
	w.apply(withSecret)
	w.expectState("web", state.Pending, "Podman secret web-db already exists")
	w.apply(withSecret.without("web/"))
	w.expectSecret("web-db", "foreign")

	delete(w.host.PodmanSecrets, "web-db")
	w.apply(withSecret.with(repo{"db/component.toml": withSecret["web/component.toml"]}))
	w.expectState("web", state.Pending, "Podman secret web-db also exists in component db")
}

func TestKilledSecretUpdateIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()
	for name, app2 := range map[string]hosttest.Behaviour{"update": {}, "rollback": {Crashes: true}} {
		for step := 0; ; step++ {
			w := newWorld(t)
			w.host.Behaviours["sha256:app2"] = app2
			w.secrets["db"] = "one"
			w.apply(withSecret)
			w.confirm(withSecret)
			w.secrets["db"] = "two"
			next := withSecret.with(repo{"web/web.container": container("app:2", "Secret=web-db")})
			w.killAt(step)
			finished := w.tryKilled(next)
			w.killAt(-1)
			w.apply(next)
			w.expectSecret("web-db", map[bool]string{false: "two", true: "one"}[app2.Crashes])
			if t.Failed() {
				t.Fatalf("%s, killed at step %d", name, step)
			}
			if finished {
				break
			}
		}
	}
}

func TestRestartOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := repo{
		"web/web.container":  container("app:1"),
		"web/tool.service":   "[Service]\nExecStart=/x\n",
		"web/extra/a.conf":   "1",
		"web/component.toml": "[restart_on]\n\"web.container\" = [\"extra\"]\n",
	}
	w.apply(r)
	w.apply(r.with(repo{"web/extra/a.conf": "2"}))
	w.expectStarts(map[string]int{"web.service": 2, "tool.service": 1})
}
