package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestQuitWaitsForRunningAction(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 120, 40
	m.running = []runningCmd{{cmd: Command{"lab", "down", "demo"}}}
	if cmd := press(m, "q"); cmd != nil {
		t.Fatal("quit did not wait for the running lab down")
	}
	if !strings.Contains(ansi.Strip(m.statusLine()), "q again to force") {
		t.Fatalf("status line = %q", ansi.Strip(m.statusLine()))
	}
	_, cmd := m.Update(actionMsg{res: Result{Cmd: Command{"lab", "down", "demo"}}})
	if cmd == nil {
		t.Fatal("finished action did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("finished action did not quit")
	}
}

func TestChainStreamErrorMeansChainDown(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 140, 40
	feedStream(t, m, streamStatus, "status_w_down.ndjson")
	feedStream(t, m, streamConsensus, "consensus_w_down.ndjson")
	if m.status != nil || m.consensus != nil || m.chainUp() {
		t.Fatalf("status %+v consensus %+v kept after the stream failed", m.status, m.consensus)
	}
	if m.proposals != nil || m.accounts != nil {
		t.Fatal("chain panels still show data from before the failure")
	}
	if h := ansi.Strip(m.header()); strings.Contains(h, "connection refused") || !strings.Contains(h, "Starting the chain…") {
		t.Fatalf("header while the chain has not answered yet: %q", h)
	}
	m.last = nil
	m.quietSince = time.Now().Add(-2 * startGrace)
	if h := ansi.Strip(m.header()); strings.Contains(h, "connection refused") || !strings.Contains(h, "Chain not answering, see the status line") {
		t.Fatalf("header after the grace: %q", h)
	}
	if line := ansi.Strip(m.statusLine()); !strings.Contains(line, "connection refused") {
		t.Fatalf("status line does not carry the failure: %q", line)
	}
	m.poll(true)
	for _, k := range []loadKind{loadProposals, loadAccounts, loadProposal} {
		if m.loads[k].inflight {
			t.Errorf("load %d polled while the chain is down", k)
		}
	}
	if !m.loads[loadNodes].inflight || !m.loads[loadLabs].inflight || !m.loads[loadUpgrade].inflight {
		t.Error("local queries stopped with the chain")
	}
	press(m, "2")
	if v := ansi.Strip(m.render()); !strings.Contains(v, "no node answers: node0") {
		t.Errorf("consensus pane does not show the failure:\n%s", v)
	}
}

func TestStoppedLabCanBeStarted(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 120, 40
	m.setStatus(nil)
	m.loads[loadNodes].seq++
	m.Update(resultMsg{kind: loadNodes, seq: m.loads[loadNodes].seq, res: envelopeData(t, "node_list_down.json")})
	m.loads[loadLabs].seq++
	m.Update(resultMsg{kind: loadLabs, seq: m.loads[loadLabs].seq, res: Result{Data: []byte(`[{"name":"demo","mode":"fresh","validators":2,"running":false}]`)}})
	if len(m.nodes) != 0 {
		t.Fatalf("nodes of a stopped lab still listed: %+v", m.nodes)
	}
	press(m, "6")
	if !labCanStart(m) {
		t.Fatal("u disabled for a stopped lab")
	}
	press(m, "u")
	if m.overlay != overlayConfirm || m.pending.cmd.String() != "forklab lab up demo --json" {
		t.Fatalf("u: overlay %v pending %+v", m.overlay, m.pending)
	}
}

func TestCtrlCClosesOverlays(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 120, 40
	for _, open := range []string{"?", "c", "s", "ctrl+k"} {
		press(m, open)
		if m.overlay == overlayNone {
			t.Fatalf("%s opened nothing", open)
		}
		if cmd := press(m, "ctrl+c"); cmd != nil || m.overlay != overlayNone {
			t.Errorf("ctrl+c in the overlay from %s: overlay %v, quit %v", open, m.overlay, cmd != nil)
		}
	}
}

func TestPaletteReachesOtherPanelsActions(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 120, 40
	press(m, "3", "ctrl+k")
	for _, r := range "stop lab" {
		press(m, strings.ReplaceAll(string(r), " ", "space"))
	}
	items := m.paletteItems()
	if len(items) == 0 || items[0].label != "Labs: Stop lab" {
		t.Fatalf("top item = %+v, want Labs: Stop lab", items)
	}
	press(m, "enter")
	if m.panel != panelLabs || m.overlay != overlayConfirm || m.pending.cmd.String() != "forklab lab down demo --json" {
		t.Fatalf("panel %v overlay %v pending %+v", m.panel, m.overlay, m.pending)
	}
}

func TestMultiLineErrorsStayOnOneRow(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.Update(windowSize([2]int{80, 24}))
	multi := errors.New("rpc status: failed\n\tcaused by: dial tcp\n\n   connection refused")
	m.setStatus(nil)
	m.streams[streamStatus].err = multi
	m.last = &Result{Cmd: Command{"node", "list"}, Err: multi}
	m.loads[loadNodes].err = multi
	mustFit(t, m, "ansi", [2]int{80, 24}, "multi-line error")
	m.last, m.quietSince = nil, time.Now().Add(-2*startGrace)
	lines := strings.Split(ansi.Strip(m.render()), "\n")
	if !strings.Contains(lines[len(lines)-2], "rpc status: failed caused by: dial tcp") {
		t.Errorf("status line = %q", lines[len(lines)-2])
	}
	if !strings.Contains(lines[len(lines)-1], "help") {
		t.Errorf("footer clipped: %q", lines[len(lines)-1])
	}
}

func TestRawCommandGuards(t *testing.T) {
	if got := withoutJSON([]string{"exec", "--json", "--", "status", "--json"}); strings.Join(got, " ") != "exec -- status --json" {
		t.Errorf("withoutJSON = %q, want the chain's --json kept", got)
	}
	for _, a := range []string{"-f", "-w", "--watch=true", "--follow", "-fw", "tui"} {
		if !streams(a) {
			t.Errorf("%q not treated as streaming", a)
		}
	}
	for _, a := range []string{"-h", "--from", "--height", "--in"} {
		if streams(a) {
			t.Errorf("%q treated as streaming", a)
		}
	}
}

func TestStoppedLabDropsChainData(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.logs.follow, m.logs.offset = false, 3
	m.logs.reset("1")
	if !m.logs.follow {
		t.Error("a new log stream starts paused")
	}
	m.Update(streamEvent{
		kind: streamStatus, session: m.streams[streamStatus].session,
		line: []byte(`{"ok":false,"error":{"code":"lab_not_running","message":"no lab running"}}`),
	})
	if m.proposals != nil || m.accounts != nil || m.proposal != nil {
		t.Fatal("chain data of a stopped lab still shown")
	}
}

// With several labs running the CLI has no default lab, so the TUI follows
// one of them, names it in every command about a chain, and lets the user
// move to another one.
func TestSeveralRunningLabsFollowOneAndNameIt(t *testing.T) {
	m := loadedModel(t, buildTheme("ansi", true))
	m.w, m.h = 140, 40
	labs := func(data string) {
		m.loads[loadLabs].seq++
		m.Update(resultMsg{kind: loadLabs, seq: m.loads[loadLabs].seq, res: Result{Data: []byte(data)}})
	}
	const two = `[{"name":"demo","mode":"fresh","validators":2,"running":true},{"name":"other","mode":"fresh","validators":2,"running":true},{"name":"third","mode":"fresh","validators":2,"running":false}]`
	if got := m.forLab(Command{"node", "list"}).String(); got != "forklab node list --json" {
		t.Fatalf("one running lab: %q, want the command without --lab", got)
	}
	labs(two)
	if m.streamLab != "demo" || m.status == nil {
		t.Fatalf("followed lab %q, status %+v; want demo kept with its status", m.streamLab, m.status)
	}
	for _, c := range []struct {
		cmd  Command
		want string
	}{
		{Command{"node", "list"}, "forklab node list --lab demo --json"},
		{Command{"status", "-w"}, "forklab status -w --lab demo --json"},
		{Command{"exec", "--", "q", "bank", "total"}, "forklab exec --lab demo --json -- q bank total"},
		{Command{"upgrade", "recover", "--lab", "other", "--previous"}, "forklab upgrade recover --lab other --previous --json"},
		{Command{"lab", "list"}, "forklab lab list --json"},
		{Command{"lab", "down", "other"}, "forklab lab down other --json"},
	} {
		if got := m.forLab(c.cmd).String(); got != c.want {
			t.Errorf("forLab(%v) = %q, want %q", []string(c.cmd), got, c.want)
		}
	}
	press(m, "s")
	if m.overlay != overlayConfirm || m.pending.cmd.String() != "forklab node stop 0 --lab demo --json" {
		t.Fatalf("s on the Nodes panel: overlay %v pending %+v", m.overlay, m.pending)
	}
	press(m, "esc")

	// A stopped lab starts while others run, and f moves the panels.
	press(m, "6")
	press(m, "j")
	if v := ansi.Strip(m.render()); !strings.Contains(v, "The other panels show demo. Press f to show this one.") || strings.Contains(v, "usage") {
		t.Fatalf("Labs panel on the lab that is not shown:\n%s", v)
	}
	press(m, "f")
	if m.streamLab != "other" || m.status != nil || m.nodes != nil {
		t.Fatalf("after f: followed %q, status %+v, nodes %+v; want other and nothing of demo", m.streamLab, m.status, m.nodes)
	}
	if got := m.forLab(Command{"gov", "list"}).String(); got != "forklab gov list --lab other --json" {
		t.Errorf("after f: %q", got)
	}
	if labNotShown(m) {
		t.Error("f still offered on the lab the panels show")
	}
	press(m, "j")
	if !labCanStart(m) {
		t.Fatal("u disabled for a stopped lab while other labs run")
	}

	// When the followed lab stops, the panels move to the one left, and
	// the commands lose --lab again.
	labs(`[{"name":"demo","mode":"fresh","validators":2,"running":true},{"name":"other","mode":"fresh","validators":2,"running":false}]`)
	if m.streamLab != "demo" || m.several {
		t.Fatalf("after other stopped: followed %q, several %v", m.streamLab, m.several)
	}
	if got := m.forLab(Command{"node", "list"}).String(); got != "forklab node list --json" {
		t.Errorf("one lab left: %q, want the command without --lab", got)
	}
}

// A confirm names the lab it was asked about, also when that lab is the
// only one running: by the time the user answers, another lab may be the
// one the CLI would pick. Before any lab is known it is not offered.
func TestConfirmKeepsTheLabItWasAskedAbout(t *testing.T) {
	m := emptyModel(t)
	feed(t, m, loadNodes, "node_list_stopped.json")
	if press(m, "s"); !nodeRunning(m) || m.overlay != overlayNone {
		t.Fatalf("s before the lab list and status: node running %v, overlay %v; want no confirm", nodeRunning(m), m.overlay)
	}
	feedLabs(t, m, `[{"name":"one","running":true},{"name":"two","running":false}]`)
	press(m, "s")
	if m.overlay != overlayConfirm {
		t.Fatalf("s on a running node of one: overlay %v, want the confirm", m.overlay)
	}
	if v := ansi.Strip(m.render()); !strings.Contains(v, "$ forklab node stop 0 --lab one --json") {
		t.Errorf("confirm does not show the lab it stops a node of:\n%s", v)
	}

	// two starts and one stops through the CLI before the user answers.
	feedLabs(t, m, `[{"name":"one","running":false},{"name":"two","running":true}]`)
	if m.streamLab != "two" || m.several || m.overlay != overlayConfirm {
		t.Fatalf("followed %q, several %v, overlay %v; want two alone with the confirm still open", m.streamLab, m.several, m.overlay)
	}
	if msg := runAction(t, m, press(m, "enter")); msg.res.Cmd.String() != "forklab node stop 0 --lab one --json" {
		t.Fatalf("confirm ran %q, want node0 of one stopped", msg.res.Cmd)
	}
}

// showStatus feeds the status stream an answer for lab, as the stream the
// TUI runs now would.
func showStatus(m *Model, lab string) {
	m.Update(streamEvent{kind: streamStatus, session: m.streams[streamStatus].session, line: []byte(`{"lab":"` + lab + `","chain_id":"simd-1","height":11}`)})
}

// formLoaded reports whether the open form has asked for its options and
// every answer is in.
func formLoaded(m *Model) bool {
	if m.form == nil || len(m.form.loads) == 0 {
		return false
	}
	for _, st := range m.form.loads {
		if !st.done {
			return false
		}
	}
	return true
}

// A form names the lab it opened on in its options, its preview, and its
// run: by the time the user submits, that lab may have stopped and another
// be the one the CLI would pick.
func TestSendKeepsTheLabItOpenedOn(t *testing.T) {
	m := emptyModel(t)
	feedLabs(t, m, `[{"name":"one","running":true},{"name":"two","running":false}]`)
	showStatus(m, "one")
	press(m, "5")
	cmd := press(m, "s")
	if m.form == nil || m.form.spec.title != "Send tokens" {
		t.Fatalf("s in Accounts: overlay %v, want the send form", m.overlay)
	}
	drive(t, m, cmd, func() bool { return formLoaded(m) && m.form.values()["denom"] != "" })
	if o := m.form.fields[0].opts; len(o) != 2 || o[0].value != "alice" {
		t.Errorf("From offers %+v, want the keys of one", o)
	}
	press(m, "tab", "right", "tab")
	typeText(m, "1000")
	const want = "forklab account send alice test1 1000axrp --lab one --json"
	if v := ansi.Strip(m.render()); !strings.Contains(v, "$ "+want) {
		t.Errorf("send form does not show the lab it sends on:\n%s", v)
	}

	// two starts and one stops through the CLI before the user submits.
	feedLabs(t, m, `[{"name":"one","running":false},{"name":"two","running":true}]`)
	showStatus(m, "two")
	if m.shownLab() != "two" || m.overlay != overlayForm {
		t.Fatalf("shown %q, overlay %v; want two shown with the form still open", m.shownLab(), m.overlay)
	}
	if v := ansi.Strip(m.render()); !strings.Contains(v, "$ "+want) {
		t.Errorf("send form moved to two:\n%s", v)
	}
	if msg := runAction(t, m, press(m, "enter")); msg.res.Cmd.String() != want {
		t.Fatalf("send ran %q, want %q", msg.res.Cmd, want)
	}
}

// Restart on a version lists the versions of the lab it opened on and
// restarts that lab's node, also when that lab is stopped and another one
// runs by the time the user submits. Before any lab is known it runs
// nothing, since the CLI would pick the lab.
func TestRestartOnAVersionKeepsTheLabItOpenedOn(t *testing.T) {
	m := emptyModel(t)
	feed(t, m, loadNodes, "node_list_stopped.json")
	cmd := press(m, "R")
	if m.form == nil || m.form.spec.title != "Restart on a version" {
		t.Fatalf("R on a node: overlay %v, want the restart form", m.overlay)
	}
	drive(t, m, cmd, func() bool { return formLoaded(m) })
	if press(m, "enter"); len(m.running) != 0 {
		t.Errorf("ran %q before any lab was known", m.running[0].cmd)
	}
	press(m, "esc")

	feedLabs(t, m, `[{"name":"one","running":false}]`)
	cmd = press(m, "R")
	if m.form == nil || m.form.spec.title != "Restart on a version" {
		t.Fatalf("R on a node of one: overlay %v, want the restart form", m.overlay)
	}
	drive(t, m, cmd, func() bool { return formLoaded(m) })
	var versions []string
	for _, o := range m.form.fields[1].opts {
		versions = append(versions, o.value)
	}
	if got := strings.Join(versions, " "); got != "2.0.0 1.0.0" {
		t.Errorf("versions %q, want the ones of one: 2.0.0 1.0.0", got)
	}

	// two is created and starts before the user submits.
	feedLabs(t, m, `[{"name":"one","running":false},{"name":"two","running":true}]`)
	showStatus(m, "two")
	const want = "forklab node restart 0 --binary 2.0.0 --lab one --json"
	if v := ansi.Strip(m.render()); !strings.Contains(v, "$ "+want) {
		t.Errorf("restart form does not show the lab it restarts:\n%s", v)
	}
	if msg := runAction(t, m, press(m, "enter")); msg.res.Cmd.String() != want {
		t.Fatalf("restart ran %q, want %q", msg.res.Cmd, want)
	}
}

// A node command asked for while its lab starts waits for the lab up: run
// at once, a stop ends the node's process and the lab up reports a failed
// start. Once the lab is up the waiting commands run one at a time, in the
// order they were asked for. They are dropped with the reason when the lab
// up failed. A quit drops them too.
func TestNodeCommandsWaitForLabUp(t *testing.T) {
	const stop, start = "forklab node stop 0 --lab demo --json", "forklab node start 1 --lab demo --json"
	up := Command{"lab", "up", "demo"}
	starting := func() *Model {
		m := loadedModel(t, buildTheme("ansi", true))
		m.run = fixtureRunner()
		m.w, m.h = 120, 40
		m.actionSeq = 1
		m.running = []runningCmd{{id: 1, cmd: up, at: time.Now()}}
		if cmd := press(m, "s", "enter", "j", "S"); cmd != nil || len(m.running) != 1 {
			t.Fatalf("node commands did not wait for lab up: %d commands running", len(m.running))
		}
		if line := ansi.Strip(m.statusLine()); !strings.Contains(line, "2 queued") {
			t.Fatalf("status line = %q", line)
		}
		return m
	}

	m := starting()
	_, cmd := m.Update(actionMsg{id: 1, res: Result{Cmd: up}})
	if line := ansi.Strip(m.statusLine()); len(m.running) != 1 || !strings.Contains(line, stop) || !strings.Contains(line, "1 queued") {
		t.Fatalf("after lab up: %d commands running, status line %q", len(m.running), line)
	}
	if msg := runAction(t, m, cmd); msg.res.Err != nil || msg.res.Cmd.String() != stop {
		t.Fatalf("after lab up ran %+v, want %s", msg.res, stop)
	}
	if len(m.running) != 1 || m.running[0].cmd.String() != start {
		t.Fatalf("after the stop: running %+v, want %s", m.running, start)
	}

	m = starting()
	m.Update(actionMsg{id: 1, res: Result{Cmd: up, Err: errors.New("lab demo: node1: process exited (exit 1)")}})
	if len(m.running) != 0 || m.last.Cmd.String() != start {
		t.Fatalf("after a failed lab up: %d commands running, last %s", len(m.running), m.last.Cmd)
	}
	if line := ansi.Strip(m.statusLine()); !strings.Contains(line, "not run because lab up failed: lab demo: node1: process exited") {
		t.Fatalf("status line = %q", line)
	}

	m = starting()
	press(m, "q")
	if line := ansi.Strip(m.statusLine()); strings.Contains(line, "queued") {
		t.Fatalf("status line after q = %q", line)
	}
	_, cmd = m.Update(actionMsg{id: 1, res: Result{Cmd: up}})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("finished lab up did not quit")
	}

	// A typed lab up with a flag before the name names no lab to wait for.
	m = emptyModel(t)
	m.running = []runningCmd{{id: 1, cmd: Command{"lab", "up", "--timeout", "5m", "demo"}}}
	if m.runRaw([]string{"node", "stop", "0"}); len(m.running) != 2 || m.running[1].cmd.String() != "forklab node stop 0 --json" {
		t.Fatalf("node stop during a lab up with its flags first: running %+v, queued %+v", m.running, m.queued)
	}
}
