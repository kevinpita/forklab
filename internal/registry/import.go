package registry

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/snapshot"
)

// Source says where the value of a profile field came from.
type Source string

const (
	SourceRegistry Source = "registry"
	// SourceDefault is a forklab lab setting the registry does not describe.
	SourceDefault Source = "default"
	// SourceGuess is a value the registry does not have and the chain may
	// not accept as is.
	SourceGuess Source = "guess"
	// SourceFlag is a value the user set over the mapping.
	SourceFlag Source = "flag"
)

// Field is one field of the saved profile. Path is as in profile validation
// errors, such as gov.voting_period or binaries[1.0.0].
type Field struct {
	Path   string `json:"path"`
	Value  string `json:"value"`
	Source Source `json:"source"`
	Note   string `json:"note,omitempty"`
}

// Todo is something the registry cannot tell and the user has to check.
type Todo struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// UpgradeName compares the registry's upgrade plan name of a version with
// what the profile's upgrade_name template gives for it.
type UpgradeName struct {
	Version  string `json:"version"`
	Registry string `json:"registry"`
	Profile  string `json:"profile"`
	Match    bool   `json:"match"`
}

// Report explains a saved import.
type Report struct {
	// Registry is the chain.json the profile came from.
	Registry string  `json:"registry"`
	Fields   []Field `json:"fields"`
	Todo     []Todo  `json:"todo"`
	// UpgradeNames has every profile version the registry names an upgrade for.
	UpgradeNames []UpgradeName `json:"upgrade_names"`
	// SkippedVersions are registry versions without a release binary for
	// this platform; only the current version falls back to a git build.
	SkippedVersions []string `json:"skipped_versions"`
}

// Mapping is the profile an entry maps to. Doc can lack required fields
// when the registry has no data for them.
type Mapping struct {
	Doc profile.Document

	location string
	vars     profile.Vars
	// mapped has the value of every field as mapped, by path. Doc shares
	// its maps with the copies the caller edits, so it cannot tell later.
	mapped       map[string]string
	origins      map[string]origin
	todo         []Todo
	upgradeNames map[string]string
	skipped      []string
}

type origin struct {
	source Source
	note   string
}

// upgradeNameTemplates are tried against the registry's plan names.
// The first is the default when none fits.
var upgradeNameTemplates = []string{"v{version}", "{version}"}

// Import maps e to a profile named name for the goos/goarch platform.
func Import(e Entry, name, goos, goarch string) (Mapping, error) {
	c := e.Chain
	if c.ChainType != "" && c.ChainType != "cosmos" {
		return Mapping{}, fmt.Errorf("%s is a %s chain; forklab runs Cosmos SDK chains", e.Location, c.ChainType)
	}
	m := Mapping{
		Doc:          profile.Document{Name: name, Binaries: map[string]profile.BinaryDocument{}},
		location:     e.Location,
		vars:         profile.Vars{OS: goos, Arch: goarch},
		origins:      map[string]origin{},
		upgradeNames: map[string]string{},
	}
	d := &m.Doc
	set := func(path string, field *string, value string, source Source, note string) {
		if value != "" {
			*field = value
			m.origins[path] = origin{source, note}
		}
	}

	set("binary_name", &d.BinaryName, c.DaemonName, SourceRegistry, "daemon_name")
	set("chain_id", &d.ChainID, c.ChainID, SourceRegistry, "chain_id")
	set("bech32_prefix", &d.Bech32Prefix, c.Bech32Prefix, SourceRegistry, "bech32_prefix")
	if len(c.KeyAlgos) > 0 {
		algo := c.KeyAlgos[0]
		if algo == "ethsecp256k1" {
			// The keyring of EVM chains names the registry's ethsecp256k1 this way.
			algo = "eth_secp256k1"
		}
		set("key_algo", &d.KeyAlgo, algo, SourceRegistry, "key_algos[0]")
	} else {
		set("key_algo", &d.KeyAlgo, "secp256k1", SourceDefault, "the registry lists no key_algos")
	}
	if tokens := c.Staking.StakingTokens; len(tokens) > 0 {
		set("bond_denom", &d.BondDenom, tokens[0].Denom, SourceRegistry, "staking.staking_tokens[0].denom")
	}
	if tokens := c.Fees.FeeTokens; len(tokens) > 0 {
		set("fee_denom", &d.FeeDenom, tokens[0].Denom, SourceRegistry, "fees.fee_tokens[0].denom")
		if price, field := gasPrice(tokens[0]); field != "" {
			set("gas_prices", &d.GasPrices, price+tokens[0].Denom, SourceRegistry, "fees.fee_tokens[0]."+field)
		}
	}
	set("block_time", &d.BlockTime, "1s", SourceDefault, "")
	set("gov.voting_period", &d.Gov.VotingPeriod, "30s", SourceDefault, "")
	set("gov.expedited_voting_period", &d.Gov.ExpeditedVotingPeriod, "20s", SourceDefault, "")

	platform := goos + "/" + goarch
	releases, current := e.releases()
	for _, r := range releases {
		path := "binaries[" + r.key + "]"
		switch {
		case r.Binaries[platform] != "":
			d.Binaries[r.key] = profile.BinaryDocument{URL: templateURL(r.Binaries, r.key, goos, goarch)}
			m.origins[path] = origin{SourceRegistry, "release binary for " + platform}
		case r.key == current && c.Codebase.GitRepo != "":
			build, out := "make build", "build/"+c.DaemonName
			d.Binaries[r.key] = profile.BinaryDocument{
				Git:   c.Codebase.GitRepo,
				Ref:   templateVersion(cmp.Or(r.Tag, r.RecommendedVersion), r.key),
				Build: build,
				Out:   out,
			}
			m.origins[path] = origin{SourceGuess, "the registry has no " + platform + " release binary; git and ref are from the registry, build and out are guesses"}
			m.todo = append(m.todo, Todo{path, fmt.Sprintf("build %q and out %q are guesses, not registry data. Check them against the build instructions of %s and fix them with profile edit --binary-build and --binary-out", build, out, c.Codebase.GitRepo)})
		default:
			m.skipped = append(m.skipped, r.key)
			continue
		}
		if r.Name != "" {
			m.upgradeNames[r.key] = r.Name
		}
	}

	best, bestMatches := upgradeNameTemplates[0], 0
	for _, t := range upgradeNameTemplates {
		n := 0
		for version, want := range m.upgradeNames {
			if profile.Template(t).Expand(profile.Vars{Version: version}) == want {
				n++
			}
		}
		if n > bestMatches {
			best, bestMatches = t, n
		}
	}
	switch {
	case len(m.upgradeNames) == 0:
		set("upgrade_name", &d.UpgradeName, best, SourceDefault, "the registry names no upgrade for these versions")
	case bestMatches == 0:
		set("upgrade_name", &d.UpgradeName, best, SourceDefault, "no template gives the registry's upgrade names")
	default:
		set("upgrade_name", &d.UpgradeName, best, SourceRegistry, fmt.Sprintf("gives the registry's upgrade name for %d of %d versions", bestMatches, len(m.upgradeNames)))
	}

	for _, s := range c.Snapshots {
		slug := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(s.Provider))
		if _, taken := d.Snapshots[slug]; slug == "" || taken || !snapshot.Discovers(s.URL) {
			continue
		}
		if d.Snapshots == nil {
			d.Snapshots = map[string]string{}
		}
		d.Snapshots[slug] = s.URL
		m.origins["snapshots["+slug+"]"] = origin{SourceRegistry, "snapshots[].url"}
	}

	m.todo = append(m.todo, Todo{"fresh_patches", "not in the registry. A fresh lab starts from the genesis that the chain's own init writes, with no chain-specific corrections. Add fresh_patches if lab create, lab up, or a lab transaction fails on that genesis"})
	if len(d.Snapshots) == 0 {
		m.todo = append(m.todo, Todo{"snapshots", fmt.Sprintf("none of the %d snapshot sources in the registry is a page forklab can discover an archive on. Add one with profile edit --snapshot NAME=URL, or pass an archive to lab create --fork", len(c.Snapshots))})
	}
	m.todo = append(m.todo,
		Todo{"fork_patches", "not in the registry, and neither is export_args. A fork may need them when the chain's export or the validator takeover leaves the genesis invalid"},
		Todo{"extra_ports", "not in the registry. A chain that listens on ports beyond the CometBFT and SDK defaults, such as an EVM JSON-RPC, needs them for a lab with more than one validator"},
	)
	m.mapped = map[string]string{}
	for _, f := range fields(m.Doc) {
		m.mapped[f.Path] = f.Value
	}
	return m, nil
}

// gasPrice picks the registry price a lab transaction pays and names its
// field. The average price is first because it is never under the chain's
// minimum.
func gasPrice(t FeeToken) (price, field string) {
	for _, p := range []struct {
		value *float64
		field string
	}{
		{t.AverageGasPrice, "average_gas_price"},
		{t.LowGasPrice, "low_gas_price"},
		{t.FixedMinGasPrice, "fixed_min_gas_price"},
	} {
		if p.value != nil {
			return strconv.FormatFloat(*p.value, 'f', -1, 64), p.field
		}
	}
	return "", ""
}

type release struct {
	// key is the version in the profile's binaries.
	key string
	Version
}

// releases merges versions.json and the codebase block of chain.json by
// profile version, and returns the version of the codebase block, the one
// the chain runs now, or the newest one when the block names none.
func (e Entry) releases() (all []release, current string) {
	for _, v := range append(slices.Clone(e.Versions), e.Chain.Codebase.Version) {
		// A version is what `<bin> version` prints: the tag without a path,
		// as in dydx's protocol/v9.9.0, and without the leading v that
		// forklab ignores when it compares.
		key := cmp.Or(v.RecommendedVersion, v.Tag)
		key = strings.TrimPrefix(key[strings.LastIndex(key, "/")+1:], "v")
		if key == "" {
			continue
		}
		current = key
		if i := slices.IndexFunc(all, func(r release) bool { return r.key == key }); i >= 0 {
			r := &all[i]
			r.Name, r.Tag = cmp.Or(r.Name, v.Name), cmp.Or(r.Tag, v.Tag)
			if len(r.Binaries) == 0 {
				r.Binaries = v.Binaries
			}
			continue
		}
		all = append(all, release{key, v})
	}
	return all, current
}

// templateVersion replaces version in s with {version}. A version without a
// dot, such as 8, is left alone since it also matches unrelated digits.
func templateVersion(s, version string) string {
	if !strings.Contains(version, ".") {
		return s
	}
	return strings.ReplaceAll(s, version, "{version}")
}

// templateURL returns the goos/goarch URL of bins as a profile template.
// {version} is always exact, because a binary entry expands it to its own
// version only. {os}, {Os}, and {arch} make the URL point at another file
// on another machine, so each is used only when the registry lists at least
// two values for it and the template gives every URL the registry lists.
func templateURL(bins map[string]string, version, goos, goarch string) string {
	host := bins[goos+"/"+goarch]
	osPairs := []string{goos, "{os}", profile.Template("{Os}").Expand(profile.Vars{OS: goos}), "{Os}"}
	archPairs := []string{goarch, "{arch}"}
	for _, c := range []struct{ os, arch bool }{{true, true}, {true, false}, {false, true}} {
		var pairs []string
		if c.os {
			pairs = append(pairs, osPairs...)
		}
		if c.arch {
			pairs = append(pairs, archPairs...)
		}
		t := profile.Template(strings.NewReplacer(pairs...).Replace(host))
		oses, arches, exact := map[string]bool{}, map[string]bool{}, true
		for platform, url := range bins {
			o, a, _ := strings.Cut(platform, "/")
			// forklab does not run on windows, whose archives are named apart.
			if o == "windows" || !c.os && o != goos || !c.arch && a != goarch {
				continue
			}
			oses[o], arches[a] = true, true
			exact = exact && t.Expand(profile.Vars{OS: o, Arch: a}) == url
		}
		if exact && (!c.os || len(oses) > 1) && (!c.arch || len(arches) > 1) {
			return templateVersion(string(t), version)
		}
	}
	return templateVersion(host, version)
}

// Report explains final, which is m.Doc after the user's flags. A field
// that differs from the mapping is the user's.
func (m Mapping) Report(final profile.Document) Report {
	r := Report{
		Registry:        m.location,
		Fields:          fields(final),
		Todo:            []Todo{},
		UpgradeNames:    []UpgradeName{},
		SkippedVersions: append([]string{}, m.skipped...),
	}
	for i, f := range r.Fields {
		if o, ok := m.origins[f.Path]; ok && m.mapped[f.Path] == f.Value {
			r.Fields[i].Source, r.Fields[i].Note = o.source, o.note
		} else {
			r.Fields[i].Source = SourceFlag
		}
	}
	for _, t := range m.todo {
		// A todo about a mapped field stands while the field is as mapped;
		// one about a missing field stands until the user fills it.
		_, wasMapped := m.mapped[t.Path]
		open := !wasMapped
		for _, f := range r.Fields {
			if f.Path == t.Path || strings.HasPrefix(f.Path, t.Path+"[") {
				open = wasMapped && f.Source != SourceFlag
				break
			}
		}
		if open {
			r.Todo = append(r.Todo, t)
		}
	}
	for _, version := range slices.Sorted(maps.Keys(final.Binaries)) {
		name, ok := m.upgradeNames[version]
		if !ok {
			continue
		}
		vars := m.vars
		vars.Version, vars.ChainID = version, final.ChainID
		got := profile.Template(final.UpgradeName).Expand(vars)
		r.UpgradeNames = append(r.UpgradeNames, UpgradeName{Version: version, Registry: name, Profile: got, Match: got == name})
	}
	return r
}

// fields lists the set fields of d in profile order, without the name. The
// entries of gov, binaries, snapshots, and extra_ports are fields of their own.
func fields(d profile.Document) []Field {
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		panic(err) // a Document is strings, lists, and maps
	}
	var out []Field
	each(data.Bytes(), func(key string, value json.RawMessage) {
		switch {
		case key == "name":
		case key == "gov":
			each(value, func(sub string, v json.RawMessage) {
				out = append(out, Field{Path: "gov." + sub, Value: text(v)})
			})
		case value[0] == '{':
			each(value, func(sub string, v json.RawMessage) {
				out = append(out, Field{Path: key + "[" + sub + "]", Value: text(v)})
			})
		default:
			out = append(out, Field{Path: key, Value: text(value)})
		}
	})
	return out
}

// each calls fn for the members of a JSON object in their order.
func each(object json.RawMessage, fn func(key string, value json.RawMessage)) {
	dec := json.NewDecoder(bytes.NewReader(object))
	_, _ = dec.Token()
	for dec.More() {
		key, _ := dec.Token()
		var value json.RawMessage
		_ = dec.Decode(&value)
		fn(key.(string), value)
	}
}

func text(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return string(v)
}
