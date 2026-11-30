package anchor

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	"cosmossdk.io/store/metrics"
	"cosmossdk.io/store/rootmulti"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmstate "github.com/cometbft/cometbft/state"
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
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	slashing "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
)

const (
	powerReduction = 1_000_000
	poaDenom       = "poa"
	accountPrefix  = "ethm"
)

func prepareApp(dataDir string, source *cmstate.State, signers []localSigner, anchorTime time.Time) (hash []byte, operators []string, err error) {
	db, err := appdb.NewDB("application", appdb.GoLevelDBBackend, dataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("open application DB: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close application DB: %w", closeErr))
		}
	}()

	height := source.LastBlockHeight
	if version := rootmulti.GetLatestVersion(db); version != height {
		return nil, nil, fmt.Errorf("application height %d does not match Comet height %d", version, height)
	}
	logger := log.NewNopLogger()
	rs := rootmulti.NewStore(db, logger, metrics.NewNoOpMetrics())
	commit, err := rs.GetCommitInfo(height)
	if err != nil {
		return nil, nil, fmt.Errorf("read canonical application commit: %w", err)
	}
	if commit.Version != height || !bytes.Equal(commit.Hash(), source.AppHash) {
		return nil, nil, errors.New("application and Comet canonical app hashes differ")
	}
	keys := make(map[string]*storetypes.KVStoreKey, len(commit.StoreInfos))
	for _, info := range commit.StoreInfos {
		if info.Name == "" || keys[info.Name] != nil || info.CommitId.Version != height {
			return nil, nil, fmt.Errorf("invalid IAVL store at application height %d: %q", height, info.Name)
		}
		key := storetypes.NewKVStoreKey(info.Name)
		keys[info.Name] = key
		rs.MountStoreWithDB(key, storetypes.StoreTypeIAVL, nil)
	}
	for _, name := range []string{authtypes.StoreKey, banktypes.StoreKey, staking.StoreKey, slashing.StoreKey, upgradetypes.StoreKey, "gov"} {
		if keys[name] == nil {
			return nil, nil, fmt.Errorf("missing required XRPL application store %q", name)
		}
	}
	if err := rs.LoadLatestVersion(); err != nil {
		return nil, nil, fmt.Errorf("load canonical application stores: %w", err)
	}

	registry := codectypes.NewInterfaceRegistry()
	std.RegisterInterfaces(registry)
	authtypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)
	accCodec := addresscodec.NewBech32Codec(accountPrefix)
	valCodec := addresscodec.NewBech32Codec(accountPrefix + "valoper")
	consCodec := addresscodec.NewBech32Codec(accountPrefix + "valcons")
	authority, err := accCodec.BytesToString(authtypes.NewModuleAddress("gov"))
	if err != nil {
		return nil, nil, fmt.Errorf("encode governance module address: %w", err)
	}
	ak := authkeeper.NewAccountKeeper(cdc, runtime.NewKVStoreService(keys[authtypes.StoreKey]), authtypes.ProtoBaseAccount,
		map[string][]string{staking.BondedPoolName: nil, staking.NotBondedPoolName: nil}, accCodec, accountPrefix, authority)
	bk := bankkeeper.NewBaseKeeper(cdc, runtime.NewKVStoreService(keys[banktypes.StoreKey]), ak, nil, authority, logger)
	sk := stakingkeeper.NewKeeper(cdc, runtime.NewKVStoreService(keys[staking.StoreKey]), ak, bk, authority, valCodec, consCodec)
	slashingKeeper := slashingkeeper.NewKeeper(cdc, nil, runtime.NewKVStoreService(keys[slashing.StoreKey]), sk, authority)

	cache := rs.CacheMultiStore()
	header := cmtproto.Header{ChainID: source.ChainID, Height: height + 1, Time: anchorTime}
	ctx := sdk.NewContext(cache, header, false, logger)
	if err := checkUpgradePlan(ctx.KVStore(keys[upgradetypes.StoreKey]), header.Height); err != nil {
		return nil, nil, err
	}
	for _, name := range []string{staking.BondedPoolName, staking.NotBondedPoolName} {
		account, ok := ak.GetAccount(ctx, ak.GetModuleAddress(name)).(sdk.ModuleAccountI)
		if !ok || account.GetName() != name {
			return nil, nil, fmt.Errorf("missing staking module account %q", name)
		}
	}

	stakingStore := ctx.KVStore(keys[staking.StoreKey])
	slashingStore := ctx.KVStore(keys[slashing.StoreKey])
	operators, err = replaceValidators(ctx, source, signers, sk, slashingKeeper, stakingStore, slashingStore)
	if err != nil {
		return nil, nil, err
	}
	cache.Write()
	rs.SetCommitHeader(header)
	id := rs.Commit()
	if id.Version != header.Height || len(id.Hash) != sha256.Size {
		return nil, nil, errors.New("unexpected application commit for synthetic anchor")
	}
	return id.Hash, operators, nil
}

func checkUpgradePlan(store storetypes.KVStore, anchorHeight int64) error {
	data := store.Get(upgradetypes.PlanKey())
	if data == nil {
		return nil
	}
	var plan upgradetypes.Plan
	if err := plan.Unmarshal(data); err != nil {
		return fmt.Errorf("decode pending software upgrade: %w", err)
	}
	if plan.Height <= anchorHeight {
		return fmt.Errorf("pending software upgrade %q at height %d would be skipped by the synthetic anchor", plan.Name, plan.Height)
	}
	return nil
}

func replaceValidators(ctx sdk.Context, source *cmstate.State, signers []localSigner, sk *stakingkeeper.Keeper, slashingKeeper slashingkeeper.Keeper, stake, slash storetypes.KVStore) ([]string, error) {
	params, err := sk.GetParams(ctx)
	if err != nil {
		return nil, fmt.Errorf("read source staking parameters: %w", err)
	}
	reduction := math.NewInt(powerReduction)
	if params.BondDenom != poaDenom {
		return nil, fmt.Errorf("source bond denomination is %q, expected XRPL testnet denomination %q", params.BondDenom, poaDenom)
	}
	if sdkReduction := sk.PowerReduction(ctx); !sdkReduction.Equal(reduction) {
		return nil, fmt.Errorf("SDK staking power reduction is %s, expected %s", sdkReduction, reduction)
	}
	if source.NextValidators.Size() < validatorCount || uint64(source.NextValidators.Size()) > uint64(params.MaxValidators) {
		return nil, errors.New("source staking validator count does not match the supported XRPL PoA shape")
	}

	bonded, err := verifyAppValidators(ctx, source, sk, stake, reduction)
	if err != nil {
		return nil, err
	}
	for i, signer := range signers {
		address := sdk.ConsAddress(signer.pub.Address())
		hasBitmap, err := hasPrefix(slash, slashing.ValidatorMissedBlockBitmapPrefixKey(address))
		if err != nil {
			return nil, fmt.Errorf("check node%d slashing bitmap: %w", i, err)
		}
		if stake.Has(staking.GetValidatorByConsAddrKey(address)) || slash.Has(slashing.ValidatorSigningInfoKey(address)) ||
			slash.Has(slashing.AddrPubkeyRelationKey(address)) || hasBitmap {
			return nil, fmt.Errorf("node%d validator address is already in application indexes", i)
		}
	}

	params.MaxValidators = validatorCount
	if err := sk.SetParams(ctx, params); err != nil {
		return nil, fmt.Errorf("set local maximum validator count: %w", err)
	}
	updates, err := sk.ApplyAndReturnValidatorSetUpdates(ctx)
	if err != nil {
		return nil, fmt.Errorf("apply staking validator removals: %w", err)
	}
	if len(updates) != len(bonded)-validatorCount {
		return nil, errors.New("staking returned an unexpected number of validator removals")
	}
	for _, update := range updates {
		if update.Power != 0 {
			return nil, errors.New("staking selected a validator outside the canonical bonded set")
		}
	}
	if err := sk.SetValidatorUpdates(ctx, nil); err != nil {
		return nil, fmt.Errorf("clear consumed staking validator updates: %w", err)
	}

	retained, err := sk.GetLastValidators(ctx)
	if err != nil {
		return nil, fmt.Errorf("load retained staking validators: %w", err)
	}
	total, err := sk.GetLastTotalPower(ctx)
	if err != nil {
		return nil, fmt.Errorf("read retained staking total power: %w", err)
	}
	if len(retained) != validatorCount || !total.Equal(math.NewInt(validatorCount*poaVotingPower)) {
		return nil, errors.New("staking did not retain four validators of power one")
	}
	operators := make([]string, validatorCount)
	for i, val := range retained {
		if !bonded[val.OperatorAddress] || !val.IsBonded() || val.Jailed || val.ConsensusPower(reduction) != poaVotingPower {
			return nil, fmt.Errorf("retained staking validator %s is not a source power-one bonded validator", val.OperatorAddress)
		}
		if err := rekeyValidator(ctx, sk, slashingKeeper, stake, slash, val, signers[i]); err != nil {
			return nil, fmt.Errorf("rekey source operator %s for node%d: %w", val.OperatorAddress, i, err)
		}
		operators[i] = val.OperatorAddress
	}
	return operators, nil
}

func verifyAppValidators(ctx sdk.Context, source *cmstate.State, sk *stakingkeeper.Keeper, stake storetypes.KVStore, reduction math.Int) (map[string]bool, error) {
	set := source.NextValidators // The SDK's EndBlock(H) updates take effect in Comet at H+2.
	bonded := make(map[string]bool, set.Size())
	seen := make(map[string]bool, set.Size())
	var verifyErr error
	err := sk.IterateLastValidatorPowers(ctx, func(operator sdk.ValAddress, power int64) bool {
		verifyErr = func() error {
			val, err := sk.GetValidator(ctx, operator)
			if err != nil {
				return err
			}
			decoded, err := sk.ValidatorAddressCodec().StringToBytes(val.OperatorAddress)
			if err != nil || !bytes.Equal(decoded, operator) || bonded[val.OperatorAddress] {
				return errors.New("invalid or duplicate staking operator index")
			}
			if !val.IsBonded() || val.Jailed || val.Tokens.IsNil() || !val.Tokens.Equal(reduction) || power != poaVotingPower {
				return fmt.Errorf("staking validator %s is not a power-one XRPL PoA validator", val.OperatorAddress)
			}
			pub, err := val.ConsPubKey()
			if err != nil {
				return err
			}
			address := sdk.ConsAddress(pub.Address())
			_, comet := set.GetByAddress(address)
			if comet == nil || seen[string(address)] || !bytes.Equal(pub.Bytes(), comet.PubKey.Bytes()) {
				return fmt.Errorf("staking validator %s has no matching Comet consensus key", val.OperatorAddress)
			}
			if !bytes.Equal(stake.Get(staking.GetValidatorByConsAddrKey(address)), operator) ||
				!bytes.Equal(stake.Get(staking.GetValidatorsByPowerIndexKey(val, reduction, sk.ValidatorAddressCodec())), operator) {
				return fmt.Errorf("staking validator %s has inconsistent consensus or power indexes", val.OperatorAddress)
			}
			bonded[val.OperatorAddress] = true
			seen[string(address)] = true
			return nil
		}()
		return verifyErr != nil
	})
	if err = errors.Join(err, verifyErr); err != nil {
		return nil, fmt.Errorf("verify canonical staking validators: %w", err)
	}
	total, err := sk.GetLastTotalPower(ctx)
	if err != nil {
		return nil, fmt.Errorf("read canonical staking total power: %w", err)
	}
	if len(bonded) != set.Size() || !total.Equal(math.NewInt(int64(set.Size())*poaVotingPower)) {
		return nil, errors.New("canonical staking and Comet validator count or total power differ")
	}
	return bonded, nil
}

func rekeyValidator(ctx sdk.Context, sk *stakingkeeper.Keeper, slashingKeeper slashingkeeper.Keeper, stake, slash storetypes.KVStore, val staking.Validator, signer localSigner) error {
	oldPub, err := val.ConsPubKey()
	if err != nil {
		return err
	}
	oldAddr := sdk.ConsAddress(oldPub.Address())
	oldRelation, err := slashingKeeper.GetPubkey(ctx, oldPub.Address())
	if err != nil {
		return fmt.Errorf("read source slashing public key: %w", err)
	}
	if !oldPub.Equals(oldRelation) {
		return errors.New("source slashing public key does not match staking")
	}
	si, err := slashingKeeper.GetValidatorSigningInfo(ctx, oldAddr)
	if err != nil {
		return fmt.Errorf("read source slashing signing info: %w", err)
	}
	oldRecorded, err := sk.ConsensusAddressCodec().StringToBytes(si.Address)
	if err != nil || !bytes.Equal(oldRecorded, oldAddr) {
		return errors.New("source slashing signing info has an incorrect consensus address")
	}

	pub := &ed25519.PubKey{Key: signer.pub.Bytes()}
	newAddr := sdk.ConsAddress(pub.Address())
	val.ConsensusPubkey, err = codectypes.NewAnyWithValue(pub)
	if err != nil {
		return err
	}
	si.Address, err = sk.ConsensusAddressCodec().BytesToString(newAddr)
	if err != nil {
		return err
	}
	if err := sk.SetValidator(ctx, val); err != nil {
		return err
	}
	if err := sk.SetValidatorByConsAddr(ctx, val); err != nil {
		return err
	}
	if err := slashingKeeper.AddPubkey(ctx, pub); err != nil {
		return err
	}
	if err := slashingKeeper.SetValidatorSigningInfo(ctx, newAddr, si); err != nil {
		return err
	}
	if err := moveBitmap(slash, oldAddr, newAddr); err != nil {
		return err
	}
	stake.Delete(staking.GetValidatorByConsAddrKey(oldAddr))
	slash.Delete(slashing.ValidatorSigningInfoKey(oldAddr))
	slash.Delete(slashing.AddrPubkeyRelationKey(oldAddr))
	return nil
}

func hasPrefix(store storetypes.KVStore, prefix []byte) (bool, error) {
	it := store.Iterator(prefix, storetypes.PrefixEndBytes(prefix))
	valid := it.Valid()
	return valid, it.Close()
}

func moveBitmap(store storetypes.KVStore, oldAddr, newAddr sdk.ConsAddress) error {
	oldPrefix := slashing.ValidatorMissedBlockBitmapPrefixKey(oldAddr)
	newPrefix := slashing.ValidatorMissedBlockBitmapPrefixKey(newAddr)
	it := store.Iterator(oldPrefix, storetypes.PrefixEndBytes(oldPrefix))
	type chunk struct{ key, value []byte }
	var chunks []chunk
	for ; it.Valid(); it.Next() {
		chunks = append(chunks, chunk{bytes.Clone(it.Key()), bytes.Clone(it.Value())})
	}
	if err := it.Close(); err != nil {
		return fmt.Errorf("read source slashing bitmap: %w", err)
	}
	for _, c := range chunks {
		key := bytes.Clone(c.key)
		copy(key, newPrefix)
		store.Set(key, c.value)
		store.Delete(c.key)
	}
	return nil
}
