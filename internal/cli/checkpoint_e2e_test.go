//go:build e2e

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/chain"
	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/supervisor"
)

// TestE2ECheckpointExrpd saves and restores checkpoints of fresh
// two-validator exrpd labs around the 11.1.1 to 11.2.0 upgrade: a
// checkpoint saved with the plan pending makes the upgrade run a second
// time with the automatic swap, also under cosmovisor, and a checkpoint
// saved before a plan whose binary cannot start takes the lab back for a
// plan that works.
func TestE2ECheckpointExrpd(t *testing.T) {
	oldBin, newBin := os.Getenv("FORKLAB_EXRPD_OLD"), os.Getenv("FORKLAB_EXRPD_NEW")
	if oldBin == "" || newBin == "" {
		t.Skip("FORKLAB_EXRPD_OLD or FORKLAB_EXRPD_NEW not set")
	}
	config := t.TempDir()
	t.Setenv("FORKLAB_CONFIG_DIR", config)
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_TEST_CHILD", "1")
	e, err := profile.Store{Dir: t.TempDir()}.Get("xrplevm")
	if err != nil {
		t.Fatal(err)
	}
	badBin := filepath.Join(t.TempDir(), "bad-exrpd")
	if err := os.WriteFile(badBin, []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 11.3.0; exit 0; fi\necho 'bad binary refuses to start' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Doc.Binaries = map[string]profile.BinaryDocument{exrpdOld: {Path: oldBin}, exrpdNew: {Path: newBin}, "11.3.0": {Path: badBin}}
	if _, err := (profile.Store{Dir: filepath.Join(config, "profiles")}).Save(e.Doc); err != nil {
		t.Fatal(err)
	}
	t.Run("pending-upgrade", func(t *testing.T) { checkpointRerunsUpgrade(t, "cppend", newBin) })
	t.Run("failed-upgrade", func(t *testing.T) { checkpointUndoesFailedUpgrade(t, "cpfail", newBin) })
	t.Run("cosmovisor", func(t *testing.T) {
		cosmovisor := os.Getenv("FORKLAB_COSMOVISOR")
		if cosmovisor == "" {
			t.Skip("FORKLAB_COSMOVISOR not set")
		}
		checkpointRerunsUpgrade(t, "cpcv", newBin, "--cosmovisor-bin", cosmovisor)
	})
}

// waitUpgradeRuns waits for the pending plan to complete with every node
// on the new release and blocks past the plan height, and checks that each
// node's log then holds runs halts for the plan and runs migrations.
func waitUpgradeRuns(t *testing.T, name, dir string, c lab.Config, planHeight int64, newBin string, runs int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	var st upgradeStatusView
	for {
		st = forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name)
		if st.Completed != nil {
			break
		}
		for _, n := range st.Nodes {
			if n.Phase == supervisor.SwapFailed {
				t.Fatalf("%s: %s", n.Name, n.SwapError)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("upgrade never completed: %+v", st)
		}
		time.Sleep(time.Second)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, n := range c.Nodes {
		client, err := chain.New(fmt.Sprintf("http://127.0.0.1:%d", n.RPCPort()), 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.WaitHeight(ctx, planHeight+3); err != nil {
			t.Fatalf("%s: %v", n.Name, err)
		}
	}
	st = forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name)
	if st.Pending != nil || st.Completed.Version != exrpdNew || st.Completed.Height != planHeight {
		t.Errorf("pending = %+v, completed = %+v; want the %s plan at %d completed", st.Pending, st.Completed, exrpdNew, planHeight)
	}
	for _, n := range st.Nodes {
		if n.Version != exrpdNew || n.Binary != newBin || n.State != supervisor.StateRunning {
			t.Errorf("%s = %+v, want version %s running %s", n.Name, n, exrpdNew, newBin)
		}
	}
	applying := fmt.Sprintf(`applying upgrade "v%s" at height: %d`, exrpdNew, planHeight)
	needed := fmt.Sprintf(`UPGRADE "v%s" NEEDED at height: %d`, exrpdNew, planHeight)
	for _, n := range c.Nodes {
		data, _ := os.ReadFile(nodeLog(dir, n))
		log := supervisor.StripANSI(string(data))
		if halts, migrations := strings.Count(log, needed), strings.Count(log, applying); halts != runs || migrations != runs {
			t.Errorf("%s log has %d halt lines and %d migrations, want %d of each", n.Name, halts, migrations, runs)
		}
	}
}

// checkRestored asserts what a restore of cp leaves on disk and what the
// next lab up starts from: every node on the old release below the plan
// height, at or one block before the checkpoint height.
func checkRestored(t *testing.T, name string, cp checkpointView, planHeight int64) {
	t.Helper()
	upped := forklabData[labUp](t, "lab", "up", name)
	for _, n := range upped.Nodes {
		if n.Binary != oldBin(t) || n.Height < cp.Height-1 || n.Height >= planHeight {
			t.Errorf("after restore %s = height %d on %s, want it on %s from height %d, below the plan at %d", n.Name, n.Height, n.Binary, oldBin(t), cp.Height, planHeight)
		}
	}
	t.Logf("after restore: nodes at heights %d and %d, checkpoint at %d", upped.Nodes[0].Height, upped.Nodes[1].Height, cp.Height)
}

func checkpointRerunsUpgrade(t *testing.T, name, newBin string, create ...string) {
	dir, c := upLab(t, name, create...)
	v := forklabData[scheduleView](t, "upgrade", "schedule", exrpdNew, "--in", planIn, "--no-wait", "--lab", name)
	if code, stdout, _ := run("lab", "checkpoint", "save", name, "pre", "--json"); code != 1 || !strings.Contains(stdout, "lab is running") {
		t.Fatalf("save of a running lab: code %d, %s; want it refused", code, stdout)
	}
	cp := forklabData[checkpointView](t, "lab", "checkpoint", "save", name, "pre", "--force")
	if cp.Height < 2 || cp.Height >= v.Plan.Height || cp.SizeBytes == 0 || cp.Upgrade == nil || cp.Upgrade.Height != v.Plan.Height || cp.Nodes[0].Version != exrpdOld {
		t.Fatalf("checkpoint = %+v, want the %s lab below the pending plan at %d", cp, exrpdOld, v.Plan.Height)
	}
	t.Logf("checkpoint at height %d, %d bytes, reflink %t; plan at %d", cp.Height, cp.SizeBytes, cp.Reflink, v.Plan.Height)
	current := filepath.Join(dir, "node0", "cosmovisor", "current")

	forklab(t, "lab", "up", name)
	waitUpgradeRuns(t, name, dir, c, v.Plan.Height, newBin, 1)

	if code, stdout, _ := run("lab", "checkpoint", "restore", name, "pre", "--json"); code != 1 || !strings.Contains(stdout, "lab is running") {
		t.Fatalf("restore into a running lab: code %d, %s; want it refused", code, stdout)
	}
	restored := forklabData[checkpointView](t, "lab", "checkpoint", "restore", name, "pre", "--force")
	if restored.Height != cp.Height {
		t.Errorf("restore = %+v, want the checkpoint at %d", restored, cp.Height)
	}
	st := forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name)
	if st.Completed != nil || st.Pending == nil || st.Pending.Height != v.Plan.Height || !st.Pending.AutoSwap || st.Pending.Binary != newBin {
		t.Fatalf("after restore pending = %+v, completed = %+v; want the plan at %d pending again", st.Pending, st.Completed, v.Plan.Height)
	}
	for _, n := range st.Nodes {
		if n.Version != exrpdOld || n.Binary != oldBin(t) || n.Phase != supervisor.SwapNone {
			t.Errorf("after restore %s = %+v, want version %s with no swap state", n.Name, n, exrpdOld)
		}
	}
	if len(create) > 0 {
		if link, err := os.Readlink(current); err != nil || link != "genesis" {
			t.Errorf("cosmovisor current after restore = %q, %v; want genesis", link, err)
		}
	}
	checkRestored(t, name, cp, v.Plan.Height)
	waitUpgradeRuns(t, name, dir, c, v.Plan.Height, newBin, 2)
	if len(create) > 0 {
		if link, err := os.Readlink(current); err != nil || !strings.HasSuffix(link, "upgrades/v"+exrpdNew) {
			t.Errorf("cosmovisor current after the second upgrade = %q, %v; want the plan's slot", link, err)
		}
	}
}

func checkpointUndoesFailedUpgrade(t *testing.T, name, newBin string) {
	dir, c := upLab(t, name)
	cp := forklabData[checkpointView](t, "lab", "checkpoint", "save", name, "clean", "--force")
	forklab(t, "lab", "up", name)
	if code, stdout, _ := run("upgrade", "schedule", "11.3.0", "--name", "v"+exrpdNew, "--in", planIn, "--lab", name, "--json"); code != 1 || !strings.Contains(stdout, "bad binary refuses to start") {
		t.Fatalf("schedule onto a bad binary: code %d, %s; want the swap failure", code, stdout)
	}
	failed := forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name)
	if failed.Pending == nil {
		t.Fatalf("after the failed swap status = %+v, want the plan pending", failed)
	}

	forklab(t, "lab", "checkpoint", "restore", name, "clean", "--force")
	st := forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name)
	if st.Pending != nil || st.Completed != nil {
		t.Fatalf("after restore pending = %+v, completed = %+v; want no plan", st.Pending, st.Completed)
	}
	for _, n := range st.Nodes {
		if n.Version != exrpdOld || n.Phase != supervisor.SwapNone || n.Halt != nil {
			t.Errorf("after restore %s = %+v, want version %s with no halt", n.Name, n, exrpdOld)
		}
	}
	checkRestored(t, name, cp, failed.Pending.Height)
	if st := forklabData[upgradeStatusView](t, "upgrade", "status", "--lab", name); st.Plan != nil || st.Pending != nil {
		t.Fatalf("restored chain schedules %+v, supervisor %+v; want the failed plan gone from both", st.Plan, st.Pending)
	}
	// A longer --in than the failed plan had, so the two heights differ and
	// the log holds one halt line for the plan that works.
	v := forklabData[scheduleView](t, "upgrade", "schedule", exrpdNew, "--in", "60", "--lab", name)
	if !v.Upgraded || v.Plan.Binary != newBin {
		t.Fatalf("schedule after restore = %+v, want the upgrade to %s done", v, exrpdNew)
	}
	waitUpgradeRuns(t, name, dir, c, v.Plan.Height, newBin, 1)
}
