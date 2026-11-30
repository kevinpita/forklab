package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kevinpita/forklab/internal/lab"
	"github.com/kevinpita/forklab/internal/supervisor"
)

func TestLabVersionShowsWhatTheNodesRun(t *testing.T) {
	cfg := func(versions ...string) lab.Config {
		c := lab.Config{Version: "11.1.1"}
		for _, v := range versions {
			c.Nodes = append(c.Nodes, lab.Node{Version: v})
		}
		return c
	}
	for _, c := range []struct {
		cfg  lab.Config
		want string
	}{
		{cfg("11.1.1", "11.1.1"), "11.1.1"},
		{cfg("11.2.0", "11.2.0"), "11.2.0 (created 11.1.1)"},
		{cfg("11.2.0", "11.1.1"), "11.2.0, 11.1.1 (created 11.1.1)"},
	} {
		if got := versionText(c.cfg); got != c.want {
			t.Errorf("versionText(%+v) = %q, want %q", c.cfg.Nodes, got, c.want)
		}
	}
}

func TestLabInvalidNameIsAUsageError(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	for _, args := range [][]string{
		{"lab", "show", "../x"},
		{"lab", "delete", "Bad"},
		{"lab", "up", "../x"},
		{"lab", "down", "Bad"},
		{"lab", "reset", "../x"},
		{"lab", "checkpoint", "list", "../x"},
		{"lab", "checkpoint", "save", "../x", "snap"},
		{"lab", "checkpoint", "restore", "Bad", "snap"},
		{"lab", "checkpoint", "delete", "../x", "snap"},
		{"lab", "create", "a/b", "--profile", "simd", "--version", "0.53.8"},
	} {
		if code, _, stderr := run(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2 (%s)", args, code, stderr)
		}
	}
}

func TestLabListKeepsBrokenLabsAndDeleteRemovesThem(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	broken := filepath.Join(home, "labs", "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "lab.yaml"), []byte("not: [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run("lab", "list", "--json")
	if code != 0 {
		t.Fatalf("lab list: exit %d: %s", code, stderr)
	}
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data) != 1 || env.Data[0]["name"] != "broken" || env.Data[0]["error"] == nil || env.Data[0]["dir"] != broken {
		t.Fatalf("lab list rows = %v, want the broken lab with name, dir, and error", env.Data)
	}
	if code, _, stderr := run("lab", "delete", "broken"); code != 0 {
		t.Fatalf("lab delete broken: exit %d: %s", code, stderr)
	}
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Fatalf("broken lab still exists: %v", err)
	}
}

func TestLabCreateChecksItsFlagsBeforeItReachesForASnapshot(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	for _, tt := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--cosmovisor-bin", filepath.Join(t.TempDir(), "absent")}, "--cosmovisor-bin"},
		{[]string{"--runtime", "podman"}, "--runtime must be host or docker"},
		{[]string{"--image", "img"}, "--image needs --runtime docker"},
		{[]string{"--port-offset", "-1"}, "--port-offset must not be negative"},
	} {
		args := append([]string{"lab", "create", "demo", "--profile", "simd", "--version", "0.53.8", "--fork", "http://127.0.0.1:1/snapshot.tar.lz4"}, tt.flags...)
		if code, _, stderr := run(args...); code != 2 || !strings.Contains(stderr, tt.want) {
			t.Errorf("%v: exit %d, want the usage error 2 with %q: %s", tt.flags, code, tt.want, stderr)
		}
	}
}

// lab list and lab show print the ports the lab recorded when it was
// created, also for a lab from before port offsets, which records none.
func TestLabListAndShowPrintTheRecordedPorts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	for name, c := range map[string]lab.Config{
		"legacy": {Nodes: []lab.Node{{Name: "node0", Ports: []lab.Port{{File: "config.toml", Key: "rpc.laddr", Port: 26657}}}}},
		"second": {PortOffset: 1000, Nodes: []lab.Node{{Name: "node0", Ports: []lab.Port{{File: "config.toml", Key: "rpc.laddr", Port: 27657}}}}},
	} {
		dir := filepath.Join(home, "labs", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		c.Name, c.Validators = name, 1
		if err := lab.Save(dir, c); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := run("lab", "list")
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if code != 0 || len(lines) != 3 || !strings.Contains(lines[0], "RPC") || !strings.Contains(lines[1], "26657") || !strings.Contains(lines[2], "27657") {
		t.Errorf("lab list: exit %d, want the RPC port of each lab\n%s%s", code, stdout, stderr)
	}
	for name, want := range map[string][]string{"legacy": {"port offset 0", "rpc.laddr=26657"}, "second": {"port offset 1000", "rpc.laddr=27657"}} {
		_, stdout, _ := run("lab", "show", name)
		for _, w := range want {
			if !strings.Contains(stdout, w) {
				t.Errorf("lab show %s: want %q in\n%s", name, w, stdout)
			}
		}
	}
	if _, stdout, _ := run("lab", "show", "second", "--json"); !strings.Contains(stdout, `"port_offset":1000`) {
		t.Errorf("lab show second --json: want the port offset in\n%s", stdout)
	}
}

// The fork method is chosen by the user and never by forklab: the two give
// different guarantees. A method the profile or the lab's shape cannot
// serve is a usage error, before anything is fetched.
func TestLabCreateChecksTheForkMethodBeforeItReachesForASnapshot(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_CONFIG_DIR", t.TempDir())
	snapshot := "http://127.0.0.1:1/snapshot.tar.lz4"
	for _, tt := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"an unknown method", []string{"--profile", "xrplevm", "--version", "11.2.0", "--fork", snapshot, "--fork-method", "magic"}, "--fork-method must be export or in-place"},
		{"in place without a snapshot", []string{"--profile", "xrplevm", "--version", "11.2.0", "--fork-method", "in-place"}, "--fork-method in-place needs --fork"},
		{"a profile that does not declare it", []string{"--profile", "simd", "--version", "0.53.8", "--fork", snapshot, "--fork-method", "in-place"}, "profile simd does not declare in_place"},
		{"the docker runtime", []string{"--profile", "xrplevm", "--version", "11.2.0", "--fork", snapshot, "--fork-method", "in-place", "--runtime", "docker"}, "docker runtime is not supported"},
		{"the export method's work directory", []string{"--profile", "xrplevm", "--version", "11.2.0", "--fork", snapshot, "--fork-method", "in-place", "--keep-snapshot-work"}, "--keep-snapshot-work belongs to the export method"},
	} {
		args := append([]string{"lab", "create", "demo"}, tt.flags...)
		if code, _, stderr := run(args...); code != 2 || !strings.Contains(stderr, tt.want) {
			t.Errorf("%s: exit %d, want the usage error 2 with %q: %s", tt.name, code, tt.want, stderr)
		}
	}
	// Without add_validator in the profile, a second validator is refused.
	if code, _, stderr := run("profile", "edit", "xrplevm", "--in-place-add-validator", ""); code != 0 {
		t.Fatalf("profile edit: exit %d: %s", code, stderr)
	}
	args := []string{"lab", "create", "demo", "--profile", "xrplevm", "--version", "11.2.0", "--fork", snapshot, "--fork-method", "in-place", "--validators", "2"}
	if code, _, stderr := run(args...); code != 2 || !strings.Contains(stderr, "can only have 1 validator, not 2") {
		t.Errorf("two validators without add_validator: exit %d: %s", code, stderr)
	}
}

// A lab forked in place cannot replay a genesis: reset says so and leaves
// the lab as it is, and show names the method.
func TestLabForkedInPlaceRefusesResetAndShowsItsMethod(t *testing.T) {
	dir := newShellLab(t)
	c, err := lab.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.Mode, c.Fork = lab.ModeFork, &lab.Fork{Source: "s.tar.lz4", Archive: "/s.tar.lz4", Height: 900, Method: lab.ForkInPlace}
	if err := lab.Save(dir, c); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := run("lab", "reset", "demo", "--force")
	if code != 1 || !strings.Contains(stderr, "forked in place and has no genesis to replay") {
		t.Fatalf("lab reset: exit %d: %s", code, stderr)
	}
	code, stdout, stderr := run("lab", "show", "demo")
	if code != 0 || !strings.Contains(stdout, "forked in place at height 900: node0 holds nearly all the voting power") {
		t.Fatalf("lab show: exit %d: %s%s", code, stdout, stderr)
	}
	code, stdout, _ = run("lab", "show", "demo", "--json")
	if code != 0 || !strings.Contains(stdout, `"method":"in-place"`) {
		t.Fatalf("lab show --json lacks the method: %s", stdout)
	}
}

func TestLabRehearsalChecksFlagsBeforeReachingForASnapshot(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_CONFIG_DIR", t.TempDir())
	snapshot := "http://127.0.0.1:1/snap.tar.lz4"
	base := []string{"lab", "create", "demo", "--profile", "xrplevm", "--version", "11.3.0"}
	for _, tt := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"snapshot required", []string{"--fork", ""}, "--fork-method rehearsal needs --fork"},
		{"export work", []string{"--keep-snapshot-work"}, "--keep-snapshot-work belongs to the export method"},
		{"docker", []string{"--runtime", "docker"}, "rehearsal requires the host runtime"},
		{"chain ID", []string{"--chain-id", "xrplevm_1440000-1"}, "xrplevm_1449000-1"},
		{"empty chain ID", []string{"--chain-id", ""}, "xrplevm_1449000-1"},
		{"validator count", []string{"--validators", "2"}, "rehearsal requires exactly 4 validators"},
		{"binary version", []string{"--version", "11.2.0"}, "11.3.0"},
		{"binary name", []string{"--profile", "simd", "--binary", "11.3.0=path:/not-used/simd"}, "exrpd"},
		{"test accounts", []string{"--test-accounts", "1"}, "does not fund --test-accounts"},
		{"cosmovisor", []string{"--cosmovisor"}, "does not support cosmovisor"},
		{"zero height", []string{"--fork-height", "0"}, "--fork-height must be positive"},
		{"negative height", []string{"--fork-height", "-1"}, "--fork-height must be positive"},
		{"height without RPC", []string{"--fork-height", "42"}, "--fork-height needs --fork-rpc"},
		{"non-HTTP RPC", []string{"--fork-height", "42", "--fork-rpc", "tcp://archive.example"}, "--fork-rpc must be an HTTP(S) archive RPC URL"},
		{"RPC without height", []string{"--fork-rpc", "https://archive.example"}, "--fork-rpc needs --fork-height"},
		{"start without zone", []string{"--start-time", "2026-01-02T03:04:05"}, "--start-time must be RFC3339 with a time zone"},
		{"empty start", []string{"--start-time", ""}, "--start-time must be RFC3339 with a time zone"},
		{"zero rate", []string{"--clock-rate", "0"}, "--clock-rate must be between 1 and 1000"},
		{"rate too high", []string{"--clock-rate", "1001"}, "--clock-rate must be between 1 and 1000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := append(base, "--fork", snapshot, "--fork-method", "rehearsal")
			code, _, stderr := run(append(args, tt.flags...)...)
			if code != 2 || !strings.Contains(stderr, tt.want) {
				t.Fatalf("exit %d, want usage error containing %q: %s", code, tt.want, stderr)
			}
		})
	}
	for _, method := range []string{"export", "in-place"} {
		for _, flag := range [][]string{{"--fork-height", "1"}, {"--fork-rpc", "https://archive.example"}, {"--start-time", "2026-01-02T03:04:05Z"}, {"--clock-rate", "8"}} {
			args := append(base, "--fork", snapshot, "--fork-method", method)
			code, _, stderr := run(append(args, flag...)...)
			if want := flag[0] + " needs --fork-method rehearsal"; code != 2 || !strings.Contains(stderr, want) {
				t.Errorf("%s %v: exit %d, want usage error containing %q: %s", method, flag, code, want, stderr)
			}
		}
	}
}

func TestLabRehearsalValidDefaultsAndExplicitFlagsReachSnapshotLookup(t *testing.T) {
	t.Setenv("FORKLAB_HOME", t.TempDir())
	t.Setenv("FORKLAB_CONFIG_DIR", t.TempDir())
	base := []string{"lab", "create", "demo", "--profile", "xrplevm", "--version", "11.3.0", "--fork-method", "rehearsal", "--fork", filepath.Join(t.TempDir(), "missing.tar.lz4")}
	for _, flags := range [][]string{
		nil,
		{"--clock-rate", "1"},
		{"--clock-rate", "1000", "--start-time", "2026-01-02T03:04:05-05:00", "--fork-height", "42", "--fork-rpc", "https://archive.example", "--validators", "4", "--chain-id", "xrplevm_1449000-1", "--test-accounts", "0"},
	} {
		code, _, stderr := run(append(base, flags...)...)
		if code != 2 || !strings.Contains(stderr, "is not a snapshot name, a URL, or a file") {
			t.Errorf("%v: exit %d, want only the snapshot lookup error: %s", flags, code, stderr)
		}
	}
}

func TestLabShowRehearsalReportsItsAnchorAndClock(t *testing.T) {
	dir := newShellLab(t)
	c, err := lab.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.Mode = lab.ModeFork
	c.Fork = &lab.Fork{
		Method: lab.ForkRehearsal, Height: 900, AppHash: "AABBCCDD",
		FirstTime: time.Date(2026, time.January, 2, 3, 4, 5, 123000000, time.UTC),
		ClockRate: 8,
	}
	if err := lab.Save(dir, c); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run("lab", "show", "demo")
	if code != 0 || !strings.Contains(stdout, "rehearsal: last real height 900, app hash AABBCCDD, first block time 2026-01-02T03:04:05.123Z, clock rate 8x") || strings.Contains(stdout, "nearly all the voting power") {
		t.Fatalf("lab show: exit %d: %s%s", code, stdout, stderr)
	}
	code, stdout, stderr = run("lab", "show", "demo", "--json")
	var env struct {
		Data struct {
			Fork map[string]any `json:"fork"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); code != 0 || err != nil {
		t.Fatalf("lab show --json: exit %d, %v: %s%s", code, err, stdout, stderr)
	}
	for field, want := range map[string]any{"method": "rehearsal", "height": float64(900), "app_hash": "AABBCCDD", "first_time": "2026-01-02T03:04:05.123Z", "clock_rate": float64(8)} {
		if got := env.Data.Fork[field]; got != want {
			t.Errorf("fork.%s = %v, want %v", field, got, want)
		}
	}
}

// A docker lab whose engine does not answer may still have its validators
// running: it must not be listed as stopped, and it must not be deleted.
func TestDockerLabIsNotTakenForStoppedWhenTheEngineDoesNotAnswer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	dir := filepath.Join(home, "labs", "dk")
	node := filepath.Join(dir, "node0")
	if err := os.MkdirAll(node, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := supervisor.NodeSpec{
		Name: "node0", Binary: "/cache/chaind", Args: []string{"start", "--home", node}, Home: node,
		LogPath: filepath.Join(node, "node.log"), PidPath: filepath.Join(node, "node.pid"),
		Container: &supervisor.Container{Name: "forklab-dk-node0", Network: "forklab-dk", Subnet: "10.89.3.0/24", IP: "10.89.3.10"},
	}
	if err := supervisor.SaveNodes(dir, []supervisor.NodeSpec{spec}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.PidPath, []byte(`{"pid":0,"binary":"/cache/chaind","container":"abc123"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	if code, stdout, _ := run("lab", "list", "--json"); code != 0 || !strings.Contains(stdout, `"running":true`) {
		t.Errorf("lab list: code %d, %s; want the lab listed as running", code, stdout)
	}
	for _, args := range [][]string{{"lab", "delete", "dk"}, {"lab", "delete", "dk", "--force"}} {
		code, _, stderr := run(args...)
		if code == 0 || !strings.Contains(stderr, "Cannot connect to the Docker daemon") {
			t.Errorf("%v: code %d, %s; want it refused with the engine's answer", args, code, stderr)
		}
		if _, err := os.Stat(spec.PidPath); err != nil {
			t.Fatalf("%v removed the lab under containers it could not check: %v", args, err)
		}
	}
	// A supervisor that died before it wrote the pid file leaves a running
	// container that no file records.
	if err := os.Remove(spec.PidPath); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := run("lab", "list", "--json"); code != 0 || !strings.Contains(stdout, `"running":true`) {
		t.Errorf("lab list without a pid file: code %d, %s; want the lab listed as running", code, stdout)
	}
	if code, _, stderr := run("lab", "delete", "dk"); code == 0 || !strings.Contains(stderr, "Cannot connect to the Docker daemon") {
		t.Errorf("lab delete without a pid file: code %d, %s; want it refused with the engine's answer", code, stderr)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("lab delete removed a lab whose containers it could not check: %v", err)
	}

	// The engine answers again: no container is left, and the network
	// cannot be removed. The lab stays until the engine has let go of it.
	engine := func(script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\ncase \"$*\" in\n"+script+"esac\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	engine(`"container inspect"*) echo 'Error: no such container' >&2; exit 1;;
"network inspect"*) echo '` + dir + `';;
"network rm"*) echo 'network forklab-dk has active endpoints' >&2; exit 1;;
`)
	if code, _, stderr := run("lab", "delete", "dk"); code == 0 || !strings.Contains(stderr, "has active endpoints") {
		t.Errorf("lab delete with a network that stays: code %d, %s; want it refused with the engine's answer", code, stderr)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("lab delete removed a lab whose network the engine kept: %v", err)
	}

	// Without nodes.json nothing names the lab's containers: the lab is
	// deleted only when the engine holds nothing with its label.
	if err := os.Remove(supervisor.Paths{Dir: dir}.Nodes()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lab.yaml"), []byte("name: dk\nmode: fresh\nchain_id: c-1\nversion: \"1\"\nvalidators: 0\ncreated_at: 2026-09-30T12:00:00Z\nruntime: docker\nprofile: {}\nnodes: []\naccounts: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine(`"ps -a"*) echo forklab-dk-node0;;
`)
	if code, _, stderr := run("lab", "delete", "dk"); code == 0 || !strings.Contains(stderr, "forklab-dk-node0") {
		t.Errorf("lab delete without nodes.json: code %d, %s; want it refused over the container the engine still has", code, stderr)
	}
	engine("")
	if code, _, stderr := run("lab", "delete", "dk"); code != 0 {
		t.Errorf("lab delete with nothing left in the engine: code %d, %s", code, stderr)
	}
}

// A start request has a deadline of seconds and an image build takes
// minutes, so a command that can start a container builds the image
// before it asks the supervisor for anything.
func TestCommandsThatStartContainersPrepareTheImageFirst(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORKLAB_HOME", home)
	lab := func(name string, container *supervisor.Container) string {
		dir := filepath.Join(home, "labs", name)
		node := filepath.Join(dir, "node0")
		if err := os.MkdirAll(node, 0o755); err != nil {
			t.Fatal(err)
		}
		spec := supervisor.NodeSpec{
			Name: "node0", Binary: "/bin/sh", Args: []string{"start", "--home", node}, Home: node,
			LogPath: filepath.Join(node, "node.log"), PidPath: filepath.Join(node, "node.pid"), Container: container,
		}
		if err := supervisor.SaveNodes(dir, []supervisor.NodeSpec{spec}); err != nil {
			t.Fatal(err)
		}
		runtime := ""
		if container != nil {
			runtime = "runtime: docker\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "lab.yaml"), []byte("name: "+name+"\nmode: fresh\nchain_id: c-1\nversion: \"1\"\nvalidators: 0\ncreated_at: 2026-09-30T12:00:00Z\n"+runtime+"profile: {}\nnodes: []\naccounts: []\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	docker := lab("dk", &supervisor.Container{Name: "forklab-dk-node0", Network: "forklab-dk", Subnet: "10.89.3.0/24", IP: "10.89.3.10"})
	named := lab("own", &supervisor.Container{Name: "forklab-own-node0", Image: "my/image:1", Network: "forklab-own", Subnet: "10.89.4.0/24", IP: "10.89.4.10"})
	host := lab("host", nil)

	// An engine without the node image, whose build fails.
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\necho \"$*\" >> " + calls + "\ncase \"$1\" in\nimage) echo 'No such image' >&2; exit 1;;\nbuild) echo 'apt-get failed' >&2; exit 1;;\nesac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	// A supervisor that a regression lets start is this test binary. It
	// must then act as one, not run the tests again, and must not stay.
	t.Setenv("FORKLAB_TEST_CHILD", "1")
	t.Cleanup(func() {
		lock, _ := os.ReadFile(supervisor.Paths{Dir: docker}.Lock())
		if pid, err := strconv.Atoi(strings.TrimSpace(string(lock))); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	for _, args := range [][]string{
		{"lab", "up", "dk"},
		{"node", "start", "0", "--lab", docker},
		{"node", "restart", "0", "--lab", docker},
	} {
		_ = os.Remove(calls)
		code, _, stderr := run(args...)
		if code == 0 || !strings.Contains(stderr, "apt-get failed") || !strings.Contains(stderr, "building the node image") {
			t.Errorf("%v: code %d, %s; want the build announced and its failure reported", args, code, stderr)
		}
		if recorded, _ := os.ReadFile(calls); !strings.Contains(string(recorded), "build --load -t forklab-node:") {
			t.Errorf("%v: docker was called with %q, want the image built", args, recorded)
		}
		if _, err := os.Stat(supervisor.Paths{Dir: docker}.Log()); !os.IsNotExist(err) {
			t.Fatalf("%v: a supervisor was started before the image was there (%v)", args, err)
		}
	}

	// A lab with an image of its own, and a host lab, need no image built.
	_ = os.Remove(calls)
	for _, dir := range []string{named, host} {
		if err := prepareImage(t.Context(), dir, io.Discard); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if recorded, err := os.ReadFile(calls); !os.IsNotExist(err) {
		t.Errorf("docker was called for a lab that does not run the forklab image: %q", recorded)
	}
}
