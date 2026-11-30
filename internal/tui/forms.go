package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The forms, one spec per forklab command that takes more than a
// selection. Each build is a pure function from field values to argv.

// profileDoc is the part of a profile document the forms read, from
// profile show and from the snapshot lab list keeps of a lab's profile.
type profileDoc struct {
	BinaryName   string `json:"binary_name"`
	ChainID      string `json:"chain_id"`
	Bech32Prefix string `json:"bech32_prefix"`
	KeyAlgo      string `json:"key_algo"`
	BondDenom    string `json:"bond_denom"`
	FeeDenom     string `json:"fee_denom"`
	GasPrices    string `json:"gas_prices"`
	BlockTime    string `json:"block_time"`
	UpgradeName  string `json:"upgrade_name"`
	Gov          struct {
		VotingPeriod          string `json:"voting_period"`
		ExpeditedVotingPeriod string `json:"expedited_voting_period"`
	} `json:"gov"`
	Binaries  map[string]map[string]any `json:"binaries"`
	Snapshots map[string]string         `json:"snapshots"`
}

// scalar is the flag of each single-value profile field, and its value in
// a document. The flag name is the field key.
var profileScalars = []struct {
	flag, label string
	get         func(profileDoc) string
}{
	{"binary-name", "Binary name", func(d profileDoc) string { return d.BinaryName }},
	{"chain-id", "Chain ID", func(d profileDoc) string { return d.ChainID }},
	{"bech32-prefix", "Bech32 prefix", func(d profileDoc) string { return d.Bech32Prefix }},
	{"key-algo", "Key algo", func(d profileDoc) string { return d.KeyAlgo }},
	{"bond-denom", "Bond denom", func(d profileDoc) string { return d.BondDenom }},
	{"fee-denom", "Fee denom", func(d profileDoc) string { return d.FeeDenom }},
	{"gas-prices", "Gas prices", func(d profileDoc) string { return d.GasPrices }},
	{"block-time", "Block time", func(d profileDoc) string { return d.BlockTime }},
	{"voting-period", "Voting period", func(d profileDoc) string { return d.Gov.VotingPeriod }},
	{"expedited-voting-period", "Expedited vote", func(d profileDoc) string { return d.Gov.ExpeditedVotingPeriod }},
	{"upgrade-name", "Upgrade name", func(d profileDoc) string { return d.UpgradeName }},
}

var binaryKinds = []string{"url", "path", "git", "src"}

func binaryKind(b map[string]any) string {
	for _, k := range binaryKinds {
		if _, ok := b[k]; ok {
			return k
		}
	}
	return "?"
}

// versionLess orders versions numerically part by part, so 11.10.0 comes
// after 11.2.0.
func versionLess(a, b string) bool {
	pa, pb := strings.FieldsFunc(a, notDigit), strings.FieldsFunc(b, notDigit)
	for i := range min(len(pa), len(pb)) {
		x, errx := strconv.Atoi(pa[i])
		y, erry := strconv.Atoi(pb[i])
		if errx == nil && erry == nil && x != y {
			return x < y
		}
	}
	if len(pa) != len(pb) {
		return len(pa) < len(pb)
	}
	return a < b
}

func notDigit(r rune) bool { return r < '0' || r > '9' }

// versionOptions are a profile's binary versions, newest first; the
// versions nodes run sort last and say so, since upgrading to one is a
// no-op.
func versionOptions(d profileDoc, running []string, kinds ...string) []option {
	var vs []string
	for v, b := range d.Binaries {
		if len(kinds) == 0 || slices.Contains(kinds, binaryKind(b)) {
			vs = append(vs, v)
		}
	}
	sort.Slice(vs, func(i, j int) bool {
		if ri, rj := slices.Contains(running, vs[i]), slices.Contains(running, vs[j]); ri != rj {
			return rj
		}
		return versionLess(vs[j], vs[i])
	})
	opts := make([]option, 0, len(vs))
	for _, v := range vs {
		label := v + "  " + binaryKind(d.Binaries[v])
		if slices.Contains(running, v) {
			label += "  (running)"
		}
		opts = append(opts, option{value: v, label: label})
	}
	return opts
}

// Sources

var profilesSource = &source{
	cmd: func(values) Command { return Command{"profile", "list"} },
	parse: func(data json.RawMessage, _ values) ([]option, error) {
		var ps []profileInfo
		if err := json.Unmarshal(data, &ps); err != nil {
			return nil, err
		}
		opts := make([]option, 0, len(ps))
		for _, p := range ps {
			opts = append(opts, option{value: p.Name, label: p.Name + "  " + p.Origin})
		}
		return opts, nil
	},
}

// profileVersions lists the binary versions of the profile the field key
// names, newest first. oldestFirst reverses that, so a new lab starts on the
type profileShowEnvelope struct {
	Profile profileDoc `json:"profile"`
}

func decodeProfileShow(data json.RawMessage) (profileDoc, error) {
	var p profileShowEnvelope
	if err := json.Unmarshal(data, &p); err != nil {
		return profileDoc{}, err
	}
	return p.Profile, nil
}

// version an upgrade rehearsal upgrades from.
func profileVersions(key string, oldestFirst bool, kinds ...string) *source {
	return &source{
		cmd: profileCommand(key),
		parse: func(data json.RawMessage, _ values) ([]option, error) {
			doc, err := decodeProfileShow(data)
			if err != nil {
				return nil, err
			}
			opts := versionOptions(doc, nil, kinds...)
			if oldestFirst {
				slices.Reverse(opts)
			}
			return opts, nil
		},
	}
}

func profileCommand(key string) func(values) Command {
	return func(v values) Command {
		if v[key] == "" {
			return nil
		}
		return Command{"profile", "show", v[key]}
	}
}

var profileChainID = &placeholderSource{
	cmd:     profileCommand("profile"),
	loading: "Profile (loading…)",
	parse: func(data json.RawMessage) (string, error) {
		doc, err := decodeProfileShow(data)
		if err != nil {
			return "", err
		}
		if doc.ChainID == "" {
			return "Profile (not set)", nil
		}
		return "Profile (" + doc.ChainID + ")", nil
	},
}

const customSnapshot = "custom"

var profileSnapshots = &source{
	cmd: profileCommand("profile"),
	parse: func(data json.RawMessage, _ values) ([]option, error) {
		doc, err := decodeProfileShow(data)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(doc.Snapshots))
		for name := range doc.Snapshots {
			names = append(names, name)
		}
		sort.Strings(names)
		opts := make([]option, 0, len(names)+1)
		for _, name := range names {
			opts = append(opts, option{value: "named:" + name, label: name})
		}
		return append(opts, option{value: customSnapshot, label: "Custom URL or file"}), nil
	},
}

// activeLab is the lab commands act on by default: the running lab named
// followed, which is the one the chain panels show, else a running one,
// else the only one.
func activeLab(labs []labInfo, followed string) (labInfo, bool) {
	for _, running := range []func(labInfo) bool{
		func(l labInfo) bool { return l.Running && l.Name == followed },
		func(l labInfo) bool { return l.Running },
	} {
		if i := slices.IndexFunc(labs, running); i >= 0 {
			return labs[i], true
		}
	}
	if len(labs) == 1 {
		return labs[0], true
	}
	return labInfo{}, false
}

// labVersions lists the versions of the profile snapshot the form's lab
// was created with, which is what upgrade and restart resolve against,
// marking the ones its nodes run now. It asks for that lab by name, also
// once it stops, and lists nothing while no lab is known.
func labVersions(m *Model) *source {
	lab := m.formLab()
	return &source{
		cmd: func(values) Command {
			if lab == "" {
				return nil
			}
			return Command{"lab", "show", lab}
		},
		parse: func(data json.RawMessage, _ values) ([]option, error) {
			var l struct {
				labInfo
				Profile profileDoc `json:"profile"`
			}
			if err := json.Unmarshal(data, &l); err != nil {
				return nil, err
			}
			var running []string
			for _, n := range l.Nodes {
				running = append(running, n.Version)
			}
			return versionOptions(l.Profile, running), nil
		},
	}
}

func accountsOf(data json.RawMessage) ([]account, error) {
	var as []account
	err := json.Unmarshal(data, &as)
	return as, err
}

// keysSource lists the lab's keys; other adds a last option that stands
// for any address.
func keysSource(other bool) *source {
	return &source{
		cmd: func(values) Command { return Command{"account", "list"} },
		parse: func(data json.RawMessage, _ values) ([]option, error) {
			as, err := accountsOf(data)
			if err != nil {
				return nil, err
			}
			opts := make([]option, 0, len(as)+1)
			for _, a := range as {
				opts = append(opts, option{value: a.Name, label: a.Name + "  " + shortAddr(a.Address)})
			}
			if other {
				opts = append(opts, option{value: otherAddress, label: "another address…"})
			}
			return opts, nil
		},
	}
}

const otherAddress = "address"

func shortAddr(a string) string {
	if len(a) <= 20 {
		return a
	}
	return a[:12] + "…" + a[len(a)-6:]
}

// denomsSource lists the denoms the sending key holds.
var denomsSource = &source{
	cmd: func(values) Command { return Command{"account", "list"} },
	parse: func(data json.RawMessage, v values) ([]option, error) {
		as, err := accountsOf(data)
		if err != nil {
			return nil, err
		}
		var opts []option
		for _, a := range as {
			if a.Name != v["from"] {
				continue
			}
			for _, c := range a.Balances {
				opts = append(opts, option{value: c.Denom, label: c.Denom + "  " + groupDigits(c.Amount) + " held"})
			}
		}
		return opts, nil
	},
}

var proposalsSource = &source{
	cmd: func(values) Command { return Command{"gov", "list"} },
	parse: func(data json.RawMessage, _ values) ([]option, error) {
		var ps []proposal
		if err := json.Unmarshal(data, &ps); err != nil {
			return nil, err
		}
		// Proposals still in their voting period come first, newest first.
		sort.SliceStable(ps, func(i, j int) bool {
			vi, vj := voting(ps[i]), voting(ps[j])
			if vi != vj {
				return vi
			}
			return ps[i].ID > ps[j].ID
		})
		opts := make([]option, 0, len(ps))
		for _, p := range ps {
			status := strings.ToLower(trimProposalStatus(p.Status))
			opts = append(opts, option{value: strconv.FormatUint(p.ID, 10), label: fmt.Sprintf("#%d %s  %s", p.ID, p.Title, status)})
		}
		return opts, nil
	},
}

func trimProposalStatus(status string) string {
	return strings.TrimPrefix(status, "PROPOSAL_STATUS_")
}

func voting(p proposal) bool {
	return trimProposalStatus(p.Status) == "VOTING_PERIOD"
}

var nodesSource = &source{
	cmd: func(values) Command { return Command{"node", "list"} },
	parse: func(data json.RawMessage, _ values) ([]option, error) {
		var ns []nodeInfo
		if err := json.Unmarshal(data, &ns); err != nil {
			return nil, err
		}
		opts := make([]option, 0, len(ns)+1)
		for _, n := range ns {
			opts = append(opts, option{value: strconv.Itoa(n.Index), label: n.Name + "  " + n.State})
		}
		return append(opts, option{value: "all", label: "all nodes"}), nil
	},
}

// Checks

func has(key string, want ...string) func(values) bool {
	return func(v values) bool { return slices.Contains(want, v[key]) }
}

func set(key string) func(values) bool {
	return func(v values) bool { return v[key] != "" }
}

func checkName(s string, _ values) string {
	if strings.ContainsAny(s, " /\\\t") || strings.HasPrefix(s, "-") {
		return "letters, digits, dots, dashes, underscores"
	}
	return ""
}

func checkDigits(s string, _ values) string {
	if strings.Trim(s, "0123456789") != "" || strings.Trim(s, "0") == "" {
		return "a whole number above 0"
	}
	return ""
}

// Forms

// labCreateSpec is the lab create form; wizard asks one question at a time
// in the order a first-time user thinks about a lab.
func labCreateSpec(m *Model, wizard bool) *formSpec {
	taken := map[string]bool{}
	for _, l := range m.labs {
		taken[l.Name] = true
	}
	name := fieldSpec{
		key: "name", label: "Name", kind: fieldText, hint: "the lab's directory name",
		check: func(s string, v values) string {
			if taken[s] {
				return "a lab named " + s + " exists"
			}
			return checkName(s, v)
		},
	}
	fields := []fieldSpec{
		{key: "profile", label: "Profile", kind: fieldSelect, src: profilesSource, hint: "the chain to run"},
		{
			key: "bin-kind", label: "Binary source", kind: fieldSelect, listChoices: true, def: "profile", options: labBinaryOptions,
			choiceHints: map[string]string{
				"profile": "Choose a version configured in this profile.",
				"path":    "Use an already built binary on your machine.",
				"url":     "Download a binary or archive from a URL.",
				"git":     "Clone a repository, then build its code.",
				"src":     "Build code in a source folder on this machine.",
			},
		},
		{key: "version", label: "Version", kind: fieldSelect, src: profileVersions("profile", true), show: has("bin-kind", "profile"), hint: "configured profile version"},
	}
	fields = append(fields, binarySourceFields(false)...)
	fields = append(fields, []fieldSpec{
		{key: "validators", label: "Validators", kind: fieldNumber, def: "2"},
		{
			key: "mode", label: "Genesis", kind: fieldSelect, def: "fresh",
			options: []option{{"fresh", "fresh genesis"}, {"fork", "fork a snapshot"}},
		},
		{key: "snapshot-source", label: "Snapshot", kind: fieldSelect, listChoices: true, src: profileSnapshots, show: has("mode", "fork"), hint: "Choose a profile snapshot or use your own URL or archive."},
		{key: "snapshot", label: "URL or file", kind: fieldText, show: func(v values) bool {
			return v["mode"] == "fork" && (v["snapshot-source"] == "" || v["snapshot-source"] == customSnapshot)
		}, hint: "URL or local .tar.lz4, .tar.gz, or .tar.zst archive"},
		{key: "chain-id", label: "Chain ID", kind: fieldText, optional: true, placeholder: "Profile (unavailable)", placeholderFrom: profileChainID, check: checkName},
	}...)
	if !wizard {
		fields = append(fields, []fieldSpec{
			{
				key: "fork-method", label: "Fork method", kind: fieldSelect, def: "export", show: has("mode", "fork"),
				options: []option{{"export", "export and replay a genesis"}, {"in-place", "rewrite the snapshot in place"}},
				hint:    "In place needs no export and far less memory, but one validator then holds nearly all the power, and the profile must declare it.",
			},
			{
				key: "upgrades", label: "Upgrades", kind: fieldSelect, def: "forklab",
				options: []option{{"forklab", "forklab swaps binaries"}, {"cosmovisor", "cosmovisor swaps binaries"}, {"download", "cosmovisor downloads binaries"}},
				hint:    "Cosmovisor runs each node and switches binaries at an upgrade, as on a real validator.",
			},
			{key: "cosmovisor-bin", label: "Cosmovisor", kind: fieldText, optional: true, placeholder: "pinned version, built on first use", show: func(v values) bool { return v["upgrades"] != "" && v["upgrades"] != "forklab" }, hint: "path of a cosmovisor binary to use instead"},
			{
				key: "runtime", label: "Runtime", kind: fieldSelect, def: "host",
				options: []option{{"host", "host processes"}, {"docker", "one container per node"}},
				hint:    "Docker gives every validator its own container to log in to; it needs the docker CLI and a running engine.",
			},
			{key: "image", label: "Image", kind: fieldText, optional: true, placeholder: "built by forklab", show: has("runtime", "docker"), hint: "container image to use instead, for a binary that needs extra libraries"},
		}...)
	}

	if wizard {
		name.def = "devnet"
		fields = append(fields, name)
	} else {
		fields = append([]fieldSpec{name}, fields...)
	}
	title := "New lab"
	if wizard {
		title = "Create your first lab"
	}
	return &formSpec{
		title: title, fields: fields, stepped: wizard,
		build: func(v values) Command {
			version := v["version"]
			if v["bin-kind"] != "profile" {
				version = v["bin-version"]
			}
			c := appendBinary(Command{"lab", "create", v["name"], "--profile", v["profile"], "--version", version, "--validators", v["validators"]}, v)
			if v["mode"] == "fork" {
				snapshot := v["snapshot"]
				if name, ok := strings.CutPrefix(v["snapshot-source"], "named:"); ok {
					snapshot = name
				}
				c = append(c, "--fork", snapshot)
				if v["fork-method"] == "in-place" {
					c = append(c, "--fork-method", "in-place")
				}
			}
			if v["chain-id"] != "" {
				c = append(c, "--chain-id", v["chain-id"])
			}
			switch v["upgrades"] {
			case "cosmovisor":
				c = append(c, "--cosmovisor")
			case "download":
				c = append(c, "--cosmovisor-download")
			}
			if v["cosmovisor-bin"] != "" && (v["upgrades"] == "cosmovisor" || v["upgrades"] == "download") {
				c = append(c, "--cosmovisor-bin", v["cosmovisor-bin"])
			}
			if v["runtime"] == "docker" {
				c = append(c, "--runtime", "docker")
				if v["image"] != "" {
					c = append(c, "--image", v["image"])
				}
			}
			return c
		},
		then: func(v values) *pendingRun {
			return &pendingRun{cmd: Command{"lab", "up", v["name"]}, prompt: "Lab " + v["name"] + " is ready. Bring it up now?"}
		},
	}
}

var customBinaryOptions = []option{
	{"path", "Use a binary file"},
	{"url", "Download from a URL"},
	{"git", "Build from Git"},
	{"src", "Build local source"},
}

var labBinaryOptions = append([]option{{"profile", "Use a profile version"}}, customBinaryOptions...)

func binarySourceFields(optional bool) []fieldSpec {
	active := func(v values) bool { return v["bin-kind"] != "profile" && (!optional || v["bin-version"] != "") }
	kind := func(kinds ...string) func(values) bool {
		return func(v values) bool { return active(v) && slices.Contains(kinds, v["bin-kind"]) }
	}
	version := fieldSpec{key: "bin-version", label: "Binary version", kind: fieldText, optional: optional, placeholder: "version, such as 0.53.8", hint: "expected version reported by the binary", show: active}
	if optional {
		version.label, version.show, version.hint = "Add binary", nil, "adds or replaces this version"
	}
	return []fieldSpec{
		version,
		{key: "bin-location", label: "Binary file", kind: fieldText, show: kind("path"), hint: "absolute, relative, or ~/ path to the executable"},
		{key: "bin-location", label: "Download URL", kind: fieldText, show: kind("url"), hint: "binary or archive URL; supports {version}, {os}, {arch}"},
		{key: "bin-location", label: "Repository URL", kind: fieldText, show: kind("git"), hint: "Git repository to clone and build"},
		{key: "bin-location", label: "Source folder", kind: fieldText, show: kind("src"), hint: "absolute, relative, or ~/ path to your source directory"},
		{key: "bin-ref", label: "Git ref", kind: fieldText, show: kind("git"), hint: "branch, tag, or commit to build"},
		{key: "bin-build", label: "Build command", kind: fieldText, show: kind("git", "src"), hint: "shell command run in the checkout, such as make build"},
		{key: "bin-out", label: "Output path", kind: fieldText, show: kind("git", "src"), hint: "built executable path relative to the checkout"},
	}
}

var profileBinaryFields = func() []fieldSpec {
	fields := binarySourceFields(true)
	source := fieldSpec{key: "bin-kind", label: "Source", kind: fieldSelect, def: "path", show: set("bin-version"), options: customBinaryOptions}
	return append([]fieldSpec{fields[0], source}, fields[1:]...)
}()

func appendBinary(c Command, v values) Command {
	version, kind := v["bin-version"], v["bin-kind"]
	if version == "" || kind == "profile" {
		return c
	}
	c = append(c, "--binary", version+"="+kind+":"+v["bin-location"])
	if kind == "git" && v["bin-ref"] != "" {
		c = append(c, "--binary-ref", version+"="+v["bin-ref"])
	}
	if kind == "git" || kind == "src" {
		for _, key := range []string{"build", "out"} {
			if v["bin-"+key] != "" {
				c = append(c, "--binary-"+key, version+"="+v["bin-"+key])
			}
		}
	}
	return c
}

func profileCreateSpec(m *Model) *formSpec {
	taken := map[string]bool{}
	for _, p := range m.profiles {
		taken[p.Name+"/"+p.Origin] = true
	}
	fields := []fieldSpec{
		{key: "name", label: "Name", kind: fieldText, check: func(s string, v values) string {
			if taken[s+"/user"] {
				return "profile " + s + " exists; edit it with e"
			}
			return checkName(s, v)
		}},
		{key: "from", label: "Clone", kind: fieldSelect, src: profilesSource, def: "simd", optional: true, hint: "starting point; the fields below override it"},
	}
	for _, s := range profileScalars {
		fields = append(fields, fieldSpec{key: s.flag, label: s.label, kind: fieldText, optional: true, placeholder: "from the clone"})
	}
	fields = append(fields, profileBinaryFields...)
	return &formSpec{
		title: "New profile", fields: fields,
		build: func(v values) Command {
			c := Command{"profile", "create", v["name"]}
			if v["from"] != "" {
				c = append(c, "--from", v["from"])
			}
			for _, s := range profileScalars {
				if x := v[s.flag]; x != "" {
					c = append(c, "--"+s.flag, x)
				}
			}
			return appendBinary(c, v)
		},
	}
}

func profileImportSpec(*Model) *formSpec {
	return &formSpec{
		title: "Import profile", show: true,
		fields: []fieldSpec{
			{key: "chain", label: "Chain", kind: fieldText, hint: "chain-registry directory, such as osmosis or testnets/osmosistestnet"},
			{key: "name", label: "Name", kind: fieldText, optional: true, placeholder: "the chain's directory name", check: checkName},
			{key: "registry", label: "Registry", kind: fieldText, optional: true, placeholder: "cosmos/chain-registry on GitHub", hint: "base URL or local checkout directory"},
			{key: "force", label: "Overwrite", kind: fieldToggle, hint: "replace a user profile or shadow a built-in one"},
		},
		build: func(v values) Command {
			c := Command{"profile", "import", v["chain"]}
			for _, key := range []string{"name", "registry"} {
				if v[key] != "" {
					c = append(c, "--"+key, v[key])
				}
			}
			return withForce(c, v)
		},
	}
}

// profileEditSpec starts from the shown profile; only the fields that
// change become flags.
func profileEditSpec(m *Model) *formSpec {
	p := m.profile
	var doc profileDoc
	_ = json.Unmarshal(p.Profile, &doc)
	fields := slices.Clone(profileBinaryFields)
	var have []string
	for _, o := range versionOptions(doc, nil) {
		have = append(have, o.value)
	}
	if len(have) > 0 {
		fields[0].hint = "has " + strings.Join(have, ", ") + "; a version here is added or replaced"
	}
	for _, s := range profileScalars {
		fields = append(fields, fieldSpec{key: s.flag, label: s.label, kind: fieldText, def: s.get(doc), optional: true})
	}
	name := p.Name
	return &formSpec{
		title: "Edit profile " + name, fields: fields,
		build: func(v values) Command {
			c := appendBinary(Command{"profile", "edit", name}, v)
			for _, s := range profileScalars {
				if x := v[s.flag]; x != s.get(doc) {
					c = append(c, "--"+s.flag, x)
				}
			}
			return c
		},
	}
}

func upgradeScheduleSpec(m *Model) *formSpec {
	return &formSpec{
		title: "Schedule upgrade",
		fields: []fieldSpec{
			{key: "version", label: "Version", kind: fieldSelect, src: labVersions(m), hint: "from the lab's profile"},
			{key: "at", label: "When", kind: fieldSelect, def: "in", options: []option{{"in", "blocks from now"}, {"height", "at a height"}}},
			{key: "in", label: "Blocks", kind: fieldNumber, def: "40", show: has("at", "in"), hint: "must outlast the voting period"},
			{key: "height", label: "Height", kind: fieldNumber, show: has("at", "height")},
			{key: "name", label: "Plan name", kind: fieldText, optional: true, placeholder: "the profile's upgrade_name"},
			{key: "no-auto-swap", label: "Manual swap", kind: fieldToggle, hint: "leave halted nodes for R restart on a version"},
			{key: "expedited", label: "Expedited", kind: fieldToggle},
		},
		build: func(v values) Command {
			c := Command{"upgrade", "schedule", v["version"]}
			if v["at"] == "height" {
				c = append(c, "--height", v["height"])
			} else {
				c = append(c, "--in", v["in"])
			}
			if v["name"] != "" {
				c = append(c, "--name", v["name"])
			}
			for _, t := range []string{"no-auto-swap", "expedited"} {
				if v[t] != "" {
					c = append(c, "--"+t)
				}
			}
			return c
		},
	}
}

func sendSpec(m *Model) *formSpec {
	from, to := "", ""
	if a, ok := pick(m.accounts, m.cursor[panelAccounts]); ok {
		from = a.Name
	}
	for _, a := range m.accounts {
		if a.Name != from && to == "" {
			to = a.Name
		}
	}
	return &formSpec{
		title: "Send tokens",
		fields: []fieldSpec{
			{key: "from", label: "From", kind: fieldSelect, src: keysSource(false), def: from},
			{key: "to", label: "To", kind: fieldSelect, src: keysSource(true), def: to, check: func(s string, v values) string {
				if s == v["from"] {
					return "pick another key"
				}
				return ""
			}},
			{key: "address", label: "Address", kind: fieldText, show: has("to", otherAddress)},
			{key: "amount", label: "Amount", kind: fieldNumber, hint: "in base units"},
			{key: "denom", label: "Denom", kind: fieldSelect, src: denomsSource},
		},
		build: func(v values) Command {
			to := v["to"]
			if to == otherAddress {
				to = v["address"]
			}
			return Command{"account", "send", v["from"], to, v["amount"] + v["denom"]}
		},
	}
}

func govSubmitSpec(*Model) *formSpec {
	return &formSpec{
		title: "New proposal",
		fields: []fieldSpec{
			{key: "outcome", label: "Action", kind: fieldSelect, def: "save", options: []option{{"save", "Save to file"}, {"submit", "Submit to chain"}}},
			{key: "path", label: "JSON file", kind: fieldText, show: has("outcome", "save"), placeholder: "./proposal.json"},
			{key: "force", label: "Overwrite", kind: fieldToggle, show: has("outcome", "save")},
			{
				key: "template", label: "Template", kind: fieldSelect, def: "text",
				options: []option{{"text", "text  signaling only"}, {"params", "params  change module params"}, {"upgrade", "upgrade  software upgrade plan"}},
			},
			{key: "title", label: "Title", kind: fieldText, optional: true, placeholder: "per template"},
			{key: "summary", label: "Summary", kind: fieldText, optional: true, placeholder: "the title"},
			{key: "module", label: "Module", kind: fieldText, show: has("template", "params"), hint: "such as staking"},
			{key: "set", label: "Changes", kind: fieldText, show: has("template", "params"), hint: "key=value, space separated; value is JSON or a string", check: func(s string, _ values) string {
				for _, kv := range strings.Fields(s) {
					if k, _, ok := strings.Cut(kv, "="); !ok || k == "" {
						return "want key=value"
					}
				}
				return ""
			}},
			{key: "plan", label: "Plan name", kind: fieldText, show: has("template", "upgrade")},
			{key: "height", label: "Height", kind: fieldNumber, show: has("template", "upgrade")},
			{key: "info", label: "Plan info", kind: fieldText, optional: true, show: has("template", "upgrade")},
			{key: "expedited", label: "Expedited", kind: fieldToggle},
			{key: "auto-vote", label: "Auto vote", kind: fieldToggle, def: "true", show: has("outcome", "submit"), hint: "vote yes from every lab key that can pass it"},
		},
		build: func(v values) Command {
			c := Command{"gov", "submit", "--template", v["template"]}
			if v["outcome"] == "save" {
				c = withForce(append(c, "--output", v["path"]), v)
			}
			for _, k := range []string{"title", "summary", "module"} {
				if v[k] != "" {
					c = append(c, "--"+k, v[k])
				}
			}
			for _, kv := range strings.Fields(v["set"]) {
				c = append(c, "--set", kv)
			}
			if v["plan"] != "" {
				c = append(c, "--name", v["plan"])
			}
			for _, k := range []string{"height", "info"} {
				if v[k] != "" {
					c = append(c, "--"+k, v[k])
				}
			}
			for _, t := range []string{"expedited", "auto-vote"} {
				if v[t] != "" && (t != "auto-vote" || v["outcome"] != "save") {
					c = append(c, "--"+t)
				}
			}
			return c
		},
	}
}

func govVoteSpec(m *Model) *formSpec {
	id := ""
	if p, ok := m.selectedProposal(); ok {
		id = strconv.FormatUint(p.ID, 10)
	}
	return &formSpec{
		title: "Vote",
		fields: []fieldSpec{
			{key: "proposal", label: "Proposal", kind: fieldSelect, src: proposalsSource, def: id},
			{
				key: "option", label: "Option", kind: fieldSelect, def: "yes",
				options: []option{{"yes", "yes"}, {"no", "no"}, {"abstain", "abstain"}, {"veto", "no with veto"}},
			},
			{key: "from", label: "From keys", kind: fieldText, def: "gov", hint: "comma separated; a fresh lab's validators are val0, val1, …"},
		},
		build: func(v values) Command {
			return Command{"gov", "vote", v["proposal"], v["option"], "--from", v["from"]}
		},
	}
}

func nodeRestartSpec(m *Model) *formSpec {
	node := ""
	if n, ok := m.selectedNode(); ok {
		node = strconv.Itoa(n.Index)
	}
	return &formSpec{
		title: "Restart on a version",
		fields: []fieldSpec{
			{key: "node", label: "Node", kind: fieldSelect, src: nodesSource, def: node},
			{key: "version", label: "Version", kind: fieldSelect, src: labVersions(m), hint: "recorded in lab.yaml; later restarts keep it"},
		},
		build: func(v values) Command {
			return Command{"node", "restart", v["node"], "--binary", v["version"]}
		},
	}
}

// binarySpec fetches or builds a profile's binary version; build takes only
// the versions built from source.
func binarySpec(verb string) func(*Model) *formSpec {
	return func(m *Model) *formSpec {
		prof := ""
		if b, ok := pick(m.binaries, m.cursor[panelBinaries]); ok {
			prof = b.Profile
		}
		if l, ok := activeLab(m.labs, m.streamLab); ok && prof == "" {
			prof = l.Profile.Name
		}
		src, title := profileVersions("profile", false), "Fetch binary"
		if verb == "build" {
			src, title = profileVersions("profile", false, "git", "src"), "Build binary"
		}
		return &formSpec{
			title: title,
			fields: []fieldSpec{
				{key: "profile", label: "Profile", kind: fieldSelect, src: profilesSource, def: prof},
				{key: "version", label: "Version", kind: fieldSelect, src: src},
				{key: "no-verify", label: "Skip check", kind: fieldToggle, hint: "accept a binary whose version output differs"},
			},
			build: func(v values) Command {
				c := Command{"binary", verb, v["version"], "--profile", v["profile"]}
				if v["no-verify"] != "" {
					c = append(c, "--no-verify")
				}
				return c
			},
		}
	}
}

func execSpec(*Model) *formSpec {
	return &formSpec{
		title: "Run the chain binary", show: true,
		fields: []fieldSpec{
			{key: "args", label: "Arguments", kind: fieldText, hint: "such as q bank total; forklab adds --home --node --chain-id", check: func(s string, _ values) string {
				if _, err := splitArgs(s); err != nil {
					return err.Error()
				}
				return ""
			}},
		},
		build: func(v values) Command {
			args, _ := splitArgs(v["args"])
			return append(Command{"exec", "--"}, args...)
		},
	}
}

func runbookSpec(action string) func(*Model) *formSpec {
	return func(m *Model) *formSpec {
		fields := []fieldSpec{
			{key: "file", label: "YAML file", kind: fieldText, placeholder: "./my-test.yaml"},
		}
		if action == "run" {
			selected, _ := m.selectedLab()
			opts := make([]option, 0, len(m.labs))
			for _, lab := range m.labs {
				opts = append(opts, option{value: lab.Name, label: lab.Name})
			}
			fields = append(fields, fieldSpec{key: "lab", label: "Lab", kind: fieldSelect, def: selected.Name, options: opts})
		}
		return &formSpec{title: action + " runbook", show: true, fields: fields, build: func(v values) Command {
			c := Command{"runbook", action, v["file"]}
			if action == "run" {
				c = append(c, "--lab", v["lab"])
			}
			return c
		}}
	}
}

func pauseSpec(m *Model) *formSpec {
	l, _ := m.selectedLab()
	return &formSpec{title: "Pause at exact height", fields: []fieldSpec{{key: "height", label: "Committed H", kind: fieldNumber, hint: "the halt barrier keeps query APIs available"}}, build: func(v values) Command { return Command{"lab", "pause", l.Name, "--height", v["height"]} }}
}

// forceField is the --force of a command that needs the lab down.
func forceField(hint string) fieldSpec {
	return fieldSpec{key: "force", label: "Force", kind: fieldToggle, hint: hint}
}

func withForce(c Command, v values) Command {
	if v["force"] == "true" {
		c = append(c, "--force")
	}
	return c
}

func checkpointSaveSpec(m *Model) *formSpec {
	l, _ := m.selectedLab()
	return &formSpec{title: "Save checkpoint", fields: []fieldSpec{
		{key: "name", label: "Name", kind: fieldText, placeholder: "pre-upgrade", hint: "the lab stays down afterwards; start it with u"},
		forceField("stop a running lab first, and replace a checkpoint of this name"),
	}, build: func(v values) Command {
		return withForce(Command{"lab", "checkpoint", "save", l.Name, v["name"]}, v)
	}}
}

// checkpointSpec restores or deletes one of the selected lab's checkpoints.
func checkpointSpec(verb string) func(*Model) *formSpec {
	return func(m *Model) *formSpec {
		l, _ := m.selectedLab()
		checkpoints := &source{
			cmd: func(values) Command { return Command{"lab", "checkpoint", "list", l.Name} },
			parse: func(data json.RawMessage, _ values) ([]option, error) {
				var cps []struct {
					Name   string `json:"name"`
					Height int64  `json:"height"`
				}
				if err := json.Unmarshal(data, &cps); err != nil {
					return nil, err
				}
				opts := make([]option, 0, len(cps))
				for _, cp := range cps {
					opts = append(opts, option{value: cp.Name, label: cp.Name + "  height " + strconv.FormatInt(cp.Height, 10)})
				}
				return opts, nil
			},
		}
		spec := &formSpec{title: "Delete checkpoint", fields: []fieldSpec{{key: "name", label: "Checkpoint", kind: fieldSelect, src: checkpoints}}}
		if verb == "restore" {
			spec.title = "Restore checkpoint"
			spec.fields[0].hint = "the lab returns to this state and stays down; start it with u"
			spec.fields = append(spec.fields, forceField("stop a running lab first"))
		}
		spec.build = func(v values) Command {
			return withForce(Command{"lab", "checkpoint", verb, l.Name, v["name"]}, v)
		}
		return spec
	}
}

func storeSpec(*Model) *formSpec {
	return &formSpec{title: "Inspect raw store", show: true, fields: []fieldSpec{
		{key: "module", label: "Module store", kind: fieldText, def: "bank"},
		{key: "key", label: "Key (hex)", kind: fieldText, placeholder: "00"},
		{key: "height", label: "State height", kind: fieldNumber, optional: true, hint: "empty means latest"},
		{key: "prefix", label: "Prefix query", kind: fieldToggle, hint: "only when this chain supports ABCI subspace queries"},
	}, build: func(v values) Command {
		c := Command{"store", v["module"], v["key"]}
		if v["height"] != "" {
			c = append(c, "--height", v["height"])
		}
		if v["prefix"] == "true" {
			c = append(c, "--prefix")
		}
		return c
	}}
}
