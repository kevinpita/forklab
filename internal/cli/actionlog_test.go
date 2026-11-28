package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/spf13/cobra"
)

type actionRecord struct {
	TS   string   `json:"ts"`
	Cmd  string   `json:"cmd"`
	Argv []string `json:"argv"`
	Exit int      `json:"exit"`
	MS   int64    `json:"ms"`
}

// actionLines is every line logged under $FORKLAB_HOME/logs/<lab>, oldest
// first, and the file that holds the first one.
func actionLines(t *testing.T, lab string) (lines []string, path string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(os.Getenv("FORKLAB_HOME"), "logs", lab, "*", "*.jsonl"))
	for _, file := range slices.Backward(files) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"), lines...)
		path = file
	}
	return lines, path
}

func TestActionLogFilesEachCommandUnderItsLab(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("FORKLAB_HOME", home)
	alpha := addShellLab(t, "alpha")
	writeLog(t, alpha, "hello alpha")
	start := time.Now().Truncate(time.Second)

	code, stdout, stderr := run("lab", "show", "alpha", "--json")
	var env struct {
		OK bool `json:"ok"`
	}
	if code != 0 || stderr != "" || json.Unmarshal([]byte(stdout), &env) != nil || !env.OK || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("lab show --json: code %d, stdout %q, stderr %q; want one envelope", code, stdout, stderr)
	}
	for _, args := range [][]string{
		{"node", "logs", "0", "--lab", alpha},
		{"node", "logs", "0"},
		{"lab", "delete", "alpha"},
		{"lab", "show", "alpha"},
		{"lab", "delete", "alpha", "--force"},
		{"lab", "create", "beta", "--profile", "nope", "--version", "1"},
		{"version"},
		{"version", "--nope"},
		{"nope"},
		{"lab", "--nope"},
		{"lab", "typo"},
	} {
		run(args...)
	}

	lines, path := actionLines(t, "alpha")
	want := `","cmd":"lab show","argv":["lab","show","alpha","--json"],"exit":0,"ms":`
	if len(lines) != 4 || !strings.HasPrefix(lines[0], `{"ts":"`) || !strings.Contains(lines[0], want) {
		t.Fatalf("alpha log = %q, want 4 records, the first with %s", lines, want)
	}
	var first actionRecord
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	ts, err := time.Parse(time.RFC3339, first.TS)
	if err != nil || ts.Before(start) || ts.After(time.Now()) || first.MS < 0 || first.MS > time.Since(start).Milliseconds() {
		t.Errorf("ts %q (%v), ms %d; want the command's start and duration", first.TS, err, first.MS)
	}
	if want := filepath.Join(home, "logs", "alpha", ts.Format("2006-01-02"), ts.Format("15")+".jsonl"); path != want {
		t.Errorf("log file %s, want %s", path, want)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700, filepath.Join(home, "logs", "alpha"): 0o700, filepath.Join(home, "logs"): 0o700} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %v (%v), want %o", p, fi.Mode().Perm(), err, mode)
		}
	}

	type row struct {
		cmd  string
		exit int
	}
	for _, tt := range []struct {
		lab  string
		want []row
	}{
		{"alpha", []row{{"lab show", 0}, {"node logs", 0}, {"node logs", 0}, {"lab delete", 0}}},
		{"beta", []row{{"lab create", 1}}},
		{"_global", []row{{"lab show", 1}, {"lab delete", 1}, {"version", 0}, {"version", 2}, {"", 2}, {"lab", 2}, {"lab", 0}}},
	} {
		lines, _ := actionLines(t, tt.lab)
		var got []row
		for _, line := range lines {
			var r actionRecord
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatalf("%s: %v: %q", tt.lab, err, line)
			}
			got = append(got, row{r.Cmd, r.Exit})
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s log = %v, want %v", tt.lab, got, tt.want)
		}
	}
}

func TestActionLogSkipsHelpPlumbingAndTheOffSwitch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	for _, args := range [][]string{
		{"supervisor", "exit", "--lab", home},
		{"help"},
		{"lab", "--help"},
		{"version", "-h"},
		{"lab"},
		{"completion", "bash"},
		{"shell", "init", "bash"},
		{"__complete", "lab", ""},
		{"__completeNoDesc", "lab", ""},
	} {
		run(args...)
		if _, err := os.Stat(filepath.Join(home, "logs")); err == nil {
			t.Fatalf("%v wrote the action log", args)
		}
	}
	t.Setenv("FORKLAB_ACTION_LOG", "off")
	run("version")
	if lines, _ := actionLines(t, "_global"); len(lines) != 0 {
		t.Fatalf("FORKLAB_ACTION_LOG=off logged %q", lines)
	}
	t.Setenv("FORKLAB_ACTION_LOG", "")
	run("version")
	if lines, _ := actionLines(t, "_global"); len(lines) != 1 {
		t.Fatalf("version logged %q, want one record", lines)
	}
}

func TestActionLogFailureIsOnlyAWarning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "logs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run("version", "--json")
	if code != 0 || !strings.HasPrefix(stdout, `{"ok":true`) || !strings.HasPrefix(stderr, "warning: action log: ") || strings.Count(stderr, "\n") != 1 {
		t.Errorf("code %d, stdout %q, stderr %q; want success and one warning line", code, stdout, stderr)
	}
}

func TestActionLogRecordsTheExitStatusTheShellSees(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	a := &app{}
	root := newRootCmd(a)
	root.AddCommand(&cobra.Command{Use: "killed", RunE: func(*cobra.Command, []string) error { return output.ExitStatus(-1) }})

	if got := execute(a, root, []string{"killed"}, io.Discard, io.Discard); got != -1 {
		t.Errorf("exit code = %d, want -1", got)
	}
	lines, _ := actionLines(t, "_global")
	var rec actionRecord
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &rec) != nil || rec.Exit != 255 {
		t.Fatalf("log = %q, want one record with exit 255", lines)
	}
}
