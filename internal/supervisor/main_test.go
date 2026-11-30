package supervisor_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/supervisor"
)

// childEnv gates the child supervisor roles below: the test binary
// re-executes itself as the supervisor or as a short-lived client.
const childEnv = "FORKLAB_TEST_CHILD"

// haltWaitEnv overrides Options.HaltExitWait in child supervisors so tests
// exercising a halted node that stays up do not wait 5 seconds.
const haltWaitEnv = "FORKLAB_TEST_HALT_WAIT"

// fakeNodeBin is a non-race standalone binary built once per test run for
// fake-node and fake-cosmovisor, avoiding the 1s -race exit delay per node.
var fakeNodeBin string

func TestMain(m *testing.M) {
	if os.Getenv(childEnv) != "" && len(os.Args) > 1 {
		os.Exit(runChild(os.Args[1], os.Args[2:]))
	}
	binDir, err := os.MkdirTemp("", "forklab-fakenode-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeNodeBin = filepath.Join(binDir, "fakenode")
	build := exec.Command("go", "build", "-race=false", "-o", fakeNodeBin, "./testdata/fakenode")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		_ = os.RemoveAll(binDir)
		fmt.Fprintf(os.Stderr, "build fakenode: %v\n%s\n", err, out)
		os.Exit(1)
	}
	code := m.Run()
	if leaked := leakedChildren(); len(leaked) > 0 {
		fmt.Fprintf(os.Stderr, "processes left running after the tests:\n%s\n", strings.Join(leaked, "\n"))
		if code == 0 {
			code = 1
		}
	}
	_ = os.RemoveAll(binDir)
	os.Exit(code)
}

// leakedChildren lists every other process running this binary or fakeNodeBin
// (a supervisor or fake node some test spawned and never killed) as
// "<pid> <argv>", after a short grace for the cleanups' SIGKILLs to land.
func leakedChildren() []string {
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		var leaked []string
		entries, _ := os.ReadDir("/proc")
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid == os.Getpid() {
				continue
			}
			exe, err := os.Readlink("/proc/" + e.Name() + "/exe")
			if err != nil || (exe != self && exe != fakeNodeBin) {
				continue
			}
			data, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
			leaked = append(leaked, e.Name()+" "+strings.ReplaceAll(strings.TrimRight(string(data), "\x00"), "\x00", " "))
		}
		if len(leaked) == 0 || time.Now().After(deadline) {
			return leaked
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runChild(role string, args []string) int {
	switch role {
	case "supervisor-run":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		opts := supervisor.Options{LabDir: args[0]}
		if path := os.Getenv(sublogEnv); path != "" {
			opts.Subscriber = &fileSubscriber{path: path}
		}
		if path := os.Getenv(versionLogEnv); path != "" {
			opts.RecordVersion = slowRecorder(path)
		}
		if raw := os.Getenv(haltWaitEnv); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil {
				opts.HaltExitWait = d
			}
		}
		err := supervisor.Run(ctx, opts)
		if errors.Is(err, supervisor.ErrAlreadyRunning) {
			return 0
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "ensure":
		if _, err := supervisor.EnsureRunning(context.Background(), args[0], testSpawner); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, "unknown child role", role)
	return 2
}

// sublogEnv names a file the child supervisor's subscriber appends
// "<index>: <line>" to, so a test can see what the subscriber received.
const sublogEnv = "FORKLAB_TEST_SUBLOG"

// versionLogEnv names a file the child supervisor's RecordVersion appends
// "<index> <version>" to, or "overlap" when two calls run at once.
const versionLogEnv = "FORKLAB_TEST_VERSIONLOG"

// slowRecorder stands in for the lab.yaml writer, which is a read-modify-
// write that two concurrent swaps would corrupt; it takes long enough that
// unserialized calls overlap.
func slowRecorder(path string) func(int, string) error {
	var busy atomic.Bool
	return func(index int, version string) error {
		if !busy.CompareAndSwap(false, true) {
			return appendLine(path, "overlap\n")
		}
		defer busy.Store(false)
		time.Sleep(80 * time.Millisecond)
		return appendLine(path, fmt.Sprintf("%d %s\n", index, version))
	}
}

type fileSubscriber struct {
	mu   sync.Mutex
	path string
}

func (s *fileSubscriber) NodeLine(index int, line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = appendLine(s.path, fmt.Sprintf("%d: %s\n", index, line))
}

func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(line)
	return err
}

func testSpawner(labDir string) (*exec.Cmd, error) {
	cmd := exec.Command(os.Args[0], "supervisor-run", labDir)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	return cmd, nil
}
