package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/kevinpita/forklab/internal/lab"
	"github.com/spf13/cobra"
)

func newLabCheckpointCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "checkpoint",
		Short: "Save a stopped lab's chain state and restore it later",
		Long: "Save a stopped lab's chain state and restore it later.\n\n" +
			"A checkpoint holds every node's chain data, cosmovisor tree, binary, version, and\n" +
			"arguments, the upgrade state, and the pause, so a restored lab continues from the\n" +
			"checkpoint as it would have when it was saved: a pending upgrade runs again.\n" +
			"Checkpoints live in the lab directory and go when the lab is deleted.",
	}
	cmd.AddCommand(newLabCheckpointSaveCmd(a), newLabCheckpointListCmd(a), newLabCheckpointRestoreCmd(a), newLabCheckpointDeleteCmd(a))
	return cmd
}

// completeCheckpoints completes a lab name, then one of its checkpoints.
func completeCheckpoints(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 1 {
		return completeLabs(cmd, args, prefix)
	}
	var names []string
	if l, err := labs(); err == nil {
		if dir, err := l.Path(args[0]); err == nil {
			cps, _ := lab.Checkpoints(dir)
			for _, cp := range cps {
				names = append(names, cp.Name)
			}
		}
	}
	return completionValues(names, prefix, cobra.ShellCompDirectiveNoFileComp)
}

// checkpointView is a checkpoint with the lab it belongs to. action is
// what the command did with it.
type checkpointView struct {
	Lab string `json:"lab"`
	lab.Checkpoint
	action string
}

func (v checkpointView) WriteHuman(w io.Writer) error {
	next := "forklab lab up " + v.Lab
	if v.PauseHeight > 0 {
		next = "forklab lab resume " + v.Lab
	}
	copied := "copied"
	if v.Reflink {
		copied = "shared with the lab's files"
	}
	_, err := fmt.Fprintf(w, "%s checkpoint %s of lab %s at height %d (%s, %s); the lab is down, continue with %s\n", v.action, v.Name, v.Lab, v.Height, byteSizes(v.SizeBytes), copied, next)
	return err
}

type checkpointList []lab.Checkpoint

func (l checkpointList) WriteHuman(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tHEIGHT\tVERSION\tPENDING UPGRADE\tSIZE\tCREATED")
	for _, cp := range l {
		var versions []string
		for _, n := range cp.Nodes {
			if len(versions) == 0 || versions[len(versions)-1] != n.Version {
				versions = append(versions, n.Version)
			}
		}
		upgrade := "-"
		if up := cp.Upgrade; up != nil {
			upgrade = fmt.Sprintf("%s at %d", up.Name, up.Height)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\n", cp.Name, cp.Height, strings.Join(versions, ", "), upgrade, byteSizes(cp.SizeBytes), cp.CreatedAt.Local().Format(time.DateTime))
	}
	return tw.Flush()
}

// checkpointErr adds what to do next to the errors a user can act on.
func checkpointErr(labName string, err error) error {
	switch {
	case errors.Is(err, lab.ErrCheckpointNotFound):
		return fmt.Errorf("lab %s: %w; list them with forklab lab checkpoint list %s", labName, err, labName)
	case errors.Is(err, lab.ErrCheckpointExists):
		return fmt.Errorf("lab %s: %w; pass --force to replace it", labName, err)
	case errors.Is(err, lab.ErrCheckpointBusy):
		// The error names the lab already.
		return fmt.Errorf("%w; run this one again when it has finished", err)
	case errors.Is(err, lab.ErrRunning):
		// The error names the lab already.
		return fmt.Errorf("%w; stop it first with forklab lab down %s, or pass --force", err, labName)
	}
	return fmt.Errorf("lab %s: %w", labName, err)
}

func newLabCheckpointSaveCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		ValidArgsFunction: completeLabs,
		Use:               "save <lab> <name>",
		Short:             "Save a stopped lab's chain state as a named checkpoint",
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := lab.CheckCheckpointName(args[1]); err != nil {
				return output.Usage(err)
			}
			l, err := labs()
			if err != nil {
				return err
			}
			c, dir, err := l.Get(args[0])
			if err != nil {
				return err
			}
			actionLab = c.Name
			if _, err := lab.GetCheckpoint(dir, args[1]); err == nil && !force {
				return checkpointErr(c.Name, fmt.Errorf("checkpoint %s: %w", args[1], lab.ErrCheckpointExists))
			}
			if err := requireDown(cmd.Context(), c.Name, dir, force); err != nil {
				return err
			}
			cp, err := lab.SaveCheckpoint(dir, args[1], force)
			if err != nil {
				return checkpointErr(c.Name, err)
			}
			return a.print(cmd, checkpointView{Lab: c.Name, Checkpoint: cp, action: "saved"})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "bring the lab down first if it is running, and replace a checkpoint of the same name")
	return cmd
}

func newLabCheckpointListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		ValidArgsFunction: completeLabs,
		Use:               "list <lab>",
		Short:             "List a lab's checkpoints",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := labs()
			if err != nil {
				return err
			}
			c, dir, err := l.Get(args[0])
			if err != nil {
				return err
			}
			actionLab = c.Name
			cps, err := lab.Checkpoints(dir)
			if err != nil {
				return checkpointErr(c.Name, err)
			}
			return a.print(cmd, checkpointList(cps))
		},
	}
}

func newLabCheckpointRestoreCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		ValidArgsFunction: completeCheckpoints,
		Use:               "restore <lab> <name>",
		Short:             "Put a stopped lab back in the state a checkpoint holds",
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := lab.CheckCheckpointName(args[1]); err != nil {
				return output.Usage(err)
			}
			l, err := labs()
			if err != nil {
				return err
			}
			c, dir, err := l.Get(args[0])
			if err != nil {
				return err
			}
			actionLab = c.Name
			if _, err := lab.GetCheckpoint(dir, args[1]); err != nil {
				return checkpointErr(c.Name, err)
			}
			if err := requireDown(cmd.Context(), c.Name, dir, force); err != nil {
				return err
			}
			cp, err := lab.RestoreCheckpoint(dir, args[1])
			if err != nil {
				return checkpointErr(c.Name, err)
			}
			return a.print(cmd, checkpointView{Lab: c.Name, Checkpoint: cp, action: "restored"})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "bring the lab down first if it is running")
	return cmd
}

type checkpointDeleted struct {
	Lab  string `json:"lab"`
	Name string `json:"name"`
}

func (d checkpointDeleted) WriteHuman(w io.Writer) error {
	_, err := fmt.Fprintf(w, "deleted checkpoint %s of lab %s\n", d.Name, d.Lab)
	return err
}

func newLabCheckpointDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		ValidArgsFunction: completeCheckpoints,
		Use:               "delete <lab> <name>",
		Short:             "Delete a checkpoint; the lab can be running",
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := lab.CheckCheckpointName(args[1]); err != nil {
				return output.Usage(err)
			}
			l, err := labs()
			if err != nil {
				return err
			}
			c, dir, err := l.Get(args[0])
			if err != nil {
				return err
			}
			actionLab = c.Name
			if err := lab.DeleteCheckpoint(dir, args[1]); err != nil {
				return checkpointErr(c.Name, err)
			}
			return a.print(cmd, checkpointDeleted{Lab: c.Name, Name: args[1]})
		},
	}
}
