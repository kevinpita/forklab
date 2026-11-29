package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/supervisor"
)

// TestLabCheckpointNeedsADownLabAndReturnsToTheSavedState drives save,
// list, restore, and delete on the shell lab: a running lab is refused
// without --force and brought down with it, and a restore puts back the
// state the save copied.
func TestLabCheckpointNeedsADownLabAndReturnsToTheSavedState(t *testing.T) {
	t.Setenv("FORKLAB_ACTION_LOG", "")
	dir := newShellLab(t)
	state := filepath.Join(dir, "node0", "data", "application.db")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := func() {
		t.Helper()
		if code, _, stderr := run("node", "start", "0", "--lab", "demo"); code != 0 {
			t.Fatalf("node start: code %d, %s", code, stderr)
		}
	}
	write(state, "state at 42")
	write(filepath.Join(dir, "node0", "data", "priv_validator_state.json"), `{"height":"42","round":0,"step":3}`)

	start()
	code, _, stderr := run("lab", "checkpoint", "save", "demo", "pre")
	if code != 1 || !strings.Contains(stderr, "forklab lab down demo") {
		t.Fatalf("save of a running lab: code %d, %q; want refused with the down hint", code, stderr)
	}
	if code, stdout, _ := run("lab", "checkpoint", "list", "demo", "--json"); code != 0 || !strings.Contains(stdout, `"data":[]`) {
		t.Fatalf("list after the refused save: code %d, %s; want none", code, stdout)
	}
	code, stdout, stderr := run("lab", "checkpoint", "save", "demo", "pre", "--force", "--json")
	if code != 0 || !strings.Contains(stdout, `"lab":"demo","name":"pre"`) || !strings.Contains(stdout, `"height":42`) || !strings.Contains(stdout, `"size_bytes":45`) {
		t.Fatalf("save --force: code %d\n%s%s", code, stdout, stderr)
	}
	if _, err := supervisor.Dial(dir); err == nil {
		t.Error("supervisor still answers after save --force")
	}
	if code, stdout, _ := run("lab", "checkpoint", "save", "demo", "pre", "--json"); code != 1 || !strings.Contains(stdout, "checkpoint already exists; pass --force") {
		t.Errorf("save over a checkpoint: code %d, %s; want refused with the --force hint", code, stdout)
	}
	if code, stdout, _ := run("lab", "checkpoint", "list", "demo"); code != 0 || !strings.Contains(stdout, "pre") || !strings.Contains(stdout, "42") {
		t.Errorf("list: code %d\n%s", code, stdout)
	}

	write(state, "state at 60")
	start()
	code, _, stderr = run("lab", "checkpoint", "restore", "demo", "pre")
	if code != 1 || !strings.Contains(stderr, "forklab lab down demo") {
		t.Fatalf("restore into a running lab: code %d, %q; want refused with the down hint", code, stderr)
	}
	if got, _ := os.ReadFile(state); string(got) != "state at 60" {
		t.Fatalf("refused restore changed the state to %q", got)
	}
	// A supervisor whose node was stopped holds no process, but still what
	// it would start the node with: the restore stops it without --force.
	if code, _, stderr := run("node", "stop", "0", "--lab", "demo"); code != 0 {
		t.Fatalf("node stop: code %d, %s", code, stderr)
	}
	if code, stdout, stderr := run("lab", "checkpoint", "restore", "demo", "pre", "--json"); code != 0 || !strings.Contains(stdout, `"height":42`) {
		t.Fatalf("restore: code %d\n%s%s", code, stdout, stderr)
	}
	if got, _ := os.ReadFile(state); string(got) != "state at 42" {
		t.Errorf("state after restore = %q, want the saved one", got)
	}
	if _, err := supervisor.Dial(dir); err == nil {
		t.Error("supervisor still answers after restore")
	}

	if code, stdout, _ := run("lab", "checkpoint", "restore", "demo", "nope", "--json"); code != 1 || !strings.Contains(stdout, "checkpoint not found; list them with forklab lab checkpoint list demo") {
		t.Errorf("restore of an unknown checkpoint: code %d, %s", code, stdout)
	}
	if code, stdout, _ := run("lab", "checkpoint", "save", "demo", "Not/Valid", "--json"); code != 2 || !strings.Contains(stdout, `"code":"usage"`) {
		t.Errorf("save with a bad name: code %d, %s; want a usage error", code, stdout)
	}
	if code, stdout, _ := run("lab", "checkpoint", "delete", "demo", "pre", "--json"); code != 0 || !strings.Contains(stdout, `"name":"pre"`) {
		t.Errorf("delete: code %d, %s", code, stdout)
	}
	if code, _, _ := run("lab", "checkpoint", "delete", "demo", "pre"); code != 1 {
		t.Errorf("second delete: code %d, want 1", code)
	}
	lines, _ := actionLines(t, "demo")
	log := strings.Join(lines, "\n")
	for _, want := range []string{
		`"cmd":"lab checkpoint save","argv":["lab","checkpoint","save","demo","pre"],"exit":1`,
		`"cmd":"lab checkpoint list","argv":["lab","checkpoint","list","demo","--json"],"exit":0`,
		`"cmd":"lab checkpoint restore","argv":["lab","checkpoint","restore","demo","pre","--json"],"exit":0`,
		`"cmd":"lab checkpoint delete","argv":["lab","checkpoint","delete","demo","pre","--json"],"exit":0`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("demo log missing %s; got %s", want, log)
		}
	}
}

// TestLabCheckpointRefusesToRunBesideAnotherOfTheLab holds the lab's
// checkpoint lock, as a running save, restore, or delete does: each of the
// three fails at once naming the lab, list still answers, and the
// checkpoint is there when the lock is free again.
func TestLabCheckpointRefusesToRunBesideAnotherOfTheLab(t *testing.T) {
	dir := newShellLab(t)
	if code, _, stderr := run("lab", "checkpoint", "save", "demo", "pre"); code != 0 {
		t.Fatalf("save: code %d, %s", code, stderr)
	}
	lock, err := supervisor.TryLock(filepath.Join(dir, "checkpoint.lock"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"save", "demo", "other"},
		{"save", "demo", "pre", "--force"},
		{"restore", "demo", "pre"},
		{"delete", "demo", "pre"},
	} {
		code, _, stderr := run(append([]string{"lab", "checkpoint"}, args...)...)
		if code != 1 || !strings.Contains(stderr, "lab demo: another checkpoint command is running") {
			t.Errorf("%v beside another checkpoint command: code %d, %q; want refused naming the lab", args, code, stderr)
		}
	}
	if code, stdout, _ := run("lab", "checkpoint", "list", "demo"); code != 0 || !strings.Contains(stdout, "pre") || strings.Contains(stdout, "other") {
		t.Errorf("list beside another checkpoint command: code %d\n%s", code, stdout)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := run("lab", "checkpoint", "delete", "demo", "pre"); code != 0 {
		t.Errorf("delete after the other command ended: code %d, %s", code, stderr)
	}
}
