// Package memory sizes the Go memory limit forklab gives itself and the
// chain processes it starts, and recognises a process the kernel killed.
package memory

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Doc is where the fork memory needs are documented.
const Doc = "docs/fork-mode.md#memory"

// LimitEnv is the Go runtime's soft memory limit. Below it nothing
// changes; near it the garbage collector works harder instead of letting
// the heap double.
const LimitEnv = "GOMEMLIMIT"

// root is where /proc and /sys live; a test replaces it.
var root = "/"

// Available returns the memory a new process can use: the kernel's
// MemAvailable, capped by what the cgroup v2 limits of this process leave.
// It reports false where that is unknown (not Linux).
func Available() (uint64, bool) {
	avail, ok := meminfoAvailable()
	if !ok {
		return 0, false
	}
	return min(avail, cgroupAvailable()), true
}

func meminfoAvailable() (uint64, bool) {
	data, err := os.ReadFile(filepath.Join(root, "proc/meminfo"))
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
			return kb << 10, err == nil
		}
	}
	return 0, false
}

// cgroupAvailable is the smallest room left under a memory.max of this
// process's cgroup or one of its parents. Page cache counts as free: the
// kernel drops it before it kills.
func cgroupAvailable() uint64 {
	room := ^uint64(0)
	data, err := os.ReadFile(filepath.Join(root, "proc/self/cgroup"))
	if err != nil {
		return room
	}
	for line := range strings.Lines(string(data)) {
		rel, ok := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !ok {
			continue
		}
		for dir := filepath.Join(root, "sys/fs/cgroup", rel); strings.HasPrefix(dir, filepath.Join(root, "sys/fs/cgroup")); dir = filepath.Dir(dir) {
			limit, ok := readUint(filepath.Join(dir, "memory.max"))
			if !ok {
				continue
			}
			used, _ := readUint(filepath.Join(dir, "memory.current"))
			used -= min(used, cgroupPageCache(dir))
			room = min(room, limit-min(limit, used))
		}
	}
	return room
}

func cgroupPageCache(dir string) uint64 {
	data, _ := os.ReadFile(filepath.Join(dir, "memory.stat"))
	var pageCache uint64
	for line := range strings.Lines(string(data)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if key == "active_file" || key == "inactive_file" {
			n, _ := strconv.ParseUint(value, 10, 64)
			pageCache += n
		}
	}
	return pageCache
}

func readUint(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return n, err == nil
}

// share is the part of the available memory the limits hand out. The Go
// limit covers the heap, not the whole process, and other processes keep
// allocating.
const (
	shareNum = 8
	shareDen = 10
)

// Limit returns the Go memory limit for each of procs processes that start
// together: an equal part of most of the available memory. It reports
// false when the available memory is unknown or leaves no room.
func Limit(procs int) (uint64, bool) {
	avail, ok := Available()
	if !ok || procs < 1 {
		return 0, false
	}
	limit := avail / shareDen * shareNum / uint64(procs)
	return limit, limit > 0
}

// Env returns env with the Go memory limit of one of procs processes that
// start together. A limit that env already sets stays, and so does env
// when the available memory is unknown.
func Env(env []string, procs int) []string {
	if slices.ContainsFunc(env, func(kv string) bool {
		value, set := strings.CutPrefix(kv, LimitEnv+"=")
		return set && value != ""
	}) {
		return env
	}
	limit, ok := Limit(procs)
	if !ok {
		return env
	}
	// The last entry of a name wins, so an empty one need not be removed.
	return append(slices.Clone(env), fmt.Sprintf("%s=%d", LimitEnv, limit))
}

// LimitSelf gives this process the limit of a single process, unless the
// user set one in the environment.
func LimitSelf() {
	if os.Getenv(LimitEnv) != "" {
		return
	}
	if limit, ok := Limit(1); ok {
		debug.SetMemoryLimit(int64(limit))
	}
}

// Killed reports whether err is a command that ended by SIGKILL, which is
// how the kernel ends a process when memory runs out.
func Killed(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// KilledHint says what probably happened to a killed process. phase names
// what it was doing, such as "the chain state export".
func KilledHint(phase string) string {
	return fmt.Sprintf("killed (SIGKILL), probably out of memory during %s: see %s", phase, Doc)
}

// FormatBytes renders a byte count for a message.
func FormatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
