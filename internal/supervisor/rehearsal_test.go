package supervisor

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRehearsalSignerRestartsAndReleasesLock(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	markers := filepath.Join(dir, "starts")
	script := "#!/bin/sh\nprintf 'start\\n' >> '" + markers + "'\nprintf 1 >&4\nexec 4>&-\nexec sleep 30\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "supervisor.lock")
	lock, err := TryLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &rehearsal{helper: helper, dir: dir, lock: lock, log: log.New(io.Discard, "", 0), cancel: cancel, done: make(chan struct{})}
	cmd, err := r.start(ctx)
	if err != nil {
		_ = lock.Close()
		t.Fatal(err)
	}
	go r.watch(ctx, cmd)
	t.Cleanup(r.close)
	waitStarts := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			data, _ := os.ReadFile(markers)
			if strings.Count(string(data), "start\n") >= want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("signer did not start %d times", want)
	}
	waitStarts(1)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitStarts(2)
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if f, err := TryLock(lockPath); err == nil {
		_ = f.Close()
		t.Fatal("signer did not retain the supervisor lock")
	}
	r.close()
	f, err := TryLock(lockPath)
	if err != nil {
		t.Fatalf("signer retained lock after shutdown: %v", err)
	}
	_ = f.Close()
}

func TestRehearsalRejectsFailedInitialization(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := TryLock(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	r := &rehearsal{helper: helper, dir: dir, lock: lock, log: log.New(io.Discard, "", 0)}
	if _, err := r.start(context.Background()); err == nil {
		t.Fatal("accepted signer that exited before readiness")
	}
}

func TestRehearsalLivenessPipeCloses(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	script := "#!/bin/sh\nprintf 1 >&4\nexec 4>&-\nread line <&5\nexit 0\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := TryLock(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	r := &rehearsal{helper: helper, dir: dir, lock: lock, log: log.New(io.Discard, "", 0)}
	cmd, err := r.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	if err := r.alive.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("signer did not see liveness pipe close")
	}
}

func TestRehearsalRejectsHomeOutsideLab(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rehearsal.json"), []byte(`{"helper":"/untrusted"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	specs := make([]NodeSpec, 4)
	for i := range specs {
		specs[i].Home = outside
	}
	_, err := startRehearsal(dir, specs, nil, log.New(io.Discard, "", 0))
	if err == nil {
		t.Fatal("accepted a node home outside the lab")
	}
}

func TestRehearsalPrepareRunsBeforeNode(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	output := filepath.Join(dir, "prepared")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + output + "'\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := TryLock(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	r := &rehearsal{helper: helper, lock: lock, log: log.New(io.Discard, "", 0)}
	home := filepath.Join(dir, "node0")
	if err := r.prepare(NodeSpec{Home: home}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil || string(data) != "socket-prepare\n"+home+"\n" {
		t.Fatalf("socket preparation = %q, %v", data, err)
	}
}
