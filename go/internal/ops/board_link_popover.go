package ops

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Destination popovers (member_links/popover.rs) name the held target
// before any action. Web and mail links offer Open, Copy and Show full,
// plus Add to checklist in a conversation; local files offer Copy full
// path and Show full.

// popoverLine is the cells a popover line holds.
const popoverLine = 40

// urlOrigin is the address up to and including its host.
func urlOrigin(url string) string {
	after := 0
	if at := strings.Index(url, "://"); at >= 0 {
		after = at + 3
	}
	if end := strings.IndexAny(url[after:], "/?#"); end >= 0 {
		return url[:after+end]
	}
	return url
}

// textChunks cuts text into lines of at most width cells.
func textChunks(text string, width int) []string {
	lines := []string{""}
	used := 0
	for _, character := range text {
		size := clistyle.DisplayWidth(string(character))
		if used+size > width {
			lines = append(lines, "")
			used = 0
		}
		lines[len(lines)-1] += string(character)
		used += size
	}
	return lines
}

// linkTitle is a URL's last path segment, a bare host when it has none.
func linkTitle(url string) string {
	address := strings.TrimRight(strings.SplitN(strings.SplitN(url, "?", 2)[0], "#", 2)[0], "/")
	title := address
	if at := strings.LastIndex(address, "/"); at >= 0 && at+1 < len(address) {
		title = address[at+1:]
	}
	return singleLine(title)
}

// detectOpener is the opener this machine offers: open on macOS, wslview
// or cmd.exe under WSL, xdg-open with a display; none over SSH.
func detectOpener() []string {
	set := func(name string) bool { return invoke.Getenv(name) != "" }
	if set("SSH_CONNECTION") || set("SSH_TTY") {
		return nil
	}
	if runtime.GOOS == "darwin" {
		return []string{"open", "{url}"}
	}
	if runtime.GOOS == "linux" && set("WSL_DISTRO_NAME") {
		if onPath("wslview") {
			return []string{"wslview", "{url}"}
		}
		if onPath("cmd.exe") {
			return []string{"cmd.exe", "/c", "start", "", "{url}"}
		}
		return nil
	}
	if (set("DISPLAY") || set("WAYLAND_DISPLAY")) && onPath("xdg-open") {
		return []string{"xdg-open", "{url}"}
	}
	return nil
}

// linkOpener is the configured opener, else what this machine offers.
func (a *boardApp) linkOpener() []string {
	if a.opener != nil {
		return a.opener
	}
	return detectOpener()
}

func linkActions(url string, canOpen bool) []boardMenuEntry {
	shown := urlOrigin(url)
	if clistyle.DisplayWidth(shown) > popoverLine {
		shown = fit(shown, popoverLine)
	}
	entries := []boardMenuEntry{{label: shown, kind: choiceHeading}}
	if canOpen {
		entries = append(entries, boardMenuEntry{key: "o", label: "Open", kind: choiceLinkOpen, id: "link-open:" + url})
	} else {
		entries = append(entries, boardMenuEntry{key: "o", label: "Open (no browser here)", kind: choiceUnavailable, id: "unavailable:No browser here: copy the link"})
	}
	return append(entries, boardMenuEntry{key: "y", label: "Copy", kind: choiceLinkCopy, id: "link-copy:" + url},
		boardMenuEntry{key: "f", label: "Show full", kind: choiceLinkShow, id: "link-show:" + url})
}

// openURLLink opens a web link's popover; a link in a conversation can
// also go to the checklist.
func (a *boardApp) openURLLink(hit linkHit) {
	if hit.target.kind != linkURL {
		return
	}
	a.links.linkNote = nil
	if source, ok := a.noteSourceAt(tui.Position{X: hit.area.X, Y: hit.area.Y}); ok {
		url := hit.target.value
		note := &linkNote{url: url}
		if key := a.conversationChecklistKey(); key != nil {
			note.seed = &notesSeed{key: *key, actor: a.view.meID, kind: noteLink, title: notesLinkTitle(url), reference: url, source: source}
		}
		a.links.linkNote = note
	}
	a.linkPopover(hit.target.value, hit.area)
}

func (a *boardApp) linkEntries(url string, canOpen bool) []boardMenuEntry {
	entries := linkActions(url, canOpen)
	if note := a.links.linkNote; note != nil && note.url == url {
		entry := boardMenuEntry{key: "n", label: "Add to checklist", kind: choiceLinkNote, id: "link-note:" + url}
		if note.seed == nil {
			entry.kind, entry.id = choiceUnavailable, "unavailable:Select a squad member to add to checklist."
		}
		entries = append(entries, entry)
	}
	return entries
}

// linkPopover opens url's popover under anchor.
func (a *boardApp) linkPopover(url string, anchor tui.Rect) {
	canOpen := a.linkOpener() != nil
	entries := a.linkEntries(url, canOpen)
	if menuArea(a.screen, anchor, uint16(len(entries)+4)) == nil {
		a.say("Not enough room beside this link; resize to open its actions.")
		return
	}
	selected := 2
	if canOpen {
		selected = 1
	}
	a.links.popoverAnchor = anchor
	a.menu = &boardMenu{title: "Link", entries: entries, selected: selected, anchor: &anchor}
}

// filePopover opens a local file's popover under anchor.
func (a *boardApp) filePopover(path string, anchor tui.Rect) {
	entries := []boardMenuEntry{{label: fit(path, popoverLine), kind: choiceHeading},
		{key: "y", label: "Copy full path", kind: choiceFileCopy, id: "file-copy:" + path},
		{key: "f", label: "Show full", kind: choiceFileShow, id: "file-show:" + path}}
	if menuArea(a.screen, anchor, uint16(len(entries)+4)) == nil {
		a.say("Not enough room beside this file; resize to open its actions.")
		return
	}
	a.links.popoverAnchor = anchor
	a.menu = &boardMenu{title: "File", entries: entries, selected: 1, anchor: &anchor}
}

// showDestination lists the whole address, wrapped; Enter on any line
// copies it, Esc goes back to its popover.
func (a *boardApp) showDestination(target linkTarget, anchor tui.Rect) {
	var text, title, id string
	var kind menuChoiceKind
	switch target.kind {
	case linkURL:
		text, title, kind, id = target.value, "Full link", choiceLinkCopy, "link-copy:"+target.value
	case linkFile:
		text, title, kind, id = target.value, "Full path", choiceFileCopy, "file-copy:"+target.value
	case linkCommand:
		if target.command == nil {
			return
		}
		a.links.popoverCommand = target.command
		text, title, kind, id = target.command.text, "Full command", choiceCommandCopy, "command-copy:"+target.command.text
	default:
		return
	}
	var entries []boardMenuEntry
	for _, line := range textChunks(text, popoverLine) {
		entries = append(entries, boardMenuEntry{label: line, kind: kind, id: id})
	}
	if menuArea(a.screen, anchor, uint16(min(len(entries), 8)+4)) == nil {
		a.say("Not enough room beside this link; copy it instead.")
		return
	}
	a.links.popoverAnchor = anchor
	a.menu = &boardMenu{title: title, entries: entries, anchor: &anchor}
}

// destinationFullMenu is the target and anchor whose full view Esc
// returns to its popover.
func (a *boardApp) destinationFullMenu() (linkTarget, tui.Rect, bool) {
	menu := a.menu
	if menu == nil || menu.anchor == nil || len(menu.entries) == 0 {
		return linkTarget{}, tui.Rect{}, false
	}
	first := menu.entries[0]
	for _, entry := range menu.entries {
		if entry.kind != first.kind || entry.id != first.id {
			return linkTarget{}, tui.Rect{}, false
		}
	}
	switch first.kind {
	case choiceLinkCopy:
		return linkTarget{kind: linkURL, value: strings.TrimPrefix(first.id, "link-copy:")}, *menu.anchor, true
	case choiceFileCopy:
		return linkTarget{kind: linkFile, value: strings.TrimPrefix(first.id, "file-copy:")}, *menu.anchor, true
	case choiceCommandCopy:
		if command := a.links.popoverCommand; command != nil && command.text == strings.TrimPrefix(first.id, "command-copy:") {
			return linkTarget{kind: linkCommand, command: command}, *menu.anchor, true
		}
	}
	return linkTarget{}, tui.Rect{}, false
}

// onPath: an executable of this name is on PATH.
func onPath(program string) bool {
	for _, directory := range filepath.SplitList(invoke.Getenv("PATH")) {
		if info, err := os.Stat(filepath.Join(directory, program)); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// destinationChoice runs a popover entry; false for any other choice.
func (a *boardApp) destinationChoice(entry boardMenuEntry) bool {
	id := entry.id
	if a.memberLinkChoice(id) {
		return true
	}
	switch {
	case strings.HasPrefix(id, "command-form:"):
		identity, command, _ := strings.Cut(strings.TrimPrefix(id, "command-form:"), "\n")
		a.commandForm(identity, command)
	case id == "command-inline":
		if command := a.links.popoverCommand; command != nil {
			a.runTranscriptCommand(a.links.popoverTranscript, command.text, strings.Contains(command.text, "\n") || clistyle.DisplayWidth(command.shown) > popoverLine)
		}
	case strings.HasPrefix(id, "work-open:"):
		a.say("Opening Work pages is not available in this build yet; copy the reference instead.")
	case strings.HasPrefix(id, "unavailable:"):
		a.say(strings.TrimPrefix(id, "unavailable:"))
	case strings.HasPrefix(id, "checklist-item:"):
		parts := strings.Split(strings.TrimPrefix(id, "checklist-item:"), "\n")
		if len(parts) == 3 {
			a.openChecklistItem(checklistKey{parts[0], parts[1]}, ChecklistID(parts[2]))
		}
	case strings.HasPrefix(id, "link-note:"):
		if note := a.links.linkNote; note != nil && note.seed != nil && note.url == strings.TrimPrefix(id, "link-note:") {
			a.addToNotes(*note.seed)
		}
	case strings.HasPrefix(id, "link-open:"):
		a.openWebLink(strings.TrimPrefix(id, "link-open:"))
	case strings.HasPrefix(id, "link-copy:"):
		a.copyJob(strings.TrimPrefix(id, "link-copy:"), copyDestination)
	case strings.HasPrefix(id, "file-copy:"):
		a.copyJob(strings.TrimPrefix(id, "file-copy:"), copyDestination)
	case strings.HasPrefix(id, "command-copy:"):
		a.copyJob(strings.TrimPrefix(id, "command-copy:"), copyDestination)
	case id == "command-show" && a.links.popoverCommand != nil:
		a.showDestination(linkTarget{kind: linkCommand, command: a.links.popoverCommand}, a.links.popoverAnchor)
	case strings.HasPrefix(id, "link-show:"):
		a.showDestination(linkTarget{kind: linkURL, value: strings.TrimPrefix(id, "link-show:")}, a.links.popoverAnchor)
	case strings.HasPrefix(id, "file-show:"):
		a.showDestination(linkTarget{kind: linkFile, value: strings.TrimPrefix(id, "file-show:")}, a.links.popoverAnchor)
	default:
		return false
	}
	return true
}

// memberLinkTarget is identity's membership a link acts on: the selected
// one, else a shown row's, else its first (member_links.rs
// member_link_target). Never Common pool by invention.
func (a *boardApp) memberLinkTarget(identity string) *OpsTarget {
	snapshot := a.snapshot()
	if _, known := a.references.agents[identity]; a.references.err != nil || !known || snapshot == nil || !snapshot.Roster.complete() {
		return nil
	}
	same := func(target OpsTarget) bool {
		return target.Kind == TargetMember && target.Identity == identity && snapshot.Roster.contains(target)
	}
	if selected := a.workspace.Selected; selected != nil && same(*selected) {
		target := *selected
		return &target
	}
	for _, row := range a.rows() {
		if same(row.Target) {
			target := row.Target
			return &target
		}
	}
	for _, target := range sortedTargets(snapshot.Rows) {
		if same(target) {
			return &target
		}
	}
	return nil
}

// commandPopover names a transcript command, then offers Run, Copy and
// Show full (member_links/command_popover.rs).
func (a *boardApp) commandPopover(command shownCommand, anchor tui.Rect) {
	a.showCommandMenu(command, anchor, nil)
}

func (a *boardApp) showCommandMenu(command shownCommand, anchor tui.Rect, transcript *sessionKey) {
	var target *OpsTarget
	if owner := a.terminalsOwner(); owner != nil {
		target = a.memberLinkTarget(*owner)
	}
	var entries []boardMenuEntry
	for _, line := range strings.Split(command.shown, "\n") {
		for _, chunk := range textChunks(line, popoverLine) {
			entries = append(entries, boardMenuEntry{label: chunk, kind: choiceHeading})
		}
	}
	header := len(entries)
	if transcript != nil && header > 2 {
		entries = append(entries[:2], boardMenuEntry{label: "… Review full script before running", kind: choiceHeading})
		header = len(entries)
	}
	run := boardMenuEntry{label: "Run…", kind: choiceUnavailable, id: "unavailable:Run needs a member and one visible command line; copy it instead."}
	if transcript != nil {
		if _, ok := ptyprotocol.Script(command.text); ok {
			run.kind, run.id, run.label = choiceAction, "command-inline", "Run in chat"
		}
	} else if target != nil && ptyprotocol.ValidCommand(command.text) {
		run.kind, run.id = choiceAction, "command-form:"+target.Identity+"\n"+command.text
	}
	entries = append(entries, run,
		boardMenuEntry{key: "y", label: "Copy command", kind: choiceCommandCopy, id: "command-copy:" + command.text},
		boardMenuEntry{label: "Show full", kind: choiceCommandShow, id: "command-show"})
	if menuArea(a.screen, anchor, uint16(min(len(entries)+4, 0xffff))) == nil {
		a.say("Not enough room beside this command; resize to open its actions.")
		return
	}
	a.links.popoverAnchor, a.links.popoverCommand = anchor, &command
	a.links.popoverTranscript = transcript
	a.menu = &boardMenu{title: "Command", entries: entries, selected: header, anchor: &anchor}
}

// sortedTargets is rows' targets in OpsTarget order.
func sortedTargets(rows map[OpsTarget]*Object) []OpsTarget {
	targets := make([]OpsTarget, 0, len(rows))
	for target := range rows {
		targets = append(targets, target)
	}
	slices.SortFunc(targets, func(a, b OpsTarget) int {
		switch {
		case a.less(b):
			return -1
		case b.less(a):
			return 1
		}
		return 0
	})
	return targets
}

// commandForm opens the Run form prefilled with a transcript command for
// its member (command_popover.rs command_form).
func (a *boardApp) commandForm(identity, command string) {
	target := a.memberLinkTarget(identity)
	if target == nil || !ptyprotocol.ValidCommand(command) {
		a.say("This member changed or is unavailable; reopen the command menu.")
		return
	}
	label := identity
	if agent, ok := a.references.agents[identity]; ok {
		label = agent.name
	}
	var room *string
	if target.HasRoom {
		held := target.Room
		room = &held
	}
	a.openPrefilledRun(runMember{identity: identity, room: room, label: label}, command, nil)
}

// openWebLink opens url with the board's opener on the action lane.
func (a *boardApp) openWebLink(url string) {
	opener := a.linkOpener()
	if opener == nil {
		a.say("No browser here: copy the link")
		return
	}
	a.submitAct("Opening…", func(*Core) (string, *SquadError) {
		if err := openLink(url, opener); err != nil {
			return "", newError("SQUAD_ACTION_FAILED", err.Error())
		}
		return "Opened " + url, nil
	})
}
