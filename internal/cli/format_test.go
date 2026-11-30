package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/lab"
	"github.com/spf13/cobra"
)

func TestNewTabWriterAlignsColumns(t *testing.T) {
	var b bytes.Buffer
	tw := newTabWriter(&b)
	_, _ = fmt.Fprintln(tw, "A\tB")
	_, _ = fmt.Fprintln(tw, "long\tx")
	if err := tw.Flush(); err != nil {
		t.Fatal(err)
	}
	if want := "A     B\nlong  x\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestWriteWarnings(t *testing.T) {
	var b bytes.Buffer
	writeWarnings(&b, []string{"first", "second"})
	if want := "warning: first\nwarning: second\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestProgressFlags(t *testing.T) {
	cmd := &cobra.Command{}
	var pf progressFlags
	pf.register(cmd)

	r, err := pf.reporter(&bytes.Buffer{})
	if err != nil || r != nil {
		t.Fatalf("unset: r=%v err=%v, want nil, nil", r != nil, err)
	}

	pf.format = "json"
	r, err = pf.reporter(&bytes.Buffer{})
	if err != nil || r == nil {
		t.Fatalf("json: r=%v err=%v, want non-nil, nil", r != nil, err)
	}

	pf.format = "pretty"
	if _, err := pf.reporter(&bytes.Buffer{}); err == nil {
		t.Fatal("pretty format accepted")
	}
}

func TestWriteNewOrForceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "item.yaml")
	if err := writeNewOrForceFile(path, []byte("first\n"), false, "runbook", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeNewOrForceFile(path, []byte("second\n"), false, "runbook", 0o644); err == nil || !strings.Contains(err.Error(), "save runbook:") {
		t.Fatalf("overwrite without force: err = %v", err)
	}
	if err := writeNewOrForceFile(path, []byte("second\n"), true, "runbook", 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "second\n" {
		t.Fatalf("content = %q (%v), want second", data, err)
	}
}

func assertPrivateFile(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := fi.Mode().Perm(); mode&^0o600 != 0 {
		t.Errorf("%s: mode = %03o, want at most 600", path, mode)
	}
}

func TestCheckpointListDeduplicatesVersionsGlobally(t *testing.T) {
	var b bytes.Buffer
	list := checkpointList{{
		Name:      "snap",
		Height:    10,
		CreatedAt: time.Unix(0, 0).UTC(),
		Nodes: []lab.CheckpointNode{
			{Version: "1.0.0"},
			{Version: "2.0.0"},
			{Version: "1.0.0"},
		},
	}}
	if err := list.WriteHuman(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "1.0.0, 2.0.0") || strings.Contains(b.String(), "1.0.0, 2.0.0, 1.0.0") {
		t.Errorf("checkpoint output = %q", b.String())
	}
}
