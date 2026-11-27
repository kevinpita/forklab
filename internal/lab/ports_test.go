package lab

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func portOf(t *testing.T, ports []Port, file, key string) int {
	t.Helper()
	for _, p := range ports {
		if p.File == file && p.Key == key {
			return p.Port
		}
	}
	t.Fatalf("no port %s %s in %v", file, key, ports)
	return 0
}

func TestAllocatePortsOffsetsEachNode(t *testing.T) {
	extra := map[string]map[string]int{"app.toml": {"json-rpc.address": 8545}}
	nodes, err := allocatePorts(3, extra, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		node      int
		file, key string
		port      int
	}{
		{0, "config.toml", "p2p.laddr", 26656},
		{0, "config.toml", "rpc.laddr", 26657},
		{0, "config.toml", "rpc.pprof_laddr", 6060},
		{0, "app.toml", "api.address", 1317},
		{0, "app.toml", "grpc.address", 9090},
		{0, "app.toml", "json-rpc.address", 8545},
		{1, "config.toml", "rpc.laddr", 26757},
		{2, "config.toml", "p2p.laddr", 26856},
		{2, "app.toml", "json-rpc.address", 8745},
	}
	for _, w := range want {
		if got := portOf(t, nodes[w.node], w.file, w.key); got != w.port {
			t.Errorf("node%d %s %s = %d, want %d", w.node, w.file, w.key, got, w.port)
		}
	}
}

func TestAllocatePortsRejectsCollisions(t *testing.T) {
	// node1's p2p port is 26756.
	extra := map[string]map[string]int{"app.toml": {"evm.metrics": 26756}}
	_, err := allocatePorts(2, extra, 0)
	if err == nil || !strings.Contains(err.Error(), "26756") || !strings.Contains(err.Error(), "p2p.laddr") {
		t.Fatalf("err = %v, want a collision naming 26756 and p2p.laddr", err)
	}
}

func TestAllocatePortsRejectsPortsPast65535(t *testing.T) {
	if _, err := allocatePorts(400, nil, 0); err == nil || !strings.Contains(err.Error(), "65535") {
		t.Fatalf("err = %v, want a port range error", err)
	}
	// node0's p2p port would be 26656 + 39000.
	if _, err := allocatePorts(1, nil, 39000); err == nil || !strings.Contains(err.Error(), "65656 is past 65535") || !strings.Contains(err.Error(), "port offset") {
		t.Fatalf("err = %v, want a port range error naming the offset", err)
	}
}

// saveLab puts a lab on disk that records ports for one node.
func saveLab(t *testing.T, l Labs, name string, ports ...int) {
	t.Helper()
	dir := filepath.Join(l.Dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	n := Node{Name: "node0"}
	for _, p := range ports {
		n.Ports = append(n.Ports, Port{File: "config.toml", Key: "rpc.laddr", Port: p})
	}
	if err := Save(dir, Config{Name: name, Validators: 1, Nodes: []Node{n}}); err != nil {
		t.Fatal(err)
	}
}

// The ports here sit far from the defaults, so that a chain running on this
// machine does not change which block is free.
func TestPickPortsGivesEachLabItsOwnBlock(t *testing.T) {
	extra := map[string]map[string]int{"app.toml": {"custom.address": 41000}}
	l := Labs{Dir: t.TempDir()}
	for _, offset := range []int{0, 1000, 2000, 3000, 3500} {
		ports, err := allocatePorts(2, extra, offset)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkFree(ports); err != nil {
			t.Skipf("this machine has a port of the test in use: %v", err)
		}
	}
	free := func(want int, offset *int) [][]Port {
		t.Helper()
		ports, got, err := l.pickPorts(2, extra, offset)
		if err != nil || got != want || portOf(t, ports[1], "app.toml", "custom.address") != 41100+want {
			t.Fatalf("offset %d, %v, ports %v; want offset %d", got, err, ports, want)
		}
		return ports
	}
	// The first lab on a host has the default ports.
	first := free(0, nil)
	if got := portOf(t, first[0], "config.toml", "rpc.laddr"); got != 26657 {
		t.Fatalf("first lab: rpc port %d, want the default 26657", got)
	}
	// A lab from before port offsets records no offset, only its ports.
	saveLab(t, l, "legacy", 41000)
	free(1000, nil)
	saveLab(t, l, "second", 42100)
	free(2000, nil)

	// A port something listens on takes its block out too.
	ln, err := net.Listen("tcp", ":43000")
	if err != nil {
		t.Skipf("port 43000 is not free here: %v", err)
	}
	defer func() { _ = ln.Close() }()
	free(3000, nil)

	// A given offset is used as it is, and refused when it is not free.
	explicit := 3500
	free(explicit, &explicit)
	for offset, want := range map[int]string{1000: "port 42100 (node1 app.toml custom.address) belongs to lab second", 2000: "port 43000 (node0 app.toml custom.address) is in use"} {
		if _, _, err := l.pickPorts(2, extra, &offset); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("offset %d: err = %v, want %q", offset, err, want)
		}
	}
}

func TestPickPortsFailsWhenNoBlockIsFree(t *testing.T) {
	l := Labs{Dir: t.TempDir()}
	extra := map[string]map[string]int{"app.toml": {"custom.address": 63000}}
	saveLab(t, l, "a", 63000, 64000, 65000)
	_, _, err := l.pickPorts(1, extra, nil)
	if err == nil || !strings.Contains(err.Error(), "no port block is free up to offset 2000") || !strings.Contains(err.Error(), "port 63000 (node0 app.toml custom.address) belongs to lab a") {
		t.Fatalf("err = %v, want the range named and why the first block is taken", err)
	}
	// An error that no offset fixes is returned as it is.
	_, _, err = l.pickPorts(2, map[string]map[string]int{"app.toml": {"evm.metrics": 26756}}, nil)
	if err == nil || !strings.Contains(err.Error(), "port 26756 is also") {
		t.Fatalf("err = %v, want the colliding keys named", err)
	}
}

func TestCheckFreeNamesTheBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	busy := ln.Addr().(*net.TCPAddr).Port
	err = checkFree([][]Port{{{File: "config.toml", Key: "rpc.laddr", Port: busy}}})
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(busy)) || !strings.Contains(err.Error(), "rpc.laddr") {
		t.Fatalf("err = %v, want one naming port %d and rpc.laddr", err, busy)
	}
}
