package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellScripts(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		code, out, errOut := run("completion", sh)
		if code != 0 || out == "" || errOut != "" || strings.HasPrefix(out, "{") {
			t.Fatalf("%s: exit %d stdout %q stderr %q", sh, code, out, errOut)
		}
	}
	for _, args := range [][]string{{"completion"}, {"completion", "bash", "extra"}, {"shell", "init", "powershell"}, {"shell", "init", "nope"}} {
		code, out, _ := run(args...)
		if code != 2 || out != "" {
			t.Errorf("%v: exit %d stdout %q", args, code, out)
		}
	}
	for _, args := range [][]string{{"completion", "bash", "--json"}, {"shell", "init", "zsh", "--json"}} {
		code, out, stderr := run(args...)
		var envelope struct {
			OK    bool `json:"ok"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(out), &envelope); err != nil {
			t.Fatal(err)
		}
		if code != 2 || envelope.OK || envelope.Error.Code != "usage" || stderr != "" {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, code, out, stderr)
		}
	}
}

func TestShellHelpersPreserveArguments(t *testing.T) {
	for _, sh := range []shell{bash, zsh, fish} {
		t.Run(string(sh), func(t *testing.T) {
			runtime, err := exec.LookPath(string(sh))
			if err != nil {
				t.Skipf("%s unavailable", sh)
			}
			dir := t.TempDir()
			stub := "#!/bin/sh\nfor arg do printf '<%s>\\n' \"$arg\"; done\nexit 7\n"
			if err := os.WriteFile(filepath.Join(dir, "forklab"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			prelude := ""
			if sh == zsh {
				prelude = "autoload -Uz compinit\ncompinit -d " + filepath.Join(dir, "zcompdump") + "\n"
			}
			code, script, stderr := run("shell", "init", string(sh))
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			init := filepath.Join(dir, "init")
			if err := os.WriteFile(init, []byte(prelude+script), 0o600); err != nil {
				t.Fatal(err)
			}
			tests := []struct{ call, want string }{
				{`fl exec -- '' 'a b' '*' '$HOME' '; touch nope'`, "<exec>\n<-->\n<>\n<a b>\n<*>\n<$HOME>\n<; touch nope>\n"},
				{`flab 'my lab'`, "<--lab=my lab>\n<status>\n"},
				{`flab demo exec -- '' '*' 'a b'`, "<--lab=demo>\n<exec>\n<-->\n<>\n<*>\n<a b>\n"},
				{`flogs demo 0 --tail 20`, "<node>\n<logs>\n<--lab=demo>\n<0>\n<--tail>\n<20>\n"},
				{`flogs demo 1 -f '' '*'`, "<node>\n<logs>\n<--lab=demo>\n<1>\n<-f>\n<>\n<*>\n"},
			}
			badCalls := []string{"flab", "flab ''", "flogs demo", "flogs '' 0", "flogs demo ''"}
			// Run all calls inside one shell invocation so zsh compinit pays its startup cost once.
			var body strings.Builder
			body.WriteString("source " + init + "\n")
			statusVar := "$?"
			if sh == fish {
				statusVar = "$status"
			}
			for i, tt := range tests {
				fmt.Fprintf(&body, "printf '===CASE %d===\\n'\n%s\nprintf \"===EXIT %d %s===\\n\"\n", i, tt.call, i, statusVar)
			}
			for i, call := range badCalls {
				fmt.Fprintf(&body, "printf '===BAD %d===\\n'\n%s 2>&1\nprintf \"===BADEXIT %d %s===\\n\"\n", i, call, i, statusVar)
			}
			cmd := exec.Command(runtime, "-c", body.String())
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			outBytes, _ := cmd.CombinedOutput()
			out := string(outBytes)
			for i, tt := range tests {
				startMark := fmt.Sprintf("===CASE %d===\n", i)
				endMark := fmt.Sprintf("===EXIT %d 7===\n", i)
				s := strings.Index(out, startMark)
				e := strings.Index(out, endMark)
				if s < 0 || e < s {
					t.Errorf("%s: missing expected exit 7 in output:\n%s", tt.call, out)
					continue
				}
				if got := out[s+len(startMark) : e]; got != tt.want {
					t.Errorf("%s: stdout %q; want %q", tt.call, got, tt.want)
				}
			}
			for i, call := range badCalls {
				startMark := fmt.Sprintf("===BAD %d===\n", i)
				endMark := fmt.Sprintf("===BADEXIT %d 2===\n", i)
				s := strings.Index(out, startMark)
				e := strings.Index(out, endMark)
				if s < 0 || e < s {
					t.Errorf("%s: missing expected exit 2 in output:\n%s", call, out)
					continue
				}
				if got := out[s+len(startMark) : e]; !strings.HasPrefix(got, "usage:") {
					t.Errorf("%s: stdout %q; want usage prefix", call, got)
				}
			}
		})
	}
}
