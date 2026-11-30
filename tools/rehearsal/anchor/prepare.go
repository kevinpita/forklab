package anchor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	cmtdb "github.com/cometbft/cometbft-db"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/privval"
	cmstate "github.com/cometbft/cometbft/state"
	cmttypes "github.com/cometbft/cometbft/types"
)

const (
	chainID        = "xrplevm_1449000-1"
	validatorCount = 4
)

type Result struct {
	Height    int64
	FirstTime time.Time
	AppHash   string
	Operators []string
}

type localSigner struct {
	key       cmted25519.PrivKey
	pub       cmted25519.PubKey
	statePath string
}

// Prepare takes over a stopped, private copy at the canonical source height.
// Copy the three prepared databases from home to the other nodes after success;
// keep each node's key and signing state. Discard the private copy on error.
func Prepare(home string, nodeHomes []string, start time.Time) (result Result, err error) {
	stage := "validate node homes"
	defer func() {
		// Comet and SDK database APIs still panic on some corrupt on-disk records.
		if recover() != nil {
			result = Result{}
			err = fmt.Errorf("%s: Comet or Cosmos SDK rejected the on-disk state", stage)
		}
	}()

	homes, signers, err := loadSigners(home, nodeHomes)
	if err != nil {
		return Result{}, err
	}
	data := filepath.Join(homes[0], "data")
	for _, name := range []string{"state.db", "application.db", "blockstore.db"} {
		if err := checkDatabase(filepath.Join(data, name)); err != nil {
			return Result{}, err
		}
	}

	stage = "read canonical Comet state"
	stateDB, err := cmtdb.NewDB("state", cmtdb.GoLevelDBBackend, data)
	if err != nil {
		return Result{}, fmt.Errorf("open Comet state DB: %w", err)
	}
	defer func() {
		if closeErr := stateDB.Close(); closeErr != nil {
			result = Result{}
			err = errors.Join(err, fmt.Errorf("close Comet state DB: %w", closeErr))
		}
	}()
	source, err := loadSourceState(stateDB)
	if err != nil {
		return Result{}, err
	}
	if err := verifySourceValidators(source, signers); err != nil {
		return Result{}, err
	}
	if source.ConsensusParams.ABCI.VoteExtensionsEnabled(source.LastBlockHeight + 1) {
		return Result{}, errors.New("synthetic anchor does not support enabled vote extensions")
	}
	for i, dir := range homes {
		if err := checkGenesis(filepath.Join(dir, "config", "genesis.json"), source.InitialHeight); err != nil {
			return Result{}, fmt.Errorf("node%d genesis: %w", i, err)
		}
	}
	if err := verifySourceBlock(data, source); err != nil {
		return Result{}, err
	}
	anchorTime, first, err := selectTimes(source.LastBlockTime, start)
	if err != nil {
		return Result{}, err
	}

	stage = "take over XRPL application state"
	appHash, operators, err := prepareApp(data, source, signers, anchorTime)
	if err != nil {
		return Result{}, err
	}
	stage = "seed synthetic Comet anchor"
	if err := seedConsensus(data, cmstate.NewStore(stateDB, cmstate.StoreOptions{}), source, signers, appHash, anchorTime, first); err != nil {
		return Result{}, err
	}
	return Result{Height: source.LastBlockHeight, FirstTime: first, AppHash: hex.EncodeToString(source.AppHash), Operators: operators}, nil
}

func loadSigners(home string, nodeHomes []string) ([]string, []localSigner, error) {
	if len(nodeHomes) != validatorCount {
		return nil, nil, fmt.Errorf("rehearsal requires exactly %d validator homes", validatorCount)
	}
	canonicalHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve source home: %w", err)
	}
	canonicalHome, err = filepath.Abs(canonicalHome)
	if err != nil {
		return nil, nil, err
	}
	homes := make([]string, validatorCount)
	signers := make([]localSigner, validatorCount)
	seen := make(map[string]bool, validatorCount)
	for i, path := range nodeHomes {
		dir, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve node%d home: %w", i, err)
		}
		dir, err = filepath.Abs(dir)
		if err != nil {
			return nil, nil, err
		}
		if i == 0 && dir != canonicalHome {
			return nil, nil, errors.New("node0 is not the source home")
		}
		for _, prior := range homes[:i] {
			if dir == prior {
				return nil, nil, fmt.Errorf("node%d shares a validator home", i)
			}
		}
		homes[i] = dir
		for _, subdir := range []string{"config", "data"} {
			if err := checkDirectory(filepath.Join(dir, subdir)); err != nil {
				return nil, nil, fmt.Errorf("node%d: %w", i, err)
			}
		}
		signer, err := loadSigner(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("node%d: %w", i, err)
		}
		address := string(signer.pub.Address())
		if seen[address] {
			return nil, nil, fmt.Errorf("node%d shares a validator key", i)
		}
		seen[address] = true
		signers[i] = signer
	}
	return homes, signers, nil
}

func loadSigner(home string) (localSigner, error) {
	keyPath := filepath.Join(home, "config", "priv_validator_key.json")
	body, err := readRegularFile(keyPath)
	if err != nil {
		return localSigner{}, err
	}
	var key privval.FilePVKey
	if err := cmtjson.Unmarshal(body, &key); err != nil {
		return localSigner{}, errors.New("invalid priv_validator_key.json")
	}
	priv, privOK := key.PrivKey.(cmted25519.PrivKey)
	pub, pubOK := key.PubKey.(cmted25519.PubKey)
	if !privOK || !pubOK || len(priv) != ed25519.PrivateKeySize || len(pub) != ed25519.PublicKeySize ||
		!ed25519.PrivateKey(priv).Equal(ed25519.NewKeyFromSeed(priv[:ed25519.SeedSize])) || !pub.Equals(priv.PubKey()) || !bytes.Equal(key.Address, pub.Address()) {
		return localSigner{}, errors.New("priv_validator_key.json must contain a consistent Ed25519 key")
	}
	statePath := filepath.Join(home, "data", "priv_validator_state.json")
	body, err = readRegularFile(statePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return localSigner{}, err
	}
	if err == nil {
		var state privval.FilePVLastSignState
		if err := cmtjson.Unmarshal(body, &state); err != nil {
			return localSigner{}, errors.New("invalid priv_validator_state.json")
		}
		if state.Height != 0 || state.Round != 0 || state.Step != 0 || len(state.Signature) != 0 || len(state.SignBytes) != 0 {
			return localSigner{}, errors.New("rehearsal requires an unused validator key with fresh signing state")
		}
	}
	return localSigner{key: priv, pub: pub, statePath: statePath}, nil
}

func selectTimes(source, start time.Time) (anchorTime, first time.Time, err error) {
	anchorTime = source.Add(time.Second).UTC()
	if start.IsZero() {
		start = source.Add(2 * time.Second)
	}
	first = start.UTC()
	if !first.After(anchorTime) || first.Year() > 9999 {
		return time.Time{}, time.Time{}, fmt.Errorf("first block time must follow the synthetic anchor at %s and fit RFC3339", anchorTime.Format(time.RFC3339Nano))
	}
	return anchorTime, first, nil
}

func checkGenesis(path string, initialHeight int64) error {
	body, err := readRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	genesis, err := cmttypes.GenesisDocFromJSON(body)
	if err != nil {
		return fmt.Errorf("decode genesis: %w", err)
	}
	if genesis.ChainID != chainID || genesis.InitialHeight != initialHeight {
		return fmt.Errorf("genesis must have chain ID %s and initial height %d", chainID, initialHeight)
	}
	return nil
}

func checkDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a private directory at %s", path)
	}
	return nil
}

func checkDatabase(path string) error {
	if err := checkDirectory(path); err != nil {
		return err
	}
	return filepath.WalkDir(path, func(entryPath string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("non-regular entry in private database: %s", entryPath)
		}
		return nil
	})
}

func readRegularFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file at %s", path)
	}
	return os.ReadFile(path)
}

func validSourceHeight(height int64) bool {
	return height > 0 && height <= math.MaxInt64-3
}
