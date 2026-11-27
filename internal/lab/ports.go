package lab

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
)

// portStride separates the ports of consecutive nodes: node i listens on
// base + offset + i*portStride. portBlock separates the offsets that an
// automatic choice tries, so a block has room for ten nodes.
const (
	portStride = 100
	portBlock  = 1000
)

// basePort is a listen address every node gets. An optional one is set only
// when the chain's config file has the key.
type basePort struct {
	file, key string
	base      int
	optional  bool
}

var corePorts = []basePort{
	{file: "config.toml", key: "p2p.laddr", base: 26656},
	{file: "config.toml", key: "rpc.laddr", base: 26657},
	{file: "config.toml", key: "rpc.pprof_laddr", base: 6060},
	{file: "app.toml", key: "api.address", base: 1317},
	{file: "app.toml", key: "grpc.address", base: 9090},
	// SDK v0.50 serves gRPC-web on the API port and dropped this key.
	{file: "app.toml", key: "grpc-web.address", base: 9091, optional: true},
}

// allocatePorts returns each node's ports: the core ports plus the profile's
// extra ports (config file -> key -> base port), moved up by the lab's
// offset and offset per node. Two keys landing on one port, or a port past
// 65535, is an error.
func allocatePorts(n int, extra map[string]map[string]int, offset int) ([][]Port, error) {
	bases := slices.Clone(corePorts)
	for _, file := range slices.Sorted(maps.Keys(extra)) {
		for _, key := range slices.Sorted(maps.Keys(extra[file])) {
			bases = append(bases, basePort{file: file, key: key, base: extra[file][key]})
		}
	}
	owner := map[int]string{}
	nodes := make([][]Port, n)
	for i := range n {
		for _, b := range bases {
			port := b.base + offset + i*portStride
			name := fmt.Sprintf("node%d %s %s", i, b.file, b.key)
			if port > 65535 {
				fix := "use fewer validators"
				if offset > 0 {
					fix += " or a lower port offset"
				}
				return nil, fmt.Errorf("%s: port %d is past 65535; %s", name, port, fix)
			}
			if prev, ok := owner[port]; ok {
				return nil, fmt.Errorf("%s: port %d is also %s", name, port, prev)
			}
			owner[port] = name
			nodes[i] = append(nodes[i], Port{File: b.file, Key: b.key, Port: port, optional: b.optional})
		}
	}
	return nodes, nil
}

// checkFree fails on the first port something already listens on.
func checkFree(nodes [][]Port) error {
	for i, ports := range nodes {
		for _, p := range ports {
			ln, err := net.Listen("tcp", ":"+strconv.Itoa(p.Port))
			if err != nil {
				return fmt.Errorf("port %d (node%d %s %s) is in use: %w", p.Port, i, p.File, p.Key, err)
			}
			_ = ln.Close()
		}
	}
	return nil
}

// checkUnclaimed fails on the first port that another lab on disk records,
// running or not.
func checkUnclaimed(nodes [][]Port, claimed map[int]string) error {
	for i, ports := range nodes {
		for _, p := range ports {
			if lab, ok := claimed[p.Port]; ok {
				return fmt.Errorf("port %d (node%d %s %s) belongs to lab %s", p.Port, i, p.File, p.Key, lab)
			}
		}
	}
	return nil
}

// claimedPorts maps every port the labs on disk record to its lab's name.
func (l Labs) claimedPorts() (map[int]string, error) {
	rows, err := l.List()
	if err != nil {
		return nil, err
	}
	claimed := map[int]string{}
	for _, r := range rows {
		if r.Config == nil {
			continue
		}
		for _, n := range r.Config.Nodes {
			for _, p := range n.Ports {
				claimed[p.Port] = r.Name
			}
		}
	}
	return claimed, nil
}

// pickPorts returns a new lab's ports and their offset. A given offset is
// taken as it is and must be free. Without one the lab gets the first block
// that no other lab on disk records and nothing listens on, which is offset
// 0, today's default ports, on a host with no other lab.
func (l Labs) pickPorts(n int, extra map[string]map[string]int, offset *int) ([][]Port, int, error) {
	claimed, err := l.claimedPorts()
	if err != nil {
		return nil, 0, err
	}
	free := func(ports [][]Port) error {
		if err := checkUnclaimed(ports, claimed); err != nil {
			return err
		}
		return checkFree(ports)
	}
	if offset != nil {
		ports, err := allocatePorts(n, extra, *offset)
		if err == nil {
			err = free(ports)
		}
		return ports, *offset, err
	}
	var first error
	for off := 0; ; off += portBlock {
		ports, err := allocatePorts(n, extra, off)
		if err != nil {
			// Only a port past 65535 depends on the offset, so past the
			// first block this is the end of the range.
			if first != nil {
				err = fmt.Errorf("no port block is free up to offset %d; the first one: %w", off-portBlock, first)
			}
			return nil, 0, err
		}
		if err = free(ports); err == nil {
			return ports, off, nil
		}
		if first == nil {
			first = err
		}
	}
}
