//go:build formal

package lab

import (
	"errors"
	"fmt"
	"maps"
	"testing"
)

func TestCheckpointChainStateIntegrity(t *testing.T) {
	const (
		left  = "node0/data/application.db/000001.log"
		right = "node1/data/application.db/000001.log"
	)
	values := []string{"", "A", "B", "AA", "AB", "BA", "BB"}
	for _, a := range values {
		for _, b := range values {
			t.Run(fmt.Sprintf("node0=%q,node1=%q", a, b), func(t *testing.T) {
				dir, _, v2 := checkpointLab(t)
				writeTree(t, dir, map[string]string{left: "A", right: "B"})
				saved := labTree(t, dir)
				if _, err := SaveCheckpoint(dir, "pre", false); err != nil {
					t.Fatal(err)
				}
				runLab(t, dir, v2)
				before := labTree(t, dir)
				writeTree(t, checkpointDir(dir, "pre"), map[string]string{left: a, right: b})
				_, err := RestoreCheckpoint(dir, "pre")
				after := labTree(t, dir)
				if a == "A" && b == "B" {
					if err != nil {
						t.Fatal(err)
					}
					checkTree(t, "after intact restore", after, saved)
					return
				}
				if !errors.Is(err, ErrCheckpointDamaged) || !maps.Equal(after, before) {
					t.Errorf("saved (A,B), checkpoint (%q,%q): restore error = %v, lab changed = %t, live files = (%q,%q); want ErrCheckpointDamaged and unchanged lab", a, b, err, !maps.Equal(after, before), after[left], after[right])
				}
			})
		}
	}
}
