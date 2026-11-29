package supervisor

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another open file holds the lock TryLock asked for.
var ErrLocked = errors.New("locked")

// TryLock opens path and takes an exclusive flock without blocking. The lock
// lives as long as the returned file is open; the kernel drops it when the
// holder dies, so a stale lock cannot outlive its process.
func TryLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return f, nil
}

func writeLockContent(f *os.File, line string) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteString(line + "\n")
	return err
}
