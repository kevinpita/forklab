package lab

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/kevinpita/forklab/internal/supervisor"
)

// writeTree writes files (path to content) under root. A content that
// starts with "->" makes a symbolic link to the rest.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path)
		var err error
		if len(content) > 2 && content[:2] == "->" {
			err = os.Symlink(content[2:], path)
		} else {
			err = os.WriteFile(path, []byte(content), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// readTree returns every file and link under root in writeTree's form.
func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			out[rel] = "->" + link
			return err
		}
		data, err := os.ReadFile(path)
		out[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// checkpointLab writes a two-node lab on chaind 1.0.0 with a pending
// upgrade to 2.0.0. node0 runs under cosmovisor. It returns the lab
// directory and the binaries of both versions.
func checkpointLab(t *testing.T) (dir, v1, v2 string) {
	t.Helper()
	dir, bins := t.TempDir(), t.TempDir()
	v1, v2 = filepath.Join(bins, "chaind-v1"), filepath.Join(bins, "chaind-v2")
	for _, bin := range []string{v1, v2} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var specs []supervisor.NodeSpec
	c := Config{Name: "lab", Mode: ModeFresh, Version: "1.0.0", Validators: 2}
	for i, name := range []string{"node0", "node1"} {
		home := filepath.Join(dir, name)
		specs = append(specs, supervisor.NodeSpec{
			Index: i, Name: name, Binary: v1, Args: []string{"start", "--home", home}, Home: home,
			LogPath: filepath.Join(home, "node.log"), PidPath: filepath.Join(home, "node.pid"),
		})
		c.Nodes = append(c.Nodes, Node{Index: i, Name: name, Version: "1.0.0"})
	}
	specs[0].Cosmovisor = &supervisor.Cosmovisor{Path: v1, Name: "chaind"}
	if err := supervisor.SaveNodes(dir, specs); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, c); err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{
		"upgrade.json":                             `{"plan":{"name":"v2","height":50,"version":"2.0.0","binary":"` + v2 + `","auto_swap":true}}`,
		"node0/config/genesis.json":                "genesis",
		"node0/keyring-test":                       "->../keys/keyring-test",
		"node0/node.log":                           "log before\n",
		"node0/data/application.db/000001.log":     "state at 41",
		"node0/data/priv_validator_state.json":     `{"height":"41","round":0,"step":3}`,
		"node0/wasm/wasm/state/contract.wasm":      "code",
		"node0/cosmovisor/genesis/bin/chaind":      "v1",
		"node0/cosmovisor/upgrades/v2/bin/chaind":  "v2",
		"node0/cosmovisor/current":                 "->genesis",
		"node1/config/genesis.json":                "genesis",
		"node1/node.log":                           "log before\n",
		"node1/data/application.db/000001.log":     "state at 42",
		"node1/data/blockstore.db/000001.log":      "blocks",
		"node1/data/priv_validator_state.json":     `{"height":"42","round":0,"step":1}`,
		"node1/data/evmindexer.db/000001.log":      "evm",
		"node1/data/snapshots/metadata.db/0000001": "snapshots",
	})
	for path, mode := range map[string]fs.FileMode{"node1/data": 0o700, "node1/data/priv_validator_state.json": 0o600, "node0/cosmovisor/genesis/bin/chaind": 0o755} {
		if err := os.Chmod(filepath.Join(dir, path), mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir, v1, v2
}

// TestCheckpointHoldsTheChainStateAndRestoreReturnsToIt saves a lab with a
// pending upgrade, lets the upgrade and a pause change everything a run
// changes, and restores: the lab is back where the save found it, and what
// a checkpoint leaves alone is as the run left it.
func TestCheckpointHoldsTheChainStateAndRestoreReturnsToIt(t *testing.T) {
	dir, v1, v2 := checkpointLab(t)
	saved := readTree(t, dir)
	cp, err := SaveCheckpoint(dir, "pre", false)
	if err != nil {
		t.Fatal(err)
	}
	wantNodes := []CheckpointNode{{Name: "node0", Version: "1.0.0", Binary: v1, Height: 41}, {Name: "node1", Version: "1.0.0", Binary: v1, Height: 42}}
	if cp.Height != 42 || cp.SizeBytes != 116 || !reflect.DeepEqual(cp.Nodes, wantNodes) || cp.Upgrade == nil || *cp.Upgrade != (CheckpointUpgrade{Name: "v2", Height: 50, Version: "2.0.0"}) || cp.PauseHeight != 0 {
		t.Errorf("checkpoint = %+v (upgrade %+v), want height 42, 116 bytes, both nodes on 1.0.0, and the v2 plan", cp, cp.Upgrade)
	}
	held := readTree(t, filepath.Join(dir, "checkpoints", "pre"))
	delete(held, "checkpoint.json")
	want := map[string]string{}
	for name, content := range saved {
		if !slices.Contains([]string{"lab.yaml", "node0/config/genesis.json", "node1/config/genesis.json", "node0/keyring-test", "node0/node.log", "node1/node.log"}, name) {
			want[name] = content
		}
	}
	if !reflect.DeepEqual(held, want) {
		t.Errorf("checkpoint holds\n%v\nwant\n%v", held, want)
	}

	// The upgrade ran: new state, cosmovisor on the plan, both nodes on
	// 2.0.0, a pause, a pid file left by a killed supervisor.
	specs, _ := supervisor.LoadNodes(dir)
	for i := range specs {
		specs[i].Binary = v2
		specs[i].Args = append(specs[i].Args, "--halt-height", "60")
	}
	c, _ := Load(dir)
	for i := range c.Nodes {
		c.Nodes[i].Version = "2.0.0"
	}
	if err := errors.Join(supervisor.SaveNodes(dir, specs), Save(dir, c), os.RemoveAll(filepath.Join(dir, "node0/wasm")), os.RemoveAll(filepath.Join(dir, "node1/data/evmindexer.db"))); err != nil {
		t.Fatal(err)
	}
	after := map[string]string{
		"upgrade.json":                         `{"completed":{"name":"v2","height":50}}`,
		"pause.json":                           `{"height":60,"phase":"paused","args":[["start"],["start"]]}`,
		"node0/data/application.db/000001.log": "state at 60, migrated",
		"node0/data/application.db/000002.log": "more state",
		"node0/data/priv_validator_state.json": `{"height":"60","round":0,"step":3}`,
		"node0/data/upgrade-info.json":         `{"name":"v2","height":50}`,
		"node0/cosmovisor/current":             "->upgrades/v2",
		"node0/node.pid":                       `{"pid":1,"binary":"` + v2 + `","log_offset":11}`,
		"node0/node.log":                       "log before\nUPGRADE \"v2\" NEEDED at height: 50\n",
		"node0/config/app.toml":                "edited",
		"node1/data/application.db/000001.log": "state at 60, migrated",
	}
	writeTree(t, dir, after)

	restored, err := RestoreCheckpoint(dir, "pre")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Height != 42 || !reflect.DeepEqual(restored.Nodes, wantNodes) {
		t.Errorf("restore returned %+v", restored)
	}
	want = saved
	want["node0/node.log"], want["node0/config/app.toml"] = after["node0/node.log"], after["node0/config/app.toml"]
	got := readTree(t, dir)
	for name := range got {
		if rel, _ := filepath.Rel("checkpoints", name); filepath.IsLocal(rel) {
			delete(got, name)
		}
	}
	if !reflect.DeepEqual(got, want) {
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("%s = %q after restore, want %q", name, got[name], want[name])
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("%s is in the lab after restore, want it gone", name)
			}
		}
	}
	for path, mode := range map[string]fs.FileMode{"node1/data": 0o700, "node1/data/priv_validator_state.json": 0o600, "node0/cosmovisor/genesis/bin/chaind": 0o755} {
		if info, err := os.Stat(filepath.Join(dir, path)); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s after restore: %v, %v; want mode %o", path, info, err, mode)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "checkpoints", "*.*")); len(left) != 0 {
		t.Errorf("work directories left behind: %v", left)
	}
}

// TestCheckpointKeepsAPause saves a paused lab and restores it into one
// that was resumed: the halt arguments and pause.json are back, so the
// restored lab is paused at the same height.
func TestCheckpointKeepsAPause(t *testing.T) {
	dir, _, _ := checkpointLab(t)
	plain, _ := supervisor.LoadNodes(dir)
	paused := slices.Clone(plain)
	for i := range paused {
		paused[i].Args = append(slices.Clone(paused[i].Args), "--halt-height", "42")
	}
	pause := `{"height":42,"phase":"paused","args":[["start"],["start"]]}`
	writeTree(t, dir, map[string]string{"pause.json": pause})
	if err := supervisor.SaveNodes(dir, paused); err != nil {
		t.Fatal(err)
	}
	cp, err := SaveCheckpoint(dir, "paused", false)
	if err != nil || cp.PauseHeight != 42 {
		t.Fatalf("save = %+v, %v; want pause height 42", cp, err)
	}
	if err := errors.Join(supervisor.SaveNodes(dir, plain), os.Remove(filepath.Join(dir, "pause.json"))); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreCheckpoint(dir, "paused"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "pause.json")); string(got) != pause {
		t.Errorf("pause.json after restore = %q, want %q", got, pause)
	}
	if specs, err := supervisor.LoadNodes(dir); err != nil || !reflect.DeepEqual(specs, paused) {
		t.Errorf("nodes.json after restore = %+v, %v; want the halt arguments back", specs, err)
	}
}

func TestCheckpointNamesAndCollisions(t *testing.T) {
	dir, _, _ := checkpointLab(t)
	if _, err := SaveCheckpoint(dir, "../x", false); err == nil {
		t.Error("a checkpoint named ../x was saved")
	}
	for _, do := range []func() error{
		func() error { _, err := RestoreCheckpoint(dir, "pre"); return err },
		func() error { _, err := GetCheckpoint(dir, "pre"); return err },
		func() error { return DeleteCheckpoint(dir, "pre") },
	} {
		if err := do(); !errors.Is(err, ErrCheckpointNotFound) {
			t.Errorf("unknown checkpoint: %v, want ErrCheckpointNotFound", err)
		}
	}
	if _, err := SaveCheckpoint(dir, "pre", false); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "node1/data/application.db/000001.log")
	writeTree(t, dir, map[string]string{"node1/data/application.db/000001.log": "state at 43", "checkpoints/half.partial/checkpoint.json": "{"})
	if _, err := SaveCheckpoint(dir, "pre", false); !errors.Is(err, ErrCheckpointExists) {
		t.Fatalf("second save: %v, want ErrCheckpointExists", err)
	}
	if _, err := RestoreCheckpoint(dir, "pre"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(state); string(got) != "state at 42" {
		t.Errorf("state = %q, want the refused save to have left the checkpoint at 42", got)
	}
	writeTree(t, dir, map[string]string{"node1/data/application.db/000001.log": "state at 43"})
	if _, err := SaveCheckpoint(dir, "pre", true); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveCheckpoint(dir, "other", false); err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{"node1/data/application.db/000001.log": "state at 44"})
	if _, err := RestoreCheckpoint(dir, "pre"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(state); string(got) != "state at 43" {
		t.Errorf("state = %q, want what the replacing save held", got)
	}
	list, err := Checkpoints(dir)
	if err != nil || len(list) != 2 || list[0].Name != "other" || list[1].Name != "pre" {
		t.Fatalf("checkpoints = %+v, %v; want other and pre, without the partial one", list, err)
	}
	if err := DeleteCheckpoint(dir, "pre"); err != nil {
		t.Fatal(err)
	}
	if list, err := Checkpoints(dir); err != nil || len(list) != 1 || list[0].Name != "other" {
		t.Errorf("checkpoints after delete = %+v, %v", list, err)
	}
}

// TestRestoreRefusesACheckpointWhoseBinariesAreGone removes, one at a time,
// each file the checkpoint's nodes would run: the restore fails before it
// touches the lab.
func TestRestoreRefusesACheckpointWhoseBinariesAreGone(t *testing.T) {
	for _, tc := range []struct {
		name string
		// gone picks the file to remove from the node binary and the
		// binary of the pending plan.
		gone func(v1, v2 string) string
	}{
		{"node binary and cosmovisor", func(v1, _ string) string { return v1 }},
		{"plan binary", func(_, v2 string) string { return v2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, v1, v2 := checkpointLab(t)
			if _, err := SaveCheckpoint(dir, "pre", false); err != nil {
				t.Fatal(err)
			}
			writeTree(t, dir, map[string]string{"node1/data/application.db/000001.log": "state at 60"})
			if err := os.Remove(tc.gone(v1, v2)); err != nil {
				t.Fatal(err)
			}
			_, err := RestoreCheckpoint(dir, "pre")
			if !errors.Is(err, ErrCheckpointBinary) || !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("restore: %v, want ErrCheckpointBinary naming the missing file", err)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "node1/data/application.db/000001.log")); string(got) != "state at 60" {
				t.Errorf("state = %q, want the refused restore to leave the lab alone", got)
			}
		})
	}
}
