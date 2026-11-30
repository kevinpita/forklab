package anchor

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	cmtdb "github.com/cometbft/cometbft-db"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/libs/tempfile"
	"github.com/cometbft/cometbft/privval"
	stateproto "github.com/cometbft/cometbft/proto/tendermint/state"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmstate "github.com/cometbft/cometbft/state"
	cmtstore "github.com/cometbft/cometbft/store"
	cmttypes "github.com/cometbft/cometbft/types"
)

const (
	poaVotingPower = 1
	precommitStep  = 3 // Comet FilePV's on-disk signing step, not the vote type.
)

func loadSourceState(db cmtdb.DB) (*cmstate.State, error) {
	// Comet Store.Load exits the process if this record cannot be decoded.
	raw, err := db.Get([]byte("stateKey"))
	if err != nil {
		return nil, fmt.Errorf("read source Comet state: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("source Comet state is missing")
	}
	var persisted stateproto.State
	if err := persisted.Unmarshal(raw); err != nil {
		return nil, fmt.Errorf("decode source Comet state: %w", err)
	}
	state, err := cmstate.FromProto(&persisted)
	if err != nil {
		return nil, fmt.Errorf("decode source Comet state: %w", err)
	}
	if state.ChainID != chainID {
		return nil, fmt.Errorf("source Comet state must have chain ID %s", chainID)
	}
	if !validSourceHeight(state.LastBlockHeight) || state.InitialHeight < 1 || state.InitialHeight > state.LastBlockHeight ||
		state.LastBlockTime.IsZero() || !state.LastBlockID.IsComplete() || len(state.AppHash) != sha256.Size {
		return nil, errors.New("source Comet state lacks a valid canonical block height, ID, time or app hash")
	}
	if err := state.ConsensusParams.ValidateBasic(); err != nil {
		return nil, fmt.Errorf("invalid source consensus parameters: %w", err)
	}
	return state, nil
}

func verifySourceValidators(state *cmstate.State, signers []localSigner) error {
	sets := []struct {
		label string
		set   *cmttypes.ValidatorSet
	}{
		{"last", state.LastValidators},
		{"current", state.Validators},
		{"next", state.NextValidators},
	}
	for _, item := range sets {
		set := item.set
		if err := set.ValidateBasic(); err != nil {
			return fmt.Errorf("invalid %s source Comet validators: %w", item.label, err)
		}
		addresses := make(map[string]struct{}, set.Size())
		for _, val := range set.Validators {
			pub, ok := val.PubKey.(cmted25519.PubKey)
			if !ok || len(pub) != cmted25519.PubKeySize || val.VotingPower != poaVotingPower ||
				!bytes.Equal(pub.Address(), val.Address) {
				return fmt.Errorf("%s source Comet validators must all be power-one Ed25519 validators", item.label)
			}
			address := string(val.Address)
			if _, exists := addresses[address]; exists {
				return fmt.Errorf("duplicate %s source Comet validator address", item.label)
			}
			addresses[address] = struct{}{}
		}
		for i, signer := range signers {
			if _, exists := addresses[string(signer.pub.Address())]; exists {
				return fmt.Errorf("node%d validator key is already a source Comet key", i)
			}
		}
	}
	return nil
}

func verifySourceBlock(dataDir string, source *cmstate.State) (err error) {
	db, err := cmtdb.NewDB("blockstore", cmtdb.GoLevelDBBackend, dataDir)
	if err != nil {
		return fmt.Errorf("open source blockstore: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	blocks := cmtstore.NewBlockStore(db)
	height := source.LastBlockHeight
	if blocks.Height() != height && blocks.Height() != height+1 {
		return fmt.Errorf("source blockstore tip %d does not match canonical state height %d", blocks.Height(), height)
	}
	meta := blocks.LoadBlockMeta(height)
	if meta == nil || !meta.BlockID.Equals(source.LastBlockID) || meta.Header.ChainID != source.ChainID ||
		meta.Header.Height != height || !meta.Header.Time.Equal(source.LastBlockTime) ||
		!bytes.Equal(meta.Header.ValidatorsHash, source.LastValidators.Hash()) ||
		!bytes.Equal(meta.Header.NextValidatorsHash, source.Validators.Hash()) {
		return fmt.Errorf("source blockstore block %d does not match Comet state", height)
	}
	if blocks.Height() == height+1 {
		next := blocks.LoadBlockMeta(height + 1)
		if next == nil || next.Header.ChainID != source.ChainID || next.Header.Height != height+1 ||
			!next.Header.LastBlockID.Equals(source.LastBlockID) || !bytes.Equal(next.Header.AppHash, source.AppHash) ||
			!bytes.Equal(next.Header.ValidatorsHash, source.Validators.Hash()) ||
			!bytes.Equal(next.Header.NextValidatorsHash, source.NextValidators.Hash()) {
			return fmt.Errorf("source blockstore successor at %d does not match Comet state", height+1)
		}
	}
	return nil
}

func seedConsensus(dataDir string, store cmstate.Store, source *cmstate.State, signers []localSigner, appHash []byte, anchorTime, first time.Time) (err error) {
	state := *source
	h := source.LastBlockHeight + 1
	anchorHash := sha256.Sum256(fmt.Appendf(nil, "forklab:synthetic-anchor:%s:%d:%X:%X", source.ChainID, h, source.LastBlockID.Hash, appHash))
	partsHash := sha256.Sum256(fmt.Appendf(nil, "forklab:synthetic-parts:%X", anchorHash))
	id := cmttypes.BlockID{Hash: anchorHash[:], PartSetHeader: cmttypes.PartSetHeader{Total: 1, Hash: partsHash[:]}}

	validators := make([]*cmttypes.Validator, len(signers))
	for i, signer := range signers {
		validators[i] = cmttypes.NewValidator(signer.pub, poaVotingPower)
	}
	set := cmttypes.NewValidatorSet(validators)
	commit, signingStates, err := signAnchor(state.ChainID, id, h, first, set, signers)
	if err != nil {
		return err
	}

	staged, err := os.MkdirTemp(dataDir, ".anchor-")
	if err != nil {
		return fmt.Errorf("stage synthetic blockstore: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(staged); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean synthetic blockstore staging: %w", cleanupErr))
		}
	}()
	if err := writeAnchorBlockstore(staged, commit); err != nil {
		return err
	}
	for i, signer := range signers {
		if err := tempfile.WriteFileAtomic(signer.statePath, signingStates[i], 0o600); err != nil {
			return fmt.Errorf("write node%d signing state: %w", i, err)
		}
	}

	state.LastBlockHeight = h
	state.LastBlockID = id
	state.LastBlockTime = anchorTime
	state.LastValidators = set.Copy()
	state.Validators = set.Copy()
	state.NextValidators = set.CopyIncrementProposerPriority(1)
	state.LastHeightValidatorsChanged = h + 1
	state.LastHeightConsensusParamsChanged = h + 1
	state.LastResultsHash = cmstate.TxResultsHash(nil)
	state.AppHash = appHash
	if err := store.Bootstrap(state); err != nil {
		return fmt.Errorf("bootstrap synthetic Comet state: %w", err)
	}
	if err := store.SetOfflineStateSyncHeight(h); err != nil {
		return fmt.Errorf("record synthetic offline sync height: %w", err)
	}

	blockstore := filepath.Join(dataDir, "blockstore.db")
	backup := filepath.Join(staged, "canonical-blockstore.db")
	if err := os.Rename(blockstore, backup); err != nil {
		return fmt.Errorf("preserve canonical blockstore: %w", err)
	}
	if err := os.Rename(filepath.Join(staged, "blockstore.db"), blockstore); err != nil {
		return errors.Join(fmt.Errorf("install synthetic blockstore: %w", err), os.Rename(backup, blockstore))
	}
	return nil
}

func signAnchor(chain string, id cmttypes.BlockID, height int64, first time.Time, set *cmttypes.ValidatorSet, signers []localSigner) (*cmttypes.Commit, [][]byte, error) {
	commit := &cmttypes.Commit{Height: height, BlockID: id, Signatures: make([]cmttypes.CommitSig, len(signers))}
	states := make([][]byte, len(signers))
	for i, signer := range signers {
		address := signer.pub.Address()
		idx, _ := set.GetByAddress(address)
		vote := (&cmttypes.Vote{ValidatorAddress: address, ValidatorIndex: idx, Height: height, Type: cmtproto.PrecommitType, BlockID: id, Timestamp: first}).ToProto()
		signBytes := cmttypes.VoteSignBytes(chain, vote)
		sig, err := signer.key.Sign(signBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("sign synthetic anchor with node%d: %w", i, err)
		}
		commit.Signatures[idx] = cmttypes.CommitSig{BlockIDFlag: cmttypes.BlockIDFlagCommit, ValidatorAddress: address, Timestamp: first, Signature: sig}
		states[i], err = cmtjson.MarshalIndent(privval.FilePVLastSignState{Height: height, Step: precommitStep, Signature: sig, SignBytes: signBytes}, "", "  ")
		if err != nil {
			return nil, nil, fmt.Errorf("encode node%d signing state: %w", i, err)
		}
	}
	if err := set.VerifyCommit(chain, id, height, commit); err != nil {
		return nil, nil, fmt.Errorf("verify synthetic anchor commit: %w", err)
	}
	median, err := cmstate.MedianTime(commit, set)
	if err != nil || !median.Equal(first) {
		return nil, nil, errors.New("synthetic commit has the wrong median time")
	}
	return commit, states, nil
}

func writeAnchorBlockstore(dir string, commit *cmttypes.Commit) (err error) {
	db, err := cmtdb.NewDB("blockstore", cmtdb.GoLevelDBBackend, dir)
	if err != nil {
		return fmt.Errorf("open synthetic blockstore: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return cmtstore.NewBlockStore(db).SaveSeenCommit(commit.Height, commit)
}
