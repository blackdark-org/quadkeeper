package reconcile_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/state"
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

func TestErrorInTheCheckOfOneComponentDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(mounted)
	conf := w.quadletFile("web/data/conf")
	w.must(os.RemoveAll(conf))
	w.must(os.Symlink("conf", conf)) // a link to itself

	err := w.try(mounted.with(repo{"web/data/conf/app.conf": "new", "db/db.container": container("db:1")}), options{})

	if err == nil || !strings.Contains(err.Error(), "component web") {
		t.Errorf("got %v", err)
	}
	w.expectState("db", state.Unconfirmed, "")
}

func TestFileAndDirectoryReplaceEachOther(t *testing.T) {
	t.Parallel()
	base := repo{"web/web.container": container("app:1", "Volume=./conf:/conf")}
	file, directory := base.with(repo{"web/conf": "x"}), base.with(repo{"web/conf/a/b": "y"})
	for name, change := range map[string]struct {
		from, to repo
		path     string
	}{
		"file to directory": {file, directory, "conf/a/b"},
		"directory to file": {directory, file, "conf"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for n := 0; ; n++ {
				w := newWorld(t)
				w.apply(change.from)
				w.killAt(n)
				finished := w.tryKilled(change.to)
				w.killAt(-1)
				w.apply(change.to)
				w.expectState("web", state.Unconfirmed, "")
				w.expectFile(w.quadletFile("web/"+change.path), change.to["web/"+change.path])
				if finished {
					return
				}
			}
		})
	}
}

func TestWhatIsInTheWayOfAFileStays(t *testing.T) {
	t.Parallel()
	base := repo{"web/web.container": container("app:1")}
	for name, test := range map[string]struct {
		wanted  string
		prepare func(conf string) error
	}{
		"file instead of a directory": {"web/conf/a", func(conf string) error { return os.WriteFile(conf, nil, 0o600) }},
		"empty directory":             {"web/conf", func(conf string) error { return os.Mkdir(conf, 0o700) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.apply(base)
			conf := w.quadletFile("web/conf")
			w.must(test.prepare(conf))
			w.apply(base.with(repo{test.wanted: "x"}))
			w.expectState("web", state.Pending, conf+" already exists")
		})
	}
}

func TestRemovalLeavesAFileInPlaceOfADirectory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.apply(mounted)
	conf := w.quadletFile("web/data/conf")
	w.must(os.RemoveAll(conf))
	w.must(os.WriteFile(conf, []byte("of the user"), 0o600))
	w.apply(repo{"db/db.container": container("db:1")})
	w.expectFile(conf, "of the user")
}
