package registry_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/registry"
)

func importChain(t *testing.T, chain, goos, goarch string) (registry.Mapping, registry.Report) {
	t.Helper()
	m, err := registry.Import(fetch(t, chain), "test", goos, goarch)
	if err != nil {
		t.Fatal(err)
	}
	return m, m.Report(m.Doc)
}

func field(t *testing.T, r registry.Report, path string) registry.Field {
	t.Helper()
	i := slices.IndexFunc(r.Fields, func(f registry.Field) bool { return f.Path == path })
	if i < 0 {
		t.Fatalf("report has no field %s: %+v", path, r.Fields)
	}
	return r.Fields[i]
}

func todoPaths(r registry.Report) string {
	var paths []string
	for _, t := range r.Todo {
		paths = append(paths, t.Path)
	}
	return strings.Join(paths, " ")
}

func TestImportMapsRegistryFields(t *testing.T) {
	git := func(repo, ref, bin string) profile.BinaryDocument {
		return profile.BinaryDocument{Git: repo, Ref: ref, Build: "make build", Out: "build/" + bin}
	}
	osmosisURL := "https://github.com/osmosis-labs/osmosis/releases/download/v{version}/osmosisd-{version}-linux-amd64?checksum="
	tests := []struct {
		chain, goos, goarch string
		// scalars are binary_name, chain_id, bech32_prefix, key_algo,
		// bond_denom, fee_denom, gas_prices, upgrade_name.
		scalars   string
		binaries  map[string]profile.BinaryDocument
		snapshots map[string]string
		// mismatches are version=registry name pairs upgrade_name does not give.
		mismatches string
		skipped    string
		todo       string
	}{
		{
			chain: "cosmoshub", goos: "linux", goarch: "amd64",
			scalars: "gaiad cosmoshub-4 cosmos secp256k1 uatom uatom 0.025uatom v{version}",
			binaries: map[string]profile.BinaryDocument{
				// 27.3.0 lists both systems and both architectures; later
				// versions list amd64 only, so the architecture stays literal.
				"27.3.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-{arch}"},
				"27.4.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-amd64"},
				"27.5.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-amd64"},
				"27.6.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-amd64"},
				"28.0.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-amd64"},
			},
			snapshots: map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/cosmos"},
			todo:      "fresh_patches fork_patches extra_ports",
		},
		{
			// No darwin/arm64 binary for the current version: it becomes a
			// guessed git build, and older versions without one are skipped.
			chain: "cosmoshub", goos: "darwin", goarch: "arm64",
			scalars: "gaiad cosmoshub-4 cosmos secp256k1 uatom uatom 0.025uatom v{version}",
			binaries: map[string]profile.BinaryDocument{
				"27.3.0": {URL: "https://github.com/cosmos/gaia/releases/download/v{version}/gaiad-v{version}-{os}-{arch}"},
				"28.0.0": git("https://github.com/cosmos/gaia", "v{version}", "gaiad"),
			},
			snapshots: map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/cosmos"},
			skipped:   "27.4.0 27.5.0 27.6.0",
			todo:      "binaries[28.0.0] fresh_patches fork_patches extra_ports",
		},
		{
			// Each platform's URL carries its own checksum, so neither the
			// system nor the architecture can be a template variable.
			chain: "osmosis", goos: "linux", goarch: "amd64",
			scalars: "osmosisd osmosis-1 osmo secp256k1 uosmo uosmo 0.1uosmo v{version}",
			binaries: map[string]profile.BinaryDocument{
				"29.0.0": {URL: osmosisURL + "6999331507e5119228456a64f733eb1d945f5392ffcfd4673bdad25886b19a7e"},
				"30.0.0": {URL: osmosisURL + "b469237ba50239988601ec5f0b88197a507b68ca1e1cf97a7e993bd731d7a5fc"},
				"31.0.0": {URL: osmosisURL + "d435408b845e79a2594594a315d9d22797fdbb7871a5936df68f51f0df557957"},
			},
			snapshots:  map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/osmosis"},
			mismatches: "29.0.0=v29 30.0.0=v30 31.0.0=v31",
			todo:       "fresh_patches fork_patches extra_ports",
		},
		{
			// The amd64 archives are named x86_64, which {arch} cannot give.
			chain: "celestia", goos: "darwin", goarch: "amd64",
			scalars: "celestia-appd celestia celestia secp256k1 utia utia 0.02utia v{version}",
			binaries: map[string]profile.BinaryDocument{
				"9.0.8":  {URL: "https://github.com/celestiaorg/celestia-app/releases/download/v{version}/celestia-app_{Os}_x86_64.tar.gz"},
				"10.5.0": {URL: "https://github.com/celestiaorg/celestia-app/releases/download/v{version}/celestia-app_{Os}_x86_64.tar.gz"},
			},
			snapshots:  map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/celestia"},
			mismatches: "10.5.0=v10 9.0.8=v9",
			skipped:    "8.0.8",
			todo:       "fresh_patches fork_patches extra_ports",
		},
		{
			// No key_algos, no binaries, no tag, and no versions.json.
			chain: "kava", goos: "linux", goarch: "amd64",
			scalars:   "kava kava_2222-10 kava secp256k1 ukava ukava 0.1ukava v{version}",
			binaries:  map[string]profile.BinaryDocument{"0.28.2": git("https://github.com/kava-Labs/kava/", "v{version}", "kava")},
			snapshots: map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/kava"},
			todo:      "binaries[0.28.2] fresh_patches fork_patches extra_ports",
		},
		{
			// No staking token, so bond_denom stays empty, and upgrade names
			// that no template gives.
			chain: "noble", goos: "linux", goarch: "amd64",
			scalars:    "nobled noble-1 noble secp256k1  uusdc 0.1uusdc v{version}",
			binaries:   map[string]profile.BinaryDocument{"6.0.0": git("https://github.com/strangelove-ventures/noble", "v{version}", "nobled")},
			snapshots:  map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/noble"},
			mismatches: "6.0.0=xenon",
			skipped:    "4.1.3 5.0.0",
			todo:       "binaries[6.0.0] fresh_patches fork_patches extra_ports",
		},
		{
			chain: "xrplevm", goos: "linux", goarch: "arm64",
			scalars: "exrpd xrplevm_1440000-1 ethm eth_secp256k1  axrp 250000000000axrp v{version}",
			binaries: map[string]profile.BinaryDocument{
				"7.0.0": {URL: "https://github.com/xrplevm/node/releases/download/v{version}/node_{version}_{Os}_{arch}.tar.gz"},
				"8.0.0": {URL: "https://github.com/xrplevm/node/releases/download/v{version}/node_{version}_{Os}_{arch}.tar.gz"},
			},
			snapshots:  map[string]string{"polkachu": "https://polkachu.com/tendermint_snapshots/xrp"},
			mismatches: "7.0.0=v7 8.0.0=v8",
			todo:       "fresh_patches fork_patches extra_ports",
		},
		{
			chain: "osmosistestnet", goos: "linux", goarch: "arm64",
			scalars:    "osmosisd osmo-test-5 osmo secp256k1 uosmo uosmo 0.025uosmo v{version}",
			binaries:   map[string]profile.BinaryDocument{"29.0.0": {URL: "https://github.com/osmosis-labs/osmosis/releases/download/v{version}/osmosisd-{version}-linux-arm64?checksum=079d836d1bf009aab09149eb79d3c187980c5116b8319e09c66a8cae7fa0704c"}},
			mismatches: "29.0.0=v29",
			skipped:    "14.0.0-rc1 15.0.0",
			todo:       "fresh_patches snapshots fork_patches extra_ports",
		},
	}
	for _, tt := range tests {
		t.Run(tt.chain+" on "+tt.goos+"/"+tt.goarch, func(t *testing.T) {
			m, r := importChain(t, tt.chain, tt.goos, tt.goarch)
			d := m.Doc
			scalars := strings.Join([]string{d.BinaryName, d.ChainID, d.Bech32Prefix, d.KeyAlgo, d.BondDenom, d.FeeDenom, d.GasPrices, d.UpgradeName}, " ")
			if scalars != tt.scalars {
				t.Errorf("scalars = %s\n      want %s", scalars, tt.scalars)
			}
			if d.Name != "test" || d.BlockTime != "1s" || d.Gov != (profile.GovDocument{VotingPeriod: "30s", ExpeditedVotingPeriod: "20s"}) {
				t.Errorf("name and defaults = %s %s %+v", d.Name, d.BlockTime, d.Gov)
			}
			if !maps.EqualFunc(d.Binaries, tt.binaries, func(a, b profile.BinaryDocument) bool {
				return a.URL == b.URL && a.Git == b.Git && a.Ref == b.Ref && a.Build == b.Build && a.Out == b.Out
			}) {
				t.Errorf("binaries = %+v\n      want %+v", d.Binaries, tt.binaries)
			}
			if !maps.Equal(d.Snapshots, tt.snapshots) {
				t.Errorf("snapshots = %v, want %v", d.Snapshots, tt.snapshots)
			}
			var mismatches []string
			for _, u := range r.UpgradeNames {
				if u.Match != (u.Registry == u.Profile) {
					t.Errorf("upgrade name %+v: match does not agree with the names", u)
				}
				if !u.Match {
					mismatches = append(mismatches, u.Version+"="+u.Registry)
				}
			}
			if got := strings.Join(mismatches, " "); got != tt.mismatches {
				t.Errorf("upgrade name mismatches = %q, want %q", got, tt.mismatches)
			}
			if got := strings.Join(r.SkippedVersions, " "); got != tt.skipped {
				t.Errorf("skipped versions = %q, want %q", got, tt.skipped)
			}
			if got := todoPaths(r); got != tt.todo {
				t.Errorf("todo = %q, want %q", got, tt.todo)
			}
			for _, f := range r.Fields {
				if f.Value != "" && f.Source == registry.SourceFlag {
					t.Errorf("field %s has no mapped source", f.Path)
				}
			}
			// What the registry leaves empty is all that keeps the profile
			// from validating.
			if d.BondDenom == "" {
				d.BondDenom = "ustake"
			}
			if _, err := d.Profile(); err != nil {
				t.Errorf("mapped profile is invalid:\n%v", err)
			}
		})
	}
}

// Every URL template must give back the registry's own URL on each platform
// the registry lists, or the profile would download another file there.
func TestImportedURLTemplatesExpandToRegistryURLs(t *testing.T) {
	for _, chain := range []string{"cosmoshub", "osmosis", "celestia", "xrplevm", "osmosistestnet"} {
		e := fetch(t, chain)
		listed := map[string]string{}
		for _, v := range append(e.Versions, e.Chain.Codebase.Version) {
			for platform, url := range v.Binaries {
				listed[url] = platform
			}
		}
		checked := 0
		for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"} {
			goos, goarch, _ := strings.Cut(platform, "/")
			m, _ := importChain(t, chain, goos, goarch)
			for version, b := range m.Doc.Binaries {
				if b.URL == "" {
					continue
				}
				got := profile.Template(b.URL).Expand(profile.Vars{Version: version, OS: goos, Arch: goarch})
				if listed[got] != platform {
					t.Errorf("%s %s on %s expands to %s, which the registry lists for %q", chain, version, platform, got, listed[got])
				}
				checked++
			}
		}
		if checked == 0 {
			t.Errorf("%s: no URL binary was checked", chain)
		}
	}
}

func TestImportFieldSources(t *testing.T) {
	_, r := importChain(t, "kava", "linux", "amd64")
	tests := []struct {
		path   string
		source registry.Source
		value  string
		note   string
	}{
		{"binary_name", registry.SourceRegistry, "kava", "daemon_name"},
		{"key_algo", registry.SourceDefault, "secp256k1", "no key_algos"},
		{"gas_prices", registry.SourceRegistry, "0.1ukava", "fees.fee_tokens[0].average_gas_price"},
		{"block_time", registry.SourceDefault, "1s", ""},
		{"gov.voting_period", registry.SourceDefault, "30s", ""},
		{"upgrade_name", registry.SourceDefault, "v{version}", "names no upgrade"},
		{"binaries[0.28.2]", registry.SourceGuess, `"build":"make build"`, "build and out are guesses"},
		{"snapshots[polkachu]", registry.SourceRegistry, "https://polkachu.com/tendermint_snapshots/kava", "snapshots[].url"},
	}
	for _, tt := range tests {
		f := field(t, r, tt.path)
		if f.Source != tt.source || !strings.Contains(f.Value, tt.value) || !strings.Contains(f.Note, tt.note) {
			t.Errorf("%s = %+v, want source %s, value %q, note %q", tt.path, f, tt.source, tt.value, tt.note)
		}
	}
	if !strings.Contains(r.Todo[0].Message, `build "make build" and out "build/kava" are guesses`) {
		t.Errorf("guess todo = %+v", r.Todo[0])
	}
	if r.Registry != "testdata/kava/chain.json" {
		t.Errorf("registry = %s", r.Registry)
	}

	_, hub := importChain(t, "cosmoshub", "linux", "amd64")
	if f := field(t, hub, "upgrade_name"); f.Source != registry.SourceRegistry || !strings.Contains(f.Note, "5 of 5") {
		t.Errorf("upgrade_name that fits the registry = %+v", f)
	}
	_, xrp := importChain(t, "xrplevm", "linux", "amd64")
	if f := field(t, xrp, "gas_prices"); f.Value != "250000000000axrp" {
		t.Errorf("large gas price = %s, want plain digits", f.Value)
	}
}

func TestReportMarksWhatTheUserChanged(t *testing.T) {
	m, _ := importChain(t, "noble", "linux", "amd64")
	final := m.Doc
	final.BondDenom = "ustake"
	final.UpgradeName = "xenon"
	final.FreshPatches = []string{".app_state.x = 1"}
	final.Binaries = map[string]profile.BinaryDocument{"6.0.0": {Path: "/bin/nobled"}}
	r := m.Report(final)

	for path, want := range map[string]string{"bond_denom": "ustake", "upgrade_name": "xenon", "binaries[6.0.0]": `{"path":"/bin/nobled"}`, "fresh_patches": `[".app_state.x = 1"]`} {
		if f := field(t, r, path); f.Source != registry.SourceFlag || f.Value != want || f.Note != "" {
			t.Errorf("%s = %+v, want the flag value %s", path, f, want)
		}
	}
	if f := field(t, r, "fee_denom"); f.Source != registry.SourceRegistry {
		t.Errorf("untouched fee_denom = %+v", f)
	}
	// The guessed build is gone and fresh_patches are set.
	if got := todoPaths(r); got != "fork_patches extra_ports" {
		t.Errorf("todo = %q", got)
	}
	if len(r.UpgradeNames) != 1 || r.UpgradeNames[0] != (registry.UpgradeName{Version: "6.0.0", Registry: "xenon", Profile: "xenon", Match: true}) {
		t.Errorf("upgrade names after the override = %+v", r.UpgradeNames)
	}
}

func TestImportRejectsNonCosmosChains(t *testing.T) {
	e := fetch(t, "osmosis")
	e.Chain.ChainType = "eip155"
	if _, err := registry.Import(e, "test", "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "eip155 chain") {
		t.Errorf("error = %v", err)
	}
}
