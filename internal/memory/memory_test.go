package memory

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeHost writes the /proc and /sys files Available reads and points root
// at them.
func fakeHost(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := root
	root = dir
	t.Cleanup(func() { root = old })
}

const meminfo = "MemTotal:       32000000 kB\nMemFree:         1000000 kB\nMemAvailable:   10485760 kB\n"

func TestAvailableIsMemAvailable(t *testing.T) {
	fakeHost(t, map[string]string{
		"proc/meminfo":     meminfo,
		"proc/self/cgroup": "0::/user.slice/app.scope\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.max": "max\n",
	})
	got, ok := Available()
	if !ok || got != 10<<30 {
		t.Fatalf("available %d %v, want the 10 GiB of MemAvailable", got, ok)
	}
}

func TestAvailableIsCappedByTheTightestCgroupLimit(t *testing.T) {
	fakeHost(t, map[string]string{
		"proc/meminfo":     meminfo,
		"proc/self/cgroup": "0::/user.slice/app.scope\n",
		// The parent leaves 4 GiB - 1 GiB; the scope leaves 6 GiB minus
		// 2 GiB in use, of which 1 GiB is page cache.
		"sys/fs/cgroup/user.slice/memory.max":               "4294967296\n",
		"sys/fs/cgroup/user.slice/memory.current":           "1073741824\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.max":     "6442450944\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.current": "2147483648\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.stat":    "anon 1073741824\nactive_file 536870912\ninactive_file 536870912\n",
	})
	got, ok := Available()
	if !ok || got != 3<<30 {
		t.Fatalf("available %d %v, want the 3 GiB the parent cgroup leaves", got, ok)
	}
}

func TestAvailableIsUnknownWithoutMeminfo(t *testing.T) {
	fakeHost(t, nil)
	if got, ok := Available(); ok {
		t.Fatalf("available %d on a host without /proc/meminfo, want unknown", got)
	}
	env := []string{"A=1"}
	if got := Env(env, 2); !slices.Equal(got, env) {
		t.Fatalf("env %v, want it unchanged when the available memory is unknown", got)
	}
}

func TestEnvSharesTheAvailableMemoryAndKeepsTheUsersLimit(t *testing.T) {
	fakeHost(t, map[string]string{"proc/meminfo": meminfo})
	got := Env([]string{"A=1"}, 2)
	// 80% of 10 GiB for 2 processes.
	if want := []string{"A=1", "GOMEMLIMIT=4294967296"}; !slices.Equal(got, want) {
		t.Fatalf("env %v, want %v", got, want)
	}
	mine := []string{"GOMEMLIMIT=off", "A=1"}
	if got := Env(mine, 2); !slices.Equal(got, mine) {
		t.Fatalf("env %v, want the user's limit kept", got)
	}
	// A cgroup with no room left must not produce GOMEMLIMIT=0, which makes
	// the Go collector run continuously instead of leaving the limit unset.
	fakeHost(t, map[string]string{
		"proc/meminfo":     meminfo,
		"proc/self/cgroup": "0::/user.slice/app.scope\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.max":     "1048576\n",
		"sys/fs/cgroup/user.slice/app.scope/memory.current": "1048576\n",
	})
	if limit, ok := Limit(1); ok || limit != 0 {
		t.Fatalf("Limit(1) = (%d, %v) with a full cgroup, want (0, false)", limit, ok)
	}
	if got := Env([]string{"A=1"}, 1); !slices.Equal(got, []string{"A=1"}) {
		t.Fatalf("env %v with a full cgroup, want it unchanged", got)
	}
}

func TestKilledRecognisesOnlySIGKILL(t *testing.T) {
	if err := exec.Command("sh", "-c", "kill -KILL $$").Run(); !Killed(err) {
		t.Fatalf("a command ended by SIGKILL was not recognised: %v", err)
	}
	if err := exec.Command("sh", "-c", "kill -TERM $$").Run(); Killed(err) {
		t.Fatal("a command ended by SIGTERM counts as killed")
	}
	if err := exec.Command("sh", "-c", "exit 3").Run(); Killed(err) {
		t.Fatal("a command that exited with a code counts as killed")
	}
	if hint := KilledHint("the chain state export"); !strings.Contains(hint, "out of memory during the chain state export") || !strings.Contains(hint, Doc) {
		t.Fatalf("hint %q, want the cause, the phase, and the doc", hint)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		name  string
		bytes uint64
		want  string
	}{
		{"zero", 0, "0 B"},
		{"just under KiB", 1023, "1023 B"},
		{"exact KiB", 1024, "1.0 KiB"},
		{"fractional MiB", 1536 * 1024, "1.5 MiB"},
		{"GiB", 10 << 30, "10.0 GiB"},
		{"TiB", 2 << 40, "2.0 TiB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FormatBytes(tt.bytes); got != tt.want {
				t.Errorf("FormatBytes(%d) = %q, want %q", tt.bytes, got, tt.want)
			}
		})
	}
}
