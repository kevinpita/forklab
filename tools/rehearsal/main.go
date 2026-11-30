package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kevinpita/forklab/tools/rehearsal/anchor"
	"github.com/kevinpita/forklab/tools/rehearsal/clock"
	"github.com/kevinpita/forklab/tools/rehearsal/replay"
)

const (
	chainID        = "xrplevm_1449000-1"
	validatorCount = 4
)

func homes(dir string) []string {
	nodes := make([]string, validatorCount)
	for i := range nodes {
		nodes[i] = filepath.Join(dir, fmt.Sprintf("node%d", i))
	}
	return nodes
}

func prepare(ctx context.Context, args []string) error {
	if len(args) != 7 {
		return errors.New("prepare needs staging directory, final directory, chain binary, archive RPC, height, first UTC time, and clock rate")
	}
	dir, final, bin, source := args[0], args[1], args[2], args[3]
	if !filepath.IsAbs(final) || final != filepath.Clean(final) || dir != final+".partial" {
		return errors.New("prepare requires a private staging directory beside the unpublished lab")
	}
	if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("destination must not exist: %s", final)
	}
	target, err := strconv.ParseInt(args[4], 10, 64)
	if err != nil || target < 0 || (target != 0) != (source != "") {
		return errors.New("use a positive replay height with an archive RPC, or neither")
	}
	var first time.Time
	if args[5] != "" {
		first, err = time.Parse(time.RFC3339Nano, args[5])
		if err != nil {
			return err
		}
	}
	rate, err := strconv.Atoi(args[6])
	if err != nil || rate < 1 || rate > 1000 {
		return errors.New("clock rate must be an integer from 1 to 1000")
	}
	nodes := homes(dir)
	cfg := clock.Settings{ChainID: chainID, Rate: rate}
	addresses := make([]string, len(nodes))
	for i, home := range nodes {
		var key struct {
			Address string `json:"address"`
		}
		data, err := os.ReadFile(filepath.Join(home, "config", "priv_validator_key.json"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &key); err != nil {
			return fmt.Errorf("node%d: invalid generated validator key", i)
		}
		b, err := hex.DecodeString(key.Address)
		if err != nil || len(b) != 20 {
			return fmt.Errorf("node%d: invalid consensus address", i)
		}
		cfg.Addresses[i] = strings.ToUpper(key.Address)
		addresses[i] = clock.Address(filepath.Join(final, filepath.Base(home)))
	}
	if err := replay.ToHeight(ctx, nodes[0], bin, source, target); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := anchor.Prepare(nodes[0], nodes, first)
	if err != nil {
		return err
	}
	cfg.FirstHeight, cfg.FirstTime = r.Height+2, r.FirstTime.UTC()
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "rehearsal.json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Height    int64     `json:"height"`
		AppHash   string    `json:"app_hash"`
		FirstTime time.Time `json:"first_time"`
		Operators []string  `json:"operators"`
		Addresses []string  `json:"addresses"`
	}{r.Height, r.AppHash, cfg.FirstTime, r.Operators, addresses})
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "prepare" {
		return prepare(ctx, args[1:])
	}
	if len(args) != 2 {
		return errors.New("use forklab lab create --fork-method rehearsal to prepare and run a lab")
	}
	switch args[0] {
	case "socket-address":
		fmt.Println(clock.Address(args[1]))
		return nil
	case "socket-prepare":
		return clock.PrepareSocket(args[1])
	case "serve":
		dir := args[1]
		ready := os.NewFile(4, "supervisor-readiness")
		if ready == nil {
			return errors.New("serve requires a supervisor readiness pipe")
		}
		defer func() { _ = ready.Close() }()
		parent := os.NewFile(5, "supervisor-lifetime")
		if parent == nil {
			return errors.New("serve requires the supervisor lifetime pipe")
		}
		defer func() { _ = parent.Close() }()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			var b [1]byte
			_, _ = parent.Read(b[:])
			cancel()
		}()
		return clock.Serve(ctx, dir, homes(dir), func() error {
			_, err := ready.Write([]byte{'1'})
			return err
		})
	default:
		return fmt.Errorf("unknown rehearsal operation %q", args[0])
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
