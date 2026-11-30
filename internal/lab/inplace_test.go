package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/supervisor"
)

var fakeInPlaceNodeBin string

func TestMain(m *testing.M) {
	inPlacePollInterval = 20 * time.Millisecond
	binDir, err := os.MkdirTemp("", "forklab-lab-fakenode-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeInPlaceNodeBin = filepath.Join(binDir, "fakenode")
	build := exec.Command("go", "build", "-race=false", "-o", fakeInPlaceNodeBin, "./testdata/fakenode")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		_ = os.RemoveAll(binDir)
		fmt.Fprintf(os.Stderr, "build fakenode: %v\n%s\n", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(binDir)
	os.Exit(code)
}

// inPlaceBuilder prepares a one-validator build that forks in place with
// the fake chain, whose node listens on a free port. extract stands in for
// the snapshot: it puts the chain data into the node home.
func inPlaceBuilder(t *testing.T, network string, extract func(home string) error) (*builder, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "chaind")
	if err := os.WriteFile(bin, []byte(fakeForkChain), 0o755); err != nil {
		t.Fatal(err)
	}
	testdata, _ := filepath.Abs("testdata/simd")
	t.Setenv("FAKE_TESTDATA", testdata)
	t.Setenv("FAKE_NODE", fakeInPlaceNodeBin)
	t.Setenv("FAKE_NETWORK", network)
	t.Setenv("PUBKEY_node0", nodePubKey("node0"))
	partial := filepath.Join(dir, "fork.partial")
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	p := builtinProfile(t, "simd")
	p.Profile.InPlace = &profile.InPlace{Start: []profile.Template{
		"testnet-fork", "--operator", "{operator}", "--pubkey", "{validator_pubkey}", "--privkey", "{validator_privkey}", "--fund", "{accounts}", "--chain", "{chain_id}",
	}}
	in := CreateInput{
		Name: "fork", Profile: p, Version: "0.53.8", Validators: 1, TestAccounts: 2, ChainID: "mainnet-1",
		Fork: &ForkInput{Source: "mainnet.tar.lz4", InPlace: func(_ context.Context, home string) (string, error) {
			return "/snapshots/mainnet.tar.lz4", extract(home)
		}},
	}
	ports, err := allocatePorts(1, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Other chains on this machine may hold the default RPC port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	for i, port := range ports[0] {
		if port.Key == "rpc.laddr" {
			ports[0][i].Port = free
		}
	}
	var log bytes.Buffer
	return &builder{in: in, p: p.Profile, dir: filepath.Join(dir, "fork"), partial: partial, ports: ports, cli: chainCLI{ctx: context.Background(), bin: bin, log: &log}}, &log
}

func snapshotData(home string) error {
	return os.MkdirAll(filepath.Join(home, "data", "application.db"), 0o755)
}

// A fork in place has no export and no genesis rewrite: the profile's
// command gets node0's consensus key, the gov key as the operator, and the
// accounts to fund, and runs until its changes are committed.
func TestForkInPlaceBuildsALabFromTheProfilesCommand(t *testing.T) {
	b, log := inPlaceBuilder(t, "mainnet-1", snapshotData)
	c, err := b.build()
	if err == nil {
		err = b.finish(&c)
	}
	if err != nil {
		t.Fatalf("build: %v\n%s", err, log.String())
	}
	if c.Mode != ModeFork || !c.InPlace() || c.Fork.Source != "mainnet.tar.lz4" || c.Fork.Archive != "/snapshots/mainnet.tar.lz4" || c.Fork.Height < 102 {
		t.Fatalf("mode %s fork %+v, want a fork in place past the fake node's first height", c.Mode, c.Fork)
	}
	if n := c.Nodes[0]; n.Validator != "gov" || n.Operator != "cosmosvaloper1gov" {
		t.Fatalf("node0 validator %q operator %q, want the gov key operating it", n.Validator, n.Operator)
	}
	home := filepath.Join(b.partial, "node0")
	args := strings.TrimSpace(string(readGenesis(t, filepath.Join(home, "inplace.args"))))
	want := "testnet-fork --operator cosmosvaloper1gov --pubkey " + nodePubKey("node0") + " --privkey PRIVATE-node0" +
		" --fund cosmos1gzmusu4l83ndww92l6lqrngvnjlmrnlxlc033f,cosmos1mmnpa2hxpmygt0nclqezlyh0qf28f00yjrnexx,cosmos1an0untkswckdmd0sru5wcxrnlr9uywk0aa3fjv" +
		" --chain mainnet-1 --home " + home
	if args != want {
		t.Fatalf("in-place command ran with\n%s\nwant\n%s", args, want)
	}
	if strings.Contains(log.String(), "PRIVATE-node0") || !strings.Contains(log.String(), "--privkey <validator private key>") {
		t.Fatalf("the create log must name the command without the validator's private key:\n%s", log.String())
	}
	if _, err := os.Stat(filepath.Join(home, "stopped")); err != nil {
		t.Fatalf("the node of the in-place command was not stopped with SIGTERM: %v", err)
	}
	// The command sets the gov periods, so the lab records the chain's.
	if g := c.Profile.Gov; g.VotingPeriod != "20s" || g.ExpeditedVotingPeriod != "10s" {
		t.Fatalf("lab gov periods %+v, want the chain's 20s and 10s", g)
	}
	var state struct{ Height string }
	if err := json.Unmarshal(readGenesis(t, filepath.Join(home, "data", "priv_validator_state.json")), &state); err != nil || state.Height != "0" {
		t.Fatalf("priv_validator_state height %q (%v), want 0 for a key that has signed nothing", state.Height, err)
	}
	// init's genesis stays, in the encoding both genesis parsers read.
	var doc struct {
		ChainID       string `json:"chain_id"`
		InitialHeight string `json:"initial_height"`
	}
	if err := json.Unmarshal(readGenesis(t, filepath.Join(home, "config", "genesis.json")), &doc); err != nil || doc.InitialHeight != "1" {
		t.Fatalf("genesis.json initial_height %q (%v), want the string form the CometBFT parser reads", doc.InitialHeight, err)
	}
	specs, err := supervisor.LoadNodes(b.partial)
	if err != nil || len(specs) != 1 || strings.Join(specs[0].Args, " ") != "start --home "+filepath.Join(b.dir, "node0") {
		t.Fatalf("node specs %+v (%v), want node0 started with the plain start command", specs, err)
	}
	saved, err := Load(b.partial)
	if err != nil || !saved.InPlace() {
		t.Fatalf("saved lab %+v (%v), want the method recorded", saved.Fork, err)
	}
}

// A fork in place keeps the snapshot's chain ID, so a lab created under
// another one is refused with the ID to use.
func TestForkInPlaceRefusesAnotherChainID(t *testing.T) {
	b, _ := inPlaceBuilder(t, "othernet-7", snapshotData)
	c, err := b.build()
	if err == nil {
		err = b.finish(&c)
	}
	if err == nil || !strings.Contains(err.Error(), "othernet-7") || !strings.Contains(err.Error(), "--chain-id othernet-7") {
		t.Fatalf("err = %v, want the snapshot's chain ID and the flag that takes it", err)
	}
	if _, statErr := os.Stat(filepath.Join(b.partial, "node0", "stopped")); statErr != nil {
		t.Fatalf("the node was left running after the failure: %v", statErr)
	}
}

func TestForkInPlaceReportsACommandThatExits(t *testing.T) {
	b, _ := inPlaceBuilder(t, "mainnet-1", func(string) error { return nil })
	c, err := b.build()
	if err == nil {
		err = b.finish(&c)
	}
	if err == nil || !strings.Contains(err.Error(), "exited before it committed a block") || !strings.Contains(err.Error(), "no snapshot data") || !strings.Contains(err.Error(), "node.log") {
		t.Fatalf("err = %v, want the early exit, the command's last line, and its log", err)
	}
}

func TestCheckInPlace(t *testing.T) {
	plain := profile.Profile{Name: "plain"}
	one := profile.Profile{Name: "one", InPlace: &profile.InPlace{Start: []profile.Template{"fork"}}}
	many := profile.Profile{Name: "many", InPlace: &profile.InPlace{Start: []profile.Template{"fork"}, AddValidator: `{"@type":"/x.Msg"}`}}
	for _, tt := range []struct {
		name       string
		p          profile.Profile
		validators int
		runtime    string
		want       string
	}{
		{name: "a profile without the declaration", p: plain, validators: 1, want: "profile plain does not declare in_place"},
		{name: "one validator", p: one, validators: 1},
		{name: "more validators need a way to add them", p: one, validators: 2, want: "profile one declares no in_place.add_validator"},
		{name: "more validators with a way to add them", p: many, validators: 3},
		{name: "the docker runtime", p: many, validators: 1, runtime: RuntimeDocker, want: "docker runtime is not supported"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckInPlace(tt.p, tt.validators, tt.runtime)
			if tt.want == "" && err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// Create refuses the method before it resolves a binary or a snapshot.
func TestCreateRefusesAForkInPlaceTheProfileDoesNotDeclare(t *testing.T) {
	l := Labs{Dir: t.TempDir()}
	_, _, err := l.Create(context.Background(), CreateInput{
		Name: "demo", Profile: builtinProfile(t, "simd"), Validators: 1, Binary: failBinary(t),
		Fork: &ForkInput{Source: "s.tar.lz4", InPlace: func(context.Context, string) (string, error) { return "", errors.New("extracted") }},
	})
	if err == nil || !strings.Contains(err.Error(), "does not declare in_place") {
		t.Fatalf("err = %v, want the missing declaration named", err)
	}
}

// Every validator of a fork in place needs its own operator key, since the
// chain adds it as a new validator. The gov key operates the first.
func TestForkInPlaceAddsAnOperatorKeyPerExtraValidator(t *testing.T) {
	for i, want := range []string{"gov", "val1", "val2"} {
		if got := operatorKey(i); got != want {
			t.Errorf("operator key of node%d = %s, want %s", i, got, want)
		}
	}
}

// The other validators start from a copy of node0's databases, without
// what belongs to node0 as a validator.
func TestCopyNodeDataLeavesOutWhatBelongsToOneValidator(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "node0"), filepath.Join(t.TempDir(), "node1")
	files := map[string]string{
		"data/application.db/000001.log":  "state",
		"data/blockstore.db/CURRENT":      "blocks",
		"data/cs.wal/wal":                 "node0 votes",
		"data/priv_validator_state.json":  `{"height":"42","round":0,"step":3}`,
		"config/priv_validator_key.json":  "node0 key",
		"data/snapshots/metadata.db/LOCK": "",
	}
	for name, content := range files {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(dst, "data", "stale.db")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyNodeData(src, dst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"data/application.db/000001.log", "data/blockstore.db/CURRENT", "data/snapshots/metadata.db/LOCK"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != files[name] {
			t.Errorf("%s = %q (%v), want a copy", name, got, err)
		}
	}
	for _, name := range []string{"data/cs.wal", "data/stale.db", "config/priv_validator_key.json"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists in the copy (%v)", name, err)
		}
	}
	var state struct{ Height string }
	if err := json.Unmarshal(readGenesis(t, filepath.Join(dst, "data", "priv_validator_state.json")), &state); err != nil || state.Height != "0" {
		t.Fatalf("copied priv_validator_state height %q (%v), want 0", state.Height, err)
	}
}

// A lab forked in place has no genesis to replay, so reset refuses it
// before it touches anything.
func TestResetRefusesALabForkedInPlace(t *testing.T) {
	dir := t.TempDir()
	c := Config{Name: "lab", Mode: ModeFork, Validators: 1, Nodes: []Node{{Name: "node0"}}, Fork: &Fork{Source: "s", Method: ForkInPlace}}
	if err := Save(dir, c); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node0", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Reset(context.Background(), dir, "/nonexistent/chaind")
	if !errors.Is(err, ErrNoReplay) {
		t.Fatalf("err = %v, want ErrNoReplay", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node0", "data")); err != nil {
		t.Fatalf("reset touched the node data: %v", err)
	}
}
