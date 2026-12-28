package reconcile_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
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
	// ctx is what runs get.
	ctx context.Context
	// secrets are the values in Git by key.
	secrets map[string]string
}

func (w *world) secret(key string) ([]byte, error) { return []byte(w.secrets[key]), nil }

func newWorld(t *testing.T) *world {
	h := hosttest.New(t)
	for _, image := range []string{"app:1", "app:2", "db:1"} {
		h.Registry["reg.example/"+image] = "sha256:" + strings.ReplaceAll(image, ":", "")
	}
	return &world{T: t, host: h, ctx: context.Background(), secrets: map[string]string{}, runner: &reconcile.Runner{
		Systemd: h, Podman: h, Quadlet: h, Paths: h.Paths, User: "tester",
		Now: h.Now, Sleep: h.Sleep, Log: slog.New(slog.NewTextHandler(t.Output(), nil)),
	}}
}

func (w *world) apply(r repo) {
	w.Helper()
	if err := w.try(r, reconcile.Options{}); err != nil {
		w.Fatal(err)
	}
}

// confirm lets enough time pass and runs again.
func (w *world) confirm(r repo) {
	w.Helper()
	w.host.Sleep(10 * time.Minute)
	w.apply(r)
}

func (w *world) try(r repo, options reconcile.Options) error {
	files := map[string][]component.File{}
	for p, content := range r {
		name, rest, _ := strings.Cut(p, "/")
		files[name] = append(files[name], component.File{Path: rest, Data: []byte(content), Exec: strings.HasSuffix(rest, ".sh")})
	}
	snapshot := reconcile.Snapshot{Commit: "c0ffee"}
	for name, f := range files {
		snapshot.Components = append(snapshot.Components, component.New(name, f, "", w.secret))
	}
	return w.runner.Run(w.ctx, func(context.Context) (reconcile.Snapshot, error) { return snapshot, nil }, options)
}

type options = reconcile.Options

type killed struct{}

// killAt ends the run before its nth change, as SIGKILL would. A negative n turns that off.
func (w *world) killAt(n int) {
	count := 0
	step := func(string) {
		if count == n {
			panic(killed{})
		}
		count++
	}
	w.runner.Step, w.host.BeforeChange = step, step
}

// tryKilled tells whether the run finished before it was killed.
func (w *world) tryKilled(r repo) (finished bool) {
	w.Helper()
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(killed); !ok {
				panic(p)
			}
		}
	}()
	w.apply(r)
	return true
}

func (w *world) must(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func (w *world) expectFile(path, want string) {
	w.Helper()
	data, err := os.ReadFile(path)
	if want == "" && errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || string(data) != want {
		w.Errorf("%s holds %q (%v), want %q", path, data, err, want)
	}
}

func (w *world) breakSavedVersions(name string) {
	w.must(os.RemoveAll(filepath.Join(w.host.Paths.State, "versions", name)))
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
