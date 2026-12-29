package host

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var errLocked = errors.New("another run of this instance is active")

// Lock keeps other runs of the instance out. The kernel releases it when the process ends, however that happens.
func Lock(dir string) (unlock func(), err error) {
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.Chmod(dir, 0o700)); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLocked
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// WaitForLock is Lock for commands that are quick themselves and can wait for a run to end.
func WaitForLock(ctx context.Context, dir string) (unlock func(), err error) {
	for {
		unlock, err := Lock(dir)
		if !errors.Is(err, errLocked) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Boot identifies the time since the runtime directory was last emptied, which happens at every boot.
// The boot ID of the kernel does not work in a container.
func Boot(dir string) (string, error) {
	file := filepath.Join(dir, "boot")
	if id, err := os.ReadFile(file); err == nil && len(id) > 0 {
		return string(id), nil
	}
	id := rand.Text()
	return id, os.WriteFile(file, []byte(id), 0o600)
}
