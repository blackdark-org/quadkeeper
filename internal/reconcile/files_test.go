package reconcile_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// mounted lets the container write to a directory that also holds files from Git.
var mounted = repo{"web/web.container": container("app:1", "Volume=./data:/data"), "web/data/conf/app.conf": "from git"}

func TestLinkFromAContainerDoesNotLeadOutOfTheComponent(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]repo{
		"restored": mounted,
		"changed":  mounted.with(repo{"web/data/conf/app.conf": "new"}),
		"removed":  {"db/db.container": container("db:1")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.apply(mounted)
			outside := t.TempDir()
			victim := filepath.Join(outside, "app.conf")
			w.must(os.WriteFile(victim, []byte("of the host"), 0o600))
			w.must(os.RemoveAll(w.quadletFile("web/data/conf")))
			w.must(os.Symlink(outside, w.quadletFile("web/data/conf")))

			if err := w.try(next, options{}); err == nil {
				t.Error("the link was not reported")
			}

			w.expectFile(victim, "of the host")
		})
	}
}

func TestWhatReplacesAFileIsReplacedByIt(t *testing.T) {
	t.Parallel()
	for name, replace := range map[string]func(path string) error{
		"link":       func(path string) error { return os.Symlink("/dev/null", path) },
		"named pipe": func(path string) error { return syscall.Mkfifo(path, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.apply(mounted)
			file := w.quadletFile("web/data/conf/app.conf")
			w.must(os.Remove(file))
			w.must(replace(file))
			w.apply(mounted)
			if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("got %v, %v", info, err)
			}
			w.expectFile(file, "from git")
		})
	}
}
