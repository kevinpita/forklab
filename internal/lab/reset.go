package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kevinpita/forklab/internal/control"
	"github.com/kevinpita/forklab/internal/supervisor"
)

// ResetMethod is how a node's chain data was wiped.
type ResetMethod string

const (
	// ResetComet ran the chain's own `comet unsafe-reset-all`.
	ResetComet ResetMethod = "comet"
	// ResetManual removed data/ by hand for binaries without that command.
	ResetManual ResetMethod = "manual"
)

// skipUpgradesFlag is the chain's start flag that names the upgrade heights
// a node passes without running the upgrade.
const skipUpgradesFlag = "--unsafe-skip-upgrades"

// SkipUpgradeArgs splits a node's start arguments into the ones that are
// not --unsafe-skip-upgrades and the values that flag has, in order. A flag
// without a value has the empty value.
func SkipUpgradeArgs(args []string) (rest, values []string) {
	for i := 0; i < len(args); i++ {
		value, matched := strings.CutPrefix(args[i], skipUpgradesFlag+"=")
		if args[i] == skipUpgradesFlag {
			value, matched = "", true
			if i+1 < len(args) {
				i++
				value = args[i]
			}
		}
		if !matched {
			rest = append(rest, args[i])
			continue
		}
		values = append(values, value)
	}
	return rest, values
}

// Reset wipes every node's chain data so the lab replays from genesis on its
// next start. Replaying needs the binary the lab was created with, so every
// node goes back to it (binary is that path, resolved for Config.Version)
// in nodes.json and lab.yaml, a cosmovisor tree is dropped so the next start
// rebuilds it around that binary, and any pending upgrade is forgotten, as
// are the upgrade heights a recovery made the nodes skip.
// Keys and genesis stay. The lab must be down.
func Reset(ctx context.Context, dir, binary string) ([]ResetMethod, error) {
	c, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if !c.CanReplay() {
		return nil, fmt.Errorf("lab %s: %w", c.Name, ErrNoReplay)
	}
	if err := control.Clear(dir); err != nil {
		return nil, err
	}
	specs, err := supervisor.LoadNodes(dir)
	if err != nil {
		return nil, err
	}
	for i := range specs {
		specs[i].Binary = binary
		specs[i].Args, _ = SkipUpgradeArgs(specs[i].Args)
	}
	if err := supervisor.SaveNodes(dir, specs); err != nil {
		return nil, err
	}
	for i := range c.Nodes {
		c.Nodes[i].Version = c.Version
	}
	if err := Save(dir, c); err != nil {
		return nil, err
	}
	if err := os.Remove(supervisor.Paths{Dir: dir}.Upgrade()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	methods := make([]ResetMethod, len(specs))
	for i, s := range specs {
		if methods[i], err = resetNode(ctx, s); err != nil {
			return nil, fmt.Errorf("reset %s: %w", s.Name, err)
		}
		if err := supervisor.ResetCosmovisor(s); err != nil {
			return nil, fmt.Errorf("reset %s: %w", s.Name, err)
		}
	}
	return methods, nil
}

func resetNode(ctx context.Context, s supervisor.NodeSpec) (ResetMethod, error) {
	cli := chainCLI{ctx: ctx, bin: s.Binary, log: io.Discard}
	if cli.helpHas([]string{"comet", "unsafe-reset-all"}, "--keep-addr-book") {
		_, err := cli.run("reset", "comet", "unsafe-reset-all", "--keep-addr-book", "--home", s.Home)
		return ResetComet, err
	}
	return ResetManual, resetData(filepath.Join(s.Home, "data"))
}

// zeroValidatorState is priv_validator_state.json at height 0, which lets the
// validator sign the replayed chain's first blocks again.
const zeroValidatorState = `{
  "height": "0",
  "round": 0,
  "step": 0
}
`

func writeZeroValidatorState(dataDir string) error {
	return os.WriteFile(filepath.Join(dataDir, "priv_validator_state.json"), []byte(zeroValidatorState), 0o600)
}

// resetData empties a node's data directory the way unsafe-reset-all does.
func resetData(dataDir string) error {
	if err := os.RemoveAll(dataDir); err != nil {
		return err
	}
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		return err
	}
	return writeZeroValidatorState(dataDir)
}
