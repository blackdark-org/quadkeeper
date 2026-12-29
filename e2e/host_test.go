//go:build e2e

// Package e2e checks quadkeeper against real systemd and Podman. Behaviour that the simulated host can show
// belongs in internal/reconcile; a test here proves that the simulation is right.
package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

var isRoot = os.Getuid() == 0

func TestMain(m *testing.M) {
	if !isRoot {
		_ = os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
	}
	os.Exit(m.Run())
}

type instance struct {
	testing.TB
	repo string
	git  *git.Repository
}

func newInstance(t testing.TB) *instance {
	return openInstance(t, t.TempDir(), true)
}

// openInstance uses the repository in dir and creates it if there is none. removeAll cleans the host up after the test.
func openInstance(t testing.TB, dir string, removeAll bool) *instance {
	repo, err := git.PlainInit(dir, false)
	if errors.Is(err, git.ErrRepositoryAlreadyExists) {
		repo, err = git.PlainOpen(dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	i := &instance{t, dir, repo}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(i.command("systemctl", i.user("list-units", "--all", "--no-legend", "--plain", "e2e*")...))
			t.Log(i.command("journalctl", i.user("--no-pager", "--lines=25", "--output=cat")...))
		}
		if removeAll {
			i.commit(nil)
			i.run("--allow-empty")
		}
	})
	return i
}

// commit replaces the content of the repository. Files are named "component/path", others start with a slash.
func (i *instance) commit(files map[string]string) {
	i.Helper()
	var names []string
	content := map[string]string{}
	for path, text := range files {
		if name, _, isComponent := strings.Cut(path, "/"); isComponent && !strings.HasPrefix(path, "/") {
			content["components/"+path] = text
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		} else {
			content[strings.TrimPrefix(path, "/")] = text
		}
	}
	list, _ := json.Marshal(names)
	if names == nil {
		list = []byte("[]")
	}
	content["hosts.toml"] = fmt.Sprintf("[hosts.e2e.users.%s]\ncomponents = %s\n", i.command("id", "-un"), list)
	for _, dir := range []string{"components", "values", "secrets"} {
		if err := os.RemoveAll(filepath.Join(i.repo, dir)); err != nil {
			i.Fatal(err)
		}
	}
	for path, content := range content {
		target := filepath.Join(i.repo, path)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			i.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if filepath.Ext(path) == ".sh" {
			mode = 0o755
		}
		if err := os.WriteFile(target, []byte(content), mode); err != nil {
			i.Fatal(err)
		}
	}
	tree, err := i.git.Worktree()
	if err != nil {
		i.Fatal(err)
	}
	if err := tree.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		i.Fatal(err)
	}
	if _, err := tree.Commit("test", &git.CommitOptions{AllowEmptyCommits: true, Author: &object.Signature{Name: "e2e", When: time.Now()}}); err != nil {
		i.Fatal(err)
	}
}

func (i *instance) runCommand(args ...string) *exec.Cmd {
	return exec.Command("quadkeeper", append([]string{"run", "--repo", i.repo, "--host", "e2e"}, args...)...)
}

// run returns the output of a run and whether it reported that everything is fine.
func (i *instance) run(args ...string) (string, bool) {
	out, err := i.runCommand(args...).CombinedOutput()
	if len(out) > 0 {
		i.Logf("run %v: %s", args, out)
	}
	return string(out), err == nil
}

func (i *instance) mustRun() {
	i.Helper()
	if out, ok := i.run(); !ok {
		i.Fatalf("run failed: %s", out)
	}
}

// status returns the state and the reason of a component.
func (i *instance) status(component string) string {
	out, _ := exec.Command("quadkeeper", "status", "--json").Output()
	var status struct {
		Components []struct{ Name, State, Reason string }
	}
	if err := json.Unmarshal(out, &status); err != nil {
		i.Fatalf("status: %v: %s", err, out)
	}
	for _, c := range status.Components {
		if c.Name == component {
			return c.State + ": " + c.Reason
		}
	}
	return ""
}

func (i *instance) user(args ...string) []string {
	if isRoot {
		return args
	}
	return append([]string{"--user"}, args...)
}

func (i *instance) command(name string, args ...string) string {
	out, _ := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func (i *instance) property(unit, property string) string {
	return i.command("systemctl", i.user("show", "--value", "--property="+property, unit)...)
}

func (i *instance) mustBeActive(unit string) {
	i.Helper()
	for range 25 {
		if i.property(unit, "ActiveState") == "active" {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	i.Errorf("%s is %s", unit, i.property(unit, "ActiveState"))
}

func (i *instance) expect(what, got, want string) {
	i.Helper()
	if got != want {
		i.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func (i *instance) expectContains(what, got, want string) {
	i.Helper()
	if !strings.Contains(got, want) {
		i.Errorf("%s: %q does not contain %q", what, got, want)
	}
}

// waitFor runs quadkeeper until the component has the state.
func (i *instance) waitFor(component, state string) {
	i.Helper()
	for range 40 {
		i.run()
		if strings.HasPrefix(i.status(component), state+":") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	i.Fatalf("%s is %q, want %q", component, i.status(component), state)
}

func freePort(t testing.TB) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return port
}

// startRegistry serves the image in /image under every name and tag.
func startRegistry(t testing.TB) (address string, stop func()) {
	var index struct {
		Manifests []struct{ MediaType, Digest string }
	}
	data, err := os.ReadFile("/image/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatal(err)
	}
	manifest := index.Manifests[0]
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		digest := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		if strings.Contains(r.URL.Path, "/manifests/") {
			digest = manifest.Digest
			w.Header().Set("Content-Type", manifest.MediaType)
			w.Header().Set("Docker-Content-Digest", digest)
		}
		if digest == "" {
			return // the client asks whether this is a registry
		}
		http.ServeFile(w, r, "/image/blobs/"+strings.Replace(digest, ":", "/", 1))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().String(), func() { _ = server.Close() }
}
