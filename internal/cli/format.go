package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/kevinpita/forklab/internal/progress"
	"github.com/spf13/cobra"
)

func writeNewOrForceFile(path string, data []byte, force bool, label string) error {
	if force {
		f, err := os.CreateTemp(filepath.Dir(path), "."+label+"-*")
		if err != nil {
			return err
		}
		defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
		if err := f.Chmod(0o644); err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		return os.Rename(f.Name(), path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("save %s: %w (use --force to overwrite)", label, err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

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

func (f progressFlags) reporter(stderr io.Writer) (progress.Reporter, error) {
	switch f.format {
	case "":
		return nil, nil
	case "json":
		return progress.JSON(stderr), nil
	default:
		return nil, output.Usagef("--progress must be json")
	}
}
