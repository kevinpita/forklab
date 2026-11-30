package clock

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func socketDir() string {
	return fmt.Sprintf("/tmp/forklab-clock-%d", os.Geteuid())
}

func canonicalHome(home string) (string, error) {
	if home == "" {
		return "", errors.New("empty node home")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) && filepath.Dir(abs) != abs {
		if _, statErr := os.Lstat(abs); !errors.Is(statErr, os.ErrNotExist) {
			return "", err
		}
		parent, err := canonicalHome(filepath.Dir(abs))
		if err != nil {
			return "", err
		}
		return filepath.Join(parent, filepath.Base(abs)), nil
	}
	return resolved, err
}

func socketPath(canonicalNodeHome string) string {
	digest := sha256.Sum256([]byte(canonicalNodeHome))
	return filepath.Join(socketDir(), fmt.Sprintf("%x.sock", digest[:16]))
}

// Address returns the Comet priv_validator_laddr for the final node home, or empty if the path cannot be resolved.
func Address(nodeHome string) string {
	home, err := canonicalHome(nodeHome)
	if err != nil {
		return ""
	}
	return "unix://" + socketPath(home)
}

func ensureSocketDir() error {
	dir := socketDir()
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 || !owned(info) {
		return fmt.Errorf("signer socket directory %s must be owned by uid %d with mode 0700", dir, os.Geteuid())
	}
	return nil
}

func owned(info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

// PrepareSocket removes a stale Comet signer socket. Call it before spawning a stopped node, not concurrently with a spawn.
func PrepareSocket(nodeHome string) error {
	home, err := existingLocalDir(nodeHome)
	if err != nil {
		return err
	}
	if err := ensureSocketDir(); err != nil {
		return err
	}
	path := socketPath(home)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Type() != os.ModeSocket || !owned(info) {
		return fmt.Errorf("refusing to remove unexpected signer socket path %s", path)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("signer socket %s is listening; stop its node before preparing it", path)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("signer socket %s changed during preparation", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
