package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

// WriteFile replaces a file so that a kill or a power cut leaves the old or the new content, never a part of it.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	return replaceFile(path, data, mode, true)
}

func replaceFile(path string, data []byte, mode os.FileMode, sync bool) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".quadkeeper-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(mode); err != nil {
		return err
	}
	if sync {
		if err = fsync(tmp); err != nil {
			return err
		}
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if !sync {
		return nil
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return fsync(d)
}

// fsync is File.Sync without the much slower variant that Go uses on macOS, where only tests run.
func fsync(f *os.File) error { return syscall.Fsync(int(f.Fd())) }

func Mode(f component.File) os.FileMode {
	if f.Exec {
		return 0o755
	}
	return 0o644
}

// writeFiles writes files below root, which only the user can enter. Inside, other users must be able to read:
// a container that runs as one of them mounts these files.
func writeFiles(root string, files []component.File) error {
	return writeAll(root, files, WriteFile)
}

// InstallFiles is writeFiles for files that can be restored from a saved version. A kill leaves no partial file,
// but nothing waits for the disk.
func InstallFiles(root string, files []component.File) error {
	return writeAll(root, files, func(path string, data []byte, mode os.FileMode) error {
		return replaceFile(path, data, mode, false)
	})
}

// WriteTemporary is writeFiles without protection against a power cut, which makes it much faster.
func WriteTemporary(root string, files []component.File) error {
	return writeAll(root, files, os.WriteFile)
}

func writeAll(root string, files []component.File, write func(string, []byte, os.FileMode) error) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		target := filepath.Join(root, f.Path)
		if err := makeReadable(root, filepath.Dir(target)); err != nil {
			return err
		}
		if err := write(target, f.Data, Mode(f)); err != nil {
			return err
		}
	}
	return nil
}

// makeReadable creates the missing directories between root and dir. Chmod, because a strict umask of the caller would
// lock out the containers that mount them.
func makeReadable(root, dir string) error {
	if dir == filepath.Clean(root) {
		return nil
	}
	if err := makeReadable(root, filepath.Dir(dir)); err != nil {
		return err
	}
	err := os.Mkdir(dir, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}
