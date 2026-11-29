package supervisor

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/memory"
)

// A profile's binary may be a wrapper script that sets up the environment
// and execs the chain binary. The process then no longer names the wrapper,
// which is what the node was started with. It is still the supervisor's own
// child, and is signalled as such.
func TestNodeStartedThroughAWrapperThatExecsIsStopped(t *testing.T) {
	for _, tt := range []struct {
		name string
		sig  syscall.Signal
		// trap is what the wrapped program does about SIGTERM.
		trap string
	}{
		{"SIGTERM", syscall.SIGTERM, ""},
		{"SIGKILL", syscall.SIGKILL, "trap '' TERM\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			home := filepath.Join(dir, "node0")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			wrapper, wrapped := filepath.Join(dir, "wrapper"), filepath.Join(dir, "chaind")
			for path, body := range map[string]string{
				wrapper: "#!/bin/sh\nexec " + wrapped + " \"$@\"\n",
				wrapped: "#!/bin/sh\n" + tt.trap + "while :; do sleep 0.05; done\n",
			} {
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			spec := NodeSpec{
				Name: "node0", Binary: wrapper, Args: []string{"start", "--home", home}, Home: home,
				LogPath: filepath.Join(home, "node.log"), PidPath: filepath.Join(home, "node.pid"),
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			n := &node{log: log.New(io.Discard, "", 0), stop: stop, wg: &wg, rt: hostRuntime{}, spec: spec}
			if err := n.start(1); err != nil {
				t.Fatal(err)
			}
			pid := n.status().PID
			t.Cleanup(func() {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				close(stop)
				wg.Wait()
			})
			// The wrapper has become the wrapped program.
			for deadline := time.Now().Add(3 * time.Second); cmdlineMatches(pid, wrapper, home) && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
			if err := n.signal(tt.sig, 3*time.Second); err != nil {
				t.Errorf("%s did not stop the node: %v", tt.name, err)
			}
			if st := n.status(); st.State != StateExited {
				t.Errorf("node = %+v, want it exited", st)
			}
		})
	}
}

// A lab's nodes start together and each replays the genesis, so each gets
// a Go memory limit: its part of the available memory. A limit the user
// set stays.
func TestStartGivesANodeItsShareOfTheAvailableMemory(t *testing.T) {
	limitOf := func(starting int) string {
		t.Helper()
		dir := t.TempDir()
		home := filepath.Join(dir, "node0")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		bin, out := filepath.Join(dir, "chaind"), filepath.Join(dir, "limit")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$GOMEMLIMIT\" > "+out+".tmp && mv "+out+".tmp "+out+"\nwhile :; do sleep 0.05; done\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		spec := NodeSpec{
			Name: "node0", Binary: bin, Args: []string{"start", "--home", home}, Home: home,
			LogPath: filepath.Join(home, "node.log"), PidPath: filepath.Join(home, "node.pid"),
		}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		n := &node{log: log.New(io.Discard, "", 0), stop: stop, wg: &wg, rt: hostRuntime{}, spec: spec}
		if err := n.start(starting); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = n.signal(syscall.SIGKILL, 3*time.Second)
			close(stop)
			wg.Wait()
		}()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if data, err := os.ReadFile(out); err == nil {
				return strings.TrimSpace(string(data))
			}
		}
		t.Fatal("the node did not report its environment")
		return ""
	}
	if _, known := memory.Available(); known {
		t.Setenv("GOMEMLIMIT", "")
		alone, err1 := strconv.ParseFloat(limitOf(1), 64)
		shared, err2 := strconv.ParseFloat(limitOf(4), 64)
		if err1 != nil || err2 != nil || shared <= 0 || alone/shared < 3 || alone/shared > 5 {
			t.Fatalf("limits %v alone and %v among 4 starting nodes, want a quarter each", alone, shared)
		}
	}
	t.Setenv("GOMEMLIMIT", "77MiB")
	if got := limitOf(4); got != "77MiB" {
		t.Fatalf("node ran with GOMEMLIMIT %q, want the user's 77MiB", got)
	}
}

type stubRuntime struct {
	mu     sync.Mutex
	limits map[int]string
	stopCh map[int]chan struct{}
}

func (r *stubRuntime) start(spec NodeSpec) (pidFile, func(<-chan struct{}) (exitInfo, bool), error) {
	r.mu.Lock()
	if r.limits == nil {
		r.limits = map[int]string{}
	}
	r.limits[spec.Index] = spec.memoryLimit
	if r.stopCh == nil {
		r.stopCh = map[int]chan struct{}{}
	}
	exited := make(chan struct{})
	r.stopCh[spec.Index] = exited
	r.mu.Unlock()
	wait := func(stop <-chan struct{}) (exitInfo, bool) {
		select {
		case <-exited:
			code := 0
			return exitInfo{code: &code, at: time.Now()}, true
		case <-stop:
			return exitInfo{}, false
		}
	}
	return pidFile{PID: 100 + spec.Index, Binary: spec.Binary, StartedAt: time.Now()}, wait, nil
}

func (*stubRuntime) alive(NodeSpec, pidFile) (bool, error)         { return true, nil }
func (*stubRuntime) watch(NodeSpec, pidFile, <-chan struct{}) bool { return false }
func (r *stubRuntime) signal(spec NodeSpec, _ pidFile, _ syscall.Signal, _ bool) error {
	r.mu.Lock()
	ch := r.stopCh[spec.Index]
	r.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
	return nil
}
func (*stubRuntime) reap(NodeSpec) {}

// Starting or restarting several nodes in one request must give every node
// the same 1/N share of available memory, even when one node attaches or
// stops before the others reach start.
func TestBatchStartAndRestartShareMemoryAcrossAllSelectedNodes(t *testing.T) {
	if _, known := memory.Available(); !known {
		t.Skip("the available memory is unknown on this system")
	}
	t.Setenv("GOMEMLIMIT", "")
	wantLimit, ok := memory.Limit(3)
	if !ok {
		t.Skip("memory limit unavailable")
	}
	want := float64(wantLimit)

	dir := t.TempDir()
	rt := &stubRuntime{}
	stop := make(chan struct{})
	s := &supervisor{log: log.New(io.Discard, "", 0), stop: stop}
	for i := range 3 {
		home := filepath.Join(dir, "node"+strconv.Itoa(i))
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		spec := NodeSpec{
			Index: i, Name: "node" + strconv.Itoa(i), Binary: "/bin/true",
			Args: []string{"start", "--home", home}, Home: home,
			LogPath: filepath.Join(home, "node.log"), PidPath: filepath.Join(home, "node.pid"),
		}
		s.nodes = append(s.nodes, &node{log: s.log, stop: stop, wg: &s.wg, rt: rt, spec: spec})
	}
	t.Cleanup(func() {
		close(stop)
		s.wg.Wait()
	})

	parseLimit := func(t *testing.T, kv string) float64 {
		t.Helper()
		v, ok := strings.CutPrefix(kv, memory.LimitEnv+"=")
		if !ok {
			t.Fatalf("limit %q lacks %s=", kv, memory.LimitEnv)
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			t.Fatalf("limit %q: %v", kv, err)
		}
		return n
	}

	// Hold nodes 1 and 2 until node 0 has attached, so a racing notRunning()
	// would drop from 3 to 2 before they compute their memory limit.
	s.nodes[1].ops.Lock()
	s.nodes[2].ops.Lock()
	done := make(chan error, 1)
	go func() { done <- s.each(Request{Op: OpStart, Nodes: All}) }()
	for deadline := time.Now().Add(3 * time.Second); s.nodes[0].running() == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
	}
	s.nodes[1].ops.Unlock()
	s.nodes[2].ops.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("start all: %v", err)
	}
	for i := range 3 {
		got := parseLimit(t, rt.limits[i])
		if got/want < 0.8 || got/want > 1.25 {
			t.Fatalf("start all: node%d got limit %v (%q), want about 1/3 share %v", i, got, rt.limits[i], want)
		}
	}

	// Restart all 3 while node 0 restarts ahead of nodes 1 and 2: each must
	// still get a 1/3 share instead of seeing notRunning()==1.
	rt.mu.Lock()
	rt.limits = map[int]string{}
	rt.mu.Unlock()
	s.nodes[1].ops.Lock()
	s.nodes[2].ops.Lock()
	go func() { done <- s.each(Request{Op: OpRestart, Nodes: All}) }()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		rt.mu.Lock()
		_, restarted := rt.limits[0]
		rt.mu.Unlock()
		if restarted {
			break
		}
	}
	s.nodes[1].ops.Unlock()
	s.nodes[2].ops.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("restart all: %v", err)
	}
	for i := range 3 {
		got := parseLimit(t, rt.limits[i])
		if got/want < 0.8 || got/want > 1.25 {
			t.Fatalf("restart all: node%d got limit %v (%q), want about 1/3 share %v", i, got, rt.limits[i], want)
		}
	}
}

// The kernel ends a process that runs out of memory with SIGKILL, and a
// node replaying a large genesis is the usual victim. The exit then says
// so. A kill forklab sent itself is no such case.
func TestNodeKilledByAnotherProcessIsReportedAsProbablyOutOfMemory(t *testing.T) {
	for _, tt := range []struct {
		name string
		own  bool
	}{
		{name: "killed from outside"},
		{name: "killed by forklab", own: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			home := filepath.Join(dir, "node0")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(dir, "chaind")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nwhile :; do sleep 0.05; done\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			spec := NodeSpec{
				Name: "node0", Binary: bin, Args: []string{"start", "--home", home}, Home: home,
				LogPath: filepath.Join(home, "node.log"), PidPath: filepath.Join(home, "node.pid"),
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			n := &node{log: log.New(io.Discard, "", 0), stop: stop, wg: &wg, rt: hostRuntime{}, spec: spec}
			if err := n.start(1); err != nil {
				t.Fatal(err)
			}
			pid := n.status().PID
			t.Cleanup(func() {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				close(stop)
				wg.Wait()
			})
			if tt.own {
				if err := n.signal(syscall.SIGKILL, 3*time.Second); err != nil {
					t.Fatal(err)
				}
			} else if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			var st NodeStatus
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if st = n.status(); st.State == StateExited {
					break
				}
			}
			if st.State != StateExited || st.Signal != "killed" {
				t.Fatalf("node = %+v, want it ended by SIGKILL", st)
			}
			if tt.own && st.ExitHint != "" {
				t.Fatalf("exit hint %q for a node forklab killed itself", st.ExitHint)
			}
			if !tt.own && (!strings.Contains(st.ExitHint, "probably out of memory during the run of node0") || !strings.Contains(st.ExitHint, memory.Doc)) {
				t.Fatalf("exit hint %q, want memory named as the probable cause, with the doc", st.ExitHint)
			}
		})
	}
}

// Under cosmovisor the kernel kills the chain binary, not cosmovisor itself,
// so cosmovisor exits with code 1 after logging "Error: signal: killed".
func TestCosmovisorChildKilledIsReportedAsProbablyOutOfMemory(t *testing.T) {
	for _, tt := range []struct {
		name     string
		script   string
		wantHint bool
	}{
		{
			name:     "child killed by kernel",
			script:   "#!/bin/sh\necho 'running app'\necho 'Error: signal: killed' >&2\nexit 1\n",
			wantHint: true,
		},
		{
			name:     "normal non-zero exit",
			script:   "#!/bin/sh\necho 'Error: bad config' >&2\nexit 1\n",
			wantHint: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			home := filepath.Join(dir, "node0")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			chain := filepath.Join(dir, "chaind")
			if err := os.WriteFile(chain, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			cv := filepath.Join(dir, "cosmovisor")
			if err := os.WriteFile(cv, []byte(tt.script), 0o755); err != nil {
				t.Fatal(err)
			}
			logPath := filepath.Join(home, "node.log")
			// A stale killed line from an earlier run must not taint a later exit.
			if err := os.WriteFile(logPath, []byte("Error: signal: killed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			spec := NodeSpec{
				Name: "node0", Binary: chain, Args: []string{"start", "--home", home}, Home: home,
				LogPath: logPath, PidPath: filepath.Join(home, "node.pid"),
				Cosmovisor: &Cosmovisor{Path: cv, Name: "chaind"},
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			n := &node{log: log.New(io.Discard, "", 0), stop: stop, wg: &wg, rt: hostRuntime{}, spec: spec}
			if err := n.start(1); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				close(stop)
				wg.Wait()
			})
			var st NodeStatus
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if st = n.status(); st.State == StateExited {
					break
				}
			}
			if st.State != StateExited || st.ExitCode == nil || *st.ExitCode != 1 {
				t.Fatalf("node = %+v, want exit code 1", st)
			}
			if tt.wantHint && (!strings.Contains(st.ExitHint, "probably out of memory during the run of node0") || !strings.Contains(st.ExitHint, memory.Doc)) {
				t.Fatalf("exit hint %q, want memory named as the probable cause, with the doc", st.ExitHint)
			}
			if !tt.wantHint && st.ExitHint != "" {
				t.Fatalf("exit hint %q for a normal non-zero exit", st.ExitHint)
			}
		})
	}
}
