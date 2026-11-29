package lab

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/progress"
	"github.com/kevinpita/forklab/internal/supervisor"
)

const (
	RehearsalChainID    = "xrplevm_1449000-1"
	RehearsalValidators = 4
	DefaultClockRate    = 8
)

type RehearsalInput struct {
	Height int64
	RPC    string
	Start  time.Time
	Rate   int
}

func CheckRehearsal(p profile.Profile, version, chain string, validators int, runtimeName string) error {
	switch {
	case p.BinaryName != "exrpd":
		return fmt.Errorf("rehearsal requires the exrpd chain binary")
	case version != "11.3.0":
		return fmt.Errorf("rehearsal requires exrpd version 11.3.0")
	case chain != RehearsalChainID:
		return fmt.Errorf("rehearsal requires chain ID %s", RehearsalChainID)
	case validators != RehearsalValidators:
		return fmt.Errorf("rehearsal requires exactly %d validators", RehearsalValidators)
	case runtimeName != "" && runtimeName != RuntimeHost:
		return fmt.Errorf("rehearsal requires the host runtime")
	}
	return nil
}

type rehearsalResult struct {
	Height    int64     `json:"height"`
	AppHash   string    `json:"app_hash"`
	FirstTime time.Time `json:"first_time"`
	Operators []string  `json:"operators"`
	Addresses []string  `json:"addresses"`
}

func (b *builder) forkRehearsal(c *Config) error {
	b.in.Reporter.Emit("lab.rehearsal", "Preparing rehearsal", progress.Started)
	helper, err := supervisor.RehearsalHelper()
	if err != nil {
		return err
	}
	home := b.home(0)
	archive, err := b.in.Fork.InPlace(b.cli.ctx, home)
	if err != nil {
		return err
	}
	c.Fork.Archive = archive
	dataDir := filepath.Join(home, "data")
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "application.db", "state.db", "blockstore.db":
			if !entry.IsDir() {
				return fmt.Errorf("snapshot %s is not a directory", entry.Name())
			}
		default:
			if err := os.RemoveAll(filepath.Join(dataDir, entry.Name())); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"application.db", "state.db", "blockstore.db"} {
		info, err := os.Lstat(filepath.Join(dataDir, name))
		if err != nil {
			return fmt.Errorf("snapshot %s: %w", name, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("snapshot %s is not a directory", name)
		}
	}
	if err := os.WriteFile(filepath.Join(dataDir, "priv_validator_state.json"), []byte(zeroValidatorState), 0o600); err != nil {
		return err
	}
	if err := b.normalizeGenesis(); err != nil {
		return err
	}
	r := b.in.Fork.Rehearsal
	result, err := b.prepareRehearsal(helper, r)
	if err != nil {
		return err
	}
	hash, err := hex.DecodeString(result.AppHash)
	if err != nil || len(hash) != 32 || result.Height <= 0 || result.FirstTime.IsZero() || len(result.Operators) != len(c.Nodes) || len(result.Addresses) != len(c.Nodes) {
		return fmt.Errorf("prepare rehearsal returned invalid anchor or validator details")
	}
	if r.Height > 0 && result.Height != r.Height {
		return fmt.Errorf("prepare rehearsal returned height %d, requested %d", result.Height, r.Height)
	}
	c.Fork.Height, c.Fork.AppHash, c.Fork.FirstTime, c.Fork.ClockRate = result.Height, strings.ToUpper(result.AppHash), result.FirstTime, r.Rate
	for i := range c.Nodes {
		if result.Operators[i] == "" || !strings.HasPrefix(result.Addresses[i], "unix://") || len(result.Addresses[i]) == len("unix://") {
			return fmt.Errorf("prepare rehearsal returned invalid validator %d details", i)
		}
		c.Nodes[i].Operator = result.Operators[i]
		path := filepath.Join(b.home(i), "config", "config.toml")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		doc := parseTOML(data)
		if err := doc.setString("priv_validator_laddr", result.Addresses[i]); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err := os.WriteFile(path, doc.bytes(), 0o644); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(dataDir, "cs.wal")); err != nil {
		return err
	}
	for i := 1; i < len(c.Nodes); i++ {
		for _, name := range []string{"application.db", "state.db", "blockstore.db"} {
			dst := filepath.Join(b.home(i), "data", name)
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
			if err := copyTree(filepath.Join(dataDir, name), dst); err != nil {
				return fmt.Errorf("copy %s to %s: %w", name, c.Nodes[i].Name, err)
			}
		}
	}
	b.in.Reporter.Emit("lab.rehearsal", "Rehearsal prepared", progress.Completed)
	return nil
}

func (b *builder) prepareRehearsal(helper string, r *RehearsalInput) (rehearsalResult, error) {
	start := ""
	if !r.Start.IsZero() {
		start = r.Start.UTC().Format(time.RFC3339Nano)
	}
	cmd := exec.CommandContext(b.cli.ctx, helper, "prepare", b.partial, b.dir, b.cli.bin, r.RPC, strconv.FormatInt(r.Height, 10), start, strconv.Itoa(r.Rate))
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second
	var stderr stderrTail
	cmd.Stderr = io.MultiWriter(b.cli.log, &stderr)
	out, err := cmd.Output()
	if err != nil {
		if detail := lastLine(string(stderr)); detail != "" {
			return rehearsalResult{}, fmt.Errorf("prepare rehearsal: %w: %s", err, detail)
		}
		return rehearsalResult{}, fmt.Errorf("prepare rehearsal: %w", err)
	}
	var result rehearsalResult
	if err := json.Unmarshal(out, &result); err != nil {
		return rehearsalResult{}, fmt.Errorf("prepare rehearsal output: %w", err)
	}
	return result, nil
}

type stderrTail []byte

func (t *stderrTail) Write(p []byte) (int, error) {
	const limit = 8192
	n := len(p)
	if n >= limit {
		*t = append((*t)[:0], p[n-limit:]...)
		return n, nil
	}
	if excess := len(*t) + n - limit; excess > 0 {
		copy(*t, (*t)[excess:])
		*t = (*t)[:len(*t)-excess]
	}
	*t = append(*t, p...)
	return n, nil
}
