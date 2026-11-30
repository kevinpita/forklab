package lab

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/profile"
)

func TestCheckRehearsal(t *testing.T) {
	p := profile.Profile{BinaryName: "exrpd"}
	if err := CheckRehearsal(p, "11.3.0", RehearsalChainID, 4, RuntimeHost); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                    string
		p                       profile.Profile
		version, chain, runtime string
		validators              int
	}{
		{"binary", profile.Profile{BinaryName: "other"}, "11.3.0", RehearsalChainID, RuntimeHost, 4},
		{"version", p, "11.2.0", RehearsalChainID, RuntimeHost, 4},
		{"chain", p, "11.3.0", "other-1", RuntimeHost, 4},
		{"validators", p, "11.3.0", RehearsalChainID, RuntimeHost, 1},
		{"runtime", p, "11.3.0", RehearsalChainID, RuntimeDocker, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckRehearsal(tc.p, tc.version, tc.chain, tc.validators, tc.runtime); err == nil {
				t.Fatal("unsupported rehearsal accepted")
			}
		})
	}
}

func TestRehearsalInputs(t *testing.T) {
	labs := Labs{Dir: t.TempDir()}
	for _, tc := range []struct {
		name  string
		input RehearsalInput
	}{
		{"negative height", RehearsalInput{Height: -1, Rate: 8}},
		{"height without RPC", RehearsalInput{Height: 1, Rate: 8}},
		{"zero rate", RehearsalInput{Rate: 0}},
		{"excessive rate", RehearsalInput{Rate: 1001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := labs.Create(context.Background(), CreateInput{
				Name: "rehearsal", Profile: profile.Entry{Profile: profile.Profile{BinaryName: "exrpd"}},
				Version: "11.3.0", ChainID: RehearsalChainID, Validators: 4,
				Binary: func(context.Context) (string, error) { t.Fatal("binary resolved"); return "", nil },
				Fork:   &ForkInput{InPlace: func(context.Context, string) (string, error) { return "", errors.New("snapshot extracted") }, Rehearsal: &tc.input},
			})
			if err == nil || !strings.Contains(err.Error(), "rehearsal requires") {
				t.Fatalf("got %v, want a rehearsal validation error", err)
			}
		})
	}
}

func TestRehearsalCannotReset(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Name: "rehearsal", Fork: &Fork{Method: ForkRehearsal}}
	if !cfg.Rehearsal() || cfg.InPlace() || cfg.CanReplay() {
		t.Fatalf("Rehearsal=%v InPlace=%v CanReplay=%v, want true/false/false", cfg.Rehearsal(), cfg.InPlace(), cfg.CanReplay())
	}
	if err := Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := Reset(context.Background(), dir, ""); !errors.Is(err, ErrNoReplay) {
		t.Fatalf("got %v, want ErrNoReplay", err)
	}
}

func TestRehearsalPrepareCancellationStopsReplayNode(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	script := `#!/bin/sh
trap 'kill "$node"; wait "$node"; exit 0' TERM
sleep 30 >/dev/null 2>&1 &
node=$!
printf '%s\n' "$node" > "$2/node.pid"
wait "$node"
`
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := builder{
		partial: dir,
		cli:     chainCLI{ctx: ctx, log: io.Discard},
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.prepareRehearsal(helper, &RehearsalInput{Rate: DefaultClockRate})
		done <- err
	}()

	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(dir, "node.pid"))
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			if pid > 0 {
				break
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Fatalf("prepare exited before starting the replay node: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if pid == 0 {
		t.Fatal("prepare did not start the replay node")
	}
	node, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = node.Kill()
		_ = node.Release()
	}()

	cancel()
	select {
	case err := <-done:
		if signalErr := node.Signal(syscall.Signal(0)); !errors.Is(signalErr, os.ErrProcessDone) {
			t.Fatalf("prepare returned %v without reaping replay node %d (signal check: %v)", err, pid, signalErr)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prepare returned %v, want context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prepare did not return after cancellation")
	}
}
