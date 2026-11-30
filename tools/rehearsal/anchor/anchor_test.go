package anchor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cmtdb "github.com/cometbft/cometbft-db"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/privval"
	cmstate "github.com/cometbft/cometbft/state"
	cmtstore "github.com/cometbft/cometbft/store"
	cmttypes "github.com/cometbft/cometbft/types"
)

func TestFirstBlockTime(t *testing.T) {
	source := time.Date(2026, 3, 12, 5, 12, 20, 123, time.UTC)
	anchor, first, err := selectTimes(source, time.Time{})
	if err != nil || !anchor.Equal(source.Add(time.Second)) || !first.Equal(source.Add(2*time.Second)) {
		t.Fatalf("unexpected default fork times: anchor=%v first=%v err=%v", anchor, first, err)
	}
	if _, _, err := selectTimes(source, anchor); err == nil {
		t.Fatal("accepted a first block at the synthetic anchor time")
	}
	requested := anchor.Add(time.Nanosecond).In(time.FixedZone("offset", 3600))
	_, first, err = selectTimes(source, requested)
	if err != nil || first.Location() != time.UTC || !first.Equal(requested) {
		t.Fatalf("did not preserve requested first block time in UTC: got %v, error %v", first, err)
	}
}

func TestPrepareRejectsSharedValidatorKeyWithoutWriting(t *testing.T) {
	homes := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	key := cmted25519.GenPrivKey()
	pub := key.PubKey()
	encoded, err := cmtjson.Marshal(privval.FilePVKey{Address: pub.Address(), PubKey: pub, PrivKey: key})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range homes {
		for _, name := range []string{"data", "config"} {
			if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "config", "priv_validator_key.json"), encoded, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Prepare(homes[0], homes, time.Time{}); err == nil || !strings.Contains(err.Error(), "shares a validator key") {
		t.Fatalf("expected duplicate-key rejection, got %v", err)
	}
	for _, dir := range homes {
		contents, err := os.ReadDir(filepath.Join(dir, "data"))
		if err != nil || len(contents) != 0 {
			t.Fatalf("rejected preparation wrote node data: %v, %v", contents, err)
		}
	}
}

func TestSyntheticAnchorSeedsFirstRealBlockAndSigningState(t *testing.T) {
	data := t.TempDir()
	if err := os.Mkdir(filepath.Join(data, "blockstore.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	stateDB := cmtdb.NewMemDB()
	t.Cleanup(func() { _ = stateDB.Close() })
	states := cmstate.NewStore(stateDB, cmstate.StoreOptions{})
	var signers [validatorCount]localSigner
	for i := range signers {
		key := cmted25519.GenPrivKey()
		signers[i] = localSigner{key: key, pub: key.PubKey().(cmted25519.PubKey), statePath: filepath.Join(t.TempDir(), "priv_validator_state.json")}
	}
	sourceTime := time.Date(2026, 3, 12, 5, 12, 20, 123, time.UTC)
	anchorTime := sourceTime.Add(time.Second)
	first := anchorTime.Add(4500 * time.Nanosecond)
	appHash := bytes.Repeat([]byte{0xff}, 32)
	source := cmstate.State{ChainID: chainID, InitialHeight: 1, LastBlockHeight: 50, LastBlockTime: sourceTime, ConsensusParams: *cmttypes.DefaultConsensusParams()}
	if err := seedConsensus(data, states, &source, signers[:], appHash, anchorTime, first); err != nil {
		t.Fatal(err)
	}
	state, err := states.Load()
	if err != nil {
		t.Fatal(err)
	}
	if state.LastBlockHeight != 51 || !state.LastBlockTime.Equal(anchorTime) || !bytes.Equal(state.AppHash, appHash) {
		t.Fatalf("incorrect synthetic state at height %d time %v app hash %x", state.LastBlockHeight, state.LastBlockTime, state.AppHash)
	}
	if h, err := states.GetOfflineStateSyncHeight(); err != nil || h != 51 {
		t.Fatalf("wrong offline sync height %d: %v", h, err)
	}
	blockDB, err := cmtdb.NewDB("blockstore", cmtdb.GoLevelDBBackend, data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blockDB.Close() })
	bs := cmtstore.NewBlockStore(blockDB)
	commit := bs.LoadSeenCommit(51)
	if bs.Height() != 0 || commit == nil {
		t.Fatal("synthetic anchor must be a seen commit, not a materialized block")
	}
	if err := state.LastValidators.VerifyCommit(chainID, state.LastBlockID, 51, commit); err != nil {
		t.Fatal(err)
	}
	block, err := state.MakeBlock(52, nil, commit, nil, state.Validators.GetProposer().Address)
	if err != nil || !block.Time.Equal(first) {
		t.Fatalf("local block time: got block=%v err=%v, want %v", block, err, first)
	}
	advanced := state.Copy()
	advanced.LastBlockHeight = 52
	advanced.LastValidators = state.Validators
	advanced.Validators = state.NextValidators
	advanced.NextValidators = state.NextValidators.CopyIncrementProposerPriority(1)
	if err := states.Save(advanced); err != nil {
		t.Fatal(err)
	}
	reloaded, err := states.LoadValidators(54)
	if err != nil {
		t.Fatal(err)
	}
	for i, expected := range advanced.NextValidators.Validators {
		if reloaded.Validators[i].ProposerPriority != expected.ProposerPriority {
			t.Fatal("persisted proposer priorities drifted after the first local block")
		}
	}
	for i, signer := range signers {
		index, validator := state.LastValidators.GetByAddress(signer.pub.Address())
		if validator == nil || validator.VotingPower != 1 {
			t.Fatalf("node%d key did not carry one vote", i)
		}
		body, err := os.ReadFile(signer.statePath)
		if err != nil {
			t.Fatal(err)
		}
		var signed privval.FilePVLastSignState
		if err := cmtjson.Unmarshal(body, &signed); err != nil {
			t.Fatalf("node%d signing state could not be loaded: %v", i, err)
		}
		if signed.Height != 51 || signed.Round != 0 || signed.Step != 3 || !bytes.Equal(signed.Signature, commit.Signatures[index].Signature) || !signer.pub.VerifySignature(signed.SignBytes, signed.Signature) {
			t.Fatalf("node%d signing state does not record its synthetic precommit", i)
		}
	}
}
