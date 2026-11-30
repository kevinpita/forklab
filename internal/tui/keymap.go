package tui

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// action names what a key does. One catalog of bindings drives key
// dispatch, the footer, the help overlay, the palette, and the command
// preview, so none of them can drift from what a key really does.
type action int

const (
	actNone action = iota
	actQuit
	actHelp
	actPalette
	actCommandLine
	actPreview
	actRefresh
	actTheme
	actGoNodes
	actGoConsensus
	actGoProposals
	actGoUpgrades
	actGoAccounts
	actGoLabs
	actGoProfiles
	actGoBinaries
	actNextPanel
	actPrevPanel
	actFocusMain
	actFocusList
	actUp
	actDown
	actTop
	actBottom
	actPageUp
	actPageDown
	actFollow
	actWrap
	actNodeStop
	actNodeStart
	actNodeKill
	actNodeRestart
	actLabUp
	actLabDown
	actClose
	actConfirm
	actOverlayUp
	actOverlayDown
	actRun
	actFirstLab
	actStartLab
	actVersion
	actExec
	actRunbook
	actRunbookValidate
	actRunbookEditor
	actRunbookOpen
	actRunbookUp
	actRunbookDown
	actRunbookAdd
	actRunbookEdit
	actRunbookRemove
	actRunbookMoveUp
	actRunbookMoveDown
	actRunbookVariable
	actRunbookSave
	actRunbookBuilderRun
	actRunbookShow
	actPause
	actResume
	actStore
	actLabNew
	actLabReset
	actLabDelete
	actLabMnemonics
	actCheckpointSave
	actCheckpointList
	actCheckpointRestore
	actCheckpointDelete
	actLabShow
	actNodeRestartOn
	actUpgradeSchedule
	actUpgradeRecover
	actUpgradeCancel
	actSend
	actProposalNew
	actProposalVote
	actProposalExport
	actProposalClone
	actProposalDraft
	actProposalSubmitFile
	actProfileNew
	actProfileImport
	actProfileEdit
	actProfileDelete
	actProfileValidate
	actBinaryFetch
	actBinaryBuild
	actFormNext
	actFormPrev
	actFormSubmit
	actFormLeft
	actFormRight
	actFormUp
	actFormDown
)

// scope is where a binding applies. Overlays own the keyboard while open;
// otherwise the focused panel's scope wins over the focus scope, which wins
// over global.
type scope int

const (
	scopeGlobal scope = iota
	scopeList
	scopeMain
	scopeNodes
	scopeLabs
	scopeProposals
	scopeUpgrades
	scopeAccounts
	scopeProfiles
	scopeBinaries
	scopeHelp
	scopePalette
	scopePreview
	scopeConfirm
	scopeForm
	scopeRunbook
)

var scopeTitles = map[scope]string{
	scopeGlobal: "Global", scopeList: "Panel list", scopeMain: "Main pane", scopeHelp: "Help", scopePalette: "Palette",
	scopePreview: "Command preview", scopeConfirm: "Confirm", scopeForm: "Form", scopeRunbook: "Runbook builder",
}

type binding struct {
	id    action
	keys  []string
	scope scope
	name  string
	// hint is the footer label; footer is its rank there, 0 hides it.
	hint   string
	footer int
	// chord is the footer's key label when the first key reads badly there.
	chord string
	// palette lists the binding in the Ctrl+K palette.
	palette bool
	when    func(*Model) bool
	// cmd is the forklab command the binding runs. A binding has a cmd or a
	// handler, never both.
	cmd func(*Model) Command
	// confirm asks before running cmd; danger colors the prompt red.
	confirm string
	danger  bool
	// show puts cmd's result in the main pane.
	show bool
	// form opens a form that builds the command instead.
	form func(*Model) *formSpec
}

func bind(id action, sc scope, name string, keys ...string) binding {
	return binding{id: id, keys: keys, scope: sc, name: name}
}

func (b binding) foot(rank int, hint string) binding {
	b.footer, b.hint = rank, hint
	return b
}

func (b binding) shown(chord string) binding {
	b.chord = chord
	return b
}

// footerKey is the key label the footer shows.
func (b binding) footerKey() string {
	if b.chord != "" {
		return b.chord
	}
	return keyLabel(b.keys[:1])
}

func (b binding) pal() binding {
	b.palette = true
	return b
}

func (b binding) onlyIf(fn func(*Model) bool) binding {
	b.when = fn
	return b
}

func (b binding) runs(fn func(*Model) Command, confirm string, danger bool) binding {
	b.cmd, b.confirm, b.danger = fn, confirm, danger
	b.palette = true
	return b
}

func (b binding) shows() binding {
	b.show = true
	return b
}

func (b binding) opens(fn func(*Model) *formSpec) binding {
	b.form, b.palette = fn, true
	return b
}

// enabled also needs a confirm's command to name its lab, which it cannot
// before the panels know which lab they show.
func (b binding) enabled(m *Model) bool {
	return (b.when == nil || b.when(m)) && (b.confirm == "" || scoped(b.command(m)))
}

// command is what the binding runs now; a form's shows its defaults with
// the fields still to fill in capitals, on the lab the form would bind to.
// A confirm's command names the lab the panels show even when it is the
// only one running: the CLI's default may be another lab by the time the
// user answers.
func (b binding) command(m *Model) Command {
	switch {
	case b.form != nil:
		f := newForm(m.th, 0, b.form(m))
		f.lab = m.formLab()
		return f.command()
	case b.confirm != "":
		return withLab(b.cmd(m), m.shownLab())
	}
	return m.forLab(b.cmd(m))
}

var catalog = []binding{
	bind(actQuit, scopeGlobal, "Quit", "q", "ctrl+c").foot(90, "quit"),
	bind(actHelp, scopeGlobal, "Help for this panel", "?").foot(80, "help").pal(),
	bind(actPalette, scopeGlobal, "Command palette", "ctrl+k").foot(70, "palette"),
	bind(actCommandLine, scopeGlobal, "Run a forklab command", ":").foot(71, "cmd").pal(),
	bind(actPreview, scopeGlobal, "Command preview", "c").foot(60, "preview").pal(),
	bind(actRefresh, scopeGlobal, "Refresh", "ctrl+r").pal(),
	bind(actTheme, scopeGlobal, "Next theme", "T").pal(),
	bind(actGoNodes, scopeGlobal, "Go to Nodes", "1").pal(),
	bind(actGoConsensus, scopeGlobal, "Go to Consensus", "2").pal(),
	bind(actGoProposals, scopeGlobal, "Go to Proposals", "3").pal(),
	bind(actGoUpgrades, scopeGlobal, "Go to Upgrades", "4").pal(),
	bind(actGoAccounts, scopeGlobal, "Go to Accounts", "5").pal(),
	bind(actGoLabs, scopeGlobal, "Go to Labs", "6").pal(),
	bind(actGoProfiles, scopeGlobal, "Go to Profiles", "7").pal(),
	bind(actGoBinaries, scopeGlobal, "Go to Binaries", "8").pal(),
	bind(actFirstLab, scopeGlobal, "Create your first lab", "n").foot(5, "new lab").onlyIf(noLabs).
		opens(func(m *Model) *formSpec { return labCreateSpec(m, true) }),
	bind(actStartLab, scopeGlobal, "Start the lab", "u").foot(6, "start lab").onlyIf(labIdle).
		runs(labCmd("up"), "", false),
	bind(actRunbookEditor, scopeGlobal, "Open the runbook builder", "ctrl+e").pal(),
	bind(actRunbook, scopeGlobal, "Run a runbook", "ctrl+t").onlyIf(hasLab).opens(runbookSpec("run")),
	bind(actRunbookShow, scopeGlobal, "Show a runbook", "ctrl+o").opens(runbookSpec("show")),
	bind(actRunbookValidate, scopeGlobal, "Validate a runbook", "ctrl+v").opens(runbookSpec("validate")),
	bind(actPause, scopeGlobal, "Pause at a committed height", "ctrl+p").onlyIf(hasLab).opens(pauseSpec),
	bind(actResume, scopeGlobal, "Resume a paused chain", "ctrl+s").onlyIf(hasLab).runs(labCmd("resume"), "", false),
	bind(actStore, scopeGlobal, "Inspect raw store bytes", "ctrl+b").onlyIf((*Model).chainUp).opens(storeSpec),
	bind(actExec, scopeGlobal, "Run a chain binary command", "x").onlyIf((*Model).chainUp).opens(execSpec),
	bind(actVersion, scopeGlobal, "Show the forklab version", "V").runs(func(*Model) Command { return Command{"version"} }, "", false).shows(),
	bind(actNextPanel, scopeGlobal, "Next panel", "tab"),
	bind(actPrevPanel, scopeGlobal, "Previous panel", "shift+tab"),

	bind(actUp, scopeList, "Up", "k", "up"),
	bind(actDown, scopeList, "Down", "j", "down"),
	bind(actTop, scopeList, "First", "g", "home"),
	bind(actBottom, scopeList, "Last", "G", "end"),
	bind(actFocusMain, scopeList, "Focus the main pane", "enter", "right").foot(50, "focus"),

	bind(actUp, scopeMain, "Scroll up", "k", "up"),
	bind(actDown, scopeMain, "Scroll down", "j", "down"),
	bind(actTop, scopeMain, "Top", "g", "home"),
	bind(actBottom, scopeMain, "Bottom", "G", "end"),
	bind(actPageUp, scopeMain, "Page up", "pgup", "ctrl+u"),
	bind(actPageDown, scopeMain, "Page down", "pgdown", "ctrl+d"),
	bind(actFocusList, scopeMain, "Back to the panel list", "esc", "left").foot(50, "back"),

	bind(actFollow, scopeNodes, "Follow logs", "l").foot(15, "follow").pal().onlyIf(hasNode),
	bind(actWrap, scopeNodes, "Wrap log lines", "w").foot(16, "wrap").pal().onlyIf(hasNode),
	bind(actNodeStop, scopeNodes, "Stop node", "s").foot(10, "stop").onlyIf(nodeRunning).
		runs(nodeCmd("stop"), "Stop %s? It gets SIGTERM.", false),
	bind(actNodeStart, scopeNodes, "Start node", "S").foot(11, "start").onlyIf(nodeDown).
		runs(nodeCmd("start"), "", false),
	bind(actNodeKill, scopeNodes, "Kill node", "K").foot(12, "kill").onlyIf(nodeRunning).
		runs(nodeCmd("kill"), "Kill %s with SIGKILL? This simulates a crash.", true),
	bind(actNodeRestart, scopeNodes, "Restart node", "r").foot(13, "restart").onlyIf(hasNode).
		runs(nodeCmd("restart"), "Restart %s?", false),
	bind(actNodeRestartOn, scopeNodes, "Restart node on a version", "R").foot(14, "on version").onlyIf(hasNode).opens(nodeRestartSpec),

	bind(actLabUp, scopeLabs, "Start lab", "u").foot(10, "up").onlyIf(labCanStart).
		runs(labCmd("up"), "Start lab %s?", false),
	bind(actLabDown, scopeLabs, "Stop lab", "d").foot(11, "down").onlyIf(labRunning).
		runs(labCmd("down"), "Stop lab %s and all its nodes?", true),
	bind(actLabShow, scopeLabs, "Show this lab in the chain panels", "f").foot(16, "chain panels").pal().onlyIf(labNotShown),
	bind(actLabNew, scopeLabs, "New lab", "n").foot(12, "new").onlyIf(hasLabs).
		opens(func(m *Model) *formSpec { return labCreateSpec(m, false) }),
	bind(actLabReset, scopeLabs, "Reset lab", "R").foot(13, "reset").onlyIf(hasLab).
		runs(labForce("reset"), "Reset %s? Every node's chain data is wiped and the chain replays from genesis.", true),
	bind(actLabDelete, scopeLabs, "Delete lab", "D").foot(14, "delete").onlyIf(hasLab).
		runs(labForce("delete"), "Delete lab %s and everything in its directory? A running lab is stopped first.", true),
	bind(actLabMnemonics, scopeLabs, "Show keys and mnemonics", "m").foot(15, "mnemonics").onlyIf(hasLab).
		runs(func(m *Model) Command { return append(labCmd("show")(m), "--show-mnemonics") }, "", false).shows(),
	bind(actCheckpointSave, scopeLabs, "Save checkpoint", "s").foot(16, "checkpoint").onlyIf(hasLab).opens(checkpointSaveSpec),
	bind(actCheckpointRestore, scopeLabs, "Restore checkpoint", "r").foot(17, "restore").onlyIf(hasLab).opens(checkpointSpec("restore")),
	bind(actCheckpointList, scopeLabs, "List checkpoints", "C").onlyIf(hasLab).
		runs(func(m *Model) Command { l, _ := m.selectedLab(); return Command{"lab", "checkpoint", "list", l.Name} }, "", false).shows(),
	bind(actCheckpointDelete, scopeLabs, "Delete checkpoint", "X").onlyIf(hasLab).opens(checkpointSpec("delete")),

	bind(actProposalNew, scopeProposals, "New proposal", "n").foot(10, "new").onlyIf((*Model).chainUp).opens(govSubmitSpec),
	bind(actProposalExport, scopeProposals, "Export proposal record", "s").foot(12, "export").onlyIf(hasProposal).opens(proposalExportSpec),
	bind(actProposalClone, scopeProposals, "Clone proposal into draft", "C").foot(13, "clone").onlyIf(hasProposal),
	bind(actProposalDraft, scopeProposals, "Reopen proposal draft", "E").foot(14, "draft").onlyIf(func(m *Model) bool { return m.proposalDraft != nil }),
	bind(actProposalSubmitFile, scopeProposals, "Submit saved proposal file", "S").onlyIf((*Model).chainUp).opens(proposalSubmitFileSpec),
	bind(actProposalVote, scopeProposals, "Vote", "v").foot(11, "vote").onlyIf(hasProposal).opens(govVoteSpec),

	bind(actUpgradeRecover, scopeGlobal, "Recover upgrade", "U").foot(9, "recover upgrade").pal().onlyIf(canRecoverUpgrade).opens(upgradeRecoverySpec),
	bind(actUpgradeSchedule, scopeUpgrades, "Schedule an upgrade", "u").foot(10, "schedule").onlyIf((*Model).chainUp).opens(upgradeScheduleSpec),
	bind(actUpgradeCancel, scopeUpgrades, "Cancel the upgrade", "X").foot(11, "cancel").onlyIf(hasPlan).
		runs(func(*Model) Command { return Command{"upgrade", "cancel"} }, "Cancel upgrade %s through governance?", true),

	bind(actSend, scopeAccounts, "Send tokens", "s").foot(10, "send").onlyIf((*Model).chainUp).opens(sendSpec),

	bind(actProfileNew, scopeProfiles, "New profile", "n").foot(10, "new").opens(profileCreateSpec),
	bind(actProfileImport, scopeProfiles, "Import profile from the chain registry", "i").foot(14, "import").opens(profileImportSpec),
	bind(actProfileEdit, scopeProfiles, "Edit profile", "e").foot(11, "edit").onlyIf(profileShown).opens(profileEditSpec),
	bind(actProfileValidate, scopeProfiles, "Validate profile", "v").foot(12, "validate").onlyIf(hasProfile).
		runs(profileCmd("validate"), "", false).shows(),
	bind(actProfileDelete, scopeProfiles, "Delete profile", "D").foot(13, "delete").onlyIf(userProfile).
		runs(profileCmd("delete"), "Delete profile %s?", true),

	bind(actBinaryFetch, scopeBinaries, "Fetch a binary", "f").foot(10, "fetch").opens(binarySpec("fetch")),
	bind(actBinaryBuild, scopeBinaries, "Build a binary from source", "b").foot(11, "build").opens(binarySpec("build")),

	bind(actRunbookAdd, scopeRunbook, "Add a step", "a").foot(10, "add").onlyIf(runbookIdle).
		opens(func(m *Model) *formSpec { return m.runbookStepSpec(-1) }),
	bind(actRunbookEdit, scopeRunbook, "Edit the selected step", "e", "enter").foot(11, "edit").onlyIf(runbookHasStep).
		opens(func(m *Model) *formSpec { return m.runbookStepSpec(m.runbook.Cursor) }),
	bind(actRunbookRemove, scopeRunbook, "Remove the selected step", "d").foot(12, "remove").onlyIf(runbookHasStep),
	bind(actRunbookMoveUp, scopeRunbook, "Move the selected step up", "K").foot(13, "reorder").shown("J/K").onlyIf(runbookHasStep),
	bind(actRunbookMoveDown, scopeRunbook, "Move the selected step down", "J").onlyIf(runbookHasStep),
	bind(actRunbookUp, scopeRunbook, "Select the previous step", "k", "up").onlyIf(runbookHasStep),
	bind(actRunbookDown, scopeRunbook, "Select the next step", "j", "down").onlyIf(runbookHasStep),
	bind(actRunbookVariable, scopeRunbook, "Add or update a variable", "v").foot(14, "variable").onlyIf(runbookIdle).
		opens(func(m *Model) *formSpec { return m.runbookVariableSpec() }),
	bind(actRunbookSave, scopeRunbook, "Save the runbook", "s").foot(15, "save").onlyIf(runbookIdle),
	bind(actRunbookBuilderRun, scopeRunbook, "Run the saved runbook", "r").foot(16, "run").onlyIf(runbookIdle),
	bind(actRunbookOpen, scopeRunbook, "Create or load another runbook", "o").foot(17, "open").onlyIf(runbookIdle).opens(runbookEditorSpec),
	bind(actClose, scopeRunbook, "Close and keep the draft", "esc", "ctrl+c").foot(20, "close"),
	bind(actHelp, scopeRunbook, "Help for the runbook builder", "?").foot(80, "help"),

	bind(actClose, scopeHelp, "Close", "esc", "?", "q", "ctrl+c").foot(10, "close"),
	bind(actUp, scopeHelp, "Scroll up", "k", "up"),
	bind(actDown, scopeHelp, "Scroll down", "j", "down"),

	bind(actClose, scopePalette, "Close", "esc", "ctrl+c").foot(20, "close"),
	bind(actRun, scopePalette, "Run", "enter").foot(10, "run"),
	bind(actOverlayUp, scopePalette, "Previous", "up", "ctrl+p").foot(11, "select").shown("↑↓"),
	bind(actOverlayDown, scopePalette, "Next", "down", "ctrl+n"),

	bind(actClose, scopePreview, "Close", "esc", "c", "q", "ctrl+c").foot(20, "close"),
	bind(actRun, scopePreview, "Run the selected command", "enter").foot(10, "run"),
	bind(actOverlayUp, scopePreview, "Previous", "k", "up").foot(11, "select").shown("↑↓"),
	bind(actOverlayDown, scopePreview, "Next", "j", "down"),

	bind(actConfirm, scopeConfirm, "Confirm", "enter", "y").foot(10, "confirm"),
	bind(actClose, scopeConfirm, "Cancel", "esc", "n", "q", "ctrl+c").foot(11, "cancel"),

	bind(actFormSubmit, scopeForm, "Run, or next step", "enter").foot(10, "run").onlyIf(formIdle),
	bind(actFormNext, scopeForm, "Next field", "tab").foot(11, "next").onlyIf(formIdle),
	bind(actFormPrev, scopeForm, "Previous field", "shift+tab").onlyIf(formIdle),
	bind(actFormLeft, scopeForm, "Previous choice", "left").onlyIf(formOnChoice),
	bind(actFormRight, scopeForm, "Next choice", "right", "space").onlyIf(formOnChoice),
	bind(actFormUp, scopeForm, "Previous choice or increase number", "up").foot(12, "choose").shown("↑↓").onlyIf(formOnAdjustable),
	bind(actFormDown, scopeForm, "Next choice or decrease number", "down").onlyIf(formOnAdjustable),
	bind(actClose, scopeForm, "Cancel, or keep a running command in the background", "esc", "ctrl+c").foot(20, "close"),
}

// labForce runs verb on the selected lab, with --force when the lab runs,
// so that the command brings it down first.
func labForce(verb string) func(*Model) Command {
	return func(m *Model) Command {
		c := labCmd(verb)(m)
		if l, _ := m.selectedLab(); l.Running {
			c = append(c, "--force")
		}
		return c
	}
}

func profileCmd(verb string) func(*Model) Command {
	return func(m *Model) Command {
		p, _ := m.selectedProfile()
		return Command{"profile", verb, p.Name}
	}
}

func hasLabs(m *Model) bool { return len(m.labs) > 0 }

func noLabs(m *Model) bool { return m.labPhase() == phaseNoLab }

func hasLab(m *Model) bool {
	_, ok := m.selectedLab()
	return ok
}

// labIdle is true when no lab runs and the selected one can start.
func labIdle(m *Model) bool { return m.labPhase() == phaseStopped && labCanStart(m) }

func hasProposal(m *Model) bool { return m.chainUp() && len(m.proposals) > 0 }

func hasPlan(m *Model) bool { return m.chainUp() && m.plan() != nil }

func hasProfile(m *Model) bool {
	_, ok := m.selectedProfile()
	return ok
}

func userProfile(m *Model) bool {
	p, ok := m.selectedProfile()
	return ok && p.Origin == "user"
}

// profileShown is true once the selected profile's document has loaded,
// since the edit form starts from it.
func profileShown(m *Model) bool {
	p, ok := m.selectedProfile()
	return ok && m.profile != nil && m.profile.Name == p.Name
}

func nodeCmd(verb string) func(*Model) Command {
	return func(m *Model) Command {
		n, _ := m.selectedNode()
		return Command{"node", verb, strconv.Itoa(n.Index)}
	}
}

func labCmd(verb string) func(*Model) Command {
	return func(m *Model) Command {
		l, _ := m.selectedLab()
		return Command{"lab", verb, l.Name}
	}
}

func hasNode(m *Model) bool {
	_, ok := m.selectedNode()
	return ok
}

func nodeRunning(m *Model) bool {
	n, ok := m.selectedNode()
	return ok && n.State == "running"
}

func nodeDown(m *Model) bool {
	n, ok := m.selectedNode()
	return ok && n.State != "running"
}

func labRunning(m *Model) bool {
	l, ok := m.selectedLab()
	return ok && l.Running
}

// labCanStart is true for a stopped lab, also while other labs run.
func labCanStart(m *Model) bool {
	l, ok := m.selectedLab()
	return ok && !l.Running
}

// labNotShown is true for a running lab that the chain panels do not
// follow, which takes more than one running lab.
func labNotShown(m *Model) bool {
	l, ok := m.selectedLab()
	return ok && l.Running && l.Name != m.streamLab
}

// scopes lists the active scopes, most specific first.
func (m *Model) scopes() []scope { return m.scopesWith(m.overlay) }

func (m *Model) scopesWith(o overlayKind) []scope {
	switch o {
	case overlayHelp:
		return []scope{scopeHelp}
	case overlayPalette:
		return []scope{scopePalette}
	case overlayPreview:
		return []scope{scopePreview}
	case overlayConfirm:
		return []scope{scopeConfirm}
	case overlayForm:
		return []scope{scopeForm}
	case overlayRunbook:
		return []scope{scopeRunbook}
	}
	var out []scope
	if s, ok := panels[m.panel].scope(); ok {
		out = append(out, s)
	}
	if m.focus == focusMain {
		out = append(out, scopeMain)
	} else {
		out = append(out, scopeList)
	}
	return append(out, scopeGlobal)
}

// match finds the binding key triggers now. A binding whose when is false
// does not match, so its key falls through to a broader scope.
func (m *Model) match(key string) (binding, bool) {
	for _, sc := range m.scopes() {
		for _, b := range catalog {
			if b.scope == sc && slices.Contains(b.keys, key) && b.enabled(m) {
				return b, true
			}
		}
	}
	return binding{}, false
}

// footerBindings are the enabled bindings of the active scopes that rank in
// the footer, in rank order. A binding whose key a more specific scope
// takes is left out, since the key does not reach it.
func (m *Model) footerBindings() []binding {
	var out []binding
	for _, sc := range m.scopes() {
		for _, b := range catalog {
			if b.footer > 0 && b.scope == sc && b.enabled(m) {
				if match, _ := m.match(b.keys[0]); match.scope == sc && match.id == b.id {
					if b.id == actFormUp && m.form.focused().kind == fieldNumber {
						b.hint = "adjust"
					}
					if b.id == actFormSubmit && m.form.spec.stepped {
						b.hint = "next"
						if m.form.reviewing() {
							b.hint = "create lab"
						}
					}
					if b.id == actFormNext && m.form.spec.stepped && m.form.reviewing() {
						continue
					}
					out = append(out, b)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].footer < out[j].footer })
	return out
}

// helpGroups lists the bindings of the scopes that apply to the focused
// panel, most specific first, with each binding's enabled state.
func (m *Model) helpGroups() []helpGroup {
	scopes := []scope{scopeRunbook}
	if m.overlay != overlayRunbook && (m.overlay != overlayHelp || m.helpFrom != overlayRunbook) {
		scopes = nil
		if s, ok := panels[m.panel].scope(); ok {
			scopes = append(scopes, s)
		}
		scopes = append(scopes, scopeList, scopeMain, scopeGlobal)
	}
	var groups []helpGroup
	for _, sc := range scopes {
		g := helpGroup{title: scopeTitles[sc]}
		if p, ok := panelOf(sc); ok {
			g.title = panels[p].title
		}
		for _, b := range catalog {
			if b.scope == sc {
				g.rows = append(g.rows, helpRow{keys: keyLabel(b.keys), name: b.name, enabled: b.enabled(m)})
			}
		}
		groups = append(groups, g)
	}
	return groups
}

type helpGroup struct {
	title string
	rows  []helpRow
}

type helpRow struct {
	keys, name string
	enabled    bool
}

func keyLabel(keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		switch k {
		case "up":
			k = "↑"
		case "down":
			k = "↓"
		case "left":
			k = "←"
		case "right":
			k = "→"
		}
		out[i] = k
	}
	return strings.Join(out, " ")
}

// paletteEntries are every enabled palette action of every panel, the
// focused panel's first, so each action is reachable from anywhere.
func (m *Model) paletteEntries() []binding {
	order := []scope{}
	if s, ok := panels[m.panel].scope(); ok {
		order = append(order, s)
	}
	order = append(order, scopeGlobal)
	for _, p := range panels {
		if s, ok := p.scope(); ok && !slices.Contains(order, s) {
			order = append(order, s)
		}
	}
	var out []binding
	for _, sc := range order {
		for _, b := range catalog {
			if b.scope == sc && b.palette && b.enabled(m) {
				out = append(out, b)
			}
		}
	}
	return out
}

// activeCommands are the enabled command bindings the keyboard reaches now,
// outside any overlay.
func (m *Model) activeCommands() []binding {
	var out []binding
	for _, sc := range m.scopesWith(overlayNone) {
		for _, b := range catalog {
			if b.scope == sc && (b.cmd != nil || b.form != nil) && b.enabled(m) {
				out = append(out, b)
			}
		}
	}
	return out
}

// panelOf is the panel whose scope sc is.
func panelOf(sc scope) (panelID, bool) {
	for p, spec := range panels {
		if s, ok := spec.scope(); ok && s == sc {
			return panelID(p), true
		}
	}
	return 0, false
}

// handlers are the bindings that change the TUI itself rather than run a
// command. init fills it, since overlayRun dispatches through it.
var handlers map[action]func(*Model) tea.Cmd

func init() {
	handlers = map[action]func(*Model) tea.Cmd{
		actQuit:          (*Model).quit,
		actProposalClone: (*Model).cloneProposal,
		actProposalDraft: func(m *Model) tea.Cmd {
			m.openOverlay(overlayProposal)
			m.sizeProposalEditor()
			return m.proposalDraft.Input.Focus()
		},
		actHelp:              (*Model).openHelp,
		actPalette:           func(m *Model) tea.Cmd { m.openPalette(""); return nil },
		actCommandLine:       func(m *Model) tea.Cmd { m.openPalette("forklab "); return nil },
		actPreview:           func(m *Model) tea.Cmd { m.openOverlay(overlayPreview); return nil },
		actRefresh:           (*Model).refresh,
		actTheme:             func(m *Model) tea.Cmd { m.th = nextTheme(m.th); return nil },
		actGoNodes:           goPanel(panelNodes),
		actGoConsensus:       goPanel(panelConsensus),
		actGoProposals:       goPanel(panelProposals),
		actGoUpgrades:        goPanel(panelUpgrades),
		actGoAccounts:        goPanel(panelAccounts),
		actGoLabs:            goPanel(panelLabs),
		actGoProfiles:        goPanel(panelProfiles),
		actGoBinaries:        goPanel(panelBinaries),
		actNextPanel:         func(m *Model) tea.Cmd { return m.setPanel((m.panel + 1) % numPanels) },
		actPrevPanel:         func(m *Model) tea.Cmd { return m.setPanel((m.panel + numPanels - 1) % numPanels) },
		actFocusMain:         func(m *Model) tea.Cmd { m.focus = focusMain; return nil },
		actFocusList:         (*Model).back,
		actUp:                func(m *Model) tea.Cmd { return m.move(-1) },
		actDown:              func(m *Model) tea.Cmd { return m.move(1) },
		actTop:               func(m *Model) tea.Cmd { return m.move(-1 << 30) },
		actBottom:            func(m *Model) tea.Cmd { return m.move(1 << 30) },
		actPageUp:            func(m *Model) tea.Cmd { return m.move(-m.pageSize()) },
		actPageDown:          func(m *Model) tea.Cmd { return m.move(m.pageSize()) },
		actFollow:            (*Model).toggleFollow,
		actLabShow:           (*Model).showLab,
		actWrap:              func(m *Model) tea.Cmd { m.logs.wrap = !m.logs.wrap; return nil },
		actClose:             (*Model).closeOverlay,
		actConfirm:           (*Model).confirmRun,
		actOverlayUp:         func(m *Model) tea.Cmd { m.overlayMove(-1); return nil },
		actOverlayDown:       func(m *Model) tea.Cmd { m.overlayMove(1); return nil },
		actRun:               (*Model).overlayRun,
		actRunbookEditor:     (*Model).openRunbookEditor,
		actRunbookUp:         func(m *Model) tea.Cmd { m.runbook.move(-1); return nil },
		actRunbookDown:       func(m *Model) tea.Cmd { m.runbook.move(1); return nil },
		actRunbookRemove:     func(m *Model) tea.Cmd { m.runbook.remove(); return nil },
		actRunbookMoveUp:     func(m *Model) tea.Cmd { m.runbook.reorder(-1); return nil },
		actRunbookMoveDown:   func(m *Model) tea.Cmd { m.runbook.reorder(1); return nil },
		actRunbookSave:       (*Model).saveRunbook,
		actRunbookBuilderRun: (*Model).runRunbook,
		actFormSubmit:        (*Model).formSubmit,
		actFormNext:          (*Model).formNext,
		actFormPrev:          func(m *Model) tea.Cmd { m.form.back(); return m.syncForm() },
		actFormLeft:          func(m *Model) tea.Cmd { return m.formCycle(-1) },
		actFormRight:         func(m *Model) tea.Cmd { return m.formCycle(1) },
		actFormUp:            func(m *Model) tea.Cmd { return m.formCycle(-1) },
		actFormDown:          func(m *Model) tea.Cmd { return m.formCycle(1) },
	}
}

func goPanel(p panelID) func(*Model) tea.Cmd {
	return func(m *Model) tea.Cmd { return m.setPanel(p) }
}
