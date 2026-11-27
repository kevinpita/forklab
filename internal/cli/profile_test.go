package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kevinpita/forklab/internal/profile"
)

type profileEnvelope struct {
	OK   bool `json:"ok"`
	Data struct {
		Name           string           `json:"name"`
		Origin         string           `json:"origin"`
		Path           string           `json:"path"`
		Profile        profile.Document `json:"profile"`
		BuiltinVisible bool             `json:"builtin_visible"`
	} `json:"data"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func runJSON(t *testing.T, wantCode int, args ...string) profileEnvelope {
	t.Helper()
	code, stdout, stderr := run(append(args, "--json")...)
	if code != wantCode {
		t.Fatalf("%v: code = %d, want %d\nstdout: %s\nstderr: %s", args, code, wantCode, stdout, stderr)
	}
	var env profileEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("%v: stdout is not an envelope: %v: %q", args, err, stdout)
	}
	return env
}

func configDir(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("FORKLAB_CONFIG_DIR", dir)
	return dir
}

func TestProfileRoundTrip(t *testing.T) {
	dir := configDir(t)
	file := filepath.Join(dir, "profiles", "mychain.yaml")

	runJSON(t, 0, "profile", "create", "mychain",
		"--binary-name", "mychaind",
		"--chain-id", "mychain-1",
		"--bech32-prefix", "my",
		"--key-algo", "secp256k1",
		"--bond-denom", "umy",
		"--fee-denom", "umy",
		"--gas-prices", "0.01umy",
		"--block-time", "2s",
		"--voting-period", "40s",
		"--upgrade-name", "v{version}",
		"--export-arg", "--chain-id", "--export-arg", "{chain_id}",
		"--extra-port", "app.toml:json-rpc.address=8545",
		"--binary", "1.0.0=url:https://example.com/mychain_{version}_{os}_{arch}.tar.gz",
		"--binary", "2.0.0=git:https://github.com/me/mychain",
		"--binary-ref", "2.0.0=v{version}",
		"--binary-build", "2.0.0=make build LDFLAGS=-X=a,b",
		"--binary-out", "2.0.0=build/mychaind",
		"--binary-env", "2.0.0=CGO_ENABLED=0",
		"--snapshot", "local=/tmp/snap.tar.lz4",
		"--fresh-patch", ".app_state.x = 1",
		"--fork-patch", ".app_state.y = 2", "--fork-patch", ".app_state.z = 3",
	)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("create did not write %s: %v", file, err)
	}

	shown := runJSON(t, 0, "profile", "show", "mychain")
	p := shown.Data.Profile
	if shown.Data.Origin != "user" || shown.Data.Path != file {
		t.Errorf("show origin %q path %q", shown.Data.Origin, shown.Data.Path)
	}
	if p.ChainID != "mychain-1" || p.GasPrices != "0.01umy" || p.Gov.VotingPeriod != "40s" ||
		strings.Join(p.ExportArgs, " ") != "--chain-id {chain_id}" ||
		p.ExtraPorts["app.toml"]["json-rpc.address"] != 8545 ||
		p.Snapshots["local"] != "/tmp/snap.tar.lz4" || len(p.FreshPatches) != 1 || len(p.ForkPatches) != 2 {
		t.Errorf("show profile = %+v", p)
	}
	git := p.Binaries["2.0.0"]
	if git.Git != "https://github.com/me/mychain" || git.Ref != "v{version}" || git.Build != "make build LDFLAGS=-X=a,b" ||
		git.Out != "build/mychaind" || git.Env["CGO_ENABLED"] != "0" || p.Binaries["1.0.0"].URL == "" {
		t.Errorf("show binaries = %+v", p.Binaries)
	}

	runJSON(t, 0, "profile", "edit", "mychain",
		"--block-time", "500ms",
		"--remove-binary", "1.0.0",
		"--no-fork-patches",
		"--remove-extra-port", "app.toml:json-rpc.address",
	)
	p = runJSON(t, 0, "profile", "show", "mychain").Data.Profile
	if p.BlockTime != "500ms" || len(p.Binaries) != 1 || p.ForkPatches != nil || len(p.FreshPatches) != 1 || p.ExtraPorts != nil || p.ChainID != "mychain-1" {
		t.Errorf("after edit = %+v", p)
	}

	if v := runJSON(t, 0, "profile", "validate", "mychain"); v.Data.Origin != "user" {
		t.Errorf("validate by name = %+v", v.Data)
	}
	if v := runJSON(t, 0, "profile", "validate", file); v.Data.Origin != "file" || v.Data.Name != "mychain" {
		t.Errorf("validate by file = %+v", v.Data)
	}

	if d := runJSON(t, 0, "profile", "delete", "mychain"); d.Data.Path != file || d.Data.BuiltinVisible {
		t.Errorf("delete = %+v", d.Data)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("file still there after delete: %v", err)
	}
	runJSON(t, 1, "profile", "show", "mychain")
}

func TestProfileCreateFromBuiltinThenEditShadows(t *testing.T) {
	configDir(t)
	created := runJSON(t, 0, "profile", "create", "mysimd", "--from", "simd", "--chain-id", "mysimd-1")
	if p := created.Data.Profile; p.Name != "mysimd" || p.ChainID != "mysimd-1" || p.BinaryName != "simd" {
		t.Errorf("clone = %+v", p)
	}
	runJSON(t, 1, "profile", "create", "mysimd", "--from", "simd")

	edited := runJSON(t, 0, "profile", "edit", "simd", "--chain-id", "local-1")
	if edited.Data.Origin != "user" {
		t.Errorf("editing a built-in saved origin %q, want user", edited.Data.Origin)
	}
	if got := runJSON(t, 0, "profile", "show", "simd").Data.Profile.ChainID; got != "local-1" {
		t.Errorf("shadowing chain_id = %q", got)
	}
	if d := runJSON(t, 0, "profile", "delete", "simd"); !d.Data.BuiltinVisible {
		t.Errorf("delete of the shadow = %+v", d.Data)
	}
	if got := runJSON(t, 0, "profile", "show", "simd").Data.Origin; got != "builtin" {
		t.Errorf("after delete origin = %q", got)
	}
	runJSON(t, 1, "profile", "delete", "simd")
}

func TestProfilePatchFileFlagsAndClearingBundledCorrections(t *testing.T) {
	dir := configDir(t)
	patchPath := filepath.Join(dir, "profiles", "corrections.yaml")
	if err := os.MkdirAll(filepath.Dir(patchPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(patchPath, []byte("fork_patches: ['.app_state.x = 1']\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := runJSON(t, 0, "profile", "create", "custom", "--from", "simd", "--patches-file", "corrections.yaml")
	if created.Data.Profile.PatchesFile != "corrections.yaml" {
		t.Fatal("patch file reference was not saved")
	}
	runJSON(t, 0, "profile", "validate", filepath.Join(dir, "profiles", "custom.yaml"))
	runJSON(t, 0, "profile", "edit", "custom", "--patches-file", "")
	if p := runJSON(t, 0, "profile", "show", "custom").Data.Profile; p.PatchesFile != "" {
		t.Fatal("empty flag did not remove the reference")
	}
	cleared := runJSON(t, 0, "profile", "edit", "xrplevm", "--no-fork-patches").Data.Profile
	p, err := cleared.Profile()
	if err != nil || len(p.ForkPatches) != 0 || len(p.FreshPatches) == 0 {
		t.Fatalf("clearing fork corrections lost fresh corrections or kept file filters: %v", err)
	}
	cleared = runJSON(t, 0, "profile", "edit", "xrplevm", "--no-fresh-patches").Data.Profile
	p, err = cleared.Profile()
	if err != nil || len(p.FreshPatches) != 0 || len(p.ForkPatches) != 0 {
		t.Fatalf("clearing all corrections failed: %v", err)
	}
}

func TestProfileList(t *testing.T) {
	configDir(t)
	runJSON(t, 0, "profile", "create", "xrplevm", "--from", "xrplevm", "--block-time", "2s")
	code, stdout, _ := run("profile", "list", "--json")
	var env struct {
		Data []profile.Listing `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); code != 0 || err != nil {
		t.Fatalf("code %d, err %v", code, err)
	}
	if len(env.Data) != 2 || env.Data[0].Name != "simd" || env.Data[0].Origin != "builtin" ||
		env.Data[1].Name != "xrplevm" || !env.Data[1].ShadowsBuiltin {
		t.Errorf("list = %+v", env.Data)
	}
}

func TestProfileUsageErrors(t *testing.T) {
	configDir(t)
	tests := []struct {
		name    string
		args    []string
		wantMsg string
	}{
		{"create with missing fields names the flags", []string{"profile", "create", "x", "--binary-name", "xd"}, "chain_id: required (set with --chain-id)"},
		{"bad binary kind", []string{"profile", "create", "x", "--binary", "1.0=ftp:x"}, `kind "ftp"`},
		{"bad extra port", []string{"profile", "create", "x", "--extra-port", "app.toml:a=high"}, "FILE:KEY=PORT"},
		{"env for missing binary", []string{"profile", "edit", "simd", "--binary-env", "9.9.9=A=b"}, "no binary 9.9.9"},
		{"edit without flags", []string{"profile", "edit", "simd"}, "no field flags"},
		{"invalid edit names the path", []string{"profile", "edit", "simd", "--binary", "0.53.8=git:https://x"}, "binaries[0.53.8].ref: required (set with --binary-ref)"},
		{"bad url template names --binary", []string{"profile", "edit", "simd", "--binary", "1.0=url:https://x/{nope}"}, "unknown template variable {nope}; known: {version} {os} {Os} {arch} {chain_id} (set with --binary)"},
		{"remove missing binary", []string{"profile", "edit", "simd", "--remove-binary", "9.9.9"}, "no binary 9.9.9"},
		{"remove missing snapshot", []string{"profile", "edit", "simd", "--remove-snapshot", "nope"}, "no snapshot nope"},
		{"field for missing binary", []string{"profile", "edit", "simd", "--binary-out", "9.9.9=x"}, "no binary 9.9.9"},
		{"missing name", []string{"profile", "show"}, "accepts 1 arg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := runJSON(t, 2, tt.args...)
			if env.Error.Code != "usage" || !strings.Contains(env.Error.Message, tt.wantMsg) {
				t.Errorf("error = %+v, want message containing %q", env.Error, tt.wantMsg)
			}
		})
	}
}

func TestProfileValidateInvalidFile(t *testing.T) {
	dir := configDir(t)
	file := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(file, []byte("name: bad\nblock_tme: 1s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := runJSON(t, 1, "profile", "validate", file)
	if !strings.Contains(env.Error.Message, "line 2: field block_tme not found") {
		t.Errorf("error = %+v", env.Error)
	}
}

// importEnvelope is profile import's data: the profile view and the report.
type importEnvelope struct {
	Data struct {
		Name     string           `json:"name"`
		Origin   string           `json:"origin"`
		Path     string           `json:"path"`
		Profile  profile.Document `json:"profile"`
		Registry string           `json:"registry"`
		Fields   []struct {
			Path, Value, Source, Note string
		} `json:"fields"`
		Todo []struct {
			Path, Message string
		} `json:"todo"`
		UpgradeNames []struct {
			Version, Registry, Profile string
			Match                      bool
		} `json:"upgrade_names"`
		SkippedVersions []string `json:"skipped_versions"`
	} `json:"data"`
}

const registryFixtures = "../registry/testdata"

func importJSON(t *testing.T, args ...string) importEnvelope {
	t.Helper()
	code, stdout, stderr := run(append([]string{"profile", "import"}, append(args, "--json")...)...)
	var env importEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); code != 0 || err != nil {
		t.Fatalf("import %v: code %d, %v\nstdout: %s\nstderr: %s", args, code, err, stdout, stderr)
	}
	return env
}

func TestProfileImportFromHTTPRegistry(t *testing.T) {
	dir := configDir(t)
	srv := httptest.NewServer(http.FileServer(http.Dir(registryFixtures)))
	defer srv.Close()

	got := importJSON(t, "osmosistestnet", "--registry", srv.URL).Data
	file := filepath.Join(dir, "profiles", "osmosistestnet.yaml")
	if got.Name != "osmosistestnet" || got.Origin != "user" || got.Path != file || got.Registry != srv.URL+"/testnets/osmosistestnet/chain.json" {
		t.Errorf("import = %s %s %s from %s", got.Name, got.Origin, got.Path, got.Registry)
	}
	if p := got.Profile; p.BinaryName != "osmosisd" || p.ChainID != "osmo-test-5" || p.GasPrices != "0.025uosmo" || len(p.Binaries) != 1 {
		t.Errorf("profile = %+v", p)
	}
	sources := map[string]string{}
	for _, f := range got.Fields {
		sources[f.Path] = f.Source
	}
	for path, want := range map[string]string{"chain_id": "registry", "block_time": "default", "upgrade_name": "default", "binaries[29.0.0]": "registry"} {
		if sources[path] != want {
			t.Errorf("source of %s = %q, want %s", path, sources[path], want)
		}
	}
	if len(got.Todo) != 4 || got.Todo[0].Path != "fresh_patches" || got.Todo[1].Path != "snapshots" {
		t.Errorf("todo = %+v", got.Todo)
	}
	if len(got.UpgradeNames) != 1 || got.UpgradeNames[0].Match || got.UpgradeNames[0].Registry != "v29" || got.UpgradeNames[0].Profile != "v29.0.0" {
		t.Errorf("upgrade names = %+v", got.UpgradeNames)
	}
	if strings.Join(got.SkippedVersions, " ") != "14.0.0-rc1 15.0.0" {
		t.Errorf("skipped versions = %v", got.SkippedVersions)
	}

	// The saved file is what profile validate and profile show read.
	runJSON(t, 0, "profile", "validate", "osmosistestnet")
	runJSON(t, 0, "profile", "validate", file)
	if shown := runJSON(t, 0, "profile", "show", "osmosistestnet").Data.Profile; shown.Binaries["29.0.0"].URL != got.Profile.Binaries["29.0.0"].URL {
		t.Errorf("shown binaries = %+v", shown.Binaries)
	}
}

func TestProfileImportOverwriteNeedsForce(t *testing.T) {
	configDir(t)
	importJSON(t, "kava", "--registry", registryFixtures)

	exists := runJSON(t, 1, "profile", "import", "kava", "--registry", registryFixtures)
	if !strings.Contains(exists.Error.Message, "profile kava already exists; use --force") {
		t.Errorf("error = %+v", exists.Error)
	}
	forced := importJSON(t, "kava", "--registry", registryFixtures, "--force", "--chain-id", "kava-local-1")
	if got := runJSON(t, 0, "profile", "show", "kava").Data.Profile.ChainID; got != "kava-local-1" || forced.Data.Profile.ChainID != got {
		t.Errorf("chain_id after --force = %q", got)
	}

	// A registry chain named as a built-in profile does not shadow it silently.
	builtin := runJSON(t, 1, "profile", "import", "xrplevm", "--registry", registryFixtures, "--bond-denom", "apoa")
	if !strings.Contains(builtin.Error.Message, "profile xrplevm is built in; use --name") {
		t.Errorf("error = %+v", builtin.Error)
	}
	named := importJSON(t, "xrplevm", "--registry", registryFixtures, "--bond-denom", "apoa", "--name", "xrpl-registry")
	if named.Data.Name != "xrpl-registry" || named.Data.Profile.KeyAlgo != "eth_secp256k1" {
		t.Errorf("named import = %s %+v", named.Data.Name, named.Data.Profile)
	}
	if got := runJSON(t, 0, "profile", "show", "xrplevm").Data.Origin; got != "builtin" {
		t.Errorf("xrplevm origin = %q, want the built-in untouched", got)
	}
	shadow := importJSON(t, "xrplevm", "--registry", registryFixtures, "--bond-denom", "apoa", "--force")
	if shadow.Data.Origin != "user" {
		t.Errorf("forced shadow origin = %q", shadow.Data.Origin)
	}
}

func TestProfileImportRaceKeepsWinner(t *testing.T) {
	configDir(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	files := http.FileServer(http.Dir(registryFixtures))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(reached)
			<-release
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(release) })

	// The overtaken import runs on its own root, executed directly, so the
	// two imports share no CLI state beyond the profile store.
	root := newRootCmd(&app{})
	root.SetArgs([]string{"profile", "import", "kava", "--registry", srv.URL, "--chain-id", "kava-slow-1"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	slow, done := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(done)
		slow <- root.Execute()
	}()
	defer func() { unblock(); <-done }()
	select {
	case <-reached:
	case err := <-slow:
		t.Fatalf("first import finished before its registry request: %v", err)
	}
	importJSON(t, "kava", "--registry", srv.URL, "--chain-id", "kava-fast-1")
	unblock()
	if err := <-slow; err == nil || !strings.Contains(err.Error(), "profile kava already exists; use --force") {
		t.Errorf("overtaken import error = %v, want the collision", err)
	}
	if got := runJSON(t, 0, "profile", "show", "kava").Data.Profile.ChainID; got != "kava-fast-1" {
		t.Errorf("chain_id = %q, want the winning import's kava-fast-1", got)
	}
}

func TestProfileImportFlagsFillWhatTheRegistryLacks(t *testing.T) {
	dir := configDir(t)
	missing := runJSON(t, 2, "profile", "import", "noble", "--registry", registryFixtures)
	if missing.Error.Code != "usage" || !strings.Contains(missing.Error.Message, "noble/chain.json does not map to a valid profile") ||
		!strings.Contains(missing.Error.Message, "bond_denom: required (set with --bond-denom)") {
		t.Errorf("error = %+v", missing.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles", "noble.yaml")); err == nil {
		t.Error("an invalid import was saved")
	}

	got := importJSON(t, "noble", "--registry", registryFixtures, "--bond-denom", "ustake", "--binary", "6.0.0=path:/opt/nobled").Data
	sources := map[string]string{}
	for _, f := range got.Fields {
		sources[f.Path] = f.Source
	}
	if sources["bond_denom"] != "flag" || sources["binaries[6.0.0]"] != "flag" || sources["fee_denom"] != "registry" {
		t.Errorf("sources = %v", sources)
	}
	for _, todo := range got.Todo {
		if todo.Path == "binaries[6.0.0]" {
			t.Errorf("the guessed build is still a todo after --binary replaced it: %+v", todo)
		}
	}
}

func TestProfileImportErrorsAndText(t *testing.T) {
	configDir(t)
	unknown := runJSON(t, 1, "profile", "import", "nochain", "--registry", registryFixtures)
	if !strings.Contains(unknown.Error.Message, "chain nochain is not in the registry") {
		t.Errorf("error = %+v", unknown.Error)
	}
	runJSON(t, 2, "profile", "import")

	code, stdout, stderr := run("profile", "import", "noble", "--registry", registryFixtures, "--bond-denom", "ustake")
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr)
	}
	for _, want := range []string{
		"imported profile noble at ",
		"from " + filepath.Join(registryFixtures, "noble", "chain.json"),
		"bond_denom", "flag", "guess",
		"upgrade names that differ from the registry",
		"6.0.0: registry xenon, profile v6.0.0",
		"release binary, not imported: 4.1.3, 5.0.0",
		"check before a lab runs:",
		`binaries[6.0.0]: build "make build" and out "build/nobled" are guesses`,
		"fresh_patches: not in the registry",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output lacks %q:\n%s", want, stdout)
		}
	}
}

// in_place is set with flags like every other field: the command's
// arguments replace the list, the message is one value, and --no-in-place
// removes the section. An edit keeps what it does not name.
func TestProfileInPlaceFlags(t *testing.T) {
	t.Setenv("FORKLAB_CONFIG_DIR", t.TempDir())
	inPlace := func() *profile.InPlaceDocument {
		t.Helper()
		return runJSON(t, 0, "profile", "show", "xrplevm").Data.Profile.InPlace
	}
	builtin := inPlace()
	if builtin == nil || builtin.Start[0] != "unsafe-start-local-validator" || builtin.AddValidator == "" {
		t.Fatalf("built-in xrplevm in_place = %+v", builtin)
	}
	runJSON(t, 0, "profile", "edit", "xrplevm", "--in-place-arg", "testnet", "--in-place-arg", "{operator}")
	if got := inPlace(); strings.Join(got.Start, " ") != "testnet {operator}" || got.AddValidator != builtin.AddValidator {
		t.Fatalf("after --in-place-arg in_place = %+v, want the new command and the message kept", got)
	}
	runJSON(t, 0, "profile", "edit", "xrplevm", "--in-place-add-validator", `{"@type": "/x.MsgAdd", "pubkey": {consensus_pubkey}}`)
	if got := inPlace(); !strings.Contains(got.AddValidator, "/x.MsgAdd") || strings.Join(got.Start, " ") != "testnet {operator}" {
		t.Fatalf("after --in-place-add-validator in_place = %+v", got)
	}
	if code, _, stderr := run("profile", "edit", "xrplevm", "--in-place-arg", "{home}"); code == 0 || !strings.Contains(stderr, "in_place.start[0]") {
		t.Fatalf("an unknown variable: exit %d, want the field named: %s", code, stderr)
	}
	runJSON(t, 0, "profile", "edit", "xrplevm", "--no-in-place")
	if got := inPlace(); got != nil {
		t.Fatalf("after --no-in-place in_place = %+v, want none", got)
	}
}
