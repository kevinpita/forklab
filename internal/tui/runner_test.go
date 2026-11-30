package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var fixtureExe, fixtureTestdata string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "forklab-tui-fixture-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fixtureTestdata, err = filepath.Abs("testdata")
	if err != nil {
		_ = os.RemoveAll(dir)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fixtureExe = filepath.Join(dir, "fake-forklab.sh")
	script := `#!/bin/sh
td=$1
shift
args=""
for a in "$@"; do
  [ "$a" = "--progress=json" ] && continue
  if [ -z "$args" ]; then args="$a"; else args="$args $a"; fi
done
case "$args" in
  "node list --json"|"node stop 0 --lab demo --json"|"node stop 0 --lab one --json"|"node start 1 --json"|"node list --lab one --json"|"node restart 0 --binary 2.0.0 --lab one --json")
    cat "$td/node_list_stopped.json" ;;
  "node stop 7 --json")
    cat "$td/err_node.json"; exit 1 ;;
  "exec --json -- bogus")
    cat "$td/exec_fail.json"; exit 1 ;;
  "crash --json")
    printf 'panic: boom\n' >&2; exit 2 ;;
  "status -w --json")
    cat "$td/status_w.ndjson"
    printf '{"error":{"code":"error","message":"rpc status: connection refused"}}\n' ;;
  "profile list --json")
    cat "$td/profile_list.json" ;;
  "profile show lsimd --json")
    cat "$td/profile_show.json" ;;
  "lab list --json")
    cat "$td/lab_list.json" ;;
  "lab show demo --json")
    cat "$td/lab_show.json" ;;
  "lab show one --json")
    printf '{"ok":true,"data":{"name":"one","running":false,"profile":{"name":"p","binaries":{"1.0.0":{"path":"/a"},"2.0.0":{"path":"/b"}}},"nodes":[{"index":0,"name":"node0","version":"1.0.0"},{"index":1,"name":"node1","version":"1.0.0"}]}}\n' ;;
  "account list --lab one --json")
    printf '{"ok":true,"data":[{"name":"alice","address":"cosmos1alice","balances":[{"denom":"axrp","amount":"5000"}]},{"name":"test1","address":"cosmos1test1","balances":[]}]}\n' ;;
  "account send alice test1 1000axrp --lab one --json")
    printf '{"ok":true,"data":{}}\n' ;;
  "account list --json")
    cat "$td/account_list.json" ;;
  "gov list --json")
    cat "$td/gov_list.json" ;;
  "lab create devnet --profile lsimd --version 0.53.8 --validators 2 --json")
    printf '{"ok":true,"data":{"name":"devnet"}}\n' ;;
  "lab create taken --profile lsimd --version 0.53.8 --validators 2 --json")
    printf '{"ok":false,"error":{"code":"error","message":"lab taken already exists"}}\n'; exit 1 ;;
  "node logs 0 -f --tail 500 --json")
    cat "$td/node_logs.ndjson"; exec sleep 60 ;;
  *)
    printf '{"ok":false,"error":{"code":"usage","message":"fixture has no \"%s\""}}\n' "$args"; exit 2 ;;
esac
`
	if err := os.WriteFile(fixtureExe, []byte(script), 0o755); err != nil {
		_ = os.RemoveAll(dir)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func fixtureRunner() Runner {
	return Runner{Exe: fixtureExe, Prefix: []string{fixtureTestdata}}
}

func TestRunnerFixtureAcceptsLiteralPaths(t *testing.T) {
	td := filepath.Join(t.TempDir(), "$FORKLAB_TESTDATA ' \" ` \\")
	if err := os.Symlink(fixtureTestdata, td); err != nil {
		t.Fatal(err)
	}
	r := fixtureRunner()
	r.Prefix = []string{td}
	if result := r.Run(t.Context(), Command{"node", "list"}); result.Err != nil {
		t.Fatal(result.Err)
	}
}

func TestRunDecodesEnvelopes(t *testing.T) {
	r := fixtureRunner()
	ctx := context.Background()

	ok := r.Run(ctx, Command{"node", "list"})
	var nodes []nodeInfo
	if ok.Err != nil || decodeInto(ok.Data, &nodes) != nil || len(nodes) != 2 || nodes[1].State != "exited" {
		t.Fatalf("node list: err %v, nodes %+v", ok.Err, nodes)
	}

	bad := r.Run(ctx, Command{"node", "stop", "7"})
	var ce *CLIError
	if !errors.As(bad.Err, &ce) || ce.Code != "error" || !strings.Contains(ce.Message, `node "7"`) {
		t.Fatalf("node stop 7: err %#v, want the envelope's error", bad.Err)
	}

	// exec reports a failed child as ok false with data and no error body;
	// the data is still what the user needs to see.
	ex := r.Run(ctx, Command{"exec", "--", "bogus"})
	var res execResult
	if ex.Err == nil {
		t.Fatal("exec bogus: failed child reported ok")
	}
	if err := json.Unmarshal(ex.Data, &res); err != nil || res.ExitCode != 1 || !strings.Contains(res.Stderr, "unknown command") {
		t.Fatalf("exec data = %+v, %v", res, err)
	}

	crash := r.Run(ctx, Command{"crash"})
	if crash.Err == nil || !strings.Contains(crash.Err.Error(), "panic: boom") {
		t.Fatalf("crash err = %v, want the stderr line", crash.Err)
	}
}

func TestStreamSendsLinesThenDone(t *testing.T) {
	ch := make(chan streamEvent, 64)
	go fixtureRunner().Stream(context.Background(), Command{"status", "-w"}, streamStatus, 7, ch)
	var heights []int64
	var pollErr error
	for ev := range ch {
		if ev.session != 7 || ev.kind != streamStatus {
			t.Fatalf("event tagged %v/%d, want status/7", ev.kind, ev.session)
		}
		if ev.done {
			if ev.err != nil {
				t.Fatalf("clean exit reported %v", ev.err)
			}
			break
		}
		var s labStatus
		if err := decodeLine(ev.line, &s); err != nil {
			pollErr = err
			continue
		}
		heights = append(heights, s.Height)
	}
	if !slices.Equal(heights, []int64{11, 12, 13}) {
		t.Errorf("heights = %v, want 11 12 13", heights)
	}
	if pollErr == nil || pollErr.Error() != "rpc status: connection refused" {
		t.Errorf("poll error = %v", pollErr)
	}
}

func TestStreamStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan streamEvent)
	finished := make(chan struct{})
	go func() {
		fixtureRunner().Stream(ctx, logsCmd("0"), streamLogs, 1, ch)
		close(finished)
	}()
	var l logLine
	if err := decodeLine((<-ch).line, &l); err != nil || !strings.Contains(l.Line, "IAVL") {
		t.Fatalf("first log line = %+v, %v", l, err)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("stream kept running after cancel")
	}
	select {
	case ev := <-ch:
		t.Fatalf("canceled stream sent %+v", ev)
	default:
	}
}

func TestCommandString(t *testing.T) {
	tests := []struct {
		cmd  Command
		want string
	}{
		{Command{"node", "stop", "1"}, "forklab node stop 1 --json"},
		{Command{"exec", "--", "q", "bank", "total"}, "forklab exec --json -- q bank total"},
		{Command{"gov", "submit", "my file.json"}, "forklab gov submit 'my file.json' --json"},
	}
	for _, tt := range tests {
		if got := tt.cmd.String(); got != tt.want {
			t.Errorf("%q.String() = %q, want %q", []string(tt.cmd), got, tt.want)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(` exec -- q bank balances "cosmos1 x" 'a"b'`)
	want := []string{"exec", "--", "q", "bank", "balances", "cosmos1 x", `a"b`}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("splitArgs = %q, %v; want %q", got, err, want)
	}
	if _, err := splitArgs(`node "stop`); err == nil {
		t.Error("unterminated quote accepted")
	}
}
