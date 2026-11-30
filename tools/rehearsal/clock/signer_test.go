package clock_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cometbft/cometbft/crypto"
	"github.com/cometbft/cometbft/libs/log"
	"github.com/cometbft/cometbft/privval"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cometbft/cometbft/types"
	"github.com/kevinpita/forklab/tools/rehearsal/clock"
)

const (
	testChain = "xrplevm_1449000-1"
	first     = int64(10003)
	rate      = 8
)

var startTime = time.Date(2031, time.February, 3, 4, 5, 6, 789, time.UTC)

type lab struct {
	dir   string
	homes []string
	keys  []crypto.PubKey
}

func stagedLab(t *testing.T) lab {
	t.Helper()
	lab := lab{dir: t.TempDir()}
	config := clock.Settings{ChainID: testChain, FirstHeight: first, FirstTime: startTime, Rate: rate}
	for i := range 4 {
		home := filepath.Join(lab.dir, fmt.Sprintf("node%d", i))
		for _, part := range []string{"config", "data"} {
			if err := os.MkdirAll(filepath.Join(home, part), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		pv := privval.GenFilePV(filepath.Join(home, "config", "priv_validator_key.json"), filepath.Join(home, "data", "priv_validator_state.json"))
		pv.Save()
		key, err := pv.GetPubKey()
		if err != nil {
			t.Fatal(err)
		}
		anchor := newVote(key, i, first-1, 0)
		anchor.Timestamp = startTime
		if err := pv.SignVote(testChain, anchor); err != nil {
			t.Fatal(err)
		}
		config.Addresses[i] = key.Address().String()
		lab.homes = append(lab.homes, home)
		lab.keys = append(lab.keys, key)
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lab.dir, "rehearsal.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return lab
}

func (lab lab) start(t *testing.T) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan struct{})
	var result error
	go func() {
		result = clock.Serve(ctx, lab.dir, lab.homes, func() error { close(ready); return nil })
		close(done)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
			if result != nil {
				t.Errorf("signer exited: %v", result)
			}
		case <-time.After(2 * time.Second):
			t.Error("signer did not stop")
		}
	}
	t.Cleanup(stop)
	select {
	case <-ready:
	case <-done:
		t.Fatalf("signer did not start: %v", result)
	case <-time.After(2 * time.Second):
		t.Fatal("signer readiness timed out")
	}
	return stop
}

func startNode(t *testing.T, home string, leaveSocket bool) (*privval.SignerClient, func()) {
	t.Helper()
	if err := clock.PrepareSocket(home); err != nil {
		t.Fatal(err)
	}
	path := strings.TrimPrefix(clock.Address(home), "unix://")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(!leaveSocket)
	endpoint := privval.NewSignerListenerEndpoint(log.NewNopLogger(), privval.NewUnixListener(listener), privval.SignerListenerEndpointTimeoutReadWrite(150*time.Millisecond))
	client, err := privval.NewSignerClient(endpoint, testChain)
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	stop := func() { _ = endpoint.Stop() }
	t.Cleanup(func() { stop(); _ = os.Remove(path) })
	return client, stop
}

func waitForPubKey(t *testing.T, client *privval.SignerClient, expected crypto.PubKey) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		key, err := client.GetPubKey()
		if err == nil {
			if !key.Equals(expected) {
				t.Fatalf("node received an unexpected signer key: %s", key)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("node did not reconnect to signer: %v", err)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func newVote(key crypto.PubKey, index int, height int64, round int32) *cmtproto.Vote {
	return &cmtproto.Vote{
		Type:             cmtproto.PrecommitType,
		Height:           height,
		Round:            round,
		BlockID:          cmtproto.BlockID{Hash: bytes.Repeat([]byte{1}, 32), PartSetHeader: cmtproto.PartSetHeader{Total: 1, Hash: bytes.Repeat([]byte{2}, 32)}},
		Timestamp:        time.Now(),
		ValidatorAddress: key.Address(),
		ValidatorIndex:   int32(index),
	}
}

func signedVote(t *testing.T, client *privval.SignerClient, key crypto.PubKey, index int, height int64, round int32) *cmtproto.Vote {
	t.Helper()
	vote := newVote(key, index, height, round)
	if err := client.SignVote(testChain, vote); err != nil {
		t.Fatal(err)
	}
	if !key.VerifySignature(types.VoteSignBytes(testChain, vote), vote.Signature) {
		t.Fatal("returned vote is not signed by the node's validator")
	}
	return vote
}

func TestRestartFreezesClockAndPreservesVotes(t *testing.T) {
	lab := stagedLab(t)
	stop := lab.start(t)
	node0, _ := startNode(t, lab.homes[0], false)
	node1, _ := startNode(t, lab.homes[1], false)
	waitForPubKey(t, node0, lab.keys[0])
	waitForPubKey(t, node1, lab.keys[1])
	if err := node0.SignVote("not-the-rehearsal", newVote(lab.keys[0], 0, first, 0)); err == nil {
		t.Fatal("signer accepted foreign chain vote")
	}
	if err := node0.SignVote(testChain, newVote(lab.keys[1], 1, first, 0)); err == nil {
		t.Fatal("signer accepted a vote for a different node key")
	}
	if err := node0.SignVote(testChain, newVote(lab.keys[0], 0, first+2, 0)); err == nil {
		t.Fatal("signer accepted a vote ahead of the rehearsal")
	}
	proposal := &cmtproto.Proposal{Type: cmtproto.ProposalType, Height: first, PolRound: -1, Timestamp: time.Now(), BlockID: newVote(lab.keys[0], 0, first, 0).BlockID}
	if err := node0.SignProposal(testChain, proposal); err != nil || !lab.keys[0].VerifySignature(types.ProposalSignBytes(testChain, proposal), proposal.Signature) {
		t.Fatalf("signer rejected a valid local proposal: %v", err)
	}
	v := signedVote(t, node0, lab.keys[0], 0, first, 0)
	if want := startTime.Add(time.Millisecond); !v.Timestamp.Equal(want) {
		t.Fatalf("first vote timestamp = %s, want %s", v.Timestamp, want)
	}
	const active = 20 * time.Millisecond
	time.Sleep(active)
	v2 := signedVote(t, node0, lab.keys[0], 0, first+1, 0)
	if elapsed := v2.Timestamp.Sub(v.Timestamp); elapsed < active*rate {
		t.Fatalf("virtual time advanced %s, less than %s * %d", elapsed, active, rate)
	}
	lagging := signedVote(t, node1, lab.keys[1], 1, first, 0)
	if !lagging.Timestamp.Equal(v.Timestamp) {
		t.Fatalf("same height on lagging validator got %s, want %s", lagging.Timestamp, v.Timestamp)
	}

	stop()
	journal := filepath.Join(lab.homes[0], "data", "forklab-clock.jsonl")
	f, err := os.OpenFile(journal, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(`{"vote_height":`)
	if err := f.Close(); err != nil || writeErr != nil {
		t.Fatalf("write interrupted append: %v, %v", writeErr, err)
	}
	time.Sleep(50 * time.Millisecond)
	lab.start(t)
	waitForPubKey(t, node0, lab.keys[0])
	waitForPubKey(t, node1, lab.keys[1])
	duplicate := signedVote(t, node0, lab.keys[0], 0, first+1, 0)
	if !duplicate.Timestamp.Equal(v2.Timestamp) || !bytes.Equal(duplicate.Signature, v2.Signature) {
		t.Fatalf("replayed vote differs after signer restart: got time %s, want %s", duplicate.Timestamp, v2.Timestamp)
	}
	conflicting := newVote(lab.keys[0], 0, first+1, 0)
	conflicting.BlockID.Hash[0] = 3
	if err := node0.SignVote(testChain, conflicting); err == nil {
		t.Fatal("signer double-signed a different block after restart")
	}
	newRound := signedVote(t, node0, lab.keys[0], 0, first+1, 1)
	if !newRound.Timestamp.Equal(v2.Timestamp) {
		t.Fatalf("a later round changed the timestamp at the same height: %s", newRound.Timestamp)
	}
	if err := node0.SignVote(testChain, newVote(lab.keys[0], 0, first+1, 0)); err == nil {
		t.Fatal("signer regressed to a prior round after restart")
	}
	v3 := signedVote(t, node0, lab.keys[0], 0, first+2, 0)
	if want := v2.Timestamp.Add(time.Millisecond); !v3.Timestamp.Equal(want) {
		t.Fatalf("first new timestamp after downtime = %s, want %s", v3.Timestamp, want)
	}
}

func TestNodeReconnectsAfterStaleSocket(t *testing.T) {
	lab := stagedLab(t)
	lab.start(t)
	home, key := lab.homes[0], lab.keys[0]
	node, stopNode := startNode(t, home, true)
	waitForPubKey(t, node, key)
	before := signedVote(t, node, key, 0, first, 0)
	stopNode()
	path := strings.TrimPrefix(clock.Address(home), "unix://")
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("test node failed to leave a stale socket: %v", err)
	}
	restarted, _ := startNode(t, home, false)
	waitForPubKey(t, restarted, key)
	after := signedVote(t, restarted, key, 0, first, 0)
	if !after.Timestamp.Equal(before.Timestamp) || !bytes.Equal(after.Signature, before.Signature) {
		t.Fatal("node restart changed a previously issued vote")
	}
}

func TestSignerRejectsUnstagedKey(t *testing.T) {
	lab := stagedLab(t)
	home := lab.homes[1]
	extra := privval.GenFilePV(filepath.Join(home, "config", "priv_validator_key.json"), filepath.Join(t.TempDir(), "state.json"))
	extra.Save()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ready := false
	err := clock.Serve(ctx, lab.dir, lab.homes, func() error { ready = true; return nil })
	if err == nil || ready {
		t.Fatalf("signer started with an unstaged node key: ready=%v; error=%v", ready, err)
	}
}

func TestSecondSignerCannotTakeOverActiveLab(t *testing.T) {
	lab := stagedLab(t)
	lab.start(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ready := false
	err := clock.Serve(ctx, lab.dir, lab.homes, func() error { ready = true; return nil })
	if err == nil || ready {
		t.Fatalf("a second signer took over the same state: ready=%v; error=%v", ready, err)
	}
}

func TestAddressIsStableAcrossStagingMove(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, "lab.partial")
	final := filepath.Join(root, "lab")
	if err := os.MkdirAll(filepath.Join(stage, "node0"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(final, "node0")
	before := clock.Address(target)
	if before == "" || before == clock.Address(filepath.Join(stage, "node0")) {
		t.Fatal("the intended final home must have a separate, known socket address before the rename")
	}
	if err := os.Rename(stage, final); err != nil {
		t.Fatal(err)
	}
	if got := clock.Address(target); got != before {
		t.Fatalf("socket address changed across staging rename: got %s, want %s", got, before)
	}
}
