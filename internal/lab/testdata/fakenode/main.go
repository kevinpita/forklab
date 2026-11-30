package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
)

var rpcLaddr = regexp.MustCompile(`(?m)^laddr\s*=\s*"([^"]+)"`)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fakenode <home>")
		os.Exit(2)
	}
	home := os.Args[1]
	data, err := os.ReadFile(filepath.Join(home, "config", "config.toml"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Find [rpc] section's laddr.
	text := string(data)
	if idx := strings.Index(text, "[rpc]"); idx >= 0 {
		text = text[idx:]
	}
	m := rpcLaddr.FindStringSubmatch(text)
	if m == nil {
		fmt.Fprintln(os.Stderr, "rpc.laddr not found")
		os.Exit(1)
	}
	addr, _ := strconv.Unquote(`"` + m[1] + `"`)
	ln, err := net.Listen("tcp", strings.TrimPrefix(addr, "tcp://"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var height atomic.Int64
	height.Store(100)
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","result":{"node_info":{"id":"n","network":%q,"moniker":"node0"},"sync_info":{"latest_block_height":"%d","latest_block_time":"2026-01-01T00:00:00Z","earliest_block_height":"1","catching_up":false},"validator_info":{"address":"AA","voting_power":"1"}}}`,
			os.Getenv("FAKE_NETWORK"), height.Add(1))
	})
	go func() { _ = http.Serve(ln, mux) }()
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	<-term
	_ = os.WriteFile(filepath.Join(home, "stopped"), nil, 0o644)
}
