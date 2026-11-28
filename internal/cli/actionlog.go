package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/paths"
	"github.com/spf13/cobra"
)

// actionLab is the name of the lab the command resolved, which picks the
// action log's directory. A process runs one command, so one variable does.
var actionLab string

// logAction appends the finished command to
// $FORKLAB_HOME/logs/<lab>/<day>/<hour>.jsonl, unless FORKLAB_ACTION_LOG is
// off. Help, shell plumbing, and the supervisor are not actions.
func logAction(cmd *cobra.Command, argv []string, start time.Time, exit int) error {
	if os.Getenv("FORKLAB_ACTION_LOG") == "off" {
		return nil
	}
	path := strings.Fields(cmd.CommandPath())[1:]
	if len(path) > 0 {
		switch path[0] {
		case "supervisor", "help", "completion", cobra.ShellCompRequestCmd:
			return nil
		}
	}
	name := strings.Join(path, " ")
	// A command that cannot run prints its help, the same as --help, unless it got arguments or a usage error stopped it.
	if help, _ := cmd.Flags().GetBool("help"); (exit == 0 && (help || !cmd.Runnable() && len(cmd.Flags().Args()) == 0)) || name == "shell init" {
		return nil
	}
	// Log the status the shell saw: os.Exit keeps only the low 8 bits.
	line, err := json.Marshal(struct {
		TS   string   `json:"ts"`
		Cmd  string   `json:"cmd"`
		Argv []string `json:"argv"`
		Exit int      `json:"exit"`
		MS   int64    `json:"ms"`
	}{start.Format(time.RFC3339), name, argv, exit & 0xff, time.Since(start).Milliseconds()})
	if err != nil {
		return err
	}
	home, err := paths.Home()
	if err != nil {
		return err
	}
	// A lab name is a safe path segment, and none starts with "_".
	labName := "_global"
	if lab.CheckName(actionLab) == nil {
		labName = actionLab
	}
	// argv can hold secrets, so the log is private to the user.
	dir := filepath.Join(home, "logs", labName, start.Format(time.DateOnly))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, start.Format("15")+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// One Write per line: other forklab processes append to this file.
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
