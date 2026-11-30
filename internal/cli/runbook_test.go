package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/chain"
	"github.com/kevinpita/forklab/internal/runbook"
)

func TestRunbookWriteShowRoundTripAndValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "case.yaml")
	document := `{"version":1,"name":"a test","vars":{"amount":"10"},"steps":[{"id":"first","query":["bank","balances","{{ .accounts.val1.address }}"]},{"assert":".steps.first != null"}]}`
	code, out, stderr := run("runbook", "write", file, "--document", document, "--json")
	if code != 0 {
		t.Fatalf("write %d out=%s stderr=%s", code, out, stderr)
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), "version: 1") {
		t.Fatalf("YAML=%s err=%v", data, err)
	}
	code, out, stderr = run("runbook", "show", file, "--json")
	var env struct {
		OK   bool             `json:"ok"`
		Data runbook.Document `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || code != 0 || !env.OK || len(env.Data.Steps) != 2 {
		t.Fatalf("show=%s stderr=%s err=%v", out, stderr, err)
	}
	if code, _, _ := run("runbook", "write", file, "--document", document); code == 0 {
		t.Fatal("overwrote existing YAML without force")
	}
	if code, _, _ := run("runbook", "write", file, "--document", `{"version":1,"steps":[{"assert":"unknown_function"}]}`, "--force"); code != 2 {
		t.Fatalf("bad document code=%d", code)
	}
	after, _ := os.ReadFile(file)
	if string(after) != string(data) {
		t.Fatal("invalid runbook changed the file")
	}
	if code, _, _ := run("runbook", "validate", file); code != 0 {
		t.Fatal("saved runbook not valid")
	}
	replacement := strings.Replace(document, "a test", "replacement", 1)
	if code, out, stderr := run("runbook", "write", file, "--document", replacement, "--force"); code != 0 {
		t.Fatalf("force %d out=%s stderr=%s", code, out, stderr)
	}
	assertPrivateFile(t, file)
}

func TestRunbookFailureWritesOneFailedEnvelopeAndReport(t *testing.T) {
	dir, _ := fakeExecLab(t, 0, false)
	file := filepath.Join(t.TempDir(), "case.yaml")
	if err := os.WriteFile(file, []byte("version: 1\nsteps:\n - id: failed\n   assert: 'false'\n - query: [bank, total]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(t.TempDir(), "report.json")
	code, out, _ := run("runbook", "run", file, "--lab", dir, "--report", reportPath, "--json")
	var env struct {
		OK   bool           `json:"ok"`
		Data runbook.Report `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || code != 1 || env.OK || len(env.Data.Steps) != 1 || env.Data.Error == "" {
		t.Fatalf("code=%d envelope=%s err=%v", code, out, err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil || !strings.Contains(string(data), "failed") {
		t.Fatalf("report=%s err=%v", data, err)
	}
}

func TestReportDirectoryRejectedBeforeScriptRuns(t *testing.T) {
	dir, _ := fakeExecLab(t, 0, false)
	runbookPath := filepath.Join(t.TempDir(), "case.yaml")
	marker := filepath.Join(t.TempDir(), "should-not-exist")
	doc := runbook.Document{Version: 1, Steps: []runbook.Step{{Script: []string{"touch", marker}}}}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := run("runbook", "write", runbookPath, "--document", string(data)); code != 0 {
		t.Fatal(stderr)
	}
	if code, _, stderr := run("runbook", "run", runbookPath, "--lab", dir, "--report", t.TempDir()); code == 0 || !strings.Contains(stderr, "regular file") {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("script ran before report preflight: %v", err)
	}
}

func TestRunbookWritePreservesIntegerVariableTypeAndValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "numbers.yaml")
	document := `{"version":1,"vars":{"large":9007199254740993,"nested":{"n":1000000}},"steps":[{"pause":1000000}]}`
	if code, _, stderr := run("runbook", "write", file, "--document", document); code != 0 {
		t.Fatal(stderr)
	}
	code, out, stderr := run("runbook", "show", file, "--json")
	if code != 0 || !strings.Contains(out, `"large":9007199254740993`) || !strings.Contains(out, `"n":1000000`) {
		t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
	}
}

func TestInvalidStoreRunbookRejectedBeforeEarlierScript(t *testing.T) {
	dir, _ := fakeExecLab(t, 0, false)
	file := filepath.Join(t.TempDir(), "bad-store.yaml")
	marker := filepath.Join(t.TempDir(), "should-not-exist")
	document := runbook.Document{Version: 1, Steps: []runbook.Step{{Script: []string{"touch", marker}}, {Store: &chain.StoreRequest{Name: "bank", KeyHex: "not-hex"}}}}
	payload, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("runbook", "write", file, "--document", string(payload)); code != 2 {
		t.Fatalf("invalid store write accepted, exit=%d", code)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("invalid store write created file: %v", err)
	}
	if err := os.WriteFile(file, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"validate", "run"} {
		args := []string{"runbook", action, file, "--lab", dir}
		if code, _, stderr := run(args...); code != 2 || !strings.Contains(stderr, "hexadecimal") {
			t.Fatalf("%s exit=%d stderr=%s", action, code, stderr)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("script executed before store validation: %v", err)
	}
}

func TestRunbookWriteShowKeepsUpgradeGovAndNodeSteps(t *testing.T) {
	file := filepath.Join(t.TempDir(), "rehearsal.yaml")
	document := `{"version":1,"steps":[` +
		`{"id":"up","upgrade":{"version":"{{ .vars.target }}","in":45,"name":"v2","expedited":true,"no_auto_swap":true,"no_wait":true}},` +
		`{"upgrade":{"version":"2.0.0","height":120}},` +
		`{"node":{"action":"restart","target":"all","binary":"/bin/chaind","version":"2.0.0"}},` +
		`{"id":"prop","gov":{"submit":{"template":"params","title":"t","summary":"s","metadata":"m","deposit":"1stake","expedited":true,"module":"staking","msg_type":"/x.MsgUpdateParams","set":["max_validators=50"],"auto_vote":true}}},` +
		`{"gov":{"submit":{"template":"upgrade","name":"v2","height":90,"info":"i"}}},` +
		`{"gov":{"submit":{"file":"proposal.json"}}},` +
		`{"gov":{"vote":{"proposal":"{{ .steps.prop.proposal_id }}","option":"no_with_veto","from":["val0","gov"]}}}]}`
	if code, out, stderr := run("runbook", "write", file, "--document", document, "--json"); code != 0 {
		t.Fatalf("write %d out=%s stderr=%s", code, out, stderr)
	}
	code, out, stderr := run("runbook", "show", file, "--json")
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || code != 0 {
		t.Fatalf("show=%s stderr=%s err=%v", out, stderr, err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(document), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(env.Data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the runbook:\n got %s\nwant %s", env.Data, document)
	}
	for _, bad := range []string{
		`{"version":1,"steps":[{"upgrade":{"version":"2.0.0"}}]}`,
		`{"version":1,"steps":[{"gov":{"submit":{"template":"upgrade"}}}]}`,
		`{"version":1,"steps":[{"node":{"action":"reboot","target":"all"}}]}`,
	} {
		if code, _, _ := run("runbook", "write", file, "--document", bad, "--force"); code != 2 {
			t.Errorf("bad document %s: code=%d", bad, code)
		}
	}
}

func TestExampleRunbooksAreValid(t *testing.T) {
	files, err := filepath.Glob("../../examples/runbooks/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("examples=%v err=%v", files, err)
	}
	for _, file := range files {
		if code, _, stderr := run("runbook", "validate", file); code != 0 {
			t.Errorf("%s: %s", file, stderr)
		}
	}
}

func TestFailedGovStepKeepsItsProposalInTheReport(t *testing.T) {
	dir, _ := fakeExecLab(t, 0, false)
	file := filepath.Join(t.TempDir(), "case.yaml")
	doc := "version: 1\nsteps:\n - id: vote\n   gov: {vote: {proposal: 5, option: 'yes', from: [nobody]}}\n - node: {action: stop, target: all}\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := run("runbook", "run", file, "--lab", dir, "--report", filepath.Join(t.TempDir(), "report.json"), "--json")
	var env struct {
		Data runbook.Report `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || code != 1 || len(env.Data.Steps) != 1 {
		t.Fatalf("code=%d envelope=%s err=%v", code, out, err)
	}
	step := env.Data.Steps[0]
	output, _ := step.Output.(map[string]any)
	if step.Action != "gov" || !strings.Contains(step.Error, `"nobody" is not a lab key`) || output["proposal_id"] != float64(5) {
		t.Fatalf("step=%+v", step)
	}
}
