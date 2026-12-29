package state

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

// PrivateDir makes sure that dir exists and that only the user can enter it.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// openRoot fails for everything but a directory. The slash makes the kernel check that before it opens a named pipe, which
// would wait for a writer.
func openRoot(dir string) (*os.Root, error) { return os.OpenRoot(dir + "/") }

// WriteFile replaces a file so that a kill or a power cut leaves the old or the new content, never a part of it.
func WriteFile(name string, data []byte, mode os.FileMode) error {
	root, err := openRoot(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer root.Close()
	return replaceFile(root, filepath.Base(name), component.ReservedPrefix+rand.Text(), data, mode, true)
}

// temporaryName is always the same for a file, so that repeating an interrupted change removes what it left behind.
// Components cannot have files of this name, see component.ReservedPrefix.
func temporaryName(name string) string {
	sum := sha256.Sum256([]byte(path.Base(name)))
	return path.Join(path.Dir(name), component.ReservedPrefix+hex.EncodeToString(sum[:8]))
}

func replaceInstalled(root *os.Root, name string, data []byte, mode os.FileMode, sync bool) error {
	temporary := temporaryName(name)
	if err := root.RemoveAll(temporary); err != nil {
		return err
	}
	return replaceFile(root, name, temporary, data, mode, sync)
}

func replaceFile(root *os.Root, name, temporary string, data []byte, mode os.FileMode, sync bool) (err error) {
	tmp, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = root.Remove(temporary)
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
	if err = root.Rename(temporary, name); err != nil {
		return err
	}
	if !sync {
		return nil
	}
	return syncDir(root, path.Dir(name))
}

func syncDir(root *os.Root, dir string) error {
	d, err := root.Open(dir)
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

// writeFiles writes files below dir, which only the user can enter. Inside, other users must be able to read:
// a container that runs as one of them mounts these files.
func writeFiles(dir string, files []component.File) error {
	if err := PrivateDir(dir); err != nil {
		return err
	}
	return writeAll(dir, files, func(root *os.Root, name string, data []byte, mode os.FileMode) error {
		return replaceInstalled(root, name, data, mode, true)
	})
}

// InstallFiles writes files that can be restored from a saved version below dir. A kill leaves no partial file,
// but nothing waits for the disk.
func InstallFiles(dir string, files []component.File) error {
	return writeAll(dir, files, func(root *os.Root, name string, data []byte, mode os.FileMode) error {
		return replaceInstalled(root, name, data, mode, false)
	})
}

// WriteTemporary is writeFiles without protection against a power cut, which makes it much faster.
func WriteTemporary(dir string, files []component.File) error {
	if err := PrivateDir(dir); err != nil {
		return err
	}
	return writeAll(dir, files, (*os.Root).WriteFile)
}

// writeAll goes through os.Root, like everything here that touches installed files: a container can have a directory of
// its component mounted for writing, and put a link in it that leads elsewhere.
func writeAll(dir string, files []component.File, write func(*os.Root, string, []byte, os.FileMode) error) error {
	root, err := openRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range files {
		if err := makeReadable(root, path.Dir(f.Path)); err != nil {
			return err
		}
		if err := write(root, f.Path, f.Data, Mode(f)); err != nil {
			return err
		}
	}
	return nil
}

// makeReadable creates dir and its missing parents. Chmod, because a strict umask of the caller would lock out the
// containers that mount them.
func makeReadable(root *os.Root, dir string) error {
	if dir == "." {
		return nil
	}
	if err := makeReadable(root, path.Dir(dir)); err != nil {
		return err
	}
	err := root.Mkdir(dir, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return root.Chmod(dir, 0o755)
}

// IsMissing tells whether err says that there is no such file, also when one of its directories is a file.
func IsMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// IsInstalled tells whether the file below dir is exactly f.
func IsInstalled(dir string, f component.File) (bool, error) {
	root, err := openRoot(dir)
	if IsMissing(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat(f.Path)
	if IsMissing(err) || err == nil && !info.Mode().IsRegular() {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The file can become a named pipe at any time. Opening one would wait for a writer.
	file, err := root.OpenFile(f.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if IsMissing(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	if info, err = file.Stat(); err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != Mode(f) {
		return false, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(len(f.Data))+1))
	return string(data) == string(f.Data), err
}

// DeleteFile deletes a file below dir and the directories that are empty after that, but not dir itself.
// A directory in place of the file is left alone: it belongs to the next version, or to someone else.
func DeleteFile(dir, name string) error {
	root, err := openRoot(dir)
	if IsMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err == nil && !info.IsDir() {
		err = root.Remove(name)
	}
	if err != nil && !IsMissing(err) {
		return err
	}
	if err := root.RemoveAll(temporaryName(name)); err != nil && !IsMissing(err) {
		return err
	}
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		info, err := root.Lstat(parent)
		if err == nil && !info.IsDir() || root.Remove(parent) != nil {
			break // it still holds other files, or someone replaced it
		}
	}
	return nil
}
