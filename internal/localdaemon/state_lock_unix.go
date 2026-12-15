//go:build linux || darwin

package localdaemon

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// WithLock serializes read-modify-write operations; the OS releases the lock
// even if a plugin is killed in the middle of an operation.
func WithLock(name string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return errors.New("local state is busy; retry after the other operation completes")
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}
