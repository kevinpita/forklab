package lab

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/profile"
)

func TestCheckRehearsal(t *testing.T) {
	p := profile.Profile{BinaryName: "exrpd"}
	if err := CheckRehearsal(p, "11.3.0", RehearsalChainID, 4, RuntimeHost); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                    string
		p                       profile.Profile
		version, chain, runtime string
		validators              int
	}{
		{"binary", profile.Profile{BinaryName: "other"}, "11.3.0", RehearsalChainID, RuntimeHost, 4},
		{"version", p, "11.2.0", RehearsalChainID, RuntimeHost, 4},
		{"chain", p, "11.3.0", "other-1", RuntimeHost, 4},
		{"validators", p, "11.3.0", RehearsalChainID, RuntimeHost, 1},
		{"runtime", p, "11.3.0", RehearsalChainID, RuntimeDocker, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckRehearsal(tc.p, tc.version, tc.chain, tc.validators, tc.runtime); err == nil {
				t.Fatal("unsupported rehearsal accepted")
			}
		})
	}
}

func TestRehearsalInputs(t *testing.T) {
	labs := Labs{Dir: t.TempDir()}
	for _, tc := range []struct {
		name  string
		input RehearsalInput
	}{
		{"negative height", RehearsalInput{Height: -1, Rate: 8}},
		{"height without RPC", RehearsalInput{Height: 1, Rate: 8}},
		{"zero rate", RehearsalInput{Rate: 0}},
		{"excessive rate", RehearsalInput{Rate: 1001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := labs.Create(context.Background(), CreateInput{
				Name: "rehearsal", Profile: profile.Entry{Profile: profile.Profile{BinaryName: "exrpd"}},
				Version: "11.3.0", ChainID: RehearsalChainID, Validators: 4,
				Binary: func(context.Context) (string, error) { t.Fatal("binary resolved"); return "", nil },
				Fork:   &ForkInput{InPlace: func(context.Context, string) (string, error) { return "", errors.New("snapshot extracted") }, Rehearsal: &tc.input},
			})
			if err == nil || !strings.Contains(err.Error(), "rehearsal requires") {
				t.Fatalf("got %v, want a rehearsal validation error", err)
			}
		})
	}
}

func TestRehearsalCannotReset(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Config{Name: "rehearsal", Fork: &Fork{Method: ForkRehearsal}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Reset(context.Background(), dir, ""); !errors.Is(err, ErrNoReplay) {
		t.Fatalf("got %v, want ErrNoReplay", err)
	}
}
