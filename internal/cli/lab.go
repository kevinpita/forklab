package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kevinpita/forklab/internal/binary"
	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/paths"
	"github.com/kevinpita/forklab/internal/profile"
	taskprogress "github.com/kevinpita/forklab/internal/progress"
	"github.com/kevinpita/forklab/internal/snapshot"
	"github.com/kevinpita/forklab/internal/supervisor"
	"github.com/spf13/cobra"
)

func labs() (lab.Labs, error) {
	home, err := paths.Home()
	return lab.Labs{Dir: filepath.Join(home, "labs")}, err
}

func newLabCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lab",
		Short: "Create, run, pause, reset, checkpoint, and delete labs",
	}
	cmd.AddCommand(newLabCreateCmd(a), newLabListCmd(a), newLabShowCmd(a), newLabUpCmd(a), newLabDownCmd(a), newLabResetCmd(a), newLabDeleteCmd(a), newLabPauseCmd(a), newLabResumeCmd(a), newLabCheckpointCmd(a))
	return cmd
}

// running reports whether any of the lab's node processes is live, by the
// supervisor when one answers, else by the pid files. A supervisor alone does
// not make a lab running. A lab whose runtime cannot tell counts as running:
// its nodes may be up.
func running(dir string) bool {
	if c, err := supervisor.Dial(dir); err == nil {
		if nodes, err := c.Status(); err == nil {
			return slices.ContainsFunc(nodes, func(n supervisor.NodeStatus) bool { return n.State == supervisor.StateRunning })
		}
	}
	live, err := supervisor.LiveNodes(dir)
	return len(live) > 0 || errors.Is(err, supervisor.ErrLiveness)
}

type labView struct {
	lab.Config
	Dir     string `json:"dir"`
	Running bool   `json:"running"`
	// ChainIDSource says where a new lab's chain ID came from.
	ChainIDSource string         `json:"chain_id_source,omitempty"`
	Mnemonics     []lab.Mnemonic `json:"mnemonics,omitempty"`
}

func (v labView) WriteHuman(w io.Writer) error {
	state := "stopped"
	if v.Running {
		state = "running"
	}
	_, _ = fmt.Fprintf(w, "lab %s (%s, %s) at %s\n", v.Name, v.Mode, state, v.Dir)
	chain := v.ChainID
	if v.ChainIDSource != "" {
		chain += " (from " + v.ChainIDSource + ")"
	}
	_, _ = fmt.Fprintf(w, "profile %s, version %s, chain %s, %d validators, port offset %d\n", v.Profile.Name, versionText(v.Config), chain, v.Validators, v.PortOffset)
	if v.Fork != nil && v.Fork.Method == lab.ForkRehearsal {
		_, _ = fmt.Fprintf(w, "rehearsal: last real height %d, app hash %s, first block time %s, clock rate %dx\n", v.Fork.Height, v.Fork.AppHash, v.Fork.FirstTime.Format(time.RFC3339Nano), v.Fork.ClockRate)
	} else if v.InPlace() {
		_, _ = fmt.Fprintf(w, "forked in place at height %d: %s holds nearly all the voting power, and lab reset is not available\n", v.Fork.Height, v.Nodes[0].Name)
	}
	if cv := v.Cosmovisor; cv != nil {
		delivery := "forklab places upgrade binaries"
		if cv.Download {
			delivery = "cosmovisor downloads upgrade binaries"
		}
		_, _ = fmt.Fprintf(w, "cosmovisor %s, %s\n", cv.Path, delivery)
	}
	if v.Runtime == lab.RuntimeDocker && len(v.Nodes) > 0 {
		first := supervisor.ContainerName(v.Name, v.Nodes[0].Name)
		_, _ = fmt.Fprintf(w, "docker image %s, containers %s to %s; log in with docker exec -it %s bash\n", cmp.Or(v.Image, "built by forklab"), first, supervisor.ContainerName(v.Name, v.Nodes[len(v.Nodes)-1].Name), first)
	}
	_, _ = fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODE\tVERSION\tRPC\tNODE ID\tPORTS")
	for _, n := range v.Nodes {
		var ports []string
		for _, p := range n.Ports {
			ports = append(ports, p.Key+"="+strconv.Itoa(p.Port))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", n.Name, n.Version, n.RPCPort(), n.NodeID, strings.Join(ports, " "))
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(w)
	mnemonic := map[string]string{}
	for _, m := range v.Mnemonics {
		mnemonic[m.Name] = m.Mnemonic
	}
	header := "KEY\tADDRESS"
	if v.Mnemonics != nil {
		header += "\tMNEMONIC"
	}
	_, _ = fmt.Fprintln(tw, header)
	for _, acc := range v.Accounts {
		line := acc.Name + "\t" + acc.Address
		if v.Mnemonics != nil {
			line += "\t" + mnemonic[acc.Name]
		}
		_, _ = fmt.Fprintln(tw, line)
	}
	return tw.Flush()
}

func newLabCreateCmd(a *app) *cobra.Command {
	var in lab.CreateInput
	var profileName, fork, forkMethod, progressFormat, cosmovisorPath, runtimeName string
	var keepWork, cosmovisor, cosmovisorDownload bool
	var portOffset int
	var rehearsal rehearsalFlags
	var binaries binaryFlags
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a lab with a fresh genesis, or one forked from a snapshot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			actionLab = args[0]
			if progressFormat != "" && progressFormat != "json" {
				return output.Usagef("--progress must be json")
			}
			// Stderr carries the progress stream or plain warnings, not both.
			in.Warn = cmd.ErrOrStderr()
			if progressFormat == "json" {
				in.Reporter, in.Warn = taskprogress.JSON(cmd.ErrOrStderr()), nil
			}
			s, err := profile.DefaultStore()
			if err != nil {
				return err
			}
			if in.Profile, err = s.Get(profileName); err != nil {
				return err
			}
			if in.Profile, err = labProfile(in.Profile, binaries, in.Version); err != nil {
				return err
			}
			p := in.Profile.Profile
			if _, ok := p.Binaries[in.Version]; !ok {
				return output.Usagef("profile %s has no binary version %s", profileName, in.Version)
			}
			if in.Validators < 1 {
				return output.Usagef("--validators must be at least 1")
			}
			if in.TestAccounts < 0 {
				return output.Usagef("--test-accounts must not be negative")
			}
			in.Name = args[0]
			if err := lab.CheckName(in.Name); err != nil {
				return output.Usage(err)
			}
			if cmd.Flags().Changed("port-offset") {
				if portOffset < 0 {
					return output.Usagef("--port-offset must not be negative")
				}
				in.PortOffset = &portOffset
			}
			if cosmovisorPath != "" {
				if cosmovisorPath, err = cosmovisorBin(cosmovisorPath); err != nil {
					return err
				}
			}
			switch runtimeName {
			case lab.RuntimeHost:
				if in.Image != "" {
					return output.Usagef("--image needs --runtime docker")
				}
			case lab.RuntimeDocker:
				in.Runtime = lab.RuntimeDocker
			default:
				return output.Usagef("--runtime must be host or docker")
			}
			root, err := paths.Home()
			if err != nil {
				return err
			}
			chainIDSource := "--chain-id"
			if in.ChainID == "" && forkMethod != lab.ForkRehearsal {
				in.ChainID, chainIDSource = p.ChainID, "profile "+p.Name
			}
			if fork == "" && (forkMethod == lab.ForkInPlace || forkMethod == lab.ForkRehearsal) {
				return output.Usagef("--fork-method %s needs --fork", forkMethod)
			}
			switch forkMethod {
			case lab.ForkExport:
			case lab.ForkInPlace:
				if keepWork {
					return output.Usagef("--keep-snapshot-work belongs to the export method: a fork in place extracts the snapshot into the lab")
				}
				if err := lab.CheckInPlace(p, in.Validators, in.Runtime); err != nil {
					return output.Usage(err)
				}
			case lab.ForkRehearsal:
				if keepWork {
					return output.Usagef("--keep-snapshot-work belongs to the export method")
				}
				if cosmovisor || cosmovisorDownload || cosmovisorPath != "" {
					return output.Usagef("--fork-method %s does not support cosmovisor", forkMethod)
				}
				if cmd.Flags().Changed("test-accounts") && in.TestAccounts > 0 {
					return output.Usagef("--fork-method %s does not fund --test-accounts", forkMethod)
				}
				in.TestAccounts = 0
				if !cmd.Flags().Changed("chain-id") {
					in.ChainID, chainIDSource = lab.RehearsalChainID, "rehearsal default"
				}
				if !cmd.Flags().Changed("validators") {
					in.Validators = lab.RehearsalValidators
				}
				if err := lab.CheckRehearsal(p, in.Version, in.ChainID, in.Validators, in.Runtime); err != nil {
					return output.Usage(err)
				}
			default:
				return output.Usagef("--fork-method must be %s or %s or %s", lab.ForkExport, lab.ForkInPlace, lab.ForkRehearsal)
			}
			if err := rehearsal.parse(cmd, forkMethod); err != nil {
				return err
			}
			if fork != "" {
				vars := profile.Vars{Version: in.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, ChainID: in.ChainID}
				in.Reporter.Emit("snapshot.resolve", "Resolving snapshot source", taskprogress.Started)
				src, err := forkSource(p, fork, vars)
				if err != nil {
					return output.Usage(err)
				}
				src, err = snapshot.Resolve(cmd.Context(), nil, src)
				if err != nil {
					return err
				}
				if err := snapshot.Reachable(cmd.Context(), nil, src, filepath.Join(root, "snapshots")); err != nil {
					return err
				}
				in.Reporter.Emit("snapshot.resolve", "Snapshot source reachable", taskprogress.Completed)
				if !a.json && in.Reporter == nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "forking %s as chain %s (from %s)\n", src, in.ChainID, chainIDSource)
				}
				in.Fork = &lab.ForkInput{Source: fork}
				if forkMethod == lab.ForkExport {
					in.Fork.Export = func(ctx context.Context, bin string) (string, string, error) {
						return exportSnapshot(ctx, a, cmd.ErrOrStderr(), root, src, snapshot.ExportInput{
							Reporter: in.Reporter, Binary: bin, Version: in.Version, ChainID: in.ChainID, Args: expand(p.ExportArgs, vars), KeepWork: keepWork,
						})
					}
				} else {
					in.Fork.InPlace = func(ctx context.Context, home string) (string, error) {
						return extractSnapshot(ctx, a, cmd.ErrOrStderr(), root, src, home, in.Reporter)
					}
					if forkMethod == lab.ForkRehearsal {
						in.Fork.Rehearsal = &rehearsal.input
					}
				}
			}
			in.Binary = func(ctx context.Context) (string, error) {
				b, err := resolveBinary(ctx, a, cmd.ErrOrStderr(), p, in.Version, binary.Options{Reporter: in.Reporter})
				return b.Path, err
			}
			if cosmovisor || cosmovisorDownload || cosmovisorPath != "" {
				in.CosmovisorDownload = cosmovisorDownload
				in.Cosmovisor = func(ctx context.Context) (string, error) {
					if cosmovisorPath != "" {
						return cosmovisorPath, nil
					}
					return resolveCosmovisor(ctx, a, cmd.ErrOrStderr(), binary.Options{Reporter: in.Reporter})
				}
			}
			l, err := labs()
			if err != nil {
				return err
			}
			c, dir, err := l.Create(cmd.Context(), in)
			if err != nil {
				return err
			}
			return a.print(cmd, labView{Config: c, Dir: dir, ChainIDSource: chainIDSource})
		},
	}
	cmd.Flags().StringVar(&progressFormat, "progress", "", "live progress on stderr (json)")
	binaries.register(cmd.Flags())
	cmd.Flags().StringVar(&profileName, "profile", "", "profile name (required)")
	cmd.Flags().StringVar(&in.Version, "version", "", "binary version every node starts with (required)")
	registerCompletion(cmd, "version", completeProfileVersions)
	cmd.Flags().IntVar(&in.Validators, "validators", 2, "number of validator nodes (4 by default for rehearsal)")
	cmd.Flags().IntVar(&in.TestAccounts, "test-accounts", 5, "number of funded test accounts (none for rehearsal)")
	cmd.Flags().StringVar(&in.ChainID, "chain-id", "", "chain ID (default: the profile's, or "+lab.RehearsalChainID+" for rehearsal)")
	cmd.Flags().StringVar(&fork, "fork", "", "fork the chain state of a snapshot: a profile snapshot name, a URL, or a .tar.lz4|gz|zst file")
	cmd.Flags().StringVar(&forkMethod, "fork-method", lab.ForkExport, "how to fork: export to a genesis, in-place with the chain binary, or rehearsal for XRPL EVM testnet")
	cmd.Flags().Int64Var(&rehearsal.input.Height, "fork-height", 0, "last real block height for rehearsal (default: the snapshot height)")
	cmd.Flags().StringVar(&rehearsal.input.RPC, "fork-rpc", "", "HTTP(S) archive CometBFT RPC for --fork-height")
	cmd.Flags().StringVar(&rehearsal.start, "start-time", "", "time of the first rehearsal block (RFC3339 with a time zone)")
	cmd.Flags().IntVar(&rehearsal.input.Rate, "clock-rate", 0, "rehearsal clock multiplier, from 1 to 1000 (default: "+strconv.Itoa(lab.DefaultClockRate)+")")
	cmd.Flags().BoolVar(&keepWork, "keep-snapshot-work", false, "keep the extracted snapshot data after the export instead of deleting it")
	cmd.Flags().BoolVar(&cosmovisor, "cosmovisor", false, "run every node under cosmovisor, which then switches binaries at an upgrade")
	cmd.Flags().BoolVar(&cosmovisorDownload, "cosmovisor-download", false, "let cosmovisor download upgrade binaries from the plan info instead of forklab placing them (implies --cosmovisor)")
	cmd.Flags().StringVar(&cosmovisorPath, "cosmovisor-bin", "", "cosmovisor binary to use instead of the version forklab pins (implies --cosmovisor)")
	cmd.Flags().StringVar(&runtimeName, "runtime", lab.RuntimeHost, "where the nodes run: host processes, or docker for one container per node")
	cmd.Flags().StringVar(&in.Image, "image", "", "container image for --runtime docker instead of the one forklab builds")
	cmd.Flags().IntVar(&portOffset, "port-offset", 0, "add this to every default port, such as 1000 for RPC on 27657 (default: the first block of 1000 that no other lab has and nothing listens on, which is 0 for the first lab)")
	_ = cmd.MarkFlagRequired("profile")
	_ = cmd.MarkFlagRequired("version")
	return cmd
}

type rehearsalFlags struct {
	input lab.RehearsalInput
	start string
}

func (r *rehearsalFlags) parse(cmd *cobra.Command, method string) error {
	flags := cmd.Flags()
	if method != lab.ForkRehearsal {
		for _, name := range []string{"fork-height", "fork-rpc", "start-time", "clock-rate"} {
			if flags.Changed(name) {
				return output.Usagef("--%s needs --fork-method %s", name, lab.ForkRehearsal)
			}
		}
		return nil
	}
	if flags.Changed("fork-height") {
		if r.input.Height <= 0 {
			return output.Usagef("--fork-height must be positive")
		}
		if r.input.RPC == "" {
			return output.Usagef("--fork-height needs --fork-rpc")
		}
		u, err := url.Parse(r.input.RPC)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return output.Usagef("--fork-rpc must be an HTTP(S) archive RPC URL")
		}
	} else if flags.Changed("fork-rpc") {
		return output.Usagef("--fork-rpc needs --fork-height")
	}
	if flags.Changed("start-time") {
		start, err := time.Parse(time.RFC3339, r.start)
		if err != nil {
			return output.Usagef("--start-time must be RFC3339 with a time zone")
		}
		r.input.Start = start
	}
	if !flags.Changed("clock-rate") {
		r.input.Rate = lab.DefaultClockRate
	} else if r.input.Rate < 1 || r.input.Rate > 1000 {
		return output.Usagef("--clock-rate must be between 1 and 1000")
	}
	return nil
}

func labProfile(base profile.Entry, f binaryFlags, version string) (profile.Entry, error) {
	hasFields := false
	for i, specs := range f.binaryFields {
		for _, spec := range specs {
			hasFields = true
			target, _, ok := strings.Cut(spec, "=")
			if !ok || target != version {
				return profile.Entry{}, output.Usagef("--%s must target --version %s", binaryFieldFlags[i].flag, version)
			}
		}
	}
	if len(f.binaries) == 0 {
		if hasFields {
			return profile.Entry{}, output.Usagef("binary metadata requires --binary for --version %s", version)
		}
		return base, nil
	}
	if len(f.binaries) != 1 {
		return profile.Entry{}, output.Usagef("provide exactly one --binary for --version %s", version)
	}
	target, _, err := parseBinaryFlag(f.binaries[0])
	if err != nil {
		return profile.Entry{}, err
	}
	if target != version {
		return profile.Entry{}, output.Usagef("--binary must target --version %s", version)
	}
	d := base.Snapshot()
	d.Binaries = maps.Clone(d.Binaries)
	if err := f.apply(&d); err != nil {
		return profile.Entry{}, err
	}
	b := d.Binaries[version]
	for _, location := range []*string{&b.Path, &b.Src} {
		if *location == "" {
			continue
		}
		absolute, err := paths.UserPath(*location)
		if err != nil {
			return profile.Entry{}, err
		}
		*location = absolute
	}
	d.Binaries[version] = b
	p, err := d.Profile()
	if err != nil {
		return profile.Entry{}, withFlagHints(err)
	}
	base.Doc, base.Profile = d, p
	return base, nil
}

// forkSource turns the --fork argument into a URL or an existing file: a
// profile snapshot name first, then a URL, then a file.
func forkSource(p profile.Profile, arg string, vars profile.Vars) (string, error) {
	if t, ok := p.Snapshots[arg]; ok {
		return t.Expand(vars), nil
	}
	if snapshot.IsURL(arg) {
		return arg, nil
	}
	if _, err := os.Stat(arg); err != nil {
		known := "profile " + p.Name + " has no snapshots"
		if len(p.Snapshots) > 0 {
			known = "profile " + p.Name + " snapshots: " + strings.Join(slices.Sorted(maps.Keys(p.Snapshots)), ", ")
		}
		return "", fmt.Errorf("--fork %s is not a snapshot name, a URL, or a file (%s): %w", arg, known, err)
	}
	return arg, nil
}

func expand(ts []profile.Template, vars profile.Vars) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Expand(vars))
	}
	return out
}

// fetchSnapshot downloads src into <root>/snapshots, or uses the cached or
// local archive. Progress goes to stderr unless --json or a reporter is
// set; log is where the step lines of what follows go, or nil.
func fetchSnapshot(ctx context.Context, a *app, stderr io.Writer, root, src string, report taskprogress.Reporter) (archive string, log io.Writer, err error) {
	bar := &progress{w: stderr, last: -1}
	var onProgress snapshot.Progress
	if !a.json && report == nil {
		log, onProgress = stderr, bar.update
	}
	snapshots := filepath.Join(root, "snapshots")
	phase := "snapshot.fetch"
	var message string
	if snapshot.IsURL(src) {
		if _, statErr := os.Stat(filepath.Join(snapshots, snapshot.Key(src))); statErr == nil {
			message = "Reusing cached snapshot archive"
		} else {
			message = "Fetching snapshot archive"
		}
	} else {
		message = "Using local snapshot archive"
	}
	report.Emit(phase, message, taskprogress.Started)
	previous := onProgress
	downloaded := false
	archive, err = snapshot.Fetch(ctx, nil, src, snapshots, func(done, total int64) {
		if previous != nil {
			previous(done, total)
		}
		downloaded = downloaded || done > 0
		report.Bytes(phase, "Downloading snapshot", done, total)
	})
	bar.end()
	if err != nil {
		return "", nil, err
	}
	completed := "Local snapshot archive ready"
	if snapshot.IsURL(src) {
		completed = "Reused cached snapshot archive"
		if downloaded {
			completed = "Snapshot downloaded"
		}
	}
	report.Emit(phase, completed, taskprogress.Completed)
	return archive, log, nil
}

// exportSnapshot downloads src into <root>/snapshots and exports its state
// under <root>/snapshots/work/<key>. Progress and step lines go to stderr
// unless --json is set.
func exportSnapshot(ctx context.Context, a *app, stderr io.Writer, root, src string, in snapshot.ExportInput) (archive, exported string, err error) {
	archive, log, err := fetchSnapshot(ctx, a, stderr, root, src, in.Reporter)
	if err != nil {
		return "", "", err
	}
	in.Archive, in.WorkDir, in.Log = archive, filepath.Join(root, "snapshots", "work", snapshot.Key(src)), log
	out, err := snapshot.Export(ctx, in)
	if err != nil {
		return "", "", err
	}
	if out.Cached && log != nil {
		_, _ = fmt.Fprintf(log, "reusing export %s\n", out.Path)
	}
	return archive, out.Path, nil
}

// extractSnapshot downloads src into <root>/snapshots and extracts its
// data directory into the node home, for a fork in place.
func extractSnapshot(ctx context.Context, a *app, stderr io.Writer, root, src, home string, report taskprogress.Reporter) (string, error) {
	archive, log, err := fetchSnapshot(ctx, a, stderr, root, src, report)
	if err != nil {
		return "", err
	}
	report.Emit("snapshot.extract", "Extracting snapshot", taskprogress.Started)
	if log != nil {
		_, _ = fmt.Fprintf(log, "extract %s into %s\n", archive, filepath.Join(home, "data"))
	}
	if _, err := snapshot.Extract(ctx, archive, home); err != nil {
		return "", err
	}
	report.Emit("snapshot.extract", "Snapshot extracted", taskprogress.Completed)
	return archive, nil
}

// labRow is one lab list row. A lab whose lab.yaml cannot be read has a nil
// Config and an Error, so it can still be shown and deleted.
type labRow struct {
	*lab.Config
	Name    string `json:"name"`
	Dir     string `json:"dir"`
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

type labList []labRow

func (l labList) WriteHuman(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tPROFILE\tMODE\tVERSION\tVALIDATORS\tCHAIN ID\tRPC\tSTATE")
	for _, r := range l {
		state := "stopped"
		if r.Running {
			state = "running"
		}
		if r.Config != nil && r.Runtime == lab.RuntimeDocker {
			state += ", docker"
		}
		if r.Config == nil {
			_, _ = fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t-\t-\t%s, broken: %s\n", r.Name, state, r.Error)
			continue
		}
		rpc := "-"
		if len(r.Nodes) > 0 {
			rpc = strconv.Itoa(r.Nodes[0].RPCPort())
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", r.Name, r.Profile.Name, r.Mode, versionText(*r.Config), r.Validators, r.ChainID, rpc, state)
	}
	return tw.Flush()
}

// versionText is the version the nodes run, with the creation version when
// an upgrade or a restart moved them off it.
func versionText(c lab.Config) string {
	var running []string
	for _, n := range c.Nodes {
		if !slices.Contains(running, n.Version) {
			running = append(running, n.Version)
		}
	}
	if len(running) == 0 || (len(running) == 1 && running[0] == c.Version) {
		return c.Version
	}
	return strings.Join(running, ", ") + " (created " + c.Version + ")"
}

func newLabListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List labs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := labs()
			if err != nil {
				return err
			}
			rows, err := l.List()
			if err != nil {
				return err
			}
			out := labList{}
			for _, r := range rows {
				out = append(out, labRow{Config: r.Config, Name: r.Name, Dir: r.Dir, Running: running(r.Dir), Error: r.Error})
			}
			return a.print(cmd, out)
		},
	}
}

func newLabShowCmd(a *app) *cobra.Command {
	var showMnemonics bool
	cmd := &cobra.Command{
		ValidArgsFunction: completeLabs,
		Use:               "show <name>",
		Short:             "Show a lab's nodes, ports, and keys",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := labs()
			if err != nil {
				return err
			}
			if err := lab.CheckName(args[0]); err != nil {
				return output.Usage(err)
			}
			c, dir, err := l.Get(args[0])
			if err != nil {
				return err
			}
			actionLab = c.Name
			v := labView{Config: c, Dir: dir, Running: running(dir)}
			if showMnemonics {
				data, err := os.ReadFile(lab.MnemonicsPath(dir))
				if err != nil {
					return err
				}
				v.Mnemonics = []lab.Mnemonic{}
				if err := json.Unmarshal(data, &v.Mnemonics); err != nil {
					return fmt.Errorf("%s: %w", lab.MnemonicsPath(dir), err)
				}
			}
			return a.print(cmd, v)
		},
	}
	cmd.Flags().BoolVar(&showMnemonics, "show-mnemonics", false, "include every key's mnemonic")
	return cmd
}

type labDeleted struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

func (d labDeleted) WriteHuman(w io.Writer) error {
	_, err := fmt.Fprintf(w, "deleted lab %s (%s)\n", d.Name, d.Dir)
	return err
}

func newLabDeleteCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		ValidArgsFunction: completeLabs,
		Use:               "delete <name>",
		Short:             "Delete a lab and everything in its directory; a running one only with --force",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := labs()
			if err != nil {
				return err
			}
			if err := lab.CheckName(args[0]); err != nil {
				return output.Usage(err)
			}
			actionLab = args[0]
			if force {
				dir, err := l.Path(args[0])
				if err != nil {
					return err
				}
				// A lab with no nodes.json has nothing to bring down.
				if _, _, err := downLab(cmd.Context(), dir, supervisor.DefaultStopTimeout); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("lab %s: down: %w", args[0], err)
				}
			}
			dir, err := l.Delete(args[0])
			if errors.Is(err, lab.ErrNotFound) {
				actionLab = ""
			}
			if errors.Is(err, lab.ErrRunning) {
				return fmt.Errorf("%w; stop it first with forklab lab down %s, or pass --force", err, args[0])
			}
			if err != nil {
				return err
			}
			return a.print(cmd, labDeleted{Name: args[0], Dir: dir})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "bring the lab down first if it is running")
	return cmd
}
