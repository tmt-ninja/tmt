package ops

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// What an in-place reload carries across (board/resume.rs, app/carry.rs):
// this session's view, written for the pid that execs and read back by the
// process it becomes. Selection is an identity looked up in whatever the
// new process loads; a row that is gone falls back to the usual start.

const (
	resumeVersion = 3
	resumeFreshMS = 60_000
	// Room for several long Talk drafts; more than this holds the reload.
	resumeMaxBytes = 1024 * 1024
	// boardAllTab is tabs.rs ALL: the home view's tab name.
	boardAllTab = "@all"
)

type boardResume struct {
	tab, layer     string
	controls       *viewControls
	shell          OpsTab
	squadsExpanded []string
	poolExpanded   bool
	visibility     OpsVisibility
	selected       *OpsTarget
	focus          int
	follow         bool
	scrolls        []paneOffset
	search         string
	drafts         map[draftKey]composerDraft
	// terminalSettings are the terminal's modes from before the board.
	terminalSettings string
	typing           *carriedTyping
	// chats are the places in the chats that the person read further up;
	// onlyUs is the filter, which decides the rows around them.
	chats  []savedPlace
	onlyUs bool
}

func resumePath(directory string, pid int) string {
	return filepath.Join(directory, "resume-"+strconv.Itoa(pid)+".json")
}

func (r *boardResume) write(directory string, pid int, nowMS uint64) error {
	var controls, selected any
	if r.controls != nil {
		controls = r.controls.json()
	}
	if r.selected != nil {
		selected = targetJSON(*r.selected)
	}
	shell := "agents"
	if r.shell == TabActivity {
		shell = "activity"
	}
	scrolls := []any{}
	for _, each := range r.scrolls {
		scrolls = append(scrolls, []any{each.pane.Title(), uint64(each.offset)})
	}
	var typing any
	if r.typing != nil {
		typing = Obj("framed", r.typing.framed, "terminal", r.typing.terminal)
	}
	document := Obj("version", uint64(resumeVersion), "pid", uint64(pid), "writtenAtMs", nowMS, "tab", r.tab, "view", r.layer,
		"controls", controls, "shell", shell, "squadsExpanded", stringsJSON(r.squadsExpanded), "poolExpanded", r.poolExpanded,
		"scope", stringsJSON(r.visibility.Scope), "revealHidden", r.visibility.RevealHidden, "selected", selected,
		"focus", uint64(r.focus), "follow", r.follow, "scrolls", scrolls, "expanded", []any{}, "search", r.search, "drafts", draftsJSON(r.drafts), "terminalSettings", r.terminalSettings, "typing", typing,
		"onlyUs", r.onlyUs, "chatPlaces", placesJSON(r.chats))
	raw := []byte(Encode(document))
	if len(raw) > resumeMaxBytes {
		return errors.New("The board's state is too large to carry.")
	}
	return cacheReplace(resumePath(directory, pid), raw)
}

func stringsJSON(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// takeResume reads and removes the state a reload left for pid.
func takeResume(directory string, pid int, nowMS uint64) *boardResume {
	path := resumePath(directory, pid)
	raw, ok := readRegular(path, resumeMaxBytes)
	_ = os.Remove(path)
	if !ok {
		return nil
	}
	document, err := Decode(raw)
	if err != nil {
		return nil
	}
	return decodeResume(document, pid, nowMS)
}

func roomIDs(value any) ([]string, bool) {
	items, ok := Arr(value)
	if !ok {
		return nil, false
	}
	ids := []string{}
	for _, item := range items {
		id, ok := Str(item)
		if !ok || !uuidLike(id) {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

func decodeResume(document any, pid int, nowMS uint64) *boardResume {
	object, ok := document.(*Object)
	if !ok {
		return nil
	}
	version, versionOK := U64(object.Get("version"))
	owner, ownerOK := U64(object.Get("pid"))
	written, writtenOK := U64(object.Get("writtenAtMs"))
	if !versionOK || version != resumeVersion || !ownerOK || owner != uint64(pid) || !writtenOK || satSub64(nowMS, written) > resumeFreshMS {
		return nil
	}
	resume := &boardResume{}
	if resume.tab, ok = Str(object.Get("tab")); !ok {
		return nil
	}
	if object.Has("view") {
		layer, ok := Str(object.Get("view"))
		if !ok || viewLayerName(layer) != nil {
			return nil
		}
		resume.layer = layer
	}
	if object.Has("controls") && object.Get("controls") != nil {
		if resume.controls = decodeViewControls(object.Get("controls")); resume.controls == nil {
			return nil
		}
	}
	switch shell, _ := Str(object.Get("shell")); shell {
	case "overview", "agents", "work", "digest", "orchestration":
		resume.shell = TabAgents
	case "activity":
		resume.shell = TabActivity
	default:
		return nil
	}
	if resume.squadsExpanded, ok = roomIDs(object.Get("squadsExpanded")); !ok {
		return nil
	}
	if resume.poolExpanded, ok = object.Get("poolExpanded").(bool); !ok {
		return nil
	}
	if object.Has("scope") {
		if resume.visibility.Scope, ok = roomIDs(object.Get("scope")); !ok {
			return nil
		}
		if len(resume.visibility.Scope) == 0 {
			resume.visibility.Scope = nil
		}
	}
	if object.Has("revealHidden") {
		if resume.visibility.RevealHidden, ok = object.Get("revealHidden").(bool); !ok {
			return nil
		}
	}
	switch selected := object.Get("selected"); {
	case selected == nil:
	default:
		kind, _ := Str(Path(selected, "kind"))
		if kind == "member" || kind == "lead" {
			// A squad tab's row; the home board starts from its usual selection.
			if !legacyRowValid(selected, kind) {
				return nil
			}
			break
		}
		target, ok := targetFrom(selected)
		if !ok {
			return nil
		}
		resume.selected = &target
	}
	focus, ok := U64(object.Get("focus"))
	if !ok {
		return nil
	}
	resume.focus = int(min(focus, 1<<31))
	if resume.follow, ok = object.Get("follow").(bool); !ok {
		return nil
	}
	if resume.scrolls, ok = decodeResumeScrolls(object.Get("scrolls")); !ok {
		return nil
	}
	if _, ok := Arr(object.Get("expanded")); !ok {
		return nil
	}
	if resume.search, ok = Str(object.Get("search")); !ok {
		return nil
	}
	resume.terminalSettings, _ = Str(object.Get("terminalSettings"))
	resume.onlyUs, _ = Bool(object.Get("onlyUs"))
	if object.Has("chatPlaces") {
		if resume.chats, ok = decodePlaces(object.Get("chatPlaces")); !ok {
			return nil
		}
	}
	if value := object.Get("typing"); value != nil {
		in := carriedFields{value: value}
		resume.typing = &carriedTyping{framed: in.flag("framed"), terminal: in.text("terminal")}
		if in.bad {
			return nil
		}
	}
	if object.Has("drafts") {
		if resume.drafts, ok = decodeDrafts(object.Get("drafts")); !ok {
			return nil
		}
	}
	return resume
}

// legacyRowValid is row_from for a squad tab's member or lead row.
func legacyRowValid(value any, kind string) bool {
	for _, key := range []string{"tab", "squad", "id"} {
		if _, ok := Str(Path(value, key)); !ok {
			return false
		}
	}
	if kind == "member" {
		_, ok := U64(Path(value, "section"))
		return ok
	}
	return true
}

// decodeResumeScrolls takes any number of known panes, as resume.rs does.
func decodeResumeScrolls(value any) ([]paneOffset, bool) {
	rows, ok := Arr(value)
	if !ok {
		return nil, false
	}
	var out []paneOffset
	for _, row := range rows {
		pair, ok := Arr(row)
		if !ok || len(pair) < 2 {
			return nil, false
		}
		pane, paneOK := parsePane(pair[0])
		offset, offsetOK := U64(pair[1])
		if !paneOK || !offsetOK {
			return nil, false
		}
		out = append(out, paneOffset{pane, int(offset)})
	}
	return out, true
}

// resume is the state a reload carries; nil before the home view is shown.
func (a *boardApp) resume(ratios map[string]uint16, ratioOrder []string, layer string) *boardResume {
	if a.view == nil {
		return nil
	}
	var selected *OpsTarget
	if a.workspace.Selected != nil {
		target := *a.workspace.Selected
		selected = &target
	}
	var expanded []string
	if snapshot := a.snapshot(); snapshot != nil {
		for _, squad := range snapshot.Roster.Squads {
			if a.workspace.Expanded[squad.RoomID] {
				expanded = append(expanded, squad.RoomID)
			}
		}
	}
	typing, _ := a.typingCarried()
	return &boardResume{tab: boardAllTab, layer: layer, controls: a.controlsNow(ratios, ratioOrder), shell: a.tab,
		squadsExpanded: expanded, poolExpanded: a.workspace.PoolExpanded,
		visibility: OpsVisibility{Scope: append([]string(nil), a.workspace.Visibility.Scope...), RevealHidden: a.workspace.Visibility.RevealHidden},
		selected:   selected, focus: a.focus, follow: a.follow, scrolls: a.scrollList(), drafts: a.composer.drafts, typing: typing, chats: a.conversation.places(), onlyUs: a.onlyUs}
}

// restorePending puts a carried state back once the home view exists.
func (a *boardApp) restorePending() {
	r := a.pendingResume
	if r == nil || a.view == nil || a.loading || r.tab != boardAllTab {
		return
	}
	a.pendingResume = nil
	if r.controls != nil {
		a.applyControls(r.controls)
	}
	a.tab = r.shell
	a.workspace.Expanded = map[string]bool{}
	for _, id := range r.squadsExpanded {
		a.workspace.Expanded[id] = true
	}
	a.workspace.PoolExpanded = r.poolExpanded
	a.focus = min(r.focus, len(focusPanes)-1)
	for _, each := range r.scrolls {
		a.scrolls[each.pane] = each.offset
	}
	a.follow = r.follow
	a.onlyUs = r.onlyUs
	a.conversation.restorePlaces(r.chats)
	if len(r.drafts) > 0 {
		a.composer.drafts = r.drafts
	}
	if r.selected != nil && a.present(&a.snapshot().Roster, *r.selected) {
		target := *r.selected
		a.workspace.Selected = &target
	}
}

// reloadBusy: the board waits for an answer that only this process can take.
func (a *boardApp) reloadBusy() bool {
	return a.view == nil || a.loading || a.pendingResume != nil || a.pendingTyping != nil || a.inFlight > 0 ||
		a.recovery != nil && a.recovery.pending != ""
}

// reloadLoses names what a reload cannot carry: every kept text but the
// Talk drafts, and those too once they could not be written.
func (a *boardApp) reloadLoses(held boardHeld) []string {
	if a.reload.uncarried || a.reload.older {
		return append(held.messages, held.unsent...)
	}
	return held.unsent
}

// reloadBlocked: replacing the process now would lose something held or
// awaited (app/carry.rs reload_blocked).
func (a *boardApp) reloadBlocked() bool {
	held := a.held()
	return a.reloadBusy() || held.terminal || held.open || len(a.reloadLoses(held)) > 0 && !a.reload.now
}

// reloadWaiting says that a due reload is held back, and what lets it go;
// "" when nothing holds it.
func (a *boardApp) reloadWaiting() string {
	if !a.reload.pending() || !a.reloadBlocked() {
		return ""
	}
	held := a.held()
	switch {
	case held.terminal:
		return reloadWaiting + " · leave the terminal"
	case held.open:
		return reloadWaiting + " · finish or Esc"
	}
	loses := a.reloadLoses(held)
	if len(loses) == 0 {
		return reloadWaiting
	}
	more := ""
	if len(loses) > 1 {
		more = " and " + itoa(len(loses)-1) + " more"
	}
	waiting := reloadWaiting + " · " + strings.TrimRight(fit(loses[0], reloadNameWidth-len(more)), " ") + more
	if a.goToAvailable() {
		waiting += " · ^P Reload now"
	}
	return waiting
}

// reloadNameWidth leaves the way to reload in view at 80 columns.
const reloadNameWidth = 40

// reloadNow is Go to's Reload now: it asks once when text would be lost.
func (a *boardApp) reloadNow() {
	unsent := a.reloadLoses(a.held())
	if len(unsent) == 0 {
		a.reload.now = true
		return
	}
	lines := []string{"The new tmt-ops starts without these:"}
	for i, name := range unsent {
		if i == 5 && len(unsent) > 6 {
			lines = append(lines, "  and "+itoa(len(unsent)-i)+" more")
			break
		}
		lines = append(lines, "  "+name)
	}
	a.confirmWith("Reload the board now?", lines, "Reload now", false, func(a *boardApp) { a.reload.now = true })
}
