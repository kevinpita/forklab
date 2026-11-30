package supervisor

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type readyWriter chan struct{}

func (w readyWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("ready\n")) {
		w <- struct{}{}
	}
	return len(p), nil
}

func TestRehearsalSignerRestartsAndReleasesLock(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	script := "#!/bin/sh\nprintf 1 >&4\nexec 4>&-\nprintf 'ready\\n'\nexec sleep 30\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "supervisor.lock")
	lock, err := TryLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	// Signal starts through the helper's stdout pipe, which cmd.Start wires
	// after os.StartProcess reads lock.Fd(), so closing lock below cannot
	// race with the restarted signer's start.
	started := make(readyWriter, 4)
	ctx, cancel := context.WithCancel(context.Background())
	r := &rehearsalSigner{binary: helper, dir: dir, lock: lock, log: log.New(started, "", 0), cancel: cancel, done: make(chan struct{})}
	cmd, err := r.start(ctx)
	if err != nil {
		_ = lock.Close()
		t.Fatal(err)
	}
	go r.watch(ctx, cmd)
	t.Cleanup(r.close)
	waitStart := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("signer did not start")
		}
	}
	waitStart()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitStart()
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
	r := &rehearsalSigner{binary: helper, dir: dir, lock: lock, log: log.New(io.Discard, "", 0)}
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
	r := &rehearsalSigner{binary: helper, dir: dir, lock: lock, log: log.New(io.Discard, "", 0)}
	cmd, err := r.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	if err := r.lifetimePipe.Close(); err != nil {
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
	_, err := startRehearsalSigner(dir, specs, nil, log.New(io.Discard, "", 0))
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
	r := &rehearsalSigner{binary: helper, lock: lock, log: log.New(io.Discard, "", 0)}
	home := filepath.Join(dir, "node0")
	if err := r.prepare(NodeSpec{Home: home}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil || string(data) != "socket-prepare\n"+home+"\n" {
		t.Fatalf("socket preparation = %q, %v", data, err)
	}
}
