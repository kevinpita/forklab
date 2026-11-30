package cli

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/kevinpita/forklab/internal/cli/output"
	"github.com/kevinpita/forklab/internal/runbook"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
)

type runbookDocument struct{ runbook.Document }

func (v runbookDocument) WriteHuman(w io.Writer) error { return yaml.NewEncoder(w).Encode(v.Document) }

func newRunbookShowCmd(a *app) *cobra.Command {
	return &cobra.Command{Use: "show <file.yaml>", Short: "Read a runbook as YAML or JSON", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		d, err := readRunbook(args[0])
		if err != nil {
			return err
		}
		return a.print(cmd, runbookDocument{d})
	}}
}

func newRunbookWriteCmd(a *app) *cobra.Command {
	var document string
	var force bool
	cmd := &cobra.Command{Use: "write <file.yaml>", Short: "Validate a JSON document and save it as YAML (used by the visual builder)", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		dec := json.NewDecoder(bytes.NewBufferString(document))
		dec.DisallowUnknownFields()
		var d runbook.Document
		if err := dec.Decode(&d); err != nil {
			return output.Usage(err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return output.Usagef("expected one JSON document")
		}
		// YAML's integer decoder preserves numeric variables beyond float64 precision.
		if err := yaml.Unmarshal([]byte(document), &d); err != nil {
			return output.Usage(err)
		}
		if err := d.Validate(); err != nil {
			return output.Usage(err)
		}
		data, err := yaml.Marshal(d)
		if err != nil {
			return err
		}
		if err := writeNewOrForceFile(args[0], data, force, "runbook", 0o644); err != nil {
			return err
		}
		return a.print(cmd, runbookValidation{Name: d.Name, Steps: len(d.Steps)})
	}}
	cmd.Flags().StringVar(&document, "document", "", "runbook document as JSON (required)")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing recipe")
	_ = cmd.MarkFlagRequired("document")
	return cmd
}
