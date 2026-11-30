package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/kevinpita/forklab/internal/cli/output"
	taskprogress "github.com/kevinpita/forklab/internal/progress"
	"github.com/spf13/cobra"
)

func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

func writeWarnings(w io.Writer, warnings []string) {
	for _, warn := range warnings {
		_, _ = fmt.Fprintf(w, "warning: %s\n", warn)
	}
}

type progressFlags struct {
	format string
}

func (f *progressFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.format, "progress", "", "live progress on stderr (json)")
}

func (f progressFlags) reporter(stderr io.Writer) (taskprogress.Reporter, error) {
	switch f.format {
	case "":
		return nil, nil
	case "json":
		return taskprogress.JSON(stderr), nil
	default:
		return nil, output.Usagef("--progress must be json")
	}
}
