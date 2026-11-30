package anchor

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	"cosmossdk.io/store/metrics"
	"cosmossdk.io/store/rootmulti"
	storetypes "cosmossdk.io/store/types"
	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmstate "github.com/cometbft/cometbft/state"
	cmttypes "github.com/cometbft/cometbft/types"
	appdb "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/std"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	slashing "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
)

func TestPrepareAppRetainsOperatorsAndProposals(t *testing.T) {
	data := t.TempDir()
	logger := log.NewNopLogger()
	registry := codectypes.NewInterfaceRegistry()
	std.RegisterInterfaces(registry)
	authtypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)
	acc := addresscodec.NewBech32Codec("ethm")
	val := addresscodec.NewBech32Codec("ethmvaloper")
	cons := addresscodec.NewBech32Codec("ethmvalcons")
	authority, err := acc.BytesToString(authtypes.NewModuleAddress("gov"))
	if err != nil {
		t.Fatal(err)
	}
	keys := make(map[string]*storetypes.KVStoreKey)
	for _, name := range []string{"acc", "bank", "staking", "slashing", "upgrade", "gov"} {
		keys[name] = storetypes.NewKVStoreKey(name)
	}
	open := func() (*rootmulti.Store, appdb.DB) {
		t.Helper()
		db, err := appdb.NewDB("application", appdb.GoLevelDBBackend, data)
		if err != nil {
			t.Fatal(err)
		}
		rs := rootmulti.NewStore(db, logger, metrics.NewNoOpMetrics())
		for _, key := range keys {
			rs.MountStoreWithDB(key, storetypes.StoreTypeIAVL, nil)
		}
		if err := rs.LoadLatestVersion(); err != nil {
			t.Fatal(err)
		}
		return rs, db
	}
	ak := authkeeper.NewAccountKeeper(cdc, runtime.NewKVStoreService(keys["acc"]), authtypes.ProtoBaseAccount,
		map[string][]string{staking.BondedPoolName: {authtypes.Minter}, staking.NotBondedPoolName: nil}, acc, "ethm", authority)
	bk := bankkeeper.NewBaseKeeper(cdc, runtime.NewKVStoreService(keys["bank"]), ak, nil, authority, logger)
	sk := stakingkeeper.NewKeeper(cdc, runtime.NewKVStoreService(keys["staking"]), ak, bk, authority, val, cons)
	slashingKeeper := slashingkeeper.NewKeeper(cdc, nil, runtime.NewKVStoreService(keys["slashing"]), sk, authority)
	rs, db := open()
	clock := time.Date(2026, 3, 12, 5, 12, 20, 123, time.UTC)
	ctx := sdk.NewContext(rs, cmtproto.Header{ChainID: chainID, Height: 1, Time: clock}, false, logger)
	ak.SetModuleAccount(ctx, authtypes.NewEmptyModuleAccount(staking.BondedPoolName, authtypes.Minter))
	unbonded := authtypes.NewEmptyModuleAccount(staking.NotBondedPoolName)
	if err := unbonded.SetAccountNumber(1); err != nil {
		t.Fatal(err)
	}
	ak.SetModuleAccount(ctx, unbonded)
	if err := bk.MintCoins(ctx, staking.BondedPoolName, sdk.NewCoins(sdk.NewInt64Coin("poa", 5_000_000))); err != nil {
		t.Fatal(err)
	}
	params := staking.DefaultParams()
	params.BondDenom = "poa"
	if err := sk.SetParams(ctx, params); err != nil {
		t.Fatal(err)
	}
	if err := sk.SetLastTotalPower(ctx, math.NewInt(5)); err != nil {
		t.Fatal(err)
	}
	oldKeys := make(map[string]sdk.ConsAddress)
	sourceValidators := make([]*cmttypes.Validator, 5)
	for i := range sourceValidators {
		addr := sdk.ValAddress(bytes.Repeat([]byte{byte(i + 1)}, 20))
		operator, err := val.BytesToString(addr)
		if err != nil {
			t.Fatal(err)
		}
		pub := cmted25519.GenPrivKey().PubKey()
		sdkPub := &ed25519.PubKey{Key: pub.Bytes()}
		validator, err := staking.NewValidator(operator, sdkPub, staking.Description{})
		if err != nil {
			t.Fatal(err)
		}
		validator.Tokens = math.NewInt(1_000_000)
		validator.DelegatorShares = math.LegacyNewDec(1_000_000)
		validator.Status = staking.Bonded
		consAddr := sdk.ConsAddress(pub.Address())
		consStr, err := cons.BytesToString(consAddr)
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range []func() error{
			func() error { return sk.SetValidator(ctx, validator) },
			func() error { return sk.SetValidatorByConsAddr(ctx, validator) },
			func() error { return sk.SetValidatorByPowerIndex(ctx, validator) },
			func() error { return sk.SetLastValidatorPower(ctx, addr, 1) },
			func() error { return slashingKeeper.AddPubkey(ctx, sdkPub) },
			func() error {
				return slashingKeeper.SetValidatorSigningInfo(ctx, consAddr, slashing.ValidatorSigningInfo{Address: consStr, IndexOffset: 12, MissedBlocksCounter: 1})
			},
			func() error { return slashingKeeper.SetMissedBlockBitmapValue(ctx, consAddr, 7, true) },
		} {
			if err := action(); err != nil {
				t.Fatal(err)
			}
		}
		oldKeys[operator] = consAddr
		sourceValidators[i] = cmttypes.NewValidator(pub, 1)
	}
	proposal := &govtypes.Proposal{Id: 42, Status: govtypes.StatusVotingPeriod, Title: "Source proposal"}
	proposalRaw, err := proposal.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	proposalKey := []byte{0, 0, 0, 0, 0, 0, 0, 0, 42}
	ctx.KVStore(keys["gov"]).Set(proposalKey, proposalRaw)
	canonical := rs.Commit()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	source := cmstate.State{ChainID: chainID, LastBlockHeight: 1, AppHash: canonical.Hash, NextValidators: cmttypes.NewValidatorSet(sourceValidators)}
	signers := make([]localSigner, 4)
	for i := range signers {
		key := cmted25519.GenPrivKey()
		signers[i] = localSigner{key: key, pub: key.PubKey().(cmted25519.PubKey), statePath: filepath.Join(data, "unused")}
	}
	hash, operators, err := prepareApp(data, &source, signers, clock.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(operators) != 4 || bytes.Equal(hash, canonical.Hash) {
		t.Fatalf("unexpected takeover result: %v, hash %x", operators, hash)
	}
	rs, db = open()
	t.Cleanup(func() { _ = db.Close() })
	ctx = sdk.NewContext(rs, cmtproto.Header{ChainID: chainID, Height: 2, Time: clock.Add(time.Second)}, false, logger)
	if got := rs.LastCommitID(); got.Version != 2 || !bytes.Equal(got.Hash, hash) {
		t.Fatalf("wrong persisted application commit: %v", got)
	}
	if got := ctx.KVStore(keys["gov"]).Get(proposalKey); !bytes.Equal(got, proposalRaw) {
		t.Fatal("source governance proposal changed")
	}
	for _, pool := range []struct {
		name string
		want int64
	}{{staking.BondedPoolName, 4_000_000}, {staking.NotBondedPoolName, 1_000_000}} {
		if got := bk.GetBalance(ctx, ak.GetModuleAddress(pool.name), "poa"); !got.Amount.Equal(math.NewInt(pool.want)) {
			t.Fatalf("%s balance = %s, want %d poa", pool.name, got, pool.want)
		}
	}
	for i, operator := range operators {
		oldAddr, prior := oldKeys[operator]
		if !prior {
			t.Fatalf("node%d got invented or duplicate staking operator %v", i, operator)
		}
		delete(oldKeys, operator)
		newAddr := sdk.ConsAddress(signers[i].pub.Address())
		validator, err := sk.GetValidatorByConsAddr(ctx, newAddr)
		if err != nil || validator.OperatorAddress != operator || !validator.IsBonded() {
			t.Fatalf("node%d consensus index does not resolve to its bonded source operator: %v", i, err)
		}
		if _, err := sk.GetValidatorByConsAddr(ctx, oldAddr); err == nil || slashingKeeper.HasValidatorSigningInfo(ctx, oldAddr) {
			t.Fatalf("node%d retained stale live indexes at %X", i, oldAddr)
		}
		si, err := slashingKeeper.GetValidatorSigningInfo(ctx, newAddr)
		if err != nil || si.IndexOffset != 12 || si.MissedBlocksCounter != 1 {
			t.Fatalf("node%d signing history was not moved: %v %v", i, si, err)
		}
		if missed, err := slashingKeeper.GetMissedBlockBitmapValue(ctx, newAddr, 7); err != nil || !missed {
			t.Fatalf("node%d missed-block bitmap was not moved: %v, %v", i, missed, err)
		}
	}
	for _, oldAddr := range oldKeys {
		validator, err := sk.GetValidatorByConsAddr(ctx, oldAddr)
		if err != nil || !validator.IsUnbonding() {
			t.Fatalf("removed validator did not become unbonding: %v", err)
		}
	}
}
