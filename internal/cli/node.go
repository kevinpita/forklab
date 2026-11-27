package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/kevinpita/forklab/internal/supervisor"
	"github.com/spf13/cobra"
)

func newNodeCmd(a *app) *cobra.Command {
	var labArg, labDir string
	cmd := &cobra.Command{
		Use:   "node",
		Short: "Control a lab's node processes",
		PersistentPreRunE: func(*cobra.Command, []string) error {
			var err error
			labDir, err = resolveLab(labArg)
			return err
		},
	}
	cmd.PersistentFlags().StringVar(&labArg, "lab", "", "lab name or directory (default: the only running lab, else the only lab)")
	cmd.AddCommand(
		newNodeListCmd(a, &labDir),
		newNodeStartCmd(a, &labDir),
		newNodeStopCmd(a, &labDir),
		newNodeKillCmd(a, &labDir),
		newNodeRestartCmd(a, &labDir),
		newNodeLogsCmd(a, &labDir),
	)
	return cmd
}

type nodeList []supervisor.NodeStatus

func (l nodeList) WriteHuman(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODE\tSTATE\tPID\tUPTIME\tEXIT\tBINARY")
	for _, n := range l {
		pid, uptime, exit := "-", "-", "-"
		switch n.State {
		case supervisor.StateRunning:
			pid = cmp.Or(n.Container, strconv.Itoa(n.PID))
			uptime = (time.Duration(n.UptimeSeconds) * time.Second).String()
			if n.Adopted {
				pid += " (adopted)"
			}
			if n.Cosmovisor {
				pid += " (cosmovisor)"
			}
		case supervisor.StateExited:
			exit = exitOf(n)
		}
		_, _ = fmt.Fprintf(tw, "%d %s\t%s\t%s\t%s\t%s\t%s\n", n.Index, n.Name, n.State, pid, uptime, exit, n.Binary)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, n := range l {
		if n.State == supervisor.StateExited && n.ExitHint != "" {
			_, _ = fmt.Fprintf(w, "%s: %s\n", n.Name, n.ExitHint)
		}
	}
	return nil
}

func exitOf(n supervisor.NodeStatus) string {
	switch {
	case n.Signal != "":
		return n.Signal
	case n.ExitCode != nil:
		return strconv.Itoa(*n.ExitCode)
	}
	return "unknown"
}

var nodeArg = cobra.ExactArgs(1)

func newNodeListCmd(a *app, labDir *string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Show every node's state, pid, uptime, and binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dial(*labDir)
			if err != nil {
				return err
			}
			nodes, err := c.Status()
			if err != nil {
				return err
			}
			return a.print(cmd, nodeList(nodes))
		},
	}
}

// nodeControl is one node start, stop, kill, or restart: sel is a node
// index or all, timeout bounds a stop, and binary and version are node
// restart's --binary and --version.
type nodeControl struct {
	action, sel     string
	binary, version string
	timeout         time.Duration
}

// controlNode does what n says through the lab's supervisor and returns the
// nodes it touched. A paused lab refuses start and restart.
func controlNode(ctx context.Context, a *app, stderr io.Writer, labDir string, n nodeControl) (nodeList, error) {
	var path, version string
	if n.action == "start" || n.action == "restart" {
		if err := requireUnpaused(labDir); err != nil {
			return nil, err
		}
	}
	if n.action == "restart" {
		var err error
		if path, version, err = restartBinary(ctx, a, stderr, labDir, n.binary, n.version); err != nil {
			return nil, err
		}
	}
	c, err := ensureSupervisor(ctx, labDir)
	if err != nil {
		return nil, err
	}
	switch n.action {
	case "start":
		return c.Start(n.sel)
	case "stop":
		return c.Stop(n.sel, n.timeout)
	case "kill":
		return c.Kill(n.sel)
	case "restart":
		return c.Restart(n.sel, path, version, n.timeout)
	}
	return nil, fmt.Errorf("node action %q: want start, stop, kill, or restart", n.action)
}

func newNodeStartCmd(a *app, labDir *string) *cobra.Command {
	return &cobra.Command{
		ValidArgsFunction: completeNodes(true),
		Use:               "start <i|all>",
		Short:             "Start a node, or all of them",
		Args:              nodeArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			nodes, err := controlNode(cmd.Context(), a, cmd.ErrOrStderr(), *labDir, nodeControl{action: "start", sel: args[0]})
			if err != nil {
				return err
			}
			return a.print(cmd, nodes)
		},
	}
}

func newNodeStopCmd(a *app, labDir *string) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		ValidArgsFunction: completeNodes(true),
		Use:               "stop <i|all>",
		Short:             "Stop a node with SIGTERM and wait for it to exit",
		Args:              nodeArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			nodes, err := controlNode(cmd.Context(), a, cmd.ErrOrStderr(), *labDir, nodeControl{action: "stop", sel: args[0], timeout: timeout})
			if err != nil {
				return err
			}
			return a.print(cmd, nodes)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", supervisor.DefaultStopTimeout, "how long to wait for the node to exit")
	return cmd
}

func newNodeKillCmd(a *app, labDir *string) *cobra.Command {
	return &cobra.Command{
		ValidArgsFunction: completeNodes(true),
		Use:               "kill <i|all>",
		Short:             "Kill a node with SIGKILL to simulate a crash",
		Args:              nodeArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			nodes, err := controlNode(cmd.Context(), a, cmd.ErrOrStderr(), *labDir, nodeControl{action: "kill", sel: args[0]})
			if err != nil {
				return err
			}
			return a.print(cmd, nodes)
		},
	}
}

func newNodeRestartCmd(a *app, labDir *string) *cobra.Command {
	var timeout time.Duration
	var binary, version string
	cmd := &cobra.Command{
		ValidArgsFunction: completeNodes(true),
		Use:               "restart <i|all>",
		Short:             "Stop a node and start it again, optionally with another binary",
		Args:              nodeArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			nodes, err := controlNode(cmd.Context(), a, cmd.ErrOrStderr(), *labDir, nodeControl{action: "restart", sel: args[0], binary: binary, version: version, timeout: timeout})
			if err != nil {
				return err
			}
			return a.print(cmd, nodes)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", supervisor.DefaultStopTimeout, "how long to wait for the node to exit")
	cmd.Flags().StringVar(&binary, "binary", "", "binary to run from now on: a version of the lab's profile, or a path containing a slash")
	cmd.Flags().StringVar(&version, "version", "", "profile version a --binary path is, recorded in lab.yaml")
	registerCompletion(cmd, "version", completeLabVersions)
	registerCompletion(cmd, "binary", completeLabBinary)
	return cmd
}

// closedChan makes Tail read the file once instead of following it.
var closedChan = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type logLine struct {
	Node int    `json:"node"`
	Line string `json:"line"`
}

func newNodeLogsCmd(a *app, labDir *string) *cobra.Command {
	var (
		follow bool
		last   int
	)
	cmd := &cobra.Command{
		ValidArgsFunction: completeNodes(false),
		Use:               "logs <i>",
		Short:             "Print a node's log; --json emits one object per line",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			specs, err := supervisor.LoadNodes(*labDir)
			if err != nil {
				return err
			}
			i, err := strconv.Atoi(args[0])
			if err != nil || i < 0 || i >= len(specs) {
				return output.Usagef("node %q: want an index 0..%d", args[0], len(specs)-1)
			}
			var done <-chan struct{} = closedChan
			if follow {
				done = cmd.Context().Done()
			}
			from, err := supervisor.TailOffset(specs[i].LogPath, last)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			enc := json.NewEncoder(w)
			return supervisor.Tail(specs[i].LogPath, from, done, func(line string) {
				if a.json {
					_ = enc.Encode(logLine{Node: i, Line: line})
				} else {
					_, _ = fmt.Fprintln(w, line)
				}
			})
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines until interrupted")
	cmd.Flags().IntVar(&last, "tail", 0, "start with only the last N lines (0: the whole log)")
	return cmd
}
