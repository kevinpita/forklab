package cli

import (
	"bytes"
	"fmt"
	"testing"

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
