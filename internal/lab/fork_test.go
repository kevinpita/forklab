package lab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/memory"
	"github.com/kevinpita/forklab/internal/progress"
)

// fakeForkChain stands in for a chain binary: init writes the node files a fork
// needs (FAKE_TESTDATA points at the simd config samples), keys add prints
// a key, help output advertises the modern flags, and everything else
// succeeds. testnet-fork stands in for a chain's in-place command: it
// records its arguments and becomes the fake node of inplace_test.go.
// genesis validate records the Go memory limit it ran with.
const fakeForkChain = `#!/bin/sh
cmd=$1 name=$2 key=$3 ARGS="$*"
case " $* " in *" --help "*)
  case "$cmd" in keys) echo "--key-type";; genesis) echo " validate ";; esac
  exit 0;;
esac
while [ $# -gt 0 ]; do case "$1" in --home) home=$2;; esac; shift; done
case "$cmd" in
genesis) echo "$GOMEMLIMIT" > "$home/validate.memlimit";;
init)
  mkdir -p "$home/config"
  cp "$FAKE_TESTDATA/config.toml" "$FAKE_TESTDATA/app.toml" "$FAKE_TESTDATA/node_key.json" "$home/config/"
  echo "{\"address\":\"0A8C9CFF520E\",\"pub_key\":{\"type\":\"tendermint/PubKeyEd25519\",\"value\":\"$(eval echo "\$PUBKEY_$name")\"},\"priv_key\":{\"type\":\"tendermint/PrivKeyEd25519\",\"value\":\"PRIVATE-$name\"}}" > "$home/config/priv_validator_key.json"
  echo '{"chain_id":"unused","initial_height":1,"app_state":{}}' > "$home/config/genesis.json";;
keys)
  if [ "$name" = show ]; then echo "cosmosvaloper1$key"; exit 0; fi
  case "$key" in
  gov) addr=cosmos1gzmusu4l83ndww92l6lqrngvnjlmrnlxlc033f;;
  test0) addr=cosmos1mmnpa2hxpmygt0nclqezlyh0qf28f00yjrnexx;;
  test1) addr=cosmos1an0untkswckdmd0sru5wcxrnlr9uywk0aa3fjv;;
  *) echo "unexpected key $key" >&2; exit 1;;
  esac
  echo "{\"name\":\"$key\",\"address\":\"$addr\",\"mnemonic\":\"words for $key\"}";;
testnet-fork)
  echo "$ARGS" > "$home/inplace.args"
  test -d "$home/data/application.db" || { echo "no snapshot data in $home" >&2; exit 1; }
  FORKLAB_FAKE_NODE=1 exec "$FAKE_NODE" "$home";;
q) echo '{"params":{"voting_period":"20s","expedited_voting_period":"10s","min_deposit":[{"denom":"stake","amount":"1"}]}}';;
esac
`

func nodePubKey(name string) string {
	sum := sha256.Sum256([]byte(name))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// buildFork runs the builder pipeline in fork mode on the simd export
// fixture and returns the lab config with its partial directory.
func buildFork(t *testing.T, chainID string) (Config, string) {
	t.Helper()
	b, log := forkBuilder(t, chainID)
	c, err := b.build()
	if err == nil {
		err = b.finish(&c)
	}
	if err != nil {
		t.Fatalf("build: %v\n%s", err, log.String())
	}
	if err := os.WriteFile(filepath.Join(b.partial, "create.log"), log.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return c, b.partial
}

// forkBuilder prepares the builder buildFork runs.
func forkBuilder(t *testing.T, chainID string) (*builder, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "chaind")
	if err := os.WriteFile(bin, []byte(fakeForkChain), 0o755); err != nil {
		t.Fatal(err)
	}
	testdata, _ := filepath.Abs("testdata/simd")
	t.Setenv("FAKE_TESTDATA", testdata)
	t.Setenv("PUBKEY_node0", nodePubKey("node0"))
	t.Setenv("PUBKEY_node1", nodePubKey("node1"))
	partial := filepath.Join(dir, "fork.partial")
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	p := builtinProfile(t, "simd")
	in := CreateInput{
		Name: "fork", Profile: p, Version: "0.53.8", Validators: 2, TestAccounts: 2, ChainID: chainID,
		Fork: &ForkInput{Source: "mainnet.tar.lz4", Export: func(context.Context, string) (string, string, error) {
			return "/snapshots/mainnet.tar.lz4", "../genesis/testdata/simd_export.json", nil
		}},
	}
	exported, err := loadExport(context.Background(), bin, *in.Fork, in.Validators, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := allocatePorts(2, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	return &builder{in: in, p: p.Profile, dir: filepath.Join(dir, "fork"), partial: partial, ports: ports, exported: exported, cli: chainCLI{ctx: context.Background(), bin: bin, log: &log}}, &log
}

// The chain binary that validates a forked genesis needs several times its
// size, so the builder must not still hold the document then.
func TestForkBuildReleasesTheGenesisBeforeValidating(t *testing.T) {
	b, log := forkBuilder(t, "mainnet-1")
	if b.exported.genesis == nil {
		t.Fatal("the builder starts without the exported genesis")
	}
	if _, err := b.build(); err != nil {
		t.Fatalf("build: %v\n%s", err, log.String())
	}
	if b.exported.genesis != nil {
		t.Fatal("the builder still holds the parsed genesis after the build")
	}
	if !strings.Contains(log.String(), "genesis validate") {
		t.Fatalf("the genesis was not validated:\n%s", log.String())
	}
}

func TestForkBuildTakesOverTheLargestValidatorsForTheNodes(t *testing.T) {
	c, dir := buildFork(t, "mainnet-1")
	if c.Mode != ModeFork || c.Fork == nil || c.Fork.Height != 83 || c.Fork.Source != "mainnet.tar.lz4" || c.Fork.Archive != "/snapshots/mainnet.tar.lz4" {
		t.Fatalf("mode %s fork %+v, want fork mode from the snapshot at height 83", c.Mode, c.Fork)
	}
	if c.ChainID != "mainnet-1" {
		t.Fatalf("chain id %s, want mainnet-1", c.ChainID)
	}
	var names []string
	for _, a := range c.Accounts {
		names = append(names, a.Name)
	}
	if strings.Join(names, ",") != "gov,test0,test1" {
		t.Fatalf("accounts %v, want gov and test accounts only: fork validators have no operator key", names)
	}
	// The fixture's bonded validators hold 43M, 32M, 20M, and 10M tokens.
	want := []string{"cosmosvaloper1dqn6eejcn9nkezhyhjazk3k82jsqvcn738t8sl", "cosmosvaloper12aupv3ulqapjf4nnav4t8603xeuxtq60nmvph0"}
	for i, n := range c.Nodes {
		if n.Validator != "" || n.Operator != want[i] {
			t.Fatalf("node%d validator %q operator %q, want no key name and operator %s", i, n.Validator, n.Operator, want[i])
		}
	}

	g0 := readGenesis(t, filepath.Join(dir, "node0", "config", "genesis.json"))
	g1 := readGenesis(t, filepath.Join(dir, "node1", "config", "genesis.json"))
	if !bytes.Equal(g0, g1) {
		t.Fatal("node0 and node1 got different genesis files")
	}
	var doc struct {
		ChainID   string `json:"chain_id"`
		Consensus struct {
			Validators []struct {
				PubKey struct{ Value string } `json:"pub_key"`
			} `json:"validators"`
		} `json:"consensus"`
		AppState struct {
			Gov struct {
				Params struct {
					VotingPeriod string `json:"voting_period"`
				} `json:"params"`
			} `json:"gov"`
			Bank struct {
				Balances []struct {
					Address string
					Coins   []struct{ Denom, Amount string }
				} `json:"balances"`
			} `json:"bank"`
			Staking struct {
				Delegations []struct {
					DelegatorAddress string `json:"delegator_address"`
					ValidatorAddress string `json:"validator_address"`
				} `json:"delegations"`
			} `json:"staking"`
		} `json:"app_state"`
	}
	if err := json.Unmarshal(g0, &doc); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, v := range doc.Consensus.Validators {
		keys = append(keys, v.PubKey.Value)
	}
	for _, name := range []string{"node0", "node1"} {
		if !slices.Contains(keys, nodePubKey(name)) {
			t.Fatalf("consensus validators %v lack %s's key", keys, name)
		}
	}
	if doc.AppState.Gov.Params.VotingPeriod != "30s" {
		t.Fatalf("voting period %s, want the profile's 30s", doc.AppState.Gov.Params.VotingPeriod)
	}
	gov := c.Accounts[0].Address
	funded := false
	for _, b := range doc.AppState.Bank.Balances {
		// The fixture supply is 240000328 stake; stake also pays fees, so
		// each lab account gets one percent of it.
		if b.Address == gov && len(b.Coins) == 1 && b.Coins[0].Denom == "stake" && b.Coins[0].Amount == "2400003" {
			funded = true
		}
	}
	if !funded {
		t.Fatalf("gov account %s is not funded with 2400003 stake (1%% of the supply)", gov)
	}
	delegated := map[string]bool{}
	for _, d := range doc.AppState.Staking.Delegations {
		if d.DelegatorAddress == gov {
			delegated[d.ValidatorAddress] = true
		}
	}
	if !delegated[want[0]] || !delegated[want[1]] {
		t.Fatalf("gov delegations %v, want one to each taken-over validator", delegated)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "create.log"))
	for _, want := range []string{"init node0 --chain-id mainnet-1", "node0 takes over " + want[0], "validate --home"} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("create.log lacks %q:\n%s", want, log)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "nodes.json")); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Mode != ModeFork || loaded.Fork.Height != 83 || loaded.Nodes[1].Operator != want[1] {
		t.Fatalf("lab.yaml round trip lost fork details: %+v", loaded)
	}
}

func TestForkBuildOverridesTheChainID(t *testing.T) {
	c, dir := buildFork(t, "lab-1")
	if c.ChainID != "lab-1" {
		t.Fatalf("chain id %s, want lab-1", c.ChainID)
	}
	var doc struct {
		ChainID string `json:"chain_id"`
	}
	if err := json.Unmarshal(readGenesis(t, filepath.Join(dir, "node0", "config", "genesis.json")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ChainID != "lab-1" {
		t.Fatalf("genesis chain id %s, want lab-1 (the export said mainnet-1)", doc.ChainID)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "create.log"))
	if !strings.Contains(string(log), "init node0 --chain-id lab-1") {
		t.Fatalf("nodes were not initialised with the overriding chain id:\n%s", log)
	}
}

func readGenesis(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Validating a forked genesis takes several times its size, so the chain
// binary runs with a Go memory limit sized to the available memory.
func TestForkBuildValidatesWithAMemoryLimit(t *testing.T) {
	if _, known := memory.Available(); !known {
		t.Skip("the available memory is unknown on this system")
	}
	t.Setenv("GOMEMLIMIT", "")
	_, dir := buildFork(t, "mainnet-1")
	got := strings.TrimSpace(string(readGenesis(t, filepath.Join(dir, "node0", "validate.memlimit"))))
	if n, err := strconv.ParseUint(got, 10, 64); err != nil || n == 0 {
		t.Fatalf("genesis validate ran with GOMEMLIMIT %q, want a byte count from the available memory", got)
	}
}

// A fork needs many times the size of its export in memory, and every node
// needs it at the same time. The estimate is rough, so it warns and never
// refuses.
func TestMemoryWarningComparesTheEstimateWithTheAvailableMemory(t *testing.T) {
	const gib = 1 << 30
	for _, tt := range []struct {
		name        string
		size, avail uint64
		validators  int
		want        []string
	}{
		{name: "a small export fits", size: 100 << 20, avail: 16 * gib, validators: 2},
		{name: "one node fits where two do not", size: 400 << 20, avail: 16 * gib, validators: 1},
		{name: "the nodes add up", size: 400 << 20, avail: 16 * gib, validators: 2, want: []string{"400.0 MiB", "about 3.9 GiB of memory", "first start of its 2 node(s) about 19.5 GiB (9.8 GiB each", "16.0 GiB is available", "off by 2x", memory.Doc}},
		{name: "creating the lab alone does not fit", size: 2 * gib, avail: 16 * gib, validators: 1, want: []string{"needs about 20.0 GiB of memory", "about 50.0 GiB"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := memoryWarning(tt.size, tt.avail, tt.validators)
			if (got == "") != (len(tt.want) == 0) {
				t.Fatalf("warning %q, want one: %v", got, len(tt.want) > 0)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("warning %q lacks %q", got, w)
				}
			}
		})
	}
}

func TestWarnMemoryReachesTheProgressStreamAndTheWarningWriter(t *testing.T) {
	var events []progress.Event
	var text bytes.Buffer
	warnMemory(100<<20, 64<<30, 2, true, func(e progress.Event) { events = append(events, e) }, &text)
	if len(events) != 0 || text.Len() != 0 {
		t.Fatalf("a fork that fits warned: %v %q", events, text.String())
	}
	warnMemory(1<<30, 16<<30, 2, false, func(e progress.Event) { events = append(events, e) }, &text)
	if strings.Contains(text.String(), "--fork-method") {
		t.Fatalf("the warning names a fork method the profile does not declare: %q", text.String())
	}
	if len(events) != 1 || events[0].Phase != "snapshot.memory" || !strings.HasPrefix(events[0].Message, "Warning:") || !strings.Contains(events[0].Detail, "50.0 GiB") {
		t.Fatalf("events %+v, want one snapshot.memory warning with the estimate", events)
	}
	if line := text.String(); !strings.HasPrefix(line, "warning: the exported genesis is 1.0 GiB") || !strings.HasSuffix(line, "\n") {
		t.Fatalf("warning line %q", line)
	}
	if _, ok := progress.Decode(mustJSON(t, events[0])); !ok {
		t.Fatalf("the warning event %+v is not a valid progress event", events[0])
	}
}

// forklab does not change the fork method by itself, but the warning names
// the one without an export when the profile declares it.
func TestWarnMemoryNamesTheForkInPlaceWhenTheProfileDeclaresIt(t *testing.T) {
	var text bytes.Buffer
	warnMemory(1<<30, 16<<30, 2, true, nil, &text)
	if !strings.Contains(text.String(), "--fork-method in-place (docs/fork-mode.md#fork-in-place)") {
		t.Fatalf("warning %q does not name the fork in place", text.String())
	}
}

// mustJSON wraps e in the envelope the progress stream carries.
func mustJSON(t *testing.T, e progress.Event) []byte {
	t.Helper()
	var out bytes.Buffer
	progress.JSON(&out)(e)
	return bytes.TrimSpace(out.Bytes())
}

// A chain command that is killed while the lab is built, such as the
// genesis validation of a large fork, names memory as the probable cause.
func TestChainCommandKilledNamesMemoryAsTheProbableCause(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "chaind")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'loading genesis' >&2\nkill -KILL $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	_, err := chainCLI{ctx: context.Background(), bin: bin, log: &log}.run("validate genesis", "genesis", "validate")
	if err == nil {
		t.Fatal("a killed command succeeded")
	}
	for _, want := range []string{"validate genesis: chaind genesis", "signal: killed", "probably out of memory during validate genesis", memory.Doc} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}
