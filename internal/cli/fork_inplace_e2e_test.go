//go:build e2e

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/chain"
	"github.com/kevinpita/forklab/internal/genesis"
	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/supervisor"
)

// TestE2ELabForkInPlace forks a local exrpd chain in place, with no genesis
// export: two validators, both signing, the second added by a proposal to
// x/poa. The gov key alone passes a proposal, lab reset is refused, and an
// upgrade from 11.1.1 to 11.2.0 completes with the automatic swap.
//
// The source chain stakes what a proof-of-authority chain does, 1e6 per
// validator: the in-place command gives its validator a fixed stake, which
// must outweigh what the snapshot's bonded pool holds for a vote to count.
func TestE2ELabForkInPlace(t *testing.T) {
	oldBin, newBin := os.Getenv("FORKLAB_EXRPD_OLD"), os.Getenv("FORKLAB_EXRPD_NEW")
	if oldBin == "" || newBin == "" {
		t.Skip("FORKLAB_EXRPD_OLD or FORKLAB_EXRPD_NEW not set")
	}
	config := t.TempDir()
	t.Setenv("FORKLAB_CONFIG_DIR", config)
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_TEST_CHILD", "1")
	e, err := profile.Store{Dir: t.TempDir()}.Get("xrplevm")
	if err != nil {
		t.Fatal(err)
	}
	e.Doc.Binaries = map[string]profile.BinaryDocument{exrpdOld: {Path: oldBin}, exrpdNew: {Path: newBin}}
	if _, err := (profile.Store{Dir: filepath.Join(config, "profiles")}).Save(e.Doc); err != nil {
		t.Fatal(err)
	}

	source, holder := sourceChain(t, oldBin, e.Profile)
	archive := filepath.Join(t.TempDir(), "source.tar.lz4")
	packData(t, source, archive)

	// The snapshot keeps its chain ID: another one is refused.
	if code, _, stderr := run("lab", "create", "wrong", "--profile", "xrplevm", "--version", exrpdOld, "--validators", "1", "--fork", archive, "--fork-method", "in-place"); code != 1 || !strings.Contains(stderr, "--chain-id "+labChainID) {
		t.Fatalf("a fork in place under the profile's chain ID: exit %d, want it refused with the snapshot's: %s", code, stderr)
	}

	const name = "inplace"
	forklab(t, "lab", "create", name, "--profile", "xrplevm", "--version", exrpdOld, "--validators", "2", "--fork", archive, "--fork-method", "in-place", "--chain-id", labChainID)
	l, err := labs()
	if err != nil {
		t.Fatal(err)
	}
	c, dir, err := l.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	if !c.InPlace() || c.Mode != lab.ModeFork || c.Fork.Height < 5 || c.Nodes[0].Validator != "gov" || c.Nodes[1].Validator != "val1" || c.Nodes[0].Operator == "" || c.Nodes[1].Operator == "" {
		t.Fatalf("lab.yaml fork %+v nodes %+v, want a fork in place with the gov key and val1 as operators", c.Fork, c.Nodes)
	}
	if c.Profile.Gov.VotingPeriod != "20s" {
		t.Errorf("lab gov voting period %s, want the 20s the in-place command sets", c.Profile.Gov.VotingPeriod)
	}
	createLog, _ := os.ReadFile(filepath.Join(dir, "create.log"))
	key, _ := os.ReadFile(filepath.Join(dir, "node0", "config", "priv_validator_key.json"))
	var priv struct {
		PrivKey struct{ Value string } `json:"priv_key"`
	}
	if err := json.Unmarshal(key, &priv); err != nil || priv.PrivKey.Value == "" || bytes.Contains(createLog, []byte(priv.PrivKey.Value)) {
		t.Fatalf("create.log holds node0's validator private key, or the key is unreadable (%v)", err)
	}
	t.Logf("lab forks %s in place at height %d; create.log:\n%s", c.ChainID, c.Fork.Height, tail(createLog, 1200))
	t.Cleanup(func() {
		var out bytes.Buffer
		_ = Run([]string{"lab", "down", name}, &out, &out)
		if t.Failed() {
			sup, _ := os.ReadFile(supervisor.Paths{Dir: dir}.Log())
			t.Logf("supervisor.log tail:\n%s", tail(sup, 3000))
			for _, n := range c.Nodes {
				log, _ := os.ReadFile(nodeLog(dir, n))
				t.Logf("%s log tail:\n%s", n.Name, tail(log, 3000))
			}
		}
	})
	forklab(t, "lab", "up", name)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	var clients []*chain.Client
	for _, n := range c.Nodes {
		client, err := chain.New(fmt.Sprintf("http://127.0.0.1:%d", n.RPCPort()), 0)
		if err != nil {
			t.Fatal(err)
		}
		h, err := client.WaitHeight(ctx, c.Fork.Height+5)
		if err != nil {
			t.Fatalf("%s: %v", n.Name, err)
		}
		t.Logf("%s reached height %d (forked at %d)", n.Name, h, c.Fork.Height)
		clients = append(clients, client)
	}
	// The source's validators are gone: the set is the lab's two, and both
	// sign. node0 holds nearly all the power.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		cs, err := clients[0].ConsensusState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs.Validators) == 2 && strings.Count(cs.LastCommit.Bits, "x") == 2 {
			t.Logf("last commit before height %d: %s of %d validators (%d/%d power)", cs.Height, cs.LastCommit.Bits, len(cs.Validators), cs.LastCommit.Power, cs.LastCommit.TotalPower)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last commit bits %q of %d validators, want the 2 lab validators signing", cs.LastCommit.Bits, len(cs.Validators))
		}
	}
	set, err := clients[1].Validators(ctx, 0)
	if err != nil || len(set) != 2 {
		t.Fatalf("validator set %+v (%v), want 2", set, err)
	}

	// The state is the source chain's: its account keeps its balance.
	node := fmt.Sprintf("tcp://127.0.0.1:%d", c.Nodes[0].RPCPort())
	balances := chainJSON(t, oldBin, "q", "bank", "balances", holder, "--node", node, "--output", "json")
	if !strings.Contains(fmt.Sprint(balances["balances"]), "axrp") {
		t.Fatalf("the source chain's account %s has balances %v on the fork, want its axrp", holder, balances["balances"])
	}

	// The gov key operates node0's validator, so its vote alone passes.
	submitted := forklabJSON(t, "gov", "submit", "--template", "text", "--auto-vote", "--lab", name)
	id := fmt.Sprint(submitted["proposal_id"])
	if votes, _ := submitted["votes"].([]any); len(votes) != 1 || votes[0].(map[string]any)["voter"] != "gov" {
		t.Fatalf("auto-vote cast %v, want exactly the gov key's vote", submitted["votes"])
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
		status := forklabJSON(t, "gov", "show", id, "--lab", name)["status"]
		if status == "PASSED" {
			t.Logf("proposal %s PASSED on the gov key's vote alone", id)
			break
		}
		if status != "VOTING_PERIOD" || time.Now().After(deadline) {
			t.Fatalf("proposal %s ended as %v", id, status)
		}
	}

	// There is no genesis to replay.
	if code, _, stderr := run("lab", "reset", name, "--force"); code != 1 || !strings.Contains(stderr, "forked in place") {
		t.Fatalf("lab reset: exit %d, want it refused: %s", code, stderr)
	}
	if nodes := forklabData[[]supervisor.NodeStatus](t, "node", "list", "--lab", name); len(nodes) != 2 || nodes[0].State != supervisor.StateRunning || nodes[1].State != supervisor.StateRunning {
		t.Fatalf("after the refused reset nodes = %+v, want both still running", nodes)
	}

	// The reason to fork: rehearse the upgrade on the forked state.
	v := forklabData[scheduleView](t, "upgrade", "schedule", exrpdNew, "--in", planIn, "--lab", name)
	t.Logf("schedule: proposal %d, plan %+v, upgraded %t at height %d", v.ProposalID, v.Plan, v.Upgraded, v.Height)
	if !v.Upgraded || v.Height < v.Plan.Height+3 || v.Plan.Name != "v"+exrpdNew || !v.Plan.AutoSwap || v.Plan.Binary != newBin || len(v.Votes) != 1 {
		t.Fatalf("schedule = %+v", v)
	}
	checkUpgraded(t, name, dir, c, v.Plan.Height, newBin)
}

// sourceChain builds a one-validator exrpd chain with the stake of a
// proof-of-authority validator, runs it for a few blocks, and returns its
// stopped node home and the address of its funded account.
func sourceChain(t *testing.T, bin string, p profile.Profile) (home, holder string) {
	t.Helper()
	home = filepath.Join(t.TempDir(), "source")
	run := func(args ...string) []byte {
		t.Helper()
		out, err := exec.Command(bin, append(args, "--home", home)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", filepath.Base(bin), strings.Join(args, " "), err, out)
		}
		return out
	}
	keyring := []string{"--keyring-backend", "test", "--keyring-dir", home}
	run("init", "source", "--chain-id", labChainID)
	var key struct{ Address string }
	if err := json.Unmarshal(run(append([]string{"keys", "add", "op0", "--key-type", p.KeyAlgo, "--output", "json"}, keyring...)...), &key); err != nil || key.Address == "" {
		t.Fatalf("keys add op0: %v", err)
	}
	run("genesis", "add-genesis-account", key.Address, "10000000"+p.BondDenom+",1000000000000000000000000000"+p.FeeDenom)
	run(append([]string{"genesis", "gentx", "op0", "1000000" + p.BondDenom, "--chain-id", labChainID, "--gas-prices", "0" + p.FeeDenom}, keyring...)...)
	run("genesis", "collect-gentxs")
	path := filepath.Join(home, "config", "genesis.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	g, err := genesis.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := genesis.ApplyPatches(g, append([]string{`.app_state.staking.params.bond_denom = "` + p.BondDenom + `"`}, p.FreshPatches...)); err != nil {
		t.Fatal(err)
	}
	if data, err = g.Bytes(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, "config", "config.toml")
	toml, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, bytes.Replace(toml, []byte(`timeout_commit = "5s"`), []byte(`timeout_commit = "1s"`), 1), 0o644); err != nil {
		t.Fatal(err)
	}

	logPath := filepath.Join(home, "node.log")
	logf, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logf.Close() }()
	cmd := exec.Command(bin, "start", "--home", home)
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	client, err := chain.New("http://127.0.0.1:26657", 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	h, err := client.WaitHeight(ctx, 6)
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-exited
	}
	if err != nil {
		log, _ := os.ReadFile(logPath)
		t.Fatalf("source chain: %v\n%s", err, tail(log, 3000))
	}
	t.Logf("source chain %s stopped at height %d with account %s", labChainID, h, key.Address)
	return home, key.Address
}
