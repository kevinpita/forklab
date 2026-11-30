package clock

import (
	"bufio"
	"bytes"
	"context"
	stded25519 "crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cometbft/cometbft/crypto/ed25519"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/libs/protoio"
	"github.com/cometbft/cometbft/privval"
	privvalproto "github.com/cometbft/cometbft/proto/tendermint/privval"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cometbft/cometbft/types"
)

const (
	chainID        = "xrplevm_1449000-1"
	validatorCount = 4
	manifestName   = "rehearsal.json"

	// CometBFT 0.38 FilePV step values used in priv_validator_state.json.
	stepProposal  = 1
	stepPrevote   = 2
	stepPrecommit = 3
)

// Serve signs for the four staged local validators until ctx is canceled. The optional
// readiness callback runs after the signer owns and validates its persistent state.
func Serve(ctx context.Context, labDir string, nodeHomes []string, ready func() error) error {
	if len(nodeHomes) != validatorCount {
		return errors.New("expected four node homes")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	lab, err := existingLocalDir(labDir)
	if err != nil {
		return err
	}
	config, err := loadSettings(lab)
	if err != nil {
		return err
	}

	var homes [validatorCount]string
	for i, path := range nodeHomes {
		home, err := existingLocalDir(path)
		if err != nil {
			return err
		}
		if filepath.Dir(home) != lab {
			return fmt.Errorf("node home %s must be a direct child of rehearsal lab %s", home, lab)
		}
		for _, part := range []string{"config", "data"} {
			if err := checkLocalDir(filepath.Join(home, part)); err != nil {
				return err
			}
		}
		homes[i] = home
	}
	if err := ensureSocketDir(); err != nil {
		return err
	}
	clock, err := openHistory(filepath.Join(homes[0], "data", historyName), config, cancel)
	if err != nil {
		return err
	}
	defer func() { _ = clock.file.Close() }()

	var validators [validatorCount]*signer
	for i, home := range homes {
		validator, err := loadSigner(home, config.Addresses[i], clock)
		if err != nil {
			return fmt.Errorf("node %d signer: %w", i, err)
		}
		validators[i] = validator
		defer func() { _ = validator.dataDir.Close() }()
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := clock.initHeader(validators[0].dataDir); err != nil {
		return fmt.Errorf("persist rehearsal clock header: %w", err)
	}
	if ready != nil {
		if err := ready(); err != nil {
			return fmt.Errorf("signal signer readiness: %w", err)
		}
	}
	var workers sync.WaitGroup
	for i, validator := range validators {
		workers.Add(1)
		go func() {
			defer workers.Done()
			serveNode(ctx, socketPath(homes[i]), validator)
		}()
	}
	workers.Wait()
	if errors.Is(context.Cause(ctx), context.Canceled) {
		return nil
	}
	return context.Cause(ctx)
}

func existingLocalDir(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty rehearsal path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	home, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return home, checkLocalDir(home)
}

func checkLocalDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !owned(info) {
		return fmt.Errorf("%s must be a rehearsal directory owned and writable only by the lab user", path)
	}
	return nil
}

func readLocal(path string, forbidden os.FileMode) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&forbidden != 0 || !owned(info) {
		return nil, fmt.Errorf("unexpected owner, permissions or file type for %s", path)
	}
	return os.ReadFile(path)
}

func loadSettings(lab string) (Settings, error) {
	path := filepath.Join(lab, manifestName)
	data, err := readLocal(path, 0o022)
	if err != nil {
		return Settings{}, err
	}
	var config Settings
	if err := json.Unmarshal(data, &config); err != nil {
		return Settings{}, fmt.Errorf("read %s: %w", path, err)
	}
	if config.ChainID != chainID || config.FirstHeight < 2 || config.FirstTime.IsZero() || config.FirstTime.Year() < 1 || config.Rate < 1 || config.Rate > 1000 {
		return Settings{}, fmt.Errorf("invalid XRPL EVM testnet rehearsal clock settings in %s", path)
	}
	config.FirstTime = config.FirstTime.UTC()
	for i, address := range config.Addresses {
		decoded, err := hex.DecodeString(address)
		if err != nil || len(decoded) != 20 {
			return Settings{}, fmt.Errorf("invalid validator %d address in %s", i, path)
		}
		config.Addresses[i] = hex.EncodeToString(decoded)
		for _, previous := range config.Addresses[:i] {
			if previous == config.Addresses[i] {
				return Settings{}, fmt.Errorf("duplicate validator address in %s", path)
			}
		}
	}
	return config, nil
}

type signer struct {
	*privval.FilePV
	clock   *clockHistory
	dataDir *os.File
}

var _ types.PrivValidator = (*signer)(nil)

func loadSigner(home, address string, clock *clockHistory) (*signer, error) {
	keyPath := filepath.Join(home, "config", "priv_validator_key.json")
	keyData, err := readLocal(keyPath, 0o077)
	if err != nil {
		return nil, err
	}
	var key privval.FilePVKey
	if err := cmtjson.Unmarshal(keyData, &key); err != nil {
		return nil, fmt.Errorf("read %s: %w", keyPath, err)
	}
	private, ok := key.PrivKey.(ed25519.PrivKey)
	public, pubOK := key.PubKey.(ed25519.PubKey)
	if !ok || len(private) != ed25519.PrivateKeySize || !pubOK || !bytes.Equal(private, stded25519.NewKeyFromSeed(private[:stded25519.SeedSize])) ||
		!bytes.Equal(private[stded25519.SeedSize:], public) || !bytes.Equal(public.Address(), key.Address) ||
		hex.EncodeToString(key.Address) != address {
		return nil, fmt.Errorf("validator key %s does not match the staged local validator", keyPath)
	}

	dataPath := filepath.Join(home, "data")
	statePath := filepath.Join(dataPath, "priv_validator_state.json")
	stateData, err := readLocal(statePath, 0o022)
	if err != nil {
		return nil, err
	}
	pv := privval.NewFilePV(private, keyPath, statePath)
	if err := cmtjson.Unmarshal(stateData, &pv.LastSignState); err != nil {
		return nil, fmt.Errorf("read %s: %w", statePath, err)
	}
	if err := validateSignState(pv, clock); err != nil {
		return nil, fmt.Errorf("%s: %w", statePath, err)
	}
	dataDir, err := os.Open(dataPath)
	if err != nil {
		return nil, err
	}
	if err := dataDir.Sync(); err != nil {
		_ = dataDir.Close()
		return nil, err
	}
	return &signer{FilePV: pv, clock: clock, dataDir: dataDir}, nil
}

func validateSignState(pv *privval.FilePV, clock *clockHistory) error {
	state := pv.LastSignState
	if state.Height < clock.config.FirstHeight-1 || state.Round < 0 || len(state.SignBytes) == 0 || !pv.Key.PubKey.VerifySignature(state.SignBytes, state.Signature) {
		return errors.New("invalid local validator signing state")
	}
	switch state.Step {
	case stepProposal:
		var proposal cmtproto.CanonicalProposal
		if !clock.allowsProposal(state.Height) || protoio.UnmarshalDelimited(state.SignBytes, &proposal) != nil || proposal.ChainID != chainID ||
			proposal.Height != state.Height || proposal.Round != int64(state.Round) || proposal.Type != cmtproto.ProposalType {
			return errors.New("proposal signing state does not match the rehearsal clock")
		}
	case stepPrevote, stepPrecommit:
		var vote cmtproto.CanonicalVote
		typ := cmtproto.PrevoteType
		if state.Step == stepPrecommit {
			typ = cmtproto.PrecommitType
		}
		if protoio.UnmarshalDelimited(state.SignBytes, &vote) != nil || vote.ChainID != chainID ||
			vote.Height != state.Height || vote.Round != int64(state.Round) || vote.Type != typ {
			return errors.New("invalid local vote signing state")
		}
		if state.Height == clock.config.FirstHeight-1 {
			if state.Step != stepPrecommit || state.Round != 0 || vote.BlockID == nil || !vote.Timestamp.Equal(clock.config.FirstTime) {
				return errors.New("anchor signature does not match the staged rehearsal")
			}
		} else if state.Height > clock.last().Height || !vote.Timestamp.Equal(clock.times[state.Height-clock.config.FirstHeight]) {
			return errors.New("vote signing state does not match the rehearsal clock history")
		}
	default:
		return errors.New("invalid local validator signing step")
	}
	return nil
}

func (s *signer) SignVote(id string, vote *cmtproto.Vote) error {
	if id != chainID || vote == nil || vote.Round < 0 || (vote.Type != cmtproto.PrevoteType && vote.Type != cmtproto.PrecommitType) ||
		!bytes.Equal(vote.ValidatorAddress, s.Key.Address) || vote.ValidatorIndex < 0 || vote.ValidatorIndex >= validatorCount {
		return errors.New("not a vote for this local rehearsal validator")
	}
	nilBlock := types.ProtoBlockIDIsNil(&vote.BlockID)
	if (!nilBlock && !completeBlockID(&vote.BlockID)) || (len(vote.Extension) > 0 && (vote.Type != cmtproto.PrecommitType || nilBlock)) {
		return errors.New("invalid block ID or vote extension")
	}
	when, err := s.clock.voteTime(vote.Height)
	if err != nil {
		return err
	}
	vote.Timestamp = when
	before := s.LastSignState
	if err := s.FilePV.SignVote(id, vote); err != nil {
		return err
	}
	return s.syncSignState(before)
}

func (s *signer) SignProposal(id string, proposal *cmtproto.Proposal) error {
	if id != chainID || proposal == nil || proposal.Type != cmtproto.ProposalType || proposal.Round < 0 ||
		proposal.PolRound < -1 || proposal.PolRound >= proposal.Round || !s.clock.allowsProposal(proposal.Height) {
		return errors.New("not a proposal for this local rehearsal")
	}
	if !completeBlockID(&proposal.BlockID) {
		return errors.New("invalid proposal block ID")
	}
	before := s.LastSignState
	if err := s.FilePV.SignProposal(id, proposal); err != nil {
		return err
	}
	return s.syncSignState(before)
}

func completeBlockID(id *cmtproto.BlockID) bool {
	return len(id.Hash) == sha256.Size && id.PartSetHeader.Total > 0 && len(id.PartSetHeader.Hash) == sha256.Size
}

func (s *signer) syncSignState(before privval.FilePVLastSignState) error {
	after := s.LastSignState
	if before.Height != after.Height || before.Round != after.Round || before.Step != after.Step {
		if err := s.dataDir.Sync(); err != nil {
			err = fmt.Errorf("persist validator signing state: %w", err)
			s.clock.stop(err)
			return err
		}
	}
	return nil
}

func serveNode(ctx context.Context, path string, signer *signer) {
	dialer := net.Dialer{Timeout: time.Second}
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for ctx.Err() == nil {
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err == nil {
			serveConn(ctx, conn, signer)
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
		}
	}
}

func serveConn(ctx context.Context, conn net.Conn, signer *signer) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() {
		stop()
		_ = conn.Close()
	}()
	reader := protoio.NewDelimitedReader(bufio.NewReader(conn), 10*1024)
	writer := protoio.NewDelimitedWriter(conn)
	for ctx.Err() == nil {
		var request privvalproto.Message
		if _, err := reader.ReadMsg(&request); err != nil || ctx.Err() != nil {
			return
		}
		response, _ := privval.DefaultValidationRequestHandler(signer, request, chainID)
		if response.Sum == nil || conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
			return
		}
		if _, err := writer.WriteMsg(&response); err != nil {
			return
		}
	}
}
