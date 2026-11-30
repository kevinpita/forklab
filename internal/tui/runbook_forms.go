package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func runbookEditorSpec(m *Model) *formSpec {
	path := ""
	if m.runbook != nil && m.runbook.Dirty {
		path = m.runbook.Path
	}
	fields := []fieldSpec{
		{key: "path", label: "YAML file", kind: fieldText, def: path, placeholder: "./my-test.yaml"},
		{key: "mode", label: "Mode", kind: fieldSelect, def: "new", options: []option{{"new", "Create new"}, {"edit", "Edit existing"}}},
		{key: "name", label: "Name", kind: fieldText, optional: true, show: has("mode", "new")},
	}
	if m.runbook != nil && m.runbook.Dirty {
		fields = append(fields, fieldSpec{key: "draft", label: "Unsaved draft", kind: fieldSelect, def: "keep", options: []option{{"keep", "Keep current draft"}, {"discard", "Discard and open file"}}})
	}
	return &formSpec{title: "Create or edit a runbook", returnTo: m.overlay, fields: fields, build: func(v values) Command {
		if v["mode"] == "edit" {
			return Command{"runbook", "show", v["path"]}
		}
		return Command{"runbook", "write", v["path"], "--document", "DOCUMENT"}
	}, submit: func(v values) tea.Cmd {
		if m.runbook != nil && m.runbook.Dirty && v["draft"] != "discard" {
			m.form = nil
			m.overlay = overlayRunbook
			return nil
		}
		m.runbook = &runbookEditor{Path: v["path"], Name: v["name"], Steps: []map[string]any{}, Existing: v["mode"] == "edit"}
		m.form = nil
		m.overlay = overlayRunbook
		if m.runbook.Existing {
			m.runbook.Busy = true
			return m.exec(Command{"runbook", "show", m.runbook.Path}, false, 0)
		}
		return nil
	}}
}

var runbookActions = []option{{"tx", "Transaction"}, {"query", "Query"}, {"assert", "Assert state (jq)"}, {"wait_height", "Wait for height"}, {"pause", "Pause at exact height"}, {"hold", "Wait for manual resume"}, {"resume", "Resume chain"}, {"store", "Read raw store"}, {"script", "Local script"}, {"upgrade", "Upgrade to a version"}, {"gov", "Governance proposal or vote"}, {"node", "Stop, start, kill, or restart nodes"}}

// stepField is one field of an upgrade, gov, or node step: its form key,
// its YAML key, and how the form text becomes the YAML value.
type stepField struct {
	form, key string
	kind      fieldKind
	list      bool
}

var (
	upgradeFields = []stepField{
		{form: "up_version", key: "version"},
		{form: "up_in", key: "in", kind: fieldNumber},
		{form: "up_height", key: "height", kind: fieldNumber},
		{form: "up_name", key: "name"},
		{form: "up_expedited", key: "expedited", kind: fieldToggle},
		{form: "up_no_auto_swap", key: "no_auto_swap", kind: fieldToggle},
		{form: "up_no_wait", key: "no_wait", kind: fieldToggle},
	}
	govSubmitFields = []stepField{
		{form: "gov_file", key: "file"},
		{form: "gov_title", key: "title"},
		{form: "gov_summary", key: "summary"},
		{form: "gov_metadata", key: "metadata"},
		{form: "gov_deposit", key: "deposit"},
		{form: "gov_expedited", key: "expedited", kind: fieldToggle},
		{form: "gov_name", key: "name"},
		{form: "gov_height", key: "height", kind: fieldNumber},
		{form: "gov_info", key: "info"},
		{form: "gov_module", key: "module"},
		{form: "gov_msg_type", key: "msg_type"},
		{form: "gov_set", key: "set", list: true},
		{form: "gov_auto_vote", key: "auto_vote", kind: fieldToggle},
	}
	govVoteFields = []stepField{{form: "gov_proposal", key: "proposal"}, {form: "gov_option", key: "option"}, {form: "gov_from", key: "from", list: true}}
	nodeFields    = []stepField{{form: "node_action", key: "action"}, {form: "node_target", key: "target"}, {form: "node_binary", key: "binary"}, {form: "node_version", key: "version"}}
)

// loadStepFields fills the form values from a step's action map.
func loadStepFields(initial values, action any, fields []stepField) {
	m, _ := action.(map[string]any)
	for _, f := range fields {
		switch v := m[f.key].(type) {
		case nil:
		case bool:
			if v {
				initial[f.form] = "true"
			}
		case []any, []string:
			initial[f.form] = argText(v)
		default:
			initial[f.form] = fmt.Sprint(v)
		}
	}
}

// buildStepFields turns the filled form values into a step's action map.
func buildStepFields(v values, fields []stepField) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range fields {
		s := v[f.form]
		switch {
		case s == "":
		case f.list:
			args, err := splitArgs(s)
			if err != nil {
				return nil, err
			}
			out[f.key] = args
		case f.kind == fieldNumber:
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("%s must be a positive integer", f.key)
			}
			out[f.key] = n
		case f.kind == fieldToggle:
			out[f.key] = true
		default:
			out[f.key] = s
		}
	}
	return out, nil
}

func stepAction(s map[string]any) string {
	for _, a := range runbookActions {
		if _, ok := s[a.value]; ok {
			return a.value
		}
	}
	return "tx"
}

func argText(v any) string {
	var parts []string
	switch args := v.(type) {
	case []any:
		for _, a := range args {
			parts = append(parts, shellQuote(fmt.Sprint(a)))
		}
	case []string:
		for _, a := range args {
			parts = append(parts, shellQuote(a))
		}
	}
	return strings.Join(parts, " ")
}

func (m *Model) runbookStepSpec(index int) *formSpec {
	r := m.runbook
	initial := values{"action": "tx", "from": "val0"}
	if index >= 0 {
		s := r.Steps[index]
		initial["action"] = stepAction(s)
		for _, key := range []string{"id", "timeout", "at_height"} {
			if v, ok := s[key]; ok {
				initial[key] = fmt.Sprint(v)
			}
		}
		action := initial["action"]
		switch action {
		case "tx":
			if tx, ok := s["tx"].(map[string]any); ok {
				initial["from"] = fmt.Sprint(tx["from"])
				initial["args"] = argText(tx["args"])
				if code, ok := tx["expect_code"]; ok {
					initial["expect_code"] = fmt.Sprint(code)
				}
			}
		case "query", "script":
			initial["args"] = argText(s[action])
		case "assert":
			initial["assert"] = fmt.Sprint(s[action])
		case "wait_height", "pause":
			initial["height"] = fmt.Sprint(s[action])
		case "store":
			if store, ok := s["store"].(map[string]any); ok {
				initial["store"] = fmt.Sprint(store["name"])
				initial["key_hex"] = fmt.Sprint(store["key_hex"])
				if store["prefix"] == true {
					initial["prefix"] = "true"
				}
				if h, ok := store["height"]; ok {
					initial["store_height"] = fmt.Sprint(h)
				}
			}
		case "upgrade":
			loadStepFields(initial, s[action], upgradeFields)
		case "node":
			loadStepFields(initial, s[action], nodeFields)
		case "gov":
			gov, _ := s[action].(map[string]any)
			initial["gov_op"] = "submit"
			if submit, ok := gov["submit"].(map[string]any); ok {
				loadStepFields(initial, submit, govSubmitFields)
				initial["gov_source"] = "file"
				if template, ok := submit["template"]; ok {
					initial["gov_source"] = fmt.Sprint(template)
				}
			} else {
				initial["gov_op"] = "vote"
				loadStepFields(initial, gov["vote"], govVoteFields)
			}
		}
	}
	is := func(actions ...string) func(values) bool {
		return func(v values) bool { return slices.Contains(actions, v["action"]) }
	}
	gov := func(op string, sources ...string) func(values) bool {
		return func(v values) bool {
			return v["action"] == "gov" && v["gov_op"] == op && (len(sources) == 0 || slices.Contains(sources, v["gov_source"]))
		}
	}
	restart := func(v values) bool { return v["action"] == "node" && v["node_action"] == "restart" }
	fields := []fieldSpec{
		{key: "action", label: "Action", kind: fieldSelect, options: runbookActions, def: initial["action"]},
		{key: "id", label: "Step ID", kind: fieldText, optional: true, def: initial["id"], hint: "for references such as .steps.balances"},
		{key: "from", label: "Signing key", kind: fieldText, def: initial["from"], show: is("tx"), hint: "lab key, for example val0 or val1"},
		{key: "args", label: "Command args", kind: fieldText, def: initial["args"], show: is("tx", "query", "script"), hint: "quoted arguments; templates: '{{ .accounts.val1.address }}'", check: func(s string, _ values) string {
			args, err := splitArgs(s)
			if err != nil {
				return err.Error()
			}
			if len(args) == 0 {
				return "Enter command arguments."
			}
			return ""
		}},
		{key: "expect_code", label: "Expected code", kind: fieldText, optional: true, def: initial["expect_code"], show: is("tx"), hint: "0 means success", check: func(s string, _ values) string {
			if _, err := strconv.ParseUint(s, 10, 32); err != nil {
				return "a whole number from 0 to 4294967295"
			}
			return ""
		}},
		{key: "assert", label: "Expression", kind: fieldText, def: initial["assert"], show: is("assert"), hint: "jq over all step outputs, for example .steps.send.code == 0"},
		{key: "height", label: "Height", kind: fieldNumber, def: initial["height"], show: is("wait_height", "pause")},
		{key: "store", label: "Module store", kind: fieldText, def: initial["store"], show: is("store")},
		{key: "key_hex", label: "Key (hex)", kind: fieldText, def: initial["key_hex"], show: is("store")},
		{key: "prefix", label: "Prefix query", kind: fieldToggle, def: initial["prefix"], show: is("store")},
		{key: "up_version", label: "Target version", kind: fieldText, def: initial["up_version"], show: is("upgrade"), hint: "profile version, for example 11.2.0 or '{{ .vars.target }}'"},
		{key: "up_in", label: "Blocks from now", kind: fieldNumber, optional: true, def: initial["up_in"], show: is("upgrade"), hint: "set this or the plan height; must cover the voting period"},
		{key: "up_height", label: "Plan height", kind: fieldNumber, optional: true, def: initial["up_height"], show: is("upgrade")},
		{key: "up_name", label: "Plan name", kind: fieldText, optional: true, def: initial["up_name"], show: is("upgrade"), hint: "empty uses the profile's upgrade name"},
		{key: "up_expedited", label: "Expedited", kind: fieldToggle, def: initial["up_expedited"], show: is("upgrade")},
		{key: "up_no_auto_swap", label: "Manual swap", kind: fieldToggle, def: initial["up_no_auto_swap"], show: is("upgrade"), hint: "leave halted nodes for node restart steps"},
		{key: "up_no_wait", label: "Do not wait", kind: fieldToggle, def: initial["up_no_wait"], show: is("upgrade"), hint: "continue once the plan is registered"},
		{key: "gov_op", label: "Operation", kind: fieldSelect, def: cmp.Or(initial["gov_op"], "submit"), options: []option{{"submit", "Submit a proposal"}, {"vote", "Vote on a proposal"}}, show: is("gov")},
		{key: "gov_source", label: "Proposal", kind: fieldSelect, def: cmp.Or(initial["gov_source"], "text"), options: []option{{"text", "Text template"}, {"upgrade", "Upgrade template"}, {"params", "Params template"}, {"file", "Submission file"}}, show: gov("submit")},
		{key: "gov_file", label: "Proposal file", kind: fieldText, def: initial["gov_file"], show: gov("submit", "file"), hint: "JSON document, relative to the runbook"},
		{key: "gov_name", label: "Plan name", kind: fieldText, def: initial["gov_name"], show: gov("submit", "upgrade")},
		{key: "gov_height", label: "Plan height", kind: fieldNumber, def: initial["gov_height"], show: gov("submit", "upgrade")},
		{key: "gov_info", label: "Plan info", kind: fieldText, optional: true, def: initial["gov_info"], show: gov("submit", "upgrade")},
		{key: "gov_module", label: "Module", kind: fieldText, def: initial["gov_module"], show: gov("submit", "params"), hint: "module whose params change, such as staking"},
		{key: "gov_set", label: "Changes", kind: fieldText, def: initial["gov_set"], show: gov("submit", "params"), hint: "quoted key=value arguments"},
		{key: "gov_msg_type", label: "Message type", kind: fieldText, optional: true, def: initial["gov_msg_type"], show: gov("submit", "params"), hint: "empty uses /cosmos.<module>.v1beta1.MsgUpdateParams"},
		{key: "gov_title", label: "Title", kind: fieldText, optional: true, def: initial["gov_title"], show: gov("submit", "text", "upgrade", "params")},
		{key: "gov_summary", label: "Summary", kind: fieldText, optional: true, def: initial["gov_summary"], show: gov("submit", "text", "upgrade", "params")},
		{key: "gov_metadata", label: "Metadata", kind: fieldText, optional: true, def: initial["gov_metadata"], show: gov("submit", "text", "upgrade", "params")},
		{key: "gov_deposit", label: "Deposit", kind: fieldText, optional: true, def: initial["gov_deposit"], show: gov("submit", "text", "upgrade", "params"), hint: "empty uses the chain's minimum"},
		{key: "gov_expedited", label: "Expedited", kind: fieldToggle, def: initial["gov_expedited"], show: gov("submit", "text", "upgrade", "params")},
		{key: "gov_auto_vote", label: "Vote yes", kind: fieldToggle, def: initial["gov_auto_vote"], show: gov("submit"), hint: "from every lab key that can pass the proposal"},
		{key: "gov_proposal", label: "Proposal ID", kind: fieldText, def: initial["gov_proposal"], show: gov("vote"), hint: "a number or '{{ .steps.proposal.proposal_id }}'"},
		{key: "gov_option", label: "Option", kind: fieldText, def: cmp.Or(initial["gov_option"], "yes"), show: gov("vote"), hint: "yes, no, abstain, veto, or no_with_veto"},
		{key: "gov_from", label: "Voters", kind: fieldText, optional: true, def: initial["gov_from"], show: gov("vote"), hint: "lab keys separated by spaces; empty means gov"},
		{key: "node_action", label: "Node action", kind: fieldSelect, def: cmp.Or(initial["node_action"], "stop"), options: []option{{"stop", "Stop"}, {"start", "Start"}, {"kill", "Kill"}, {"restart", "Restart"}}, show: is("node")},
		{key: "node_target", label: "Node", kind: fieldText, def: cmp.Or(initial["node_target"], "all"), show: is("node"), hint: "node index or all"},
		{key: "node_binary", label: "Binary", kind: fieldText, optional: true, def: initial["node_binary"], show: restart, hint: "profile version or path to run from now on"},
		{key: "node_version", label: "Path version", kind: fieldText, optional: true, def: initial["node_version"], show: restart, hint: "profile version of a binary path"},
		{key: "store_height", label: "State height", kind: fieldNumber, optional: true, def: initial["store_height"], show: is("store"), hint: "empty means latest"},
		{key: "at_height", label: "Start at H", kind: fieldNumber, optional: true, def: initial["at_height"], hint: "wait before this step; does not force tx inclusion at H"},
		{key: "timeout", label: "Timeout", kind: fieldText, optional: true, def: initial["timeout"], hint: "for example 2m or 24h for a manual hold"},
	}
	originalArgs := initial["args"]
	displayedArgs := strings.TrimSpace(newFieldInput(m.th, originalArgs).Value())
	buildStep := func(v values) (map[string]any, error) {
		// Single-line inputs sanitize control characters. Preserve unchanged argv.
		if index >= 0 && v["action"] == initial["action"] && v["args"] == displayedArgs {
			v["args"] = originalArgs
		}
		return buildRunbookStep(v)
	}
	return &formSpec{title: "Edit runbook step", fields: fields, returnTo: overlayRunbook, build: func(v values) Command {
		step, err := buildStep(v)
		if err != nil {
			return Command{"runbook", "write", r.Path, "--document", "DOCUMENT"}
		}
		draft := *r
		draft.Steps = slices.Clone(r.Steps)
		if index < 0 {
			draft.Steps = append(draft.Steps, step)
		} else {
			draft.Steps[index] = step
		}
		return draft.saveCommand()
	}, submit: func(v values) tea.Cmd {
		step, err := buildStep(v)
		if err != nil {
			m.form.err = err
			return nil
		}
		if index < 0 {
			r.Steps = append(r.Steps, step)
			r.Cursor = len(r.Steps) - 1
		} else {
			r.Steps[index] = step
		}
		r.Error = ""
		r.Dirty, r.Notice = true, ""
		m.form = nil
		m.overlay = overlayRunbook
		return nil
	}}
}

func buildRunbookStep(v values) (map[string]any, error) {
	s := map[string]any{}
	for _, k := range []string{"id", "timeout"} {
		if v[k] != "" {
			s[k] = v[k]
		}
	}
	number := func(k string) (int64, error) {
		n, err := strconv.ParseInt(v[k], 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%s must be a nonnegative integer", k)
		}
		return n, nil
	}
	if v["at_height"] != "" {
		n, err := number("at_height")
		if err != nil {
			return nil, err
		}
		s["at_height"] = n
	}
	action := v["action"]
	switch action {
	case "tx", "query", "script":
		args, err := splitArgs(v["args"])
		if err != nil {
			return nil, err
		}
		if action == "tx" {
			tx := map[string]any{"from": v["from"], "args": args}
			if v["expect_code"] != "" {
				n, err := number("expect_code")
				if err != nil || n > 4294967295 {
					return nil, fmt.Errorf("invalid transaction code")
				}
				tx["expect_code"] = n
			}
			s[action] = tx
		} else {
			s[action] = args
		}
	case "assert":
		s[action] = v["assert"]
	case "wait_height", "pause":
		n, err := number("height")
		if err != nil || n == 0 {
			return nil, fmt.Errorf("height must be positive")
		}
		s[action] = n
	case "resume", "hold":
		s[action] = true
	case "store":
		store := map[string]any{"name": v["store"], "key_hex": v["key_hex"]}
		if v["prefix"] == "true" {
			store["prefix"] = true
		}
		if v["store_height"] != "" {
			n, err := number("store_height")
			if err != nil {
				return nil, err
			}
			store["height"] = n
		}
		s[action] = store
	case "upgrade":
		upgrade, err := buildStepFields(v, upgradeFields)
		if err != nil {
			return nil, err
		}
		if (v["up_in"] == "") == (v["up_height"] == "") {
			return nil, fmt.Errorf("set blocks from now or the plan height, not both")
		}
		s[action] = upgrade
	case "node":
		node, err := buildStepFields(v, nodeFields)
		if err != nil {
			return nil, err
		}
		s[action] = node
	case "gov":
		fields := govVoteFields
		if v["gov_op"] == "submit" {
			fields = govSubmitFields
		}
		gov, err := buildStepFields(v, fields)
		if err != nil {
			return nil, err
		}
		if v["gov_op"] == "submit" && v["gov_source"] != "file" {
			gov["template"] = v["gov_source"]
		}
		s[action] = map[string]any{v["gov_op"]: gov}
	default:
		return nil, fmt.Errorf("choose an action")
	}
	return s, nil
}

func (m *Model) runbookVariableSpec() *formSpec {
	r := m.runbook
	return &formSpec{title: "Add or update a runbook variable", returnTo: overlayRunbook, fields: []fieldSpec{
		{key: "key", label: "Variable name", kind: fieldText, hint: "reference it with {{ .vars.name }}"},
		{key: "value", label: "Value", kind: fieldText},
	}, build: func(v values) Command {
		draft := *r
		draft.Vars = map[string]any{}
		for k, value := range r.Vars {
			draft.Vars[k] = value
		}
		draft.Vars[v["key"]] = v["value"]
		return draft.saveCommand()
	}, submit: func(v values) tea.Cmd {
		if r.Vars == nil {
			r.Vars = map[string]any{}
		}
		r.Vars[v["key"]] = v["value"]
		r.Dirty, r.Notice = true, ""
		m.form = nil
		m.overlay = overlayRunbook
		return nil
	}}
}
