package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kevinpita/forklab/internal/chain"
	"github.com/kevinpita/forklab/internal/genesis"
	"github.com/kevinpita/forklab/internal/memory"
	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/progress"
)

// The fork methods. ForkExport exports the snapshot's state to a genesis
// that every node replays; it is what a Fork without a Method used.
// ForkInPlace has the chain binary rewrite the snapshot's databases.
// ForkRehearsal rewrites the databases offline behind a synthetic anchor.
const (
	ForkExport    = "export"
	ForkInPlace   = "in-place"
	ForkRehearsal = "rehearsal"
)

// ErrNoReplay means the lab has no genesis its nodes could replay.
var ErrNoReplay = errors.New("the lab was forked in place and has no genesis to replay: delete it and create it again")

// InPlace reports whether the lab was forked in place.
func (c Config) InPlace() bool {
	return c.Fork != nil && c.Fork.Method == ForkInPlace
}

// Rehearsal reports whether the lab was created as an offline rehearsal fork.
func (c Config) Rehearsal() bool {
	return c.Fork != nil && c.Fork.Method == ForkRehearsal
}

// CanReplay reports whether the lab has a genesis its nodes can replay on reset.
func (c Config) CanReplay() bool {
	return !c.InPlace() && !c.Rehearsal()
}

// CheckInPlace says why a lab of this shape cannot be forked in place with
// profile p, or returns nil.
func CheckInPlace(p profile.Profile, validators int, runtimeName string) error {
	switch {
	case p.InPlace == nil:
		return fmt.Errorf("profile %s does not declare in_place: forklab does not know a command of this chain's binary that forks a snapshot in place (see docs/profiles.md); use the export method", p.Name)
	case validators > 1 && p.InPlace.AddValidator == "":
		return fmt.Errorf("profile %s declares no in_place.add_validator: a lab forked in place can only have 1 validator, not %d", p.Name, validators)
	case runtimeName == RuntimeDocker:
		return errors.New("a lab forked in place runs its nodes as host processes: the docker runtime is not supported with this method")
	}
	return nil
}

// operatorKey is the lab key that operates node i's validator in a lab
// forked in place. The gov key operates the first, which holds nearly all
// the voting power, so its vote alone passes a proposal.
func operatorKey(i int) string {
	if i == 0 {
		return "gov"
	}
	return fmt.Sprintf("val%d", i)
}

// inPlaceTimeout bounds each wait on the chain while validators are added.
// The start of the node on the snapshot has no bound: it takes as long as
// the state needs.
const inPlaceTimeout = 3 * time.Minute

// forkInPlace turns the node homes into a fork of the snapshot without a
// genesis export. The snapshot is extracted into node0, and the profile's
// in-place command rewrites its databases so that node0 alone controls the
// chain, then runs the node. Once that has committed a block the rewrite is
// on disk. Further validators are added by a governance proposal that the
// gov key passes, and get a copy of node0's data.
func (b *builder) forkInPlace(c *Config) error {
	ctx, home := b.cli.ctx, b.home(0)
	archive, err := b.in.Fork.InPlace(ctx, home)
	if err != nil {
		return err
	}
	c.Fork.Archive = archive
	// A snapshot may come without the file, or with its node's last vote.
	// node0's key has signed nothing yet.
	if err := os.MkdirAll(filepath.Join(home, "data"), 0o755); err != nil {
		return err
	}
	if err := writeZeroValidatorState(filepath.Join(home, "data")); err != nil {
		return err
	}

	if err := b.normalizeGenesis(); err != nil {
		return err
	}

	b.in.Reporter.Emit("lab.inplace", "Forking the snapshot in place", progress.Started)
	args, secret, err := b.inPlaceArgs(c)
	if err != nil {
		return err
	}
	node, err := b.startInPlace(args, secret)
	if err != nil {
		return err
	}
	// On success the node is stopped below, where a failure to stop counts.
	defer func() { _ = node.stop() }()
	rpc, err := chain.New("http://127.0.0.1:"+strconv.Itoa(portIn(b.ports[0], "rpc.laddr")), 0)
	if err != nil {
		return err
	}
	st, err := node.committed(ctx, rpc)
	if err != nil {
		return err
	}
	if st.Network != c.ChainID {
		return fmt.Errorf("the snapshot is of chain %s, not %s: a fork in place keeps the chain ID, so create the lab with --chain-id %s", st.Network, c.ChainID, st.Network)
	}
	_, _ = fmt.Fprintf(b.cli.log, "forked in place at height %d\n", st.LatestHeight)
	b.in.Reporter.Emit("lab.inplace", "Snapshot forked in place", progress.Completed)

	cli := chain.CLI{Bin: b.cli.bin, Home: home, Node: "tcp://127.0.0.1:" + strconv.Itoa(portIn(b.ports[0], "rpc.laddr")), ChainID: c.ChainID, KeyringDir: b.keys(), GasPrices: b.p.GasPrices.String()}
	if len(c.Nodes) > 1 {
		b.in.Reporter.Emit("lab.validators", "Adding validators", progress.Started)
		if err := b.addValidators(ctx, cli, rpc, c); err != nil {
			return fmt.Errorf("add validators: %w", err)
		}
		b.in.Reporter.Emit("lab.validators", "Validators added", progress.Completed)
	}
	// The command sets the gov periods, not the profile: record the chain's.
	params, err := cli.GovParams(ctx)
	if err != nil {
		return err
	}
	c.Profile.Gov = profile.GovDocument{VotingPeriod: params.VotingPeriod, ExpeditedVotingPeriod: params.ExpeditedVotingPeriod}
	if st, err = rpc.Status(ctx); err != nil {
		return err
	}
	c.Fork.Height = st.LatestHeight
	if err := node.stop(); err != nil {
		return err
	}
	for i := 1; i < len(c.Nodes); i++ {
		if err := copyNodeData(home, b.home(i)); err != nil {
			return fmt.Errorf("copy the chain data to %s: %w", c.Nodes[i].Name, err)
		}
	}
	return nil
}

// normalizeGenesis rewrites the genesis that init left in every node home
// into the encoding both genesis parsers accept. The nodes take the state
// from the snapshot, but still read the file for the chain ID, and a chain
// binary may do that with the CometBFT parser, which rejects init's output.
func (b *builder) normalizeGenesis() error {
	for i := range b.in.Validators {
		data, err := os.ReadFile(b.genesisPath(i))
		if err != nil {
			return err
		}
		g, err := genesis.Parse(data)
		if err != nil {
			return fmt.Errorf("%s: %w", b.genesisPath(i), err)
		}
		if data, err = g.Bytes(); err != nil {
			return err
		}
		if err := os.WriteFile(b.genesisPath(i), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// inPlaceArgs expands the profile's in-place command for node0 and
// returns the validator private key it carries, which must not be logged.
func (b *builder) inPlaceArgs(c *Config) (args []string, secret string, err error) {
	home := b.home(0)
	data, err := os.ReadFile(filepath.Join(home, "config", "priv_validator_key.json"))
	if err != nil {
		return nil, "", err
	}
	var key struct {
		PubKey  struct{ Value string } `json:"pub_key"`
		PrivKey struct{ Value string } `json:"priv_key"`
	}
	if err := json.Unmarshal(data, &key); err != nil || key.PubKey.Value == "" || key.PrivKey.Value == "" {
		return nil, "", fmt.Errorf("%s: no consensus key pair", filepath.Join(home, "config", "priv_validator_key.json"))
	}
	operator, err := b.operatorAddress(operatorKey(0))
	if err != nil {
		return nil, "", err
	}
	c.Nodes[0].Operator = operator
	var funded []string
	for _, a := range c.Accounts {
		if a.Name == "gov" || strings.HasPrefix(a.Name, "test") {
			funded = append(funded, a.Address)
		}
	}
	vars := profile.Vars{Version: b.in.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, ChainID: c.ChainID}
	own := strings.NewReplacer(
		"{operator}", operator,
		"{validator_pubkey}", key.PubKey.Value,
		"{validator_privkey}", key.PrivKey.Value,
		"{accounts}", strings.Join(funded, ","),
	)
	for _, t := range b.p.InPlace.Start {
		args = append(args, own.Replace(t.Expand(vars)))
	}
	return append(args, "--home", home), key.PrivKey.Value, nil
}

// operatorAddress is the validator operator address of a lab key.
func (b *builder) operatorAddress(key string) (string, error) {
	res, err := b.cli.run("show operator "+key, "keys", "show", key, "--bech", "val", "--address",
		"--keyring-backend", "test", "--keyring-dir", b.keys(), "--home", b.home(0))
	if err != nil {
		return "", err
	}
	addr := strings.TrimSpace(string(res.stdout))
	if addr == "" {
		return "", fmt.Errorf("show operator %s: keys show printed no address", key)
	}
	return addr, nil
}

type inPlaceNode struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	err     error
	logPath string
}

// startInPlace runs the in-place command with its output in the node's log.
func (b *builder) startInPlace(args []string, secret string) (*inPlaceNode, error) {
	n := &inPlaceNode{exited: make(chan struct{}), logPath: filepath.Join(b.home(0), "node.log")}
	logf, err := os.OpenFile(n.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer func() { _ = logf.Close() }()
	_, _ = fmt.Fprintf(b.cli.log, "$ %s %s\n", filepath.Base(b.cli.bin), strings.ReplaceAll(strings.Join(args, " "), secret, "<validator private key>"))
	n.cmd = exec.Command(b.cli.bin, args...)
	n.cmd.Stdout, n.cmd.Stderr = logf, logf
	n.cmd.Dir = b.home(0)
	// The node loads the snapshot's state like any node of the chain.
	n.cmd.Env = memory.Env(os.Environ(), 1)
	n.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := n.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		n.err = n.cmd.Wait()
		close(n.exited)
	}()
	return n, nil
}

var inPlacePollInterval = 500 * time.Millisecond

// committed waits until the node has committed two blocks after the first
// height it reports: the command's changes to the state are on disk only
// from that commit on. It returns the node's status then.
func (n *inPlaceNode) committed(ctx context.Context, rpc *chain.Client) (chain.Status, error) {
	first := int64(0)
	for {
		st, err := rpc.Status(ctx)
		if err == nil && first == 0 {
			first = st.LatestHeight
		}
		if err == nil && st.LatestHeight >= first+2 {
			return st, nil
		}
		select {
		case <-n.exited:
			return chain.Status{}, n.failure()
		case <-ctx.Done():
			return chain.Status{}, ctx.Err()
		case <-time.After(inPlacePollInterval):
		}
	}
}

// failure explains a node that exited by itself.
func (n *inPlaceNode) failure() error {
	if memory.Killed(n.err) {
		return fmt.Errorf("the in-place command: %w: %s (log: %s)", n.err, memory.KilledHint("the fork in place"), n.logPath)
	}
	data, _ := os.ReadFile(n.logPath)
	return fmt.Errorf("the in-place command exited before it committed a block: %v: %s (log: %s)", n.err, lastLine(string(data)), n.logPath)
}

// stop ends the node with SIGTERM and waits for it. A node that already
// stopped is not an error.
func (n *inPlaceNode) stop() error {
	select {
	case <-n.exited:
		return nil
	default:
	}
	if err := n.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-n.exited:
		return nil
	case <-time.After(inPlaceTimeout):
		_ = n.cmd.Process.Kill()
		<-n.exited
		return fmt.Errorf("the node did not stop within %s of SIGTERM and was killed (log: %s)", inPlaceTimeout, n.logPath)
	}
}

// addValidators makes every node after node0 a validator: one proposal
// with the profile's message for each, submitted and passed by the gov
// key, which operates node0's validator.
func (b *builder) addValidators(ctx context.Context, cli chain.CLI, rpc *chain.Client, c *Config) error {
	nodes := c.Nodes
	authority, err := cli.ModuleAddress(ctx, "gov")
	if err != nil {
		return err
	}
	show := []string{"comet", "show-validator"}
	if !b.cli.helpHas([]string{"comet"}, "show-validator") {
		show = []string{"tendermint", "show-validator"}
	}
	accounts := map[string]string{}
	for _, a := range c.Accounts {
		accounts[a.Name] = a.Address
	}
	p := chain.ProposalDocument{Messages: []any{}, Title: "add the lab validators", Summary: "add the lab validators", Metadata: "add the lab validators"}
	for i := 1; i < len(nodes); i++ {
		res, err := b.cli.run("show validator "+nodes[i].Name, append(show, "--home", b.home(i))...)
		if err != nil {
			return err
		}
		if nodes[i].Operator, err = b.operatorAddress(operatorKey(i)); err != nil {
			return err
		}
		msg := strings.NewReplacer(
			"{authority}", authority,
			"{operator_address}", accounts[operatorKey(i)],
			"{moniker}", nodes[i].Name,
			"{consensus_pubkey}", strings.TrimSpace(string(res.stdout)),
		).Replace(b.p.InPlace.AddValidator.Expand(profile.Vars{Version: b.in.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, ChainID: cli.ChainID}))
		if !json.Valid([]byte(msg)) {
			return fmt.Errorf("in_place.add_validator for %s is not JSON: %s", nodes[i].Name, msg)
		}
		p.Messages = append(p.Messages, json.RawMessage(msg))
	}
	params, err := cli.GovParams(ctx)
	if err != nil {
		return err
	}
	p.Deposit = params.MinDeposit.String()

	ctx, cancel := context.WithTimeout(ctx, inPlaceTimeout)
	defer cancel()
	hash, err := cli.SubmitProposal(ctx, "gov", p)
	if err != nil {
		return err
	}
	tx, err := rpc.WaitTx(ctx, hash)
	if err != nil {
		return err
	}
	id, err := chain.ProposalID(tx)
	if err != nil {
		return err
	}
	if hash, err = cli.Broadcast(ctx, "gov", "gov", "vote", strconv.FormatUint(id, 10), chain.VoteOptions["yes"]); err != nil {
		return err
	}
	if _, err := rpc.WaitTx(ctx, hash); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(b.cli.log, "proposal %d adds %d validator(s); the gov key voted yes\n", id, len(nodes)-1)
	for {
		prop, err := cli.Proposal(ctx, id)
		if err != nil {
			return err
		}
		if strings.HasSuffix(prop.Status, "PASSED") {
			break
		}
		if !strings.HasSuffix(prop.Status, "VOTING_PERIOD") {
			return fmt.Errorf("proposal %d ended as %s %s: the gov key's vote, with the power of node0's validator, did not pass it", id, prop.Status, prop.FailedReason)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("proposal %d is still in its voting period: %w", id, ctx.Err())
		case <-time.After(time.Second):
		}
	}
	// The new validators join the set two blocks after the proposal passed.
	for {
		set, err := rpc.Validators(ctx, 0)
		if err == nil && len(set) >= len(nodes) {
			_, _ = fmt.Fprintf(b.cli.log, "the validator set has %d validators\n", len(set))
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("proposal %d passed, but the validator set did not grow to %d: %w", id, len(nodes), ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// copyNodeData gives the node home dst a copy of src's chain data. The
// databases are the same for every node of a chain. What belongs to one
// validator is not copied: its last signed vote, which starts at zero, and
// its consensus write-ahead log. The keys are in config/, which stays.
func copyNodeData(src, dst string) error {
	from, to := filepath.Join(src, "data"), filepath.Join(dst, "data")
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		target := filepath.Join(to, rel)
		switch {
		case rel == "cs.wal":
			return filepath.SkipDir
		case rel == "priv_validator_state.json":
			return nil
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return copyFile(path, target, info.Mode().Perm())
		}
		return fmt.Errorf("%s is neither a file nor a directory", path)
	})
	if err != nil {
		return err
	}
	return writeZeroValidatorState(to)
}
