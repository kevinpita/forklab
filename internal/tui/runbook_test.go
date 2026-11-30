package tui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestVisualRunbookBuilderCreatesEditsAndReordersSteps(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 140, 45
	_ = m.openForm(runbookEditorSpec(m))
	fill(m.form, map[string]string{"path": "./debug.yaml", "name": "Debug case"})
	_ = m.formSubmit()
	if m.overlay != overlayRunbook || m.runbook == nil {
		t.Fatalf("editor did not open")
	}
	press(m, "a")
	fill(m.form, map[string]string{"action": "tx", "id": "send", "args": "bank send '{{ .accounts.val0.address }}' '{{ .accounts.val1.address }}' 10stake"})
	_ = m.formSubmit()
	press(m, "a")
	fill(m.form, map[string]string{"action": "pause", "height": "40"})
	_ = m.formSubmit()
	if m.overlay != overlayRunbook || len(m.runbook.Steps) != 2 {
		t.Fatalf("draft=%+v", m.runbook)
	}
	press(m, "K")
	if stepAction(m.runbook.Steps[0]) != "pause" {
		t.Fatalf("reorder failed: %v", m.runbook.Steps)
	}
	press(m, "e")
	fill(m.form, map[string]string{"height": "50"})
	_ = m.formSubmit()
	if m.runbook.Steps[0]["pause"] != int64(50) {
		t.Fatalf("edit=%v", m.runbook.Steps[0])
	}
	press(m, "J")
	press(m, "v")
	fill(m.form, map[string]string{"key": "amount", "value": "20stake"})
	_ = m.formSubmit()
	if m.runbook.Vars["amount"] != "20stake" || !m.runbook.Dirty {
		t.Fatalf("vars=%v", m.runbook.Vars)
	}
	c := m.runbook.saveCommand()
	if c[0] != "runbook" || c[1] != "write" || c[2] != "./debug.yaml" {
		t.Fatalf("save=%v", c)
	}
	var doc struct {
		Name  string           `json:"name"`
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal([]byte(c[4]), &doc); err != nil {
		t.Fatal(err)
	}
	tx := doc.Steps[0]["tx"].(map[string]any)
	args := tx["args"].([]any)
	if doc.Name != "Debug case" || args[2] != "{{ .accounts.val0.address }}" {
		t.Fatalf("doc=%+v", doc)
	}
	if !strings.Contains(m.footer(), "reorder") {
		t.Fatalf("no controls in builder")
	}
	press(m, "d")
	if len(m.runbook.Steps) != 1 {
		t.Fatalf("remove failed")
	}
}

func TestEditingExistingRunbookPreservesVariablesAndArgv(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.runbook = &runbookEditor{Path: "./case.yaml", Existing: true, Busy: true}
	m.runbookDone(Result{Cmd: Command{"runbook", "show", "./case.yaml"}, Data: json.RawMessage(`{"version":1,"name":"old","vars":{"amount":"10"},"steps":[{"id":"check","script":["python3","a b.py","quote's"]}]}`)})
	if m.runbook.Busy || m.runbook.Name != "old" {
		t.Fatalf("load=%+v", m.runbook)
	}
	_ = m.openForm(m.runbookStepSpec(0))
	_ = m.formSubmit()
	step := m.runbook.Steps[0]
	if !reflect.DeepEqual(step["script"], []string{"python3", "a b.py", "quote's"}) || m.runbook.Vars["amount"] != "10" {
		t.Fatalf("round trip=%v vars=%v", step, m.runbook.Vars)
	}
	if c := m.runbook.saveCommand(); c[len(c)-1] != "--force" {
		t.Fatalf("existing file save=%v", c)
	}
}

func TestBuilderCancelReturnsToDraftAndInvalidHeightKeepsForm(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.runbook = &runbookEditor{Path: "case.yaml", Steps: []map[string]any{}}
	_ = m.openForm(m.runbookStepSpec(-1))
	fill(m.form, map[string]string{"action": "pause", "height": "0"})
	_ = m.formSubmit()
	if m.overlay != overlayForm || m.form.valid() || len(m.runbook.Steps) != 0 {
		t.Fatalf("accepted invalid height")
	}
	press(m, "esc")
	if m.overlay != overlayRunbook {
		t.Fatalf("cancel discarded draft")
	}
}

func TestBuilderCatalogHelpAndCloseKeepDraft(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 140, 45
	press(m, "ctrl+e")
	fill(m.form, map[string]string{"path": "draft.yaml"})
	_ = m.formSubmit()
	press(m, "a")
	fill(m.form, map[string]string{"action": "tx", "from": "val1", "args": "bank send recipient 10stake", "expect_code": "0"})
	_ = m.formSubmit()
	if m.overlay != overlayRunbook || m.runbook.Steps[0]["tx"].(map[string]any)["expect_code"] != int64(0) {
		t.Fatalf("success code rejected: overlay=%v", m.overlay)
	}
	draft := m.runbook
	for _, key := range []string{"a", "e", "enter", "d", "J", "K", "j", "k", "v", "s", "r", "o", "esc", "?"} {
		if b, ok := m.match(key); !ok || b.scope != scopeRunbook {
			t.Errorf("builder key %q is absent from its catalog", key)
		}
	}
	view := strings.Join(m.runbookView(), "\n")
	if !strings.Contains(view, "from val1 | bank send recipient 10stake") {
		t.Fatalf("transaction sender or command missing: %s", view)
	}
	press(m, "?")
	if m.overlay != overlayHelp || !strings.Contains(strings.Join(m.helpView(), "\n"), "Move the selected step up") {
		t.Fatal("builder help does not describe its controls")
	}
	press(m, "esc")
	if m.overlay != overlayRunbook || m.runbook != draft {
		t.Fatal("help did not return to the draft")
	}
	press(m, "o", "esc")
	if m.overlay != overlayRunbook || m.runbook != draft {
		t.Fatal("canceling another file discarded the draft")
	}
	press(m, "e")
	fill(m.form, map[string]string{"from": "val0", "args": "discard these changes"})
	press(m, "esc")
	if m.runbook.Steps[0]["tx"].(map[string]any)["from"] != "val1" {
		t.Fatal("canceling the step changed the draft")
	}
	press(m, "esc", "ctrl+e")
	if m.overlay != overlayRunbook || m.runbook != draft || !m.runbook.Dirty {
		t.Fatal("closing and reopening discarded the draft")
	}
}

func TestBuilderSaveBeforeRunAndBusyCommands(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.runbook = &runbookEditor{Path: "draft.yaml", Dirty: true, Steps: []map[string]any{{"hold": true}}}
	m.overlay = overlayRunbook
	if press(m, "r") != nil || len(m.running) != 0 || m.runbook.Error == "" {
		t.Fatal("run accepted an unsaved draft")
	}
	if press(m, "s") == nil || len(m.running) != 1 || !m.runbook.Busy {
		t.Fatal("save did not start the CLI command")
	}
	save := m.running[0].cmd
	if !reflect.DeepEqual(save[:3], Command{"runbook", "write", "draft.yaml"}) {
		t.Fatalf("wrong save command: %v", save)
	}
	for _, key := range []string{"a", "e", "d", "J", "K", "v", "s", "r", "o"} {
		press(m, key)
	}
	if m.overlay != overlayRunbook || m.form != nil || len(m.running) != 1 || len(m.runbook.Steps) != 1 {
		t.Fatal("busy draft accepted an edit or another command")
	}
	press(m, "esc")
	_ = m.applyAction(actionMsg{id: m.running[0].id, res: Result{Cmd: save}})
	press(m, "ctrl+e")
	if m.runbook.Busy || m.runbook.Dirty || !m.runbook.Existing {
		t.Fatal("background save did not update the retained draft")
	}
	press(m, "r")
	if m.overlay != overlayForm || m.form.values()["file"] != "draft.yaml" {
		t.Fatal("saved runbook did not open target selection")
	}
	_ = m.formSubmit()
	if !reflect.DeepEqual(m.running[len(m.running)-1].cmd, Command{"runbook", "run", "draft.yaml", "--lab", m.labs[0].Name}) {
		t.Fatal("saved runbook did not run through the CLI")
	}
}

func TestBuilderCommandArgumentsRoundTripExactly(t *testing.T) {
	args := []string{"bank", "send", "", "a b", "quote's", `a"b`, `a\b`, "{{ .vars.amount }}", "{{ .accounts.val1.address }}", " leading and trailing ", "line\nbreak"}
	for _, action := range []string{"tx", "query", "script"} {
		t.Run(action, func(t *testing.T) {
			m := loadedModel(t, buildTheme("ansi", true))
			var payload any = args
			if action == "tx" {
				payload = map[string]any{"from": "val1", "args": args, "expect_code": 0}
			}
			data, err := json.Marshal(map[string]any{"steps": []map[string]any{{action: payload}}})
			if err != nil {
				t.Fatal(err)
			}
			m.runbook = &runbookEditor{Path: "case.yaml", Existing: true, Busy: true}
			m.runbookDone(Result{Cmd: Command{"runbook", "show", "case.yaml"}, Data: data})
			m.overlay = overlayRunbook
			press(m, "e")
			_ = m.formSubmit()
			if m.overlay != overlayRunbook {
				t.Fatalf("unchanged form did not submit: %v", m.form.err)
			}
			got := m.runbook.Steps[0][action]
			if action == "tx" {
				got = got.(map[string]any)["args"]
			}
			if !reflect.DeepEqual(got, args) {
				t.Fatalf("argument round trip changed values: got %q, want %q", got, args)
			}
		})
	}
}

func TestEditingRunbookPreservesLargeIntegers(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.runbook = &runbookEditor{Path: "./large.yaml", Existing: true, Busy: true}
	m.runbookDone(Result{Cmd: Command{"runbook", "show", "./large.yaml"}, Data: json.RawMessage(`{"version":1,"vars":{"large":9007199254740993},"steps":[{"pause":1000000}]}`)})
	if m.runbook.Error != "" {
		t.Fatal(m.runbook.Error)
	}
	_ = m.openForm(m.runbookStepSpec(0))
	_ = m.formSubmit()
	if m.overlay != overlayRunbook {
		t.Fatalf("could not edit height: %v", m.form.err)
	}
	command := m.runbook.saveCommand()
	if !strings.Contains(command[4], `"large":9007199254740993`) || !strings.Contains(command[4], `"pause":1000000`) {
		t.Fatalf("integers changed: %s", command[4])
	}
}

func TestRunbookEntryPointsRequireExplicitLab(t *testing.T) {
	for _, builder := range []bool{false, true} {
		m := loadedModel(t, buildTheme("ansi", true))
		m.labs = []labInfo{{Name: "active", Running: true}, {Name: "selected", Running: false}}
		m.cursor[panelLabs] = 1
		path := "case.yaml"
		if builder {
			m.runbook = &runbookEditor{Path: path, Existing: true, Steps: []map[string]any{{"assert": "true"}}}
			m.overlay = overlayRunbook
			press(m, "r")
		} else {
			press(m, "ctrl+t")
		}
		if m.form == nil {
			t.Fatalf("builder=%v: run skipped target selection", builder)
		}
		fill(m.form, map[string]string{"file": path})
		m.cursor[panelLabs] = 0
		_ = m.formSubmit()
		want := Command{"runbook", "run", path, "--lab", "selected"}
		if len(m.running) != 1 || !reflect.DeepEqual(m.running[0].cmd, want) {
			t.Fatalf("builder=%v command=%v want=%v", builder, m.running, want)
		}
	}
}

func TestOpeningAnotherRunbookRequiresExplicitDraftDiscard(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	draft := &runbookEditor{Path: "unsaved.yaml", Dirty: true, Vars: map[string]any{"amount": "10"}, Steps: []map[string]any{{"assert": "true"}}}
	m.runbook = draft
	m.overlay = overlayRunbook
	press(m, "o")
	fill(m.form, map[string]string{"path": "another.yaml"})
	_ = m.formSubmit()
	if m.runbook != draft || len(m.runbook.Steps) != 1 || !m.runbook.Dirty || m.overlay != overlayRunbook {
		t.Fatal("opening another runbook silently discarded unsaved draft")
	}
	press(m, "o")
	fill(m.form, map[string]string{"path": "another.yaml", "draft": "discard"})
	_ = m.formSubmit()
	if m.runbook == draft || m.runbook.Path != "another.yaml" {
		t.Fatal("explicit discard did not allow replacement")
	}
}

func TestBuilderCreatesUpgradeGovAndNodeSteps(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 140, 45
	m.runbook = &runbookEditor{Path: "rehearsal.yaml", Steps: []map[string]any{}}
	m.overlay = overlayRunbook
	add := func(v map[string]string) {
		t.Helper()
		press(m, "a")
		fill(m.form, v)
		_ = m.formSubmit()
		if m.overlay != overlayRunbook {
			t.Fatalf("form %v rejected: %v", v, m.form.err)
		}
	}
	press(m, "a")
	fill(m.form, map[string]string{"action": "upgrade", "up_version": "11.2.0", "up_in": "45", "up_height": "90"})
	_ = m.formSubmit()
	if m.overlay != overlayForm || len(m.runbook.Steps) != 0 {
		t.Fatal("accepted an upgrade with both a height and a block count")
	}
	press(m, "esc")
	add(map[string]string{"action": "upgrade", "id": "up", "up_version": "{{ .vars.target }}", "up_in": "45", "up_no_auto_swap": "true"})
	add(map[string]string{"action": "node", "node_action": "restart", "node_target": "0", "node_binary": "11.2.0"})
	add(map[string]string{"action": "gov", "gov_op": "submit", "gov_source": "params", "gov_module": "staking", "gov_set": "max_validators=50 'bond_denom=a b'", "gov_auto_vote": "true"})
	add(map[string]string{"action": "gov", "gov_op": "vote", "gov_proposal": "{{ .steps.prop.proposal_id }}", "gov_option": "no", "gov_from": "val0 gov"})
	add(map[string]string{"action": "gov", "gov_op": "submit", "gov_source": "file", "gov_file": "./proposal.json"})
	want := []map[string]any{
		{"id": "up", "upgrade": map[string]any{"version": "{{ .vars.target }}", "in": int64(45), "no_auto_swap": true}},
		{"node": map[string]any{"action": "restart", "target": "0", "binary": "11.2.0"}},
		{"gov": map[string]any{"submit": map[string]any{"template": "params", "module": "staking", "set": []string{"max_validators=50", "bond_denom=a b"}, "auto_vote": true}}},
		{"gov": map[string]any{"vote": map[string]any{"proposal": "{{ .steps.prop.proposal_id }}", "option": "no", "from": []string{"val0", "gov"}}}},
		{"gov": map[string]any{"submit": map[string]any{"file": "./proposal.json"}}},
	}
	if !reflect.DeepEqual(m.runbook.Steps, want) {
		t.Fatalf("steps=%v", m.runbook.Steps)
	}
	view := strings.Join(m.runbookView(), "\n")
	for _, text := range []string{"to {{ .vars.target }} in 45 blocks", "restart 0 on 11.2.0", "submit params proposal", "vote no on proposal", "submit ./proposal.json"} {
		if !strings.Contains(view, text) {
			t.Errorf("builder does not show %q:\n%s", text, view)
		}
	}
}

func TestEditingUpgradeGovAndNodeStepsKeepsEveryField(t *testing.T) {
	document := `{"version":1,"steps":[
		{"id":"up","timeout":"15m","upgrade":{"version":"11.2.0","height":120,"name":"v11.2.0","expedited":true,"no_wait":true}},
		{"gov":{"submit":{"template":"upgrade","title":"t","summary":"s","metadata":"m","deposit":"1axrp","expedited":true,"name":"v2","height":90,"info":"i","auto_vote":true}}},
		{"gov":{"submit":{"template":"params","module":"staking","msg_type":"/x.MsgUpdateParams","set":["a=1","b=\"two words\""]}}},
		{"gov":{"submit":{"file":"p.json","auto_vote":true}}},
		{"gov":{"vote":{"proposal":"3","option":"veto","from":["val0","gov"]}}},
		{"at_height":30,"node":{"action":"restart","target":"all","binary":"/bin/exrpd","version":"11.2.0"}},
		{"node":{"action":"kill","target":"1"}}]}`
	m := loadedModel(t, buildTheme("ansi", true))
	m.runbook = &runbookEditor{Path: "case.yaml", Existing: true, Busy: true}
	m.runbookDone(Result{Cmd: Command{"runbook", "show", "case.yaml"}, Data: json.RawMessage(document)})
	loaded := m.runbook.saveCommand()[4]
	for i := range m.runbook.Steps {
		_ = m.openForm(m.runbookStepSpec(i))
		_ = m.formSubmit()
		if m.overlay != overlayRunbook {
			t.Fatalf("step %d: unchanged form did not submit: %v", i+1, m.form.err)
		}
	}
	if saved := m.runbook.saveCommand()[4]; saved != loaded {
		t.Fatalf("editing changed the runbook:\n got %s\nwant %s", saved, loaded)
	}
}
