// Package replay advances a disposable snapshot using the chain's own binary.
package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	dbm "github.com/cometbft/cometbft-db"
	cjson "github.com/cometbft/cometbft/libs/json"
	core "github.com/cometbft/cometbft/rpc/core/types"
	sm "github.com/cometbft/cometbft/state"
	"github.com/cometbft/cometbft/store"
	"github.com/cometbft/cometbft/types"
)

// ToHeight replays canonical blocks into a stopped, disposable lab home. The
// home must contain the source chain ID, a newly generated private validator,
// default data paths and loopback-only services, and must not be used by any
// other process. sourceRPC may be a local HTTP archive implementing Comet RPC;
// it must serve signed blocks through target+1. A zero target is a no-op.
// On failure the disposable home may be partially advanced and must be discarded.
func ToHeight(ctx context.Context, home, chainBin, sourceRPC string, target int64) (err error) {
	if target == 0 {
		return nil
	}
	if target < 0 {
		return fmt.Errorf("invalid target height %d", target)
	}
	u, err := url.Parse(sourceRPC)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("invalid source RPC URL %q", sourceRPC)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	source := rpc{base: strings.TrimRight(sourceRPC, "/"), client: client}
	s, err := loadState(home)
	if err != nil {
		return err
	}
	var status core.ResultStatus
	if err = source.get(ctx, "/status", nil, &status); err != nil {
		return err
	}
	if status.NodeInfo.Network != s.ChainID {
		return fmt.Errorf("source chain %q differs from snapshot chain %q", status.NodeInfo.Network, s.ChainID)
	}
	if target < s.LastBlockHeight {
		return fmt.Errorf("target %d is below snapshot height %d", target, s.LastBlockHeight)
	}
	if target >= status.SyncInfo.LatestBlockHeight {
		return fmt.Errorf("target %d requires signed successor; source tip is %d", target, status.SyncInfo.LatestBlockHeight)
	}
	if s.LastBlockHeight+1 < status.SyncInfo.EarliestBlockHeight {
		return fmt.Errorf("source history after snapshot height %d is pruned", s.LastBlockHeight)
	}

	// A snapshot's old consensus WAL refers to the original node and must never
	// be replayed with the generated local validator.
	wal := filepath.Join(home, "data", "cs.wal")
	workDir, err := os.MkdirTemp(filepath.Join(home, "data"), ".replay-")
	if err != nil {
		return err
	}
	saved := filepath.Join(workDir, "cs.wal")
	hadWAL := false
	if e := os.Rename(wal, saved); e == nil {
		hadWAL = true
	} else if !os.IsNotExist(e) {
		return errors.Join(e, os.RemoveAll(workDir))
	}
	defer func() {
		if e := os.RemoveAll(wal); e != nil {
			err = errors.Join(err, e)
		}
		if hadWAL {
			if e := os.Rename(saved, wal); e != nil {
				err = errors.Join(err, fmt.Errorf("restore consensus WAL from %s: %w", saved, e))
				return
			}
		}
		if e := os.RemoveAll(workDir); e != nil {
			err = errors.Join(err, e)
		}
	}()
	for {
		h := s.LastBlockHeight + 1
		block, commit, parts, e := source.verifiedSuccessor(ctx, s, h)
		if e != nil {
			return e
		}
		if s.LastBlockHeight == target {
			return verifyBlockstore(home, block)
		}
		if e = saveBlock(home, block, parts, commit); e != nil {
			return e
		}
		if e = runBlock(ctx, home, chainBin, h, workDir); e != nil {
			return e
		}
		next, e := loadState(home)
		if e != nil {
			return e
		}
		if next.LastBlockHeight != h || !next.LastBlockID.Equals(blockID(block, parts)) {
			return fmt.Errorf("replay did not commit canonical block %d (state height %d)", h, next.LastBlockHeight)
		}
		s = next
	}
}

type rpc struct {
	base   string
	client *http.Client
}

func (r rpc) get(ctx context.Context, path string, q url.Values, out any) (err error) {
	u := r.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", u, err)
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %s", u, resp.Status)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("GET %s: %w", u, err)
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return fmt.Errorf("GET %s: RPC error %s", u, envelope.Error)
	}
	if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return fmt.Errorf("GET %s: missing result", u)
	}
	if err = cjson.Unmarshal(envelope.Result, out); err != nil {
		return fmt.Errorf("GET %s: %w", u, err)
	}
	return nil
}

func blockID(b *types.Block, p *types.PartSet) types.BlockID {
	return types.BlockID{Hash: b.Hash(), PartSetHeader: p.Header()}
}

func (r rpc) verifiedSuccessor(ctx context.Context, s sm.State, h int64) (*types.Block, *types.Commit, *types.PartSet, error) {
	q := url.Values{"height": {strconv.FormatInt(h, 10)}}
	var b core.ResultBlock
	if err := r.get(ctx, "/block", q, &b); err != nil {
		return nil, nil, nil, err
	}
	var c core.ResultCommit
	if err := r.get(ctx, "/commit", q, &c); err != nil {
		return nil, nil, nil, err
	}
	if b.Block == nil || c.Commit == nil {
		return nil, nil, nil, fmt.Errorf("missing block or commit at height %d", h)
	}
	if err := b.Block.ValidateBasic(); err != nil {
		return nil, nil, nil, fmt.Errorf("invalid block %d: %w", h, err)
	}
	p, err := b.Block.MakePartSet(types.BlockPartSizeBytes)
	if err != nil {
		return nil, nil, nil, err
	}
	id := blockID(b.Block, p)
	if !id.Equals(b.BlockID) || !b.Block.LastBlockID.Equals(s.LastBlockID) || !bytes.Equal(b.Block.AppHash, s.AppHash) || !bytes.Equal(b.Block.ValidatorsHash, s.Validators.Hash()) || b.Block.ChainID != s.ChainID || b.Block.Height != h {
		return nil, nil, nil, fmt.Errorf("block %d does not follow trusted state or app hash", h)
	}
	if err = s.Validators.VerifyCommit(s.ChainID, id, h, c.Commit); err != nil {
		return nil, nil, nil, fmt.Errorf("invalid commit at height %d: %w", h, err)
	}
	return b.Block, c.Commit, p, nil
}

func loadState(home string) (s sm.State, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("corrupt snapshot consensus state: %v", v)
		}
	}()
	d, err := dbm.NewDB("state", dbm.GoLevelDBBackend, filepath.Join(home, "data"))
	if err != nil {
		return sm.State{}, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	s, err = sm.NewStore(d, sm.StoreOptions{}).Load()
	if err != nil {
		return s, err
	}
	if s.Validators == nil || s.ChainID == "" {
		return s, errors.New("missing snapshot consensus state")
	}
	return s, nil
}

func withBlockstore(home string, fn func(*store.BlockStore) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("invalid snapshot blockstore: %v", v)
		}
	}()
	d, err := dbm.NewDB("blockstore", dbm.GoLevelDBBackend, filepath.Join(home, "data"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	return fn(store.NewBlockStore(d))
}

func checkBlockstoreAt(bs *store.BlockStore, b *types.Block) error {
	switch bs.Height() {
	case b.Height - 1:
		return nil
	case b.Height:
		cached := bs.LoadBlock(b.Height)
		if cached == nil || !bytes.Equal(cached.Hash(), b.Hash()) {
			return fmt.Errorf("conflicting stored block %d", b.Height)
		}
		return nil
	default:
		return fmt.Errorf("blockstore height %d is incompatible with replay height %d", bs.Height(), b.Height)
	}
}

func verifyBlockstore(home string, b *types.Block) error {
	return withBlockstore(home, func(bs *store.BlockStore) error {
		return checkBlockstoreAt(bs, b)
	})
}

func saveBlock(home string, b *types.Block, p *types.PartSet, c *types.Commit) error {
	return withBlockstore(home, func(bs *store.BlockStore) error {
		if err := checkBlockstoreAt(bs, b); err != nil {
			return err
		}
		if bs.Height() == b.Height-1 {
			bs.SaveBlock(b, p, c)
			return nil
		}
		return bs.SaveSeenCommit(b.Height, c)
	})
}

func runBlock(ctx context.Context, home, bin string, h int64, workDir string) (err error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := listener.Addr().String()
	if err = listener.Close(); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(workDir, "node.log"), os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	cmd := exec.Command(bin, "start", "--home", home, "--rpc.laddr", "tcp://"+addr, "--rpc.grpc_laddr=", "--rpc.pprof_laddr=", "--p2p.laddr=tcp://127.0.0.1:0", "--p2p.external-address=", "--p2p.persistent_peers=", "--p2p.seeds=", "--p2p.unconditional_peer_ids=", "--p2p.pex=false", "--p2p.seed_mode=false")
	cmd.Stdout = log
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	logError := func(reason string) error {
		size, e := log.Seek(0, io.SeekEnd)
		if e != nil {
			return fmt.Errorf("%s at height %d (reading log: %v)", reason, h, e)
		}
		offset := int64(0)
		if size > 8192 {
			offset = size - 8192
		}
		if _, e = log.Seek(offset, io.SeekStart); e != nil {
			return fmt.Errorf("%s at height %d (reading log: %v)", reason, h, e)
		}
		data, e := io.ReadAll(io.LimitReader(log, 8192))
		if e != nil {
			return fmt.Errorf("%s at height %d (reading log: %v)", reason, h, e)
		}
		return fmt.Errorf("%s at height %d: %s", reason, h, strings.TrimSpace(string(data)))
	}
	stop := func() error {
		if e := cmd.Process.Signal(syscall.SIGTERM); e != nil && !errors.Is(e, os.ErrProcessDone) {
			return e
		}
		select {
		case e := <-done:
			return e
		case <-time.After(10 * time.Second):
			killErr := cmd.Process.Kill()
			waitErr := <-done
			return errors.Join(errors.New("replay node did not stop after SIGTERM"), killErr, waitErr)
		}
	}
	deadline := time.NewTimer(2 * time.Minute)
	defer deadline.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	local := rpc{base: "http://" + addr, client: &http.Client{Timeout: time.Second}}
	for {
		select {
		case <-ctx.Done():
			_ = stop()
			return ctx.Err()
		case <-deadline.C:
			_ = stop()
			return logError("replay node timed out")
		case e := <-done:
			return logError(fmt.Sprintf("replay node exited early: %v", e))
		case <-tick.C:
			var result core.ResultABCIInfo
			if local.get(ctx, "/abci_info", nil, &result) == nil && result.Response.LastBlockHeight >= h {
				if result.Response.LastBlockHeight != h {
					_ = stop()
					return fmt.Errorf("replay node advanced beyond height %d", h)
				}
				if e := stop(); e != nil {
					return fmt.Errorf("stop replay node: %w", e)
				}
				return nil
			}
		}
	}
}
