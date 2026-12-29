package state

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

func TestPartialFileOfAKilledRunIsRemoved(t *testing.T) {
	f := component.File{Path: "conf/a", Data: []byte("x")}
	for name, next := range map[string]func(dir string) error{
		"by the next write": func(dir string) error { return InstallFiles(dir, []component.File{f}) },
		"with the file":     func(dir string) error { return DeleteFile(dir, f.Path) },
	} {
		dir := t.TempDir()
		if err := InstallFiles(dir, []component.File{f}); err != nil {
			t.Fatal(err)
		}
		// A container could even make a directory of this name.
		if err := os.MkdirAll(filepath.Join(dir, temporaryName(f.Path), "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := next(dir); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "conf/.quadkeeper-*")); len(left) > 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
}

func TestNamedPipeInPlaceOfTheDirectoryDoesNotBlock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	if err := syscall.Mkfifo(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	f := component.File{Path: "a"}
	if isInstalled, err := IsInstalled(dir, f); isInstalled || err != nil {
		t.Errorf("got %t, %v", isInstalled, err)
	}
	if err := DeleteFile(dir, f.Path); err != nil {
		t.Error(err)
	}
	if InstallFiles(dir, []component.File{f}) == nil {
		t.Error("wrote into a named pipe")
	}
}
