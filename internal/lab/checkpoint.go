package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/kevinpita/forklab/internal/control"
	"github.com/kevinpita/forklab/internal/snapshot"
	"github.com/kevinpita/forklab/internal/supervisor"
)

// A checkpoint is a copy of everything in a stopped lab that changes as its
// chain runs, kept in the lab directory so it goes with the lab:
//
//	<lab>/checkpoints/<name>/
//	    checkpoint.json   what Checkpoint describes
//	    nodes.json        each node's binary and arguments
//	    upgrade.json      pending plan, halts, completed plan; absent when none
//	    pause.json        the pause in effect; absent when none
//	    node0..N-1/       every node home entry that kept does not name
//
// Genesis, node keys, and node configuration never change after creation
// and are not copied. Neither are node.log, which only grows, and node.pid:
// a stopped node has no process, and the log offset a pid file carries is
// only right for the run that wrote it.
const (
	checkpointsDir     = "checkpoints"
	checkpointManifest = "checkpoint.json"
	checkpointLock     = "checkpoint.lock"
	restoreSuffix      = ".restore"
)

var (
	// ErrCheckpointNotFound means the lab has no checkpoint of the name.
	ErrCheckpointNotFound = errors.New("checkpoint not found")
	// ErrCheckpointExists means a save would replace a checkpoint.
	ErrCheckpointExists = errors.New("checkpoint already exists")
	// ErrCheckpointBinary means a file the checkpoint's nodes ran is gone.
	ErrCheckpointBinary = errors.New("a binary of the checkpoint is gone")
	// ErrCheckpointBusy means a save, a restore, or a delete of the lab's
	// checkpoints is running.
	ErrCheckpointBusy = errors.New("another checkpoint command is running")
	// ErrCheckpointDamaged means a checkpoint lacks a file it must have, or
	// holds other state than its checkpoint.json describes.
	ErrCheckpointDamaged = errors.New("its files are not what checkpoint.json describes")
)

// restoreStaged runs when a restore holds its own copy of everything it
// takes from the checkpoint and has not yet changed the lab. Tests set it.
var restoreStaged = func() {}

// Checkpoint is checkpoint.json.
type Checkpoint struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// Height is the highest height a validator had signed when the lab was
	// stopped: the last committed block, or the one after it when the stop
	// interrupted a round.
	Height    int64 `json:"height"`
	SizeBytes int64 `json:"size_bytes"`
	// Reflink says that the file system shares blocks between a copy and
	// its original, so the save, or the restore that returns this, took no
	// space of its own.
	Reflink bool `json:"reflink"`
	// Upgrade is the plan that was pending, and PauseHeight the height of
	// the pause that was in effect.
	Upgrade     *CheckpointUpgrade `json:"upgrade,omitempty"`
	PauseHeight int64              `json:"pause_height,omitempty"`
	Nodes       []CheckpointNode   `json:"nodes"`
	// StateFiles is the SHA-256 of each state file the checkpoint holds,
	// by name: nodes.json always, upgrade.json and pause.json when the lab
	// had them. A restore compares it with what it copied, so a lost or
	// changed state file is not taken for state the lab never had.
	StateFiles       map[string]string `json:"state_files"`
	ChainStateSHA256 string            `json:"chain_state_sha256,omitempty"`
}

type CheckpointUpgrade struct {
	Name    string `json:"name"`
	Height  int64  `json:"height"`
	Version string `json:"version"`
}

// CheckpointNode is what one node ran, and the height it had signed.
type CheckpointNode struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Binary  string `json:"binary"`
	Height  int64  `json:"height"`
}

// CheckCheckpointName rejects names that are not one lowercase path segment.
func CheckCheckpointName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%q is not a valid checkpoint name (lowercase letters, digits, - and _)", name)
	}
	return nil
}

func checkpointDir(dir, name string) string { return filepath.Join(dir, checkpointsDir, name) }

// lockCheckpoints takes the checkpoint lock of the lab in dir. A save, a
// restore, and a delete hold it while they run, so no two of them work on
// the lab at once. It does not wait: when another one holds the lock the
// error is ErrCheckpointBusy.
func lockCheckpoints(dir string) (unlock func(), err error) {
	f, err := supervisor.TryLock(filepath.Join(dir, checkpointLock))
	if errors.Is(err, supervisor.ErrLocked) {
		return nil, fmt.Errorf("lab %s: %w", filepath.Base(dir), ErrCheckpointBusy)
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// lockSupervisor takes the supervisor lock of the lab in dir, the lock
// supervisor.Run takes before it starts or adopts a node. A save and a
// restore hold it while they copy and swap chain state, so no supervisor
// starts on the lab while they run, and a supervisor that does run makes
// them fail with ErrRunning, as does a node left running by a killed one.
func lockSupervisor(dir string) (unlock func(), err error) {
	f, err := supervisor.TryLock(supervisor.Paths{Dir: dir}.Lock())
	if errors.Is(err, supervisor.ErrLocked) {
		return nil, fmt.Errorf("lab %s: %w (its supervisor runs)", filepath.Base(dir), ErrRunning)
	}
	if err != nil {
		return nil, err
	}
	live, err := supervisor.LiveNodes(dir)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if len(live) > 0 {
		_ = f.Close()
		return nil, fmt.Errorf("lab %s: %w (nodes %v have no supervisor)", filepath.Base(dir), ErrRunning, live)
	}
	return func() { _ = f.Close() }, nil
}

// stateFiles are the files next to lab.yaml that change with the chain
// state. A checkpoint directory holds them under the same names. A lab
// always has the first, nodes.json; the others are absent when there is no
// upgrade state and no pause.
func stateFiles(dir string) []string {
	p := supervisor.Paths{Dir: dir}
	return []string{p.Nodes(), p.Upgrade(), control.StatePath(dir)}
}

// planAndPause reads the pending plan and the height of the pause from the
// state files in dir, nil and 0 when there is none.
func planAndPause(dir string) (*CheckpointUpgrade, int64, error) {
	var plan *CheckpointUpgrade
	if up, err := supervisor.LoadUpgrade(dir); err != nil {
		return nil, 0, err
	} else if up != nil {
		plan = &CheckpointUpgrade{Name: up.Name, Height: up.Height, Version: up.Version}
	}
	pause, err := control.Load(dir)
	if err != nil || pause == nil {
		return plan, 0, err
	}
	return plan, pause.Height, nil
}

// kept reports whether a checkpoint leaves an entry of s's home alone.
func kept(s supervisor.NodeSpec, entry string) bool {
	switch filepath.Join(s.Home, entry) {
	case s.LogPath, s.PidPath:
		return true
	}
	return entry == "config" || entry == "keyring-test"
}

// homeState lists the entries of s's home that a checkpoint holds, such as
// data, cosmovisor, and wasm, and the bytes in their files.
func homeState(s supervisor.NodeSpec) (entries []string, size int64, err error) {
	all, err := os.ReadDir(s.Home)
	if err != nil {
		return nil, 0, err
	}
	for _, e := range all {
		if kept(s, e.Name()) {
			continue
		}
		entries = append(entries, e.Name())
		err := filepath.WalkDir(filepath.Join(s.Home, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			info, err := d.Info()
			size += info.Size()
			return err
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return entries, size, nil
}

// signedHeight reads the height of the last vote the validator at home
// signed, 0 when it has signed none.
func signedHeight(home string) (int64, error) {
	path := filepath.Join(home, "data", "priv_validator_state.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var st struct {
		Height string `json:"height"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	h, err := strconv.ParseInt(st.Height, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	return h, nil
}

// SaveCheckpoint copies the chain state of the lab in dir into a checkpoint
// named name. replace allows it to take the place of one that exists. The
// lab must be down, with no supervisor: nothing may write while the copy
// runs, and no supervisor can start until it ends. It fails with
// ErrRunning while a supervisor or a node of the lab runs, and with
// ErrCheckpointBusy while another save, a restore, or a delete of the
// lab's checkpoints runs.
func SaveCheckpoint(dir, name string, replace bool) (Checkpoint, error) {
	if err := CheckCheckpointName(name); err != nil {
		return Checkpoint{}, err
	}
	unlock, err := lockCheckpoints(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	defer unlock()
	unlockSupervisor, err := lockSupervisor(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	defer unlockSupervisor()
	c, err := Load(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	specs, err := supervisor.LoadNodes(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	if len(specs) != len(c.Nodes) {
		return Checkpoint{}, fmt.Errorf("nodes.json has %d nodes but lab.yaml %d", len(specs), len(c.Nodes))
	}
	dst := checkpointDir(dir, name)
	if _, err := os.Stat(dst); err == nil && !replace {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w", name, ErrCheckpointExists)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Checkpoint{}, err
	}
	cp := Checkpoint{Name: name, CreatedAt: time.Now().UTC().Truncate(time.Second), Reflink: canClone(dir)}
	if cp.Upgrade, cp.PauseHeight, err = planAndPause(dir); err != nil {
		return Checkpoint{}, err
	}
	entries := make([][]string, len(specs))
	for i, s := range specs {
		var size int64
		if entries[i], size, err = homeState(s); err != nil {
			return Checkpoint{}, err
		}
		height, err := signedHeight(s.Home)
		if err != nil {
			return Checkpoint{}, err
		}
		cp.Nodes = append(cp.Nodes, CheckpointNode{Name: s.Name, Version: c.Nodes[i].Version, Binary: s.Binary, Height: height})
		cp.Height, cp.SizeBytes = max(cp.Height, height), cp.SizeBytes+size
	}
	if !cp.Reflink {
		if err := snapshot.CheckFreeSpace(dir, cp.SizeBytes, "the chain state of every node"); err != nil {
			return Checkpoint{}, err
		}
	}

	partial := dst + partialSuffix
	if err := os.RemoveAll(partial); err != nil {
		return Checkpoint{}, err
	}
	defer func() { _ = os.RemoveAll(partial) }()
	if err := os.MkdirAll(partial, 0o755); err != nil {
		return Checkpoint{}, err
	}
	for i, f := range stateFiles(dir) {
		if err := copyTree(f, stateFiles(partial)[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Checkpoint{}, err
		}
	}
	for i, s := range specs {
		home := filepath.Join(partial, s.Name)
		if err := os.Mkdir(home, 0o755); err != nil {
			return Checkpoint{}, err
		}
		for _, e := range entries[i] {
			if err := copyTree(filepath.Join(s.Home, e), filepath.Join(home, e)); err != nil {
				return Checkpoint{}, fmt.Errorf("copy %s of %s: %w", e, s.Name, err)
			}
		}
	}
	if cp.StateFiles, err = stateDigests(partial); err != nil {
		return Checkpoint{}, err
	}
	if cp.ChainStateSHA256, _, err = chainStateDigest(partial, specs); err != nil {
		return Checkpoint{}, err
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return Checkpoint{}, err
	}
	if err := os.WriteFile(filepath.Join(partial, checkpointManifest), append(data, '\n'), 0o644); err != nil {
		return Checkpoint{}, err
	}
	if err := os.RemoveAll(dst); err != nil {
		return Checkpoint{}, err
	}
	return cp, os.Rename(partial, dst)
}

// GetCheckpoint reads the checkpoint named name of the lab in dir.
func GetCheckpoint(dir, name string) (Checkpoint, error) {
	if err := CheckCheckpointName(name); err != nil {
		return Checkpoint{}, err
	}
	path := filepath.Join(checkpointDir(dir, name), checkpointManifest)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w", name, ErrCheckpointNotFound)
	}
	if err != nil {
		return Checkpoint{}, err
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return Checkpoint{}, fmt.Errorf("%s: %w", path, err)
	}
	return cp, nil
}

// Checkpoints lists the checkpoints of the lab in dir by name, skipping
// what a save or a restore is still working on.
func Checkpoints(dir string) ([]Checkpoint, error) {
	entries, err := os.ReadDir(filepath.Join(dir, checkpointsDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := []Checkpoint{}
	for _, e := range entries {
		if !e.IsDir() || CheckCheckpointName(e.Name()) != nil {
			continue
		}
		cp, err := GetCheckpoint(dir, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, nil
}

// DeleteCheckpoint removes the checkpoint named name of the lab in dir. It
// fails with ErrCheckpointBusy while a save, a restore, or another delete
// of the lab's checkpoints runs.
func DeleteCheckpoint(dir, name string) error {
	unlock, err := lockCheckpoints(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := GetCheckpoint(dir, name); err != nil {
		return err
	}
	return os.RemoveAll(checkpointDir(dir, name))
}

// RestoreCheckpoint puts the lab in dir back in the state the checkpoint
// named name holds: every node's chain state, binary, version, and
// arguments, the upgrade state, and the pause. The lab must be down, with
// no supervisor, and no supervisor can start until the restore ends.
// Everything the restore takes from the checkpoint is first copied next to
// the lab's data and checked against checkpoint.json, and only then swapped
// in: a copy that fails, or a checkpoint that is not what it describes
// (ErrCheckpointDamaged), leaves the lab as it was, and the swap reads
// nothing from the checkpoint. A restore that stops during the swap is
// finished by running it again. It fails with ErrRunning while a
// supervisor or a node of the lab runs, and with ErrCheckpointBusy while a
// save, another restore, or a delete of the lab's checkpoints runs.
func RestoreCheckpoint(dir, name string) (Checkpoint, error) {
	unlock, err := lockCheckpoints(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	defer unlock()
	unlockSupervisor, err := lockSupervisor(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	defer unlockSupervisor()
	cp, err := GetCheckpoint(dir, name)
	if err != nil {
		return Checkpoint{}, err
	}
	if cp.ChainStateSHA256 == "" {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w: no chain-state digest in checkpoint.json", name, ErrCheckpointDamaged)
	}
	c, err := Load(dir)
	if err != nil {
		return Checkpoint{}, err
	}
	src := checkpointDir(dir, name)
	stage := src + restoreSuffix
	if err := os.RemoveAll(stage); err != nil {
		return Checkpoint{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Mkdir(stage, 0o755); err != nil {
		return Checkpoint{}, err
	}
	for i, f := range stateFiles(src) {
		if err := copyTree(f, stateFiles(stage)[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Checkpoint{}, err
		}
	}
	specs, err := supervisor.LoadNodes(stage)
	if errors.Is(err, fs.ErrNotExist) {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w: it has no nodes.json", name, ErrCheckpointDamaged)
	}
	if err != nil {
		return Checkpoint{}, err
	}
	if len(specs) != len(c.Nodes) || len(cp.Nodes) != len(c.Nodes) {
		return Checkpoint{}, fmt.Errorf("checkpoint %s holds %d nodes but the lab has %d", name, len(specs), len(c.Nodes))
	}
	for i, s := range specs {
		if home := NodeHome(dir, c.Nodes[i]); s.Home != home {
			return Checkpoint{}, fmt.Errorf("checkpoint %s was saved with %s at %s, which is now %s; a lab cannot be moved", name, s.Name, s.Home, home)
		}
	}
	if err := supervisor.CheckExecutables(stage); err != nil {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w: %w; put the file back, or fetch its version again with forklab binary fetch", name, ErrCheckpointBinary, err)
	}
	if cp.Reflink = canClone(dir); !cp.Reflink {
		if err := snapshot.CheckFreeSpace(dir, cp.SizeBytes, "the size of checkpoint "+name); err != nil {
			return Checkpoint{}, err
		}
	}
	for _, s := range specs {
		if err := copyTree(filepath.Join(src, s.Name), filepath.Join(stage, s.Name)); err != nil {
			return Checkpoint{}, fmt.Errorf("copy %s: %w", s.Name, err)
		}
	}
	if err := checkStaged(stage, cp, specs); err != nil {
		return Checkpoint{}, fmt.Errorf("checkpoint %s: %w: %w", name, ErrCheckpointDamaged, err)
	}
	restoreStaged()
	for _, s := range specs {
		if err := swapHome(s, filepath.Join(stage, s.Name)); err != nil {
			return Checkpoint{}, fmt.Errorf("restore %s: %w; run the restore again", s.Name, err)
		}
	}
	for i, f := range stateFiles(dir) {
		if err := moveState(stateFiles(stage)[i], f, i > 0); err != nil {
			return Checkpoint{}, fmt.Errorf("%w; run the restore again", err)
		}
	}
	for i := range c.Nodes {
		c.Nodes[i].Version = cp.Nodes[i].Version
	}
	return cp, Save(dir, c)
}

// checkStaged fails unless the copy of a checkpoint in stage is what cp
// describes: each node on its binary at the signed height, the same chain
// state, pending plan, pause, and top-level state files.
func checkStaged(stage string, cp Checkpoint, specs []supervisor.NodeSpec) error {
	for i, s := range specs {
		n, home := cp.Nodes[i], filepath.Join(stage, s.Name)
		info, err := os.Lstat(home)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("staged home of %s is not a directory", s.Name)
		}
		height, err := signedHeight(home)
		if err != nil {
			return err
		}
		if s.Name != n.Name || s.Binary != n.Binary || height != n.Height {
			return fmt.Errorf("it holds %s on %s at height %d, not %s on %s at height %d", s.Name, s.Binary, height, n.Name, n.Binary, n.Height)
		}
	}
	digest, size, err := chainStateDigest(stage, specs)
	if err != nil {
		return err
	}
	if size != cp.SizeBytes {
		return fmt.Errorf("it holds %d bytes of chain state, not %d", size, cp.SizeBytes)
	}
	if digest != cp.ChainStateSHA256 {
		return errors.New("its chain state differs from the saved node homes")
	}
	plan, pause, err := planAndPause(stage)
	if err != nil {
		return err
	}
	if (plan == nil) != (cp.Upgrade == nil) || plan != nil && *plan != *cp.Upgrade {
		return errors.New("its upgrade.json does not hold the pending plan")
	}
	if pause != cp.PauseHeight {
		return fmt.Errorf("its pause is at height %d, not %d", pause, cp.PauseHeight)
	}
	held, err := stateDigests(stage)
	if err != nil {
		return err
	}
	for _, f := range stateFiles(stage) {
		if name := filepath.Base(f); held[name] != cp.StateFiles[name] {
			return fmt.Errorf("its %s is not the one the save wrote", name)
		}
	}
	return nil
}

// chainStateDigest hashes the copied homes in nodes.json order. Each record
// has a type and a NUL-terminated relative path, followed by a fixed-size
// file hash or a NUL-terminated link target. WalkDir orders entries by name.
func chainStateDigest(dir string, specs []supervisor.NodeSpec) (string, int64, error) {
	tree := os.DirFS(dir)
	h, fileHash := sha256.New(), sha256.New()
	var digest [sha256.Size]byte
	var size int64
	for _, s := range specs {
		err := fs.WalkDir(tree, s.Name, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			switch {
			case d.IsDir():
				_, _ = fmt.Fprintf(h, "d%s\x00", path)
			case d.Type()&fs.ModeSymlink != 0:
				target, err := fs.ReadLink(tree, path)
				if err != nil {
					return err
				}
				_, _ = fmt.Fprintf(h, "l%s\x00%s\x00", path, target)
			case d.Type().IsRegular():
				f, err := tree.Open(path)
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				fileHash.Reset()
				n, err := io.Copy(fileHash, f)
				if err != nil {
					return err
				}
				size += n
				_, _ = fmt.Fprintf(h, "f%s\x00", path)
				_, _ = h.Write(fileHash.Sum(digest[:0]))
			}
			return nil
		})
		if err != nil {
			return "", 0, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// stateDigests returns the SHA-256 of each state file in dir, by name. A
// state file that is absent has no entry.
func stateDigests(dir string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range stateFiles(dir) {
		data, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		out[filepath.Base(f)] = hex.EncodeToString(sum[:])
	}
	return out, nil
}

// swapHome replaces the chain state in s's home with the entries of staged.
// A pid file goes too: its process is gone, and a supervisor would read the
// log of the run being undone from the offset in it and act on a halt that
// the restored chain has not reached.
func swapHome(s supervisor.NodeSpec, staged string) error {
	old, _, err := homeState(s)
	if err != nil {
		return err
	}
	for _, e := range old {
		if err := os.RemoveAll(filepath.Join(s.Home, e)); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(staged)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(staged, e.Name()), filepath.Join(s.Home, e.Name())); err != nil {
			return err
		}
	}
	if err := os.Remove(s.PidPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// moveState moves the staged state file src to dst. When src does not
// exist and the file is optional, the checkpoint had none and dst goes.
func moveState(src, dst string, optional bool) error {
	err := os.Rename(src, dst)
	if optional && errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return err
}

// canClone reports whether the file system of dir shares blocks between a
// file and its copy, as btrfs does and XFS made with reflink support.
func canClone(dir string) bool {
	var files [2]*os.File
	for i := range files {
		f, err := os.CreateTemp(dir, ".clone-*")
		if err != nil {
			return false
		}
		defer func() {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}()
		files[i] = f
	}
	if _, err := files[0].WriteString("forklab"); err != nil {
		return false
	}
	return cloneFile(files[1], files[0]) == nil
}

// copyTree copies src to dst, which must not exist, with the modes and
// symbolic links as they are. A file shares its blocks with the original
// where the file system can do that, and is copied byte by byte elsewhere.
// Sockets and other special files hold no state and are left out.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.Mkdir(target, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			return copyFile(path, target, info.Mode().Perm())
		}
		return nil
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if cloneFile(out, in) != nil {
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
	}
	return out.Close()
}
