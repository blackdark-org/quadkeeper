package reconcile_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// repo maps "component/path" to file contents.
type repo map[string]string

func (r repo) with(changes repo) repo {
	next := repo{}
	for p, content := range r {
		next[p] = content
	}
	for p, content := range changes {
		next[p] = content
	}
	return next
}

func (r repo) without(prefix string) repo {
	next := repo{}
	for p, content := range r {
		if !strings.HasPrefix(p, prefix) {
			next[p] = content
		}
	}
	return next
}

type world struct {
	*testing.T
	host   *hosttest.Host
	runner *reconcile.Runner
}

func newWorld(t *testing.T) *world {
	h := hosttest.New(t)
	for _, image := range []string{"app:1", "app:2", "db:1"} {
		h.Registry["reg.example/"+image] = "sha256:" + strings.ReplaceAll(image, ":", "")
	}
	return &world{t, h, &reconcile.Runner{
		Systemd: h, Podman: h, Quadlet: h, Paths: h.Paths, User: "tester",
		StartTimeout: time.Minute, Now: h.Now, Sleep: h.Sleep, Log: t.Logf,
	}}
}

func (w *world) apply(r repo) {
	w.Helper()
	if err := w.try(r, reconcile.Options{}); err != nil {
		w.Fatal(err)
	}
}

func (w *world) try(r repo, options reconcile.Options) error {
	files := map[string][]component.File{}
	for p, content := range r {
		name, rest, _ := strings.Cut(p, "/")
		files[name] = append(files[name], component.File{Path: rest, Data: []byte(content)})
	}
	snapshot := gitrepo.Snapshot{Commit: "c0ffee"}
	for name, f := range files {
		snapshot.Components = append(snapshot.Components, component.New(name, f, ""))
	}
	return w.runner.Run(context.Background(), snapshot, options)
}

func (w *world) status(name string) reconcile.ComponentStatus {
	w.Helper()
	status, err := w.runner.Status(context.Background())
	if err != nil {
		w.Fatal(err)
	}
	for _, c := range status.Components {
		if c.Name == name {
			return c
		}
	}
	return reconcile.ComponentStatus{}
}

func (w *world) expectState(name string, want state.Status, reason string) {
	w.Helper()
	got := w.status(name)
	if got.State != want || !strings.Contains(got.Reason, reason) || (reason == "") != (got.Reason == "") {
		w.Errorf("%s is %q (%s), want %q (%s)", name, got.State, got.Reason, want, reason)
	}
}

func (w *world) expectStarts(want map[string]int) {
	w.Helper()
	for unit, starts := range want {
		if got := w.host.Starts(unit); got != starts {
			w.Errorf("%s was started %d times, want %d", unit, got, starts)
		}
	}
}

func (w *world) exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (w *world) quadletFile(path string) string { return filepath.Join(w.host.Paths.Quadlet, path) }

func (w *world) unitFile(path string) string { return filepath.Join(w.host.Paths.Units, path) }

func container(image string, extra ...string) string {
	return "[Container]\nImage=reg.example/" + image + "\n" + strings.Join(extra, "\n") + "\n"
}
