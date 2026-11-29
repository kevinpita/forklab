package lab

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/profile"
)

func builtinProfile(t *testing.T, name string) profile.Entry {
	t.Helper()
	e, err := profile.Store{Dir: t.TempDir()}.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func sampleConfig(t *testing.T) Config {
	return Config{
		Name: "demo", Mode: ModeFresh, ChainID: "xrplevm_1440000-1", Version: "11.1.1", Validators: 1,
		CreatedAt: time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC),
		Profile:   builtinProfile(t, "xrplevm").Doc,
		Nodes: []Node{{
			Index: 0, Name: "node0", Version: "11.1.1", NodeID: "7fd4befd0aa6669059db3b22696fe49ff3c8e4f5", Validator: "val0",
			Ports: []Port{{File: "config.toml", Key: "rpc.laddr", Port: 26657}, {File: "app.toml", Key: "json-rpc.address", Port: 8545}},
		}},
		Accounts: []Account{{Name: "val0", Address: "ethm1rjx08x0d4dw44a7htfu5hddtp3f4gtv7jknvvp"}},
	}
}

func TestLabYAMLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := sampleConfig(t)
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed lab.yaml:\n got %+v\nwant %+v", got, want)
	}
	if _, err := got.Profile.Profile(); err != nil {
		t.Fatalf("profile snapshot no longer validates: %v", err)
	}
	if got.Nodes[0].RPCPort() != 26657 {
		t.Fatalf("rpc port %d, want 26657", got.Nodes[0].RPCPort())
	}
	// A lab without the newer settings is written as an earlier forklab
	// wrote it, which rejects fields it does not know.
	if data, _ := os.ReadFile(filepath.Join(dir, configFile)); strings.Contains(string(data), "cosmovisor") || strings.Contains(string(data), "runtime") || strings.Contains(string(data), "port_offset") {
		t.Errorf("lab.yaml of a plain lab carries a newer setting:\n%s", data)
	}
	want.PortOffset = 1000
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got.PortOffset != 1000 {
		t.Errorf("port offset after a round trip: %d, %v; want 1000", got.PortOffset, err)
	}
}

// A lab.yaml as the forklab before cosmovisor mode wrote it: Load rejects
// unknown fields, so a renamed one would lock every existing lab out.
func TestLoadReadsALabOfAnEarlierForklab(t *testing.T) {
	const earlier = `name: demo
mode: fork
chain_id: xrplevm_1440000-1
version: 11.1.1
validators: 1
created_at: 2026-09-30T12:00:00Z
profile:
    name: xrplevm
    binary_name: exrpd
    chain_id: xrplevm_1440000-1
fork:
    source: polkachu
    archive: /cache/snap.tar.lz4
    height: 100
nodes:
    - index: 0
      name: node0
      version: 11.1.1
      node_id: 7fd4befd0aa6669059db3b22696fe49ff3c8e4f5
      operator: ethmvaloper1x
      ports:
        - file: config.toml
          key: rpc.laddr
          port: 26657
accounts:
    - name: val0
      address: ethm1rjx08x0d4dw44a7htfu5hddtp3f4gtv7jknvvp
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte(earlier), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "demo" || c.Mode != ModeFork || c.ChainID != "xrplevm_1440000-1" || c.Version != "11.1.1" || c.Validators != 1 || c.CreatedAt.IsZero() ||
		c.Profile.Name != "xrplevm" || c.Fork == nil || c.Fork.Source != "polkachu" || c.Fork.Archive != "/cache/snap.tar.lz4" || c.Fork.Height != 100 ||
		c.Nodes[0].Name != "node0" || c.Nodes[0].Version != "11.1.1" || c.Nodes[0].NodeID == "" || c.Nodes[0].Operator != "ethmvaloper1x" || c.Nodes[0].RPCPort() != 26657 ||
		c.Accounts[0].Name != "val0" || c.Accounts[0].Address == "" || c.Cosmovisor != nil || c.PortOffset != 0 {
		t.Errorf("an earlier lab.yaml loaded as %+v", c)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, sampleConfig(t)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, configFile)
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(data, []byte("surprise: 1\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "surprise") {
		t.Fatalf("err = %v, want an unknown field error", err)
	}
}

func TestListSkipsPartialLabs(t *testing.T) {
	l := Labs{Dir: t.TempDir()}
	for _, name := range []string{"b", "a"} {
		if err := os.Mkdir(filepath.Join(l.Dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		c := sampleConfig(t)
		c.Name = name
		if err := Save(filepath.Join(l.Dir, name), c); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(l.Dir, "c"+partialSuffix), 0o755); err != nil {
		t.Fatal(err)
	}
	rows, err := l.List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatalf("listed %v, want [a b]", names)
	}
}

// failBinary fails the test if Create gets as far as resolving the binary.
func failBinary(t *testing.T) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		t.Error("binary resolved before the cheap checks failed")
		return "", errors.New("unreachable")
	}
}

func TestCreateRefusesAnExistingLab(t *testing.T) {
	l := Labs{Dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(l.Dir, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.Create(context.Background(), CreateInput{Name: "demo", Profile: builtinProfile(t, "simd"), Validators: 1, Binary: failBinary(t)})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want already exists", err)
	}
}

func TestCreateFailsOnABusyPortBeforeResolvingTheBinary(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	busy := ln.Addr().(*net.TCPAddr).Port
	p := builtinProfile(t, "simd")
	p.Profile.ExtraPorts = map[string]map[string]int{"app.toml": {"custom.address": busy}}
	l := Labs{Dir: t.TempDir()}
	// Without a port offset the lab would move to the next free block.
	_, _, err = l.Create(context.Background(), CreateInput{Name: "demo", Profile: p, Validators: 1, Binary: failBinary(t), PortOffset: new(int)})
	if err == nil || !strings.Contains(err.Error(), "custom.address") {
		t.Fatalf("err = %v, want the busy port named", err)
	}
	if _, err := os.Stat(filepath.Join(l.Dir, "demo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lab directory exists after a failed create: %v", err)
	}
}

// createTogether runs fork creates of labs ports and two in one home.
// two starts once ports reaches its binary. ports waits there until two
// reaches its binary, so both pass the port checks before either publishes. A
// create that fails earlier releases the other all the same.
func createTogether(t *testing.T, l Labs, offset *int) (map[string]Config, map[string]error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "chaind")
	if err := os.WriteFile(bin, []byte(fakeForkChain), 0o755); err != nil {
		t.Fatal(err)
	}
	testdata, _ := filepath.Abs("testdata/simd")
	t.Setenv("FAKE_TESTDATA", testdata)
	t.Setenv("PUBKEY_node0", nodePubKey("node0"))
	p := builtinProfile(t, "simd")
	var mu sync.Mutex
	configs, errs := map[string]Config{}, map[string]error{}
	done := make(chan struct{}, 2)
	// create starts a create that waits at its binary for hold, and
	// returns a channel closed once it is there or has failed before.
	create := func(name string, hold <-chan struct{}) <-chan struct{} {
		reached := make(chan struct{})
		mark := sync.OnceFunc(func() { close(reached) })
		in := CreateInput{
			Name: name, Profile: p, Version: "0.53.8", Validators: 1, ChainID: "lab-1", PortOffset: offset,
			Binary: func(context.Context) (string, error) {
				mark()
				<-hold
				return bin, nil
			},
			Fork: &ForkInput{Source: "mainnet.tar.lz4", Export: func(context.Context, string) (string, string, error) {
				return "/snapshots/mainnet.tar.lz4", "../genesis/testdata/simd_export.json", nil
			}},
		}
		go func() {
			defer func() { done <- struct{}{} }()
			defer mark()
			c, _, err := l.Create(context.Background(), in)
			mu.Lock()
			defer mu.Unlock()
			configs[name], errs[name] = c, err
		}()
		return reached
	}
	release, open := make(chan struct{}), make(chan struct{})
	close(open)
	<-create("ports", release)
	<-create("two", open)
	close(release)
	deadline := time.After(5 * time.Second)
	for range 2 {
		select {
		case <-done:
		case <-deadline:
			t.Fatal("concurrent creates of ports and two did not finish")
		}
	}
	return configs, errs
}

// recordedPorts maps every port the labs on disk record to the labs that
// record it.
func recordedPorts(t *testing.T, l Labs) map[int][]string {
	t.Helper()
	rows, err := l.List()
	if err != nil {
		t.Fatal(err)
	}
	owners := map[int][]string{}
	for _, r := range rows {
		if r.Config == nil {
			t.Fatalf("lab %s: %s", r.Name, r.Error)
		}
		for _, n := range r.Config.Nodes {
			for _, p := range n.Ports {
				owners[p.Port] = append(owners[p.Port], r.Name)
			}
		}
	}
	return owners
}

func TestConcurrentCreatesTakeDistinctPortBlocks(t *testing.T) {
	l := Labs{Dir: t.TempDir()}
	configs, errs := createTogether(t, l, nil)
	for name, err := range errs {
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	if configs["ports"].PortOffset == configs["two"].PortOffset {
		t.Errorf("both labs have port offset %d", configs["ports"].PortOffset)
	}
	owners := recordedPorts(t, l)
	if len(owners) == 0 {
		t.Fatal("the labs record no ports")
	}
	for port, labs := range owners {
		if len(labs) > 1 {
			t.Errorf("port %d is recorded by labs %v", port, labs)
		}
	}
}

func TestConcurrentCreatesRefuseOneExplicitOffsetTwice(t *testing.T) {
	offset := 30000
	ports, err := allocatePorts(1, nil, offset)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFree(ports); err != nil {
		t.Skipf("this machine has a port of the test in use: %v", err)
	}
	l := Labs{Dir: t.TempDir()}
	_, errs := createTogether(t, l, &offset)
	winner, loser := "ports", "two"
	if errs["ports"] != nil {
		winner, loser = loser, winner
	}
	if errs[winner] != nil {
		t.Fatalf("both creates failed: %v; %v", errs["one"], errs["two"])
	}
	if err := errs[loser]; err == nil || !strings.Contains(err.Error(), "belongs to lab "+winner) {
		t.Fatalf("create %s: err = %v, want its ports named as lab %s's", loser, err, winner)
	}
	if _, err := os.Stat(filepath.Join(l.Dir, loser)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lab %s exists after its create failed: %v", loser, err)
	}
	rows, err := l.List()
	if err != nil || len(rows) != 1 || rows[0].Name != winner || rows[0].Config == nil || rows[0].Config.PortOffset != offset {
		t.Fatalf("labs on disk %+v, %v; want only %s at offset %d", rows, err, winner, offset)
	}
}
