package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kevinpita/forklab/internal/genesis"
	"github.com/kevinpita/forklab/internal/memory"
	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/progress"
	"github.com/kevinpita/forklab/internal/supervisor"
)

// CreateInput describes a lab to build.
type CreateInput struct {
	Reporter progress.Reporter
	// Warn receives warnings as text lines. May be nil.
	Warn    io.Writer
	Name    string
	Profile profile.Entry
	Version string
	// Binary resolves the chain binary path. It runs after the cheap checks,
	// since it may download or build.
	Binary       func(context.Context) (string, error)
	Validators   int
	TestAccounts int
	// ChainID is the lab chain ID. A fork export carries whatever chain ID
	// its scratch home was initialised with, so the lab sets it explicitly
	// in both modes.
	ChainID string
	// Fork forks exported chain state instead of building a fresh genesis.
	Fork *ForkInput
	// Cosmovisor, when set, makes the nodes run under the cosmovisor binary
	// it resolves. It runs after Binary, since it may build.
	Cosmovisor func(context.Context) (string, error)
	// CosmovisorDownload makes cosmovisor fetch upgrade binaries itself.
	CosmovisorDownload bool
	// Runtime is RuntimeDocker to run the nodes in containers; Image then
	// names the image, or is empty for the one forklab builds.
	Runtime string
	Image   string
	// PortOffset moves every port of the lab up by a fixed amount. Nil
	// picks the first free block, which is offset 0 when no other lab
	// exists.
	PortOffset *int
}

// ForkInput is the chain state a fork lab takes over.
type ForkInput struct {
	// Source is the --fork argument as given.
	Source string
	// Export fetches the snapshot and exports its state with the chain
	// binary, returning the archive and the exported genesis path. It runs
	// after Binary, since it may download and export gigabytes.
	Export func(ctx context.Context, bin string) (archive, exported string, err error)
	// InPlace, when set, selects the fork in place: there is no export, and
	// the profile's in_place command rewrites the snapshot instead. It
	// fetches the snapshot and extracts its data into the node home, and
	// returns the archive.
	InPlace   func(ctx context.Context, home string) (archive string, err error)
	Rehearsal *RehearsalInput
}

// Genesis amounts. The stake gives every validator real voting power for a
// power reduction from 1e6 up to 1e18 while the total stays far below
// CometBFT's voting power limit; balances cover any lab fees. The fork gov
// delegation only has to exist: the gov account controls the chain through
// the boost delegations Takeover injects.
var (
	validatorStake    = pow10(21)
	bondBalance       = pow10(22)
	feeBalance        = pow10(27)
	forkGovDelegation = pow10(6)
)

func pow10(n int64) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(n), nil) }

const partialSuffix = ".partial"

// Create builds a fresh lab in <labs>/<name>.partial and renames it into
// place once complete, so <labs>/<name> exists only as a whole lab. A
// failed build leaves the partial directory and its create.log for
// inspection; the next Create of that name starts over.
func (l Labs) Create(ctx context.Context, in CreateInput) (Config, string, error) {
	dir, err := l.Path(in.Name)
	if err != nil {
		return Config{}, "", err
	}
	if _, err := os.Stat(dir); err == nil {
		return Config{}, "", fmt.Errorf("lab %s already exists at %s", in.Name, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Config{}, "", err
	}
	if err := (supervisor.Paths{Dir: dir}).CheckSock(); err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w (or set FORKLAB_HOME to a shorter path)", in.Name, err)
	}
	if in.Validators < 1 {
		return Config{}, "", fmt.Errorf("lab %s: need at least one validator", in.Name)
	}
	inPlace := in.Fork != nil && in.Fork.InPlace != nil
	rehearsal := in.Fork != nil && in.Fork.Rehearsal != nil
	if in.Binary == nil {
		return Config{}, "", fmt.Errorf("lab %s: binary resolver is required", in.Name)
	}
	if in.Fork != nil {
		if inPlace && in.Fork.Export != nil || rehearsal && (!inPlace || in.Fork.Export != nil) || !inPlace && in.Fork.Export == nil {
			return Config{}, "", fmt.Errorf("lab %s: fork requires exactly one snapshot method", in.Name)
		}
		if rehearsal {
			if err := CheckRehearsal(in.Profile.Profile, in.Version, in.ChainID, in.Validators, in.Runtime); err != nil {
				return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
			}
			r := in.Fork.Rehearsal
			if r.Height < 0 || r.Height > 0 && r.RPC == "" || r.Rate < 1 || r.Rate > 1000 {
				return Config{}, "", fmt.Errorf("lab %s: rehearsal requires a nonnegative fork height, a source RPC when height is set, and a clock rate from 1 to 1000", in.Name)
			}
			if in.Cosmovisor != nil || in.CosmovisorDownload {
				return Config{}, "", fmt.Errorf("lab %s: rehearsal does not support cosmovisor", in.Name)
			}
		} else if inPlace {
			if err := CheckInPlace(in.Profile.Profile, in.Validators, in.Runtime); err != nil {
				return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
			}
		}
	}
	// A port that is taken already fails here, before the expensive steps.
	// finish picks the ports the lab keeps.
	if _, _, err := l.pickPorts(in.Validators, in.Profile.Profile.ExtraPorts, in.PortOffset); err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
	}
	bin, err := in.Binary(ctx)
	if err != nil {
		return Config{}, "", err
	}
	var cosmovisor *Cosmovisor
	if in.Cosmovisor != nil {
		path, err := in.Cosmovisor(ctx)
		if err != nil {
			return Config{}, "", err
		}
		cosmovisor = &Cosmovisor{Path: path, Download: in.CosmovisorDownload}
	}
	if in.Runtime == RuntimeDocker {
		in.Reporter.Emit("lab.image", "Preparing the node image", progress.Started)
		// The lab records in.Image as given: an empty one means the image
		// that the forklab starting a node builds, whichever that is then.
		image := supervisor.Container{Image: in.Image}
		if err := image.Preflight(ctx, bin); err != nil {
			return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
		}
		if cosmovisor != nil {
			// forklab's own build is static; one the user names may not be.
			if err := image.Preflight(ctx, cosmovisor.Path, "help"); err != nil {
				return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
			}
		}
		in.Reporter.Emit("lab.image", "Node image ready", progress.Completed)
	}
	var exported *exportedState
	if in.Fork != nil && !inPlace {
		if exported, err = loadExport(ctx, bin, *in.Fork, in.Validators, in.Profile.Profile.InPlace != nil, in.Reporter, in.Warn); err != nil {
			return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
		}
	}

	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return Config{}, "", err
	}
	unlock, err := lockName(filepath.Join(l.Dir, "."+in.Name+".lock"))
	if err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
	}
	defer unlock()
	partial := dir + partialSuffix
	if err := os.RemoveAll(partial); err != nil {
		return Config{}, "", err
	}
	if err := os.Mkdir(partial, 0o755); err != nil {
		return Config{}, "", err
	}
	logPath := filepath.Join(partial, "create.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return Config{}, "", err
	}
	defer func() { _ = logFile.Close() }()

	// A docker lab gets its network now, and keeps it until it is deleted:
	// the nodes' addresses, which their peers are configured with, are in
	// the network's subnet.
	subnet, published := "", false
	if in.Runtime == RuntimeDocker {
		network := supervisor.NetworkName(in.Name)
		if subnet, err = supervisor.LabNetwork(ctx, network, dir); err != nil {
			return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
		}
		defer func() {
			if !published {
				_ = supervisor.RemoveNetwork(context.WithoutCancel(ctx), network, dir)
			}
		}()
	}
	b := builder{in: in, p: in.Profile.Profile, dir: dir, partial: partial, exported: exported, cosmovisor: cosmovisor, docker: in.Runtime == RuntimeDocker, subnet: subnet, cli: chainCLI{ctx: ctx, bin: bin, log: logFile}}
	c, err := b.build()
	if err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w (log: %s)", in.Name, err, logPath)
	}
	// Another create of this home may have published since the check
	// above, so the ports are picked again while holding the home's ports
	// lock, which every create holds from that pick until it publishes.
	unlockPorts, err := lockPorts(filepath.Join(l.Dir, portsLock))
	if err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
	}
	defer unlockPorts()
	if b.ports, b.offset, err = l.pickPorts(in.Validators, in.Profile.Profile.ExtraPorts, in.PortOffset); err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w", in.Name, err)
	}
	if err := b.finish(&c); err != nil {
		return Config{}, "", fmt.Errorf("lab %s: %w (log: %s)", in.Name, err, logPath)
	}
	in.Reporter.Emit("lab.publish", "Publishing lab", progress.Started)
	if err := os.Rename(partial, dir); err != nil {
		return Config{}, "", err
	}
	published = true
	in.Reporter.Emit("lab.publish", "Lab created", progress.Completed)
	return c, dir, nil
}

// The suffix keeps this lock separate from every .<lab>.lock.
const portsLock = ".ports.flock"

// lockPorts waits for an exclusive flock on path, so that the creates of
// one home pick their ports and publish one at a time. The file stays:
// removing it would let a waiter lock an unlinked file.
func lockPorts(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// lockName holds an exclusive flock so two creates of one name cannot
// share the partial directory. Unlock removes the file. A process that
// opened it before the removal ends up locking an unlinked file, so the
// lock only counts while path still names the locked file.
func lockName(path string) (func(), error) {
	busy := errors.New("another forklab process is creating this lab")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, busy
	}
	held, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if named, err := os.Stat(path); err != nil || !os.SameFile(held, named) {
		_ = f.Close()
		return nil, busy
	}
	return func() {
		_ = os.Remove(path)
		_ = f.Close()
	}, nil
}

// builder runs the recipe inside partial. Paths written into files that
// outlive the build (nodes.json) use the final dir.
type builder struct {
	in      CreateInput
	p       profile.Profile
	dir     string
	partial string
	// ports are each node's ports, moved up by offset; finish needs them.
	ports  [][]Port
	offset int
	// exported is the parsed chain state in fork mode.
	exported   *exportedState
	cosmovisor *Cosmovisor
	// docker says that the nodes run in containers, and subnet is then the
	// address range of the lab's network.
	docker bool
	subnet string
	// ips are the nodes' addresses in subnet, set by configure.
	ips []string
	cli chainCLI
	// noColor says that the chain's start command takes --log_no_color.
	noColor bool
}

// exportedState is the exported genesis a fork lab takes over.
type exportedState struct {
	genesis *genesis.Genesis
	fork    Fork
}

// Peak memory of a fork, as multiples of the size of the exported genesis:
// the chain binary validating the genesis, and one node replaying it at its
// first start. They are rounded from measurements that range from 7 to 10
// and from 20 to 39 with the content of the state (docs/fork-mode.md).
const (
	createMemoryFactor = 10
	nodeMemoryFactor   = 25
)

// memoryWarning says that a fork of an export of size bytes probably does
// not fit in the avail bytes of memory, or returns "" when it does. Every
// node replays the genesis at the same time, so the nodes add up.
func memoryWarning(size, avail uint64, validators int) string {
	create, node := size*createMemoryFactor, size*nodeMemoryFactor
	start := node * uint64(validators)
	if max(create, start) <= avail {
		return ""
	}
	return fmt.Sprintf("the exported genesis is %s: creating the lab needs about %s of memory and the first start of its %d node(s) about %s (%s each, all at once), and %s is available. These are estimates that can be off by 2x. A process that runs out of memory is killed. See %s",
		memory.FormatBytes(size), memory.FormatBytes(create), validators, memory.FormatBytes(start), memory.FormatBytes(node), memory.FormatBytes(avail), memory.Doc)
}

// warnMemory reports memoryWarning as a progress event, and on warn when
// it is set. inPlace says that the profile declares the other fork method,
// which the warning then names.
func warnMemory(size, avail uint64, validators int, inPlace bool, report progress.Reporter, warn io.Writer) {
	msg := memoryWarning(size, avail, validators)
	if msg == "" {
		return
	}
	// forklab never changes the method itself: the two differ in what they
	// guarantee.
	if inPlace {
		msg += ". This profile can also fork in place, without the export and the replay: --fork-method " + ForkInPlace + " (docs/fork-mode.md#fork-in-place)"
	}
	if report != nil {
		report(progress.Event{Phase: "snapshot.memory", Message: "Warning: this fork may not fit in memory", Detail: msg, State: progress.Completed})
	}
	if warn != nil {
		_, _ = fmt.Fprintf(warn, "warning: %s\n", msg)
	}
}

// loadExport runs the fork export and parses its result.
func loadExport(ctx context.Context, bin string, in ForkInput, validators int, inPlace bool, report progress.Reporter, warn io.Writer) (*exportedState, error) {
	archive, path, err := in.Export(ctx, bin)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil {
		if avail, known := memory.Available(); known {
			warnMemory(uint64(info.Size()), avail, validators, inPlace, report, warn)
		}
	}
	report.Emit("snapshot.load", "Loading exported chain state", progress.Started)
	// The rewrite holds several copies of the export. Near the available
	// memory the collector then frees them sooner, at the cost of time.
	memory.LimitSelf()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	g, err := genesis.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("exported genesis %s: %w", path, err)
	}
	height, err := g.InitialHeight()
	if err != nil {
		return nil, fmt.Errorf("exported genesis %s: %w", path, err)
	}
	report.Emit("snapshot.load", "Exported state loaded", progress.Completed)
	return &exportedState{genesis: g, fork: Fork{Source: in.Source, Archive: archive, Height: height.Int64()}}, nil
}

func (b *builder) home(i int) string { return filepath.Join(b.partial, nodeName(i)) }
func (b *builder) keys() string      { return KeysDir(b.partial) }

// build makes the nodes, keys, and genesis; nothing in them depends on the
// lab's ports. An in-place fork restores the snapshot during finish.
func (b *builder) build() (Config, error) {
	c := Config{
		Name:       b.in.Name,
		Mode:       ModeFresh,
		ChainID:    b.in.ChainID,
		Version:    b.in.Version,
		Validators: b.in.Validators,
		CreatedAt:  time.Now().UTC().Truncate(time.Second),
		Profile:    b.in.Profile.ResolvedDocument(),
		Cosmovisor: b.cosmovisor,
	}
	if b.docker {
		c.Runtime, c.Image = RuntimeDocker, b.in.Image
	}
	if b.exported != nil {
		c.Mode = ModeFork
		c.Fork = &b.exported.fork
	}
	inPlace := b.in.Fork != nil && b.in.Fork.InPlace != nil
	rehearsal := b.in.Fork != nil && b.in.Fork.Rehearsal != nil
	if inPlace {
		c.Mode = ModeFork
		method := ForkInPlace
		if rehearsal {
			method = ForkRehearsal
		}
		c.Fork = &Fork{Source: b.in.Fork.Source, Method: method}
	}
	b.in.Reporter.Emit("lab.nodes", "Initializing validators", progress.Started)
	for i := range b.in.Validators {
		if _, err := b.cli.run("init "+nodeName(i), "init", nodeName(i), "--chain-id", c.ChainID, "--home", b.home(i)); err != nil {
			return Config{}, err
		}
		id, err := nodeID(b.home(i))
		if err != nil {
			return Config{}, err
		}
		n := Node{Index: i, Name: nodeName(i), Version: b.in.Version, NodeID: id}
		if c.Mode == ModeFresh {
			n.Validator = fmt.Sprintf("val%d", i)
		}
		if inPlace && !rehearsal {
			n.Validator = operatorKey(i)
		}
		c.Nodes = append(c.Nodes, n)
		if b.in.Reporter != nil {
			total := int64(b.in.Validators)
			b.in.Reporter(progress.Event{Phase: "lab.nodes", Message: "Initializing validators", State: progress.Updated, Done: int64(i + 1), Total: &total, Unit: "nodes"})
		}
	}

	b.in.Reporter.Emit("lab.nodes", "Validators initialized", progress.Completed)
	if rehearsal {
		if err := os.Mkdir(b.keys(), 0o700); err != nil {
			return Config{}, err
		}
		if err := os.WriteFile(MnemonicsPath(b.partial), []byte("[]\n"), 0o600); err != nil {
			return Config{}, err
		}
	} else {
		b.in.Reporter.Emit("lab.keys", "Creating lab accounts", progress.Started)
		mnemonics, err := b.addKeys(c.Mode, inPlace)
		if err != nil {
			return Config{}, err
		}
		for _, m := range mnemonics {
			c.Accounts = append(c.Accounts, Account{Name: m.Name, Address: m.Address})
		}
		b.in.Reporter.Emit("lab.keys", "Lab accounts created", progress.Completed)
	}
	b.noColor = b.cli.helpHas([]string{"start"}, "--log_no_color")
	if inPlace {
		return c, nil
	}
	b.in.Reporter.Emit("lab.genesis", "Preparing and validating genesis", progress.Started)
	var g *genesis.Genesis
	var err error
	patches := genesis.JQPatcher(b.p.FreshPatches)
	if c.Mode == ModeFork {
		g, err = b.forkGenesis(c)
		patches = genesis.JQPatcher(b.p.ForkPatches)
	} else {
		g, err = b.freshGenesis(c)
	}
	if err != nil {
		return Config{}, err
	}
	if err := b.writeGenesis(g, string(c.Mode)+"_patches", patches); err != nil {
		return Config{}, err
	}
	// The genesis is on disk. A forked one is large, and the chain binary
	// that validates it next needs several times its size: give the memory
	// of the parsed and the encoded document back first. g is not used
	// again, so the fork's export state holds the last reference.
	if b.exported != nil {
		b.exported.genesis = nil
	}
	debug.FreeOSMemory()
	if err := b.validateGenesis(); err != nil {
		return Config{}, err
	}
	b.in.Reporter.Emit("lab.genesis", "Genesis validated", progress.Completed)
	return c, nil
}

// finish configures and saves the lab while Create holds the ports lock.
// An in-place fork also starts a node using those ports before publishing.
func (b *builder) finish(c *Config) error {
	c.PortOffset = b.offset
	b.in.Reporter.Emit("lab.config", "Configuring validators", progress.Started)
	if err := b.configure(c.Nodes); err != nil {
		return err
	}
	b.in.Reporter.Emit("lab.config", "Validators configured", progress.Completed)
	if c.Fork != nil && c.Fork.Method == ForkRehearsal {
		if err := b.forkRehearsal(c); err != nil {
			return err
		}
	} else if c.InPlace() {
		if err := b.forkInPlace(c); err != nil {
			return err
		}
	}
	return b.save(*c)
}

// save writes the supervisor's node specs and lab.yaml.
func (b *builder) save(c Config) error {
	b.in.Reporter.Emit("lab.save", "Saving lab configuration", progress.Started)
	if err := supervisor.SaveNodes(b.partial, b.nodeSpecs(c.Nodes)); err != nil {
		return err
	}
	if err := Save(b.partial, c); err != nil {
		return err
	}
	b.in.Reporter.Emit("lab.save", "Lab configuration saved", progress.Completed)
	return nil
}

// addKeys creates every lab key in the shared test keyring and saves the
// mnemonics next to it. Fresh validators get an operator key each; fork
// validators keep their mainnet operators, unless the fork is in place.
func (b *builder) addKeys(mode Mode, inPlace bool) ([]Mnemonic, error) {
	if err := os.Mkdir(b.keys(), 0o700); err != nil {
		return nil, err
	}
	algoFlag := "--key-type"
	if !b.cli.helpHas([]string{"keys", "add"}, "--key-type") {
		algoFlag = "--algo"
	}
	var names []string
	if mode == ModeFresh {
		for i := range b.in.Validators {
			names = append(names, fmt.Sprintf("val%d", i))
		}
	}
	names = append(names, "gov")
	// In a fork in place the gov key operates node0's validator, and every
	// further validator is added with an operator key of its own.
	for i := 1; inPlace && i < b.in.Validators; i++ {
		names = append(names, operatorKey(i))
	}
	for i := range b.in.TestAccounts {
		names = append(names, fmt.Sprintf("test%d", i))
	}
	var out []Mnemonic
	for _, name := range names {
		res, err := b.cli.runSecret("add key "+name, "keys", "add", name, "--keyring-backend", "test", "--keyring-dir", b.keys(),
			"--home", b.home(0), "--output", "json", algoFlag, b.p.KeyAlgo)
		if err != nil {
			return nil, err
		}
		var m Mnemonic
		// Older SDKs print the key JSON on stderr.
		raw := res.stdout
		if len(bytes.TrimSpace(raw)) == 0 {
			raw = res.stderr
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.Address == "" || m.Mnemonic == "" {
			return nil, fmt.Errorf("add key %s: keys add printed no key JSON", name)
		}
		m.Name = name
		out = append(out, m)
	}
	_, _ = fmt.Fprintf(b.cli.log, "keys added: %s\n", strings.Join(names, ", "))
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, os.WriteFile(MnemonicsPath(b.partial), append(data, '\n'), 0o600)
}

func (b *builder) genesisPath(i int) string {
	return filepath.Join(b.home(i), "config", "genesis.json")
}

// freshGenesis funds every account, collects one gentx per validator (each
// signed in its own node home, so it carries that node's consensus key),
// then sets the profile bond denom, which chain init defaults to stake.
func (b *builder) freshGenesis(c Config) (*genesis.Genesis, error) {
	coins := genesisCoins(b.p.BondDenom, b.p.FeeDenom)
	for _, a := range c.Accounts {
		if _, err := b.cli.run("fund "+a.Name, "genesis", "add-genesis-account", a.Address, coins, "--home", b.home(0)); err != nil {
			return nil, err
		}
	}
	funded, err := os.ReadFile(b.genesisPath(0))
	if err != nil {
		return nil, err
	}
	gentxDir := filepath.Join(b.home(0), "config", "gentx")
	if err := os.MkdirAll(gentxDir, 0o755); err != nil {
		return nil, err
	}
	stake := validatorStake.String() + b.p.BondDenom
	for i, n := range c.Nodes {
		if i > 0 {
			if err := os.WriteFile(b.genesisPath(i), funded, 0o644); err != nil {
				return nil, err
			}
		}
		if _, err := b.cli.run("gentx "+n.Validator, "genesis", "gentx", n.Validator, stake, "--home", b.home(i), "--chain-id", c.ChainID,
			"--keyring-backend", "test", "--keyring-dir", b.keys(), "--gas-prices", "0"+b.p.FeeDenom,
			"--output-document", filepath.Join(gentxDir, n.Validator+".json")); err != nil {
			return nil, err
		}
	}
	if _, err := b.cli.run("collect gentxs", "genesis", "collect-gentxs", "--home", b.home(0), "--gentx-dir", gentxDir); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(b.genesisPath(0))
	if err != nil {
		return nil, err
	}
	g, err := genesis.Parse(data)
	if err != nil {
		return nil, err
	}
	return g, genesis.ApplyPatches(g, []string{".app_state.staking.params.bond_denom = " + strconv.Quote(b.p.BondDenom)})
}

// forkGenesis hands the exported state's largest validators to the lab
// nodes and funds the lab accounts, with the gov account owning the
// controlling delegations. It records each node's mainnet operator.
func (b *builder) forkGenesis(c Config) (*genesis.Genesis, error) {
	g := b.exported.genesis
	bondDenom, err := g.BondDenom()
	if err != nil {
		return nil, err
	}
	var keys []genesis.NodeKey
	for i := range c.Nodes {
		key, err := ReadConsensusKey(b.home(i))
		if err != nil {
			return nil, err
		}
		keys = append(keys, genesis.NodeKey{PubKey: key.PubKey})
	}
	supply, err := g.Supply(bondDenom)
	if err != nil {
		return nil, err
	}
	// Injected bond-denom balances stay a small fraction of the existing
	// supply, so the fork keeps the chain's economics. When the bond denom
	// also pays fees the share is larger to leave room for lab transactions.
	share := big.NewInt(10_000)
	if b.p.FeeDenom == bondDenom {
		share = big.NewInt(100)
	}
	bond := new(big.Int).Quo(supply, share)
	if bond.Sign() == 0 {
		bond = big.NewInt(1)
	}
	balances := []genesis.Coin{{Denom: bondDenom, Amount: bond}}
	if b.p.FeeDenom != bondDenom {
		balances = append(balances, genesis.Coin{Denom: b.p.FeeDenom, Amount: feeBalance})
	}
	var accounts []genesis.Account
	var gov string
	for _, a := range c.Accounts {
		accounts = append(accounts, genesis.Account{Address: a.Address, Balances: balances})
		if a.Name == "gov" {
			gov = a.Address
		}
	}
	report, err := genesis.Takeover(g, genesis.TakeoverInput{
		Validators:   keys,
		Accounts:     accounts,
		GovDelegator: &genesis.GovDelegator{Address: gov, Amount: forkGovDelegation},
		ChainID:      b.in.ChainID,
	})
	if err != nil {
		return nil, err
	}
	for i, v := range report.Validators {
		c.Nodes[i].Operator = v.Operator
		_, _ = fmt.Fprintf(b.cli.log, "%s takes over %s with power %s of %s\n", c.Nodes[i].Name, v.Operator, v.Power, report.TotalPower)
	}
	return g, nil
}

// writeGenesis applies the gov patch and the profile's mode patches, then
// installs the result in every node: written once, to node0, and copied
// from there.
func (b *builder) writeGenesis(g *genesis.Genesis, patchName string, patches genesis.Patcher) error {
	if err := genesis.GovPatch(g, genesis.GovParams{
		VotingPeriod:          b.p.Gov.VotingPeriod,
		ExpeditedVotingPeriod: b.p.Gov.ExpeditedVotingPeriod,
		MinDeposit:            genesis.Coin{Denom: b.p.FeeDenom, Amount: big.NewInt(1)},
	}); err != nil {
		return err
	}
	if err := patches.Apply(g); err != nil {
		return fmt.Errorf("%s: %w", patchName, err)
	}
	data, err := g.Bytes()
	if err != nil {
		return err
	}
	if err := os.WriteFile(b.genesisPath(0), data, 0o644); err != nil {
		return err
	}
	for i := 1; i < b.in.Validators; i++ {
		dst := b.genesisPath(i)
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := copyFile(b.genesisPath(0), dst, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// validateGenesis has the chain binary check the genesis installed in node0.
func (b *builder) validateGenesis() error {
	validate := []string{"genesis", "validate"}
	if !b.cli.helpHas([]string{"genesis"}, " validate ") {
		validate = []string{"validate-genesis"}
	}
	_, err := b.cli.run("validate genesis", append(validate, "--home", b.home(0))...)
	return err
}

func genesisCoins(bond, fee string) string {
	if bond == fee {
		return bondBalance.String() + bond
	}
	return bondBalance.String() + bond + "," + feeBalance.String() + fee
}

// containerPorts returns the ports every node of a docker lab listens on in
// its container: node0's without the lab's offset, so the defaults.
func (b *builder) containerPorts() []Port {
	ports := make([]Port, len(b.ports[0]))
	for i, p := range b.ports[0] {
		p.Port -= b.offset
		ports[i] = p
	}
	return ports
}

// configure writes every node's ports and peers. A host lab's nodes share
// the host, so each listens on its own ports and dials the others on
// 127.0.0.1. A docker lab's nodes each have their own address: all listen
// on the default ports on every interface, and dial each other
// at the fixed address each has in the lab's network. Not by container
// name: a node looks a peer's name up once per start, drops the peer when
// its container does not exist at that moment, and keeps the address it
// got. Node.Ports are the host's ports in both cases; a docker lab
// publishes them.
func (b *builder) configure(nodes []Node) error {
	if b.docker {
		for i := range nodes {
			ip, err := supervisor.NodeIP(b.subnet, i)
			if err != nil {
				return err
			}
			b.ips = append(b.ips, ip)
		}
	}
	for i := range nodes {
		s := nodeSettings{ports: b.ports[i], blockTime: b.p.BlockTime, feeDenom: b.p.FeeDenom, ownClient: b.cosmovisor != nil}
		if b.in.Fork != nil && b.in.Fork.Rehearsal != nil {
			s.host, s.rehearsal = "127.0.0.1", true
		}
		if b.docker {
			s.ports, s.host, s.ownClient, s.clientChain = b.containerPorts(), "0.0.0.0", true, b.in.ChainID
		}
		for j, other := range nodes {
			switch {
			case j == i:
			case b.docker:
				s.peers = append(s.peers, fmt.Sprintf("%s@%s:%d", other.NodeID, b.ips[j], portIn(b.containerPorts(), "p2p.laddr")))
			default:
				s.peers = append(s.peers, fmt.Sprintf("%s@127.0.0.1:%d", other.NodeID, portIn(b.ports[j], "p2p.laddr")))
			}
		}
		ports, err := configure(b.home(i), s)
		if err != nil {
			return fmt.Errorf("configure %s: %w", nodes[i].Name, err)
		}
		if b.docker {
			// With client.toml's test backend, the chain binary run by hand
			// in the container then signs with the lab keys by default.
			if err := os.Symlink(filepath.Join("..", "keys", "keyring-test"), filepath.Join(b.home(i), "keyring-test")); err != nil {
				return fmt.Errorf("configure %s: %w", nodes[i].Name, err)
			}
			// The node was configured with the default ports; the lab records
			// the host port each one is published at.
			for k, p := range ports {
				ports[k].Port = portAt(b.ports[i], p)
			}
		}
		nodes[i].Ports = ports
	}
	return nil
}

// portAt returns the port that ports has for the listen address p names.
// The file counts too: two config files may use the same key.
func portAt(ports []Port, p Port) int {
	for _, q := range ports {
		if q.File == p.File && q.Key == p.Key {
			return q.Port
		}
	}
	return 0
}

func (b *builder) nodeSpecs(nodes []Node) []supervisor.NodeSpec {
	var inside []Port
	if b.docker {
		inside = b.containerPorts()
	}
	var specs []supervisor.NodeSpec
	for i, n := range nodes {
		home := NodeHome(b.dir, n)
		args := []string{"start", "--home", home}
		if b.noColor {
			args = append(args, "--log_no_color")
		}
		spec := supervisor.NodeSpec{
			Index: n.Index, Name: n.Name, Binary: b.cli.bin, Args: args, Home: home,
			LogPath: filepath.Join(home, "node.log"),
			PidPath: filepath.Join(home, "node.pid"),
		}
		if cv := b.cosmovisor; cv != nil {
			spec.Cosmovisor = &supervisor.Cosmovisor{Path: cv.Path, Name: b.p.BinaryName, Download: cv.Download}
		}
		if b.docker {
			c := &supervisor.Container{Name: supervisor.ContainerName(b.in.Name, n.Name), Image: b.in.Image, Network: supervisor.NetworkName(b.in.Name), Subnet: b.subnet, IP: b.ips[i]}
			for _, p := range n.Ports {
				c.Publish = append(c.Publish, fmt.Sprintf("127.0.0.1:%d:%d", p.Port, portAt(inside, p)))
			}
			spec.Container = c
		}
		specs = append(specs, spec)
	}
	return specs
}

// chainCLI runs the chain binary, appending every command and its output to
// log.
type chainCLI struct {
	ctx context.Context
	bin string
	log io.Writer
}

type cliResult struct {
	stdout, stderr []byte
}

func (c chainCLI) run(step string, args ...string) (cliResult, error) {
	return c.exec(step, true, args...)
}

// runSecret keeps the command's output out of the log, for commands that
// print mnemonics.
func (c chainCLI) runSecret(step string, args ...string) (cliResult, error) {
	return c.exec(step, false, args...)
}

func (c chainCLI) exec(step string, logOutput bool, args ...string) (cliResult, error) {
	cmd := exec.CommandContext(c.ctx, c.bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Env = memory.Env(os.Environ(), 1)
	_, _ = fmt.Fprintf(c.log, "$ %s %s\n", filepath.Base(c.bin), strings.Join(args, " "))
	err := cmd.Run()
	if logOutput {
		_, _ = c.log.Write(stdout.Bytes())
		_, _ = c.log.Write(stderr.Bytes())
	}
	if memory.Killed(err) {
		return cliResult{}, fmt.Errorf("%s: %s %s: %w: %s", step, filepath.Base(c.bin), args[0], err, memory.KilledHint(step))
	}
	if err != nil {
		return cliResult{}, fmt.Errorf("%s: %s %s: %w: %s", step, filepath.Base(c.bin), args[0], err, lastLine(stderr.String()))
	}
	return cliResult{stdout: stdout.Bytes(), stderr: stderr.Bytes()}, nil
}

// helpHas reports whether `<bin> <args> --help` mentions needle.
func (c chainCLI) helpHas(args []string, needle string) bool {
	out, _ := exec.CommandContext(c.ctx, c.bin, append(args, "--help")...).CombinedOutput()
	return strings.Contains(string(out), needle)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
