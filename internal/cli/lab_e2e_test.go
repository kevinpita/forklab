//go:build e2e

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/chain"
	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/profile"
)

// TestE2ELabFresh creates a two-validator fresh lab for each stock binary,
// starts it through the supervisor, and checks that both validators sign
// blocks. Each binary is registered as a user profile that copies the
// built-in one with a path source.
func TestE2ELabFresh(t *testing.T) {
	for _, c := range []struct{ env, profile, version string }{
		{"FORKLAB_SIMD", "simd", "0.53.8"},
		{"FORKLAB_EXRPD", "xrplevm", "11.1.1"},
	} {
		t.Run(c.profile, func(t *testing.T) {
			pathProfile(t, c.env, c.profile, c.version)
			runLabFresh(t, c.profile, c.version)
		})
	}
}

// pathProfile isolates forklab's dirs and saves a user profile that copies
// the built-in one with the binary named by env as a path source.
func pathProfile(t *testing.T, env, name, version string) {
	t.Helper()
	bin := os.Getenv(env)
	if bin == "" {
		t.Skipf("%s not set", env)
	}
	config := t.TempDir()
	t.Setenv("FORKLAB_CONFIG_DIR", config)
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_TEST_CHILD", "1")
	e, err := profile.Store{Dir: t.TempDir()}.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	e.Doc.Binaries = map[string]profile.BinaryDocument{version: {Path: bin}}
	if _, err := (profile.Store{Dir: filepath.Join(config, "profiles")}).Save(e.Doc); err != nil {
		t.Fatal(err)
	}
}

// TestE2ELabLifecycle runs a simd lab through up, down, reset, and up again,
// and checks that the second run replays the chain from genesis.
func TestE2ELabLifecycle(t *testing.T) {
	pathProfile(t, "FORKLAB_SIMD", "simd", "0.53.8")
	forklab(t, "lab", "create", "cycle", "--profile", "simd", "--version", "0.53.8", "--validators", "2")
	l, err := labs()
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := l.Get("cycle")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var out bytes.Buffer
		_ = Run([]string{"lab", "down", "cycle"}, &out, &out)
	})
	client, err := chain.New(fmt.Sprintf("http://127.0.0.1:%d", c.Nodes[0].RPCPort()), 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	forklab(t, "lab", "up", "cycle")
	forklab(t, "lab", "up", "cycle")
	before, err := client.WaitHeight(ctx, 8)
	if err != nil {
		t.Fatal(err)
	}
	forklab(t, "lab", "down", "cycle")
	forklab(t, "lab", "down", "cycle")
	forklab(t, "lab", "reset", "cycle")
	forklab(t, "lab", "up", "cycle")
	st, err := client.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.EarliestHeight != 1 || st.LatestHeight >= before {
		t.Fatalf("after reset: heights %d..%d, want a chain replayed from 1 below %d", st.EarliestHeight, st.LatestHeight, before)
	}
	t.Logf("height %d before reset, %d after reset and up", before, st.LatestHeight)
	forklab(t, "lab", "down", "cycle")
	forklab(t, "lab", "delete", "cycle")
	if _, _, err := l.Get("cycle"); !errors.Is(err, lab.ErrNotFound) {
		t.Fatalf("lab after delete: %v", err)
	}
}

func forklab(t *testing.T, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := Run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("forklab %v: exit %d\n%s%s", args, code, stdout.String(), stderr.String())
	}
}

func runLabFresh(t *testing.T, profileName, version string) {
	forklab(t, "lab", "create", "e2e", "--profile", profileName, "--version", version, "--validators", "2")
	l, err := labs()
	if err != nil {
		t.Fatal(err)
	}
	c, dir, err := l.Get("e2e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var out bytes.Buffer
		_ = Run([]string{"supervisor", "down", "--lab", dir}, &out, &out)
		if t.Failed() {
			for _, n := range c.Nodes {
				log, _ := os.ReadFile(filepath.Join(lab.NodeHome(dir, n), "node.log"))
				if len(log) > 3000 {
					log = log[len(log)-3000:]
				}
				t.Logf("%s log tail:\n%s", n.Name, log)
			}
		}
	})
	checkCreateLog(t, dir)
	forklab(t, "node", "start", "all", "--lab", dir)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var clients []*chain.Client
	for _, n := range c.Nodes {
		client, err := chain.New(fmt.Sprintf("http://127.0.0.1:%d", n.RPCPort()), 0)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, client)
	}
	start, err := clients[0].WaitHeight(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, client := range clients {
		h, err := client.WaitHeight(ctx, start+5)
		if err != nil {
			t.Fatalf("node%d: %v", i, err)
		}
		t.Logf("node%d reached height %d (from %d)", i, h, start)
	}
	// Equal stakes mean every block needs both precommits; check it anyway.
	cs, err := clients[0].ConsensusState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs.Validators) != 2 || cs.LastCommit.Bits != "xx" {
		t.Fatalf("validators=%d last commit bits %q, want 2 validators both signing", len(cs.Validators), cs.LastCommit.Bits)
	}
	t.Logf("last commit before height %d: %s (%d/%d power)", cs.Height, cs.LastCommit.Bits, cs.LastCommit.Power, cs.LastCommit.TotalPower)
}

// checkCreateLog asserts that create.log is private and holds no mnemonic.
func checkCreateLog(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "create.log")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("create.log mode %o, want 600", fi.Mode().Perm())
	}
	log, _ := os.ReadFile(path)
	data, _ := os.ReadFile(lab.MnemonicsPath(dir))
	var keys []lab.Mnemonic
	if err := json.Unmarshal(data, &keys); err != nil || len(keys) == 0 {
		t.Fatalf("mnemonics.json: %v", err)
	}
	for _, k := range keys {
		words := strings.Fields(k.Mnemonic)
		if strings.Contains(string(log), strings.Join(words[:4], " ")) {
			t.Fatalf("create.log holds the %s mnemonic", k.Name)
		}
	}
	t.Logf("create.log is 0600 and holds none of %d mnemonics", len(keys))
}

// TestE2ETwoLabs runs two simd labs at the same time: each has its own
// ports and answers under its name, a command without --lab is a usage
// error that names both, and taking one down leaves the other running.
func TestE2ETwoLabs(t *testing.T) {
	pathProfile(t, "FORKLAB_SIMD", "simd", "0.53.8")
	for _, name := range []string{"one", "two"} {
		forklab(t, "lab", "create", name, "--profile", "simd", "--version", "0.53.8", "--validators", "2")
		t.Cleanup(func() {
			var out bytes.Buffer
			_ = Run([]string{"lab", "down", name}, &out, &out)
		})
	}
	l, err := labs()
	if err != nil {
		t.Fatal(err)
	}
	one, _, err := l.Get("one")
	if err != nil {
		t.Fatal(err)
	}
	two, _, err := l.Get("two")
	if err != nil {
		t.Fatal(err)
	}
	if two.PortOffset <= one.PortOffset || two.Nodes[0].RPCPort() != one.Nodes[0].RPCPort()-one.PortOffset+two.PortOffset {
		t.Fatalf("lab one has port offset %d and RPC port %d, lab two %d and %d; want two in a later block", one.PortOffset, one.Nodes[0].RPCPort(), two.PortOffset, two.Nodes[0].RPCPort())
	}
	forklab(t, "lab", "up", "one")
	forklab(t, "lab", "up", "two")

	status := func(args ...string) (int, statusView, string) {
		t.Helper()
		code, stdout, _ := run(append([]string{"status", "--json"}, args...)...)
		var env struct {
			Data statusView `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("status %v: %v\n%s", args, err, stdout)
		}
		return code, env.Data, stdout
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	// advances fails unless the lab's chain commits blocks from now on.
	advances := func(c lab.Config) {
		t.Helper()
		code, st, stdout := status("--lab", c.Name)
		if code != 0 || st.Lab != c.Name || st.Height < 1 || st.Nodes[0].RPCPort != c.Nodes[0].RPCPort() {
			t.Fatalf("status --lab %s: exit %d\n%s", c.Name, code, stdout)
		}
		client, err := chain.New(fmt.Sprintf("http://127.0.0.1:%d", c.Nodes[0].RPCPort()), 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.WaitHeight(ctx, st.Height+2); err != nil {
			t.Fatalf("lab %s stopped at height %d: %v", c.Name, st.Height, err)
		}
	}
	advances(one)
	advances(two)
	if code, _, stdout := status(); code != 2 || !strings.Contains(stdout, `"code":"usage"`) || !strings.Contains(stdout, "several labs are running: one, two") {
		t.Fatalf("status without --lab while two labs run: exit %d, want the usage error 2 naming both\n%s", code, stdout)
	}

	forklab(t, "lab", "down", "one")
	advances(two)
	// With one lab left running, it is the default again.
	if code, st, stdout := status(); code != 0 || st.Lab != "two" {
		t.Fatalf("status without --lab after lab one went down: exit %d\n%s", code, stdout)
	}
	if code, _, stdout := status("--lab", "one"); code != 3 {
		t.Fatalf("status --lab one after its down: exit %d, want 3\n%s", code, stdout)
	}
}
