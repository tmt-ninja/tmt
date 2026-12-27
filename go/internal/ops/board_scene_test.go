package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board fixture (board/app/workspace/tests.rs board()) and its scenes.

const (
	// The native scene harness uses the classic layout outside live cases.
	sceneConfig = "[board]\nlive_board = false\n"
	sceneRoom   = "11111111-1111-4111-8111-111111111111"
	sceneMember = "22222222-2222-4222-8222-222222222222"
)

func sceneBoard(t *testing.T, look Look) *boardApp {
	t.Helper()
	room := sceneRoom
	working := "working"
	roster := OpsRoster{
		Members: map[string]*OpsMember{sceneMember: {ID: sceneMember, Name: "worker", State: &working, Presence: ptr(true),
			Activity: ObservedActivity{Phase: PhaseWorking}}},
		Squads: []OpsSquad{{RoomID: room, Name: "product", Members: []string{sceneMember},
			MemberStates: map[string]OpsMembershipState{sceneMember: {State: &working}}, Observation: ObservationComplete}},
		MembershipComplete: true,
		Observation:        ObservationComplete,
	}
	snapshot := OpsWorkspaceSnapshot{Roster: roster, Rows: map[OpsTarget]*Object{
		poolTarget():      Obj("name", "Common pool", "kind", "pool"),
		squadTarget(room): Obj("name", "product", "roomId", room, "revision", Num(2), "memberIds", []any{sceneMember}),
		memberTarget(&room, sceneMember): Obj("id", sceneMember, "name", "worker", "state", working, "presence", "active",
			"pane", Obj("location", Obj("host", "tmux"))),
	}}
	// Replay needs only the document. Settings writers materialize the
	// same bytes in a private directory with sceneConfigFile.
	config := &Config{original: []byte(sceneConfig), document: mustParseTOML(t, sceneConfig)}
	if err := snapshot.configure(config); err != nil {
		t.Fatal(err)
	}
	snapshot.SquadLooks = map[string]Look{room: look}
	selected := memberTarget(&room, sceneMember)
	return &boardApp{
		view:      &boardView{home: &boardHome{workspace: snapshot}, me: ptr("Owner"), meID: ptr("33333333-3333-4333-8333-333333333333")},
		tab:       TabAgents,
		workspace: OpsWorkspace{Selected: &selected, Expanded: map[string]bool{room: true}},
		look:      look,
		chart:     newUsageChart(),
		scrolls:   scrollOffsets{},
		follow:    true,
		driver:    "tmux",
		nowMS:     1_791_600_000_000,
		// Pages was just read: board tests drive their own lane jobs.
		work: workState{nextRead: time.Now().Add(time.Hour)},
	}
}

func sceneConfigFile(t *testing.T, app *boardApp) string {
	t.Helper()
	snapshot := app.snapshot()
	if snapshot.ConfigPath == "" {
		path := filepath.Join(t.TempDir(), "ops.toml")
		if err := os.WriteFile(path, []byte(sceneConfig), 0o600); err != nil {
			t.Fatal(err)
		}
		snapshot.ConfigPath = path
	}
	return snapshot.ConfigPath
}

// populatedBoard is populated_board: squads with agents dealt round robin.
func populatedBoard(t *testing.T, look Look, squads, agents int) *boardApp {
	app := sceneBoard(t, look)
	workspace := &app.view.home.workspace
	workspace.Roster.Members = map[string]*OpsMember{}
	workspace.Roster.Squads = nil
	for target := range workspace.Rows {
		if target != poolTarget() {
			delete(workspace.Rows, target)
		}
	}
	workspace.SquadLooks = map[string]Look{}
	for ordinal := range squads {
		id, name := fmt.Sprintf("55555555-5555-4555-8555-%012d", ordinal), fmt.Sprintf("squad-%02d", ordinal)
		workspace.Rows[squadTarget(id)] = Obj("name", name, "roomId", id, "revision", Num(1))
		workspace.Roster.Squads = append(workspace.Roster.Squads, OpsSquad{RoomID: id, Name: name, MemberStates: map[string]OpsMembershipState{}, Observation: ObservationComplete})
	}
	for ordinal := range agents {
		id, name := fmt.Sprintf("66666666-6666-4666-8666-%012d", ordinal), fmt.Sprintf("agent-%05d", ordinal)
		state, phase := "working", PhaseWorking
		if ordinal == 0 {
			state, phase = "blocked", PhaseIdle
		}
		workspace.Roster.Members[id] = &OpsMember{ID: id, Name: name, State: ptr(state), Presence: ptr(true), Activity: ObservedActivity{Phase: phase}}
		var room *string
		if squads > 0 {
			squad := &workspace.Roster.Squads[ordinal%squads]
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{State: ptr(state)}
			if ordinal < squads {
				squad.Lead = ptr(id)
			}
			room = &squad.RoomID
		}
		workspace.Rows[memberTarget(room, id)] = Obj("id", id, "name", name, "state", state,
			"task", "Bounded observed task", "presence", "active")
	}
	app.workspace.Expanded = map[string]bool{}
	for _, squad := range workspace.Roster.Squads {
		app.workspace.Expanded[squad.RoomID] = true
		workspace.SquadLooks[squad.RoomID] = look
	}
	app.workspace.PoolExpanded = true
	pool := poolTarget()
	app.workspace.Selected = &pool
	return app
}

// sceneCase is capture_case for the scenes ported so far.
func sceneCase(t *testing.T, scene string, look Look) *boardApp {
	return sceneCaseAt(t, scene, look, [2]uint16{160, 36})
}

func sceneCaseAt(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
	var app *boardApp
	switch scene {
	case "notes-add-link", "notes-add-todo", "notes-add-mixed", "notes-add-unavailable", "notes-add-conflict":
		return notesAddCase(t, scene, look)
	case "notes-reference-completion", "notes-reference-menu", "work-reference-menu", "notes-reference-draft":
		return notesReferenceCase(t, scene, look, size[0], size[1])
	case "todo-pending", "todo-known", "todo-zero", "todo-partial", "todo-unavailable", "todo-done":
		return notesTodoCase(t, scene, look)
	case "room-todo-known", "room-todo-empty", "room-todo-pending", "room-todo-partial", "room-todo-unavailable", "room-todo-done", "room-todo-unread":
		return notesRoomCase(t, scene, look)
	case "checklist-activity", "checklist-activity-lifecycle", "checklist-activity-legacy", "checklist-activity-pruned", "checklist-activity-failed", "checklist-activity-unresolved":
		return notesActivityCase(t, scene, look)
	case "room-checklist-list":
		return roomChecklistListCase(t, look)
	case "notes-counts", "notes-empty", "notes-unavailable":
		return notesChipCase(t, scene, look)
	case "notes-list", "notes-list-empty", "notes-list-completed", "notes-list-retired", "notes-list-conflict", "notes-form-reopened", "notes-ask-waiting", "notes-ask-updated":
		return notesListCase(t, scene, look)
	case "unread-core-capture":
		return unreadCoreCaptureCase(t, look)
	case "terminal-send-pending", "terminal-send-folded", "terminal-send-answering", "terminal-send-refused", "terminal-send-settled":
		return terminalSendCase(t, scene, look, size[0])
	case "talk-terminal-mention-menu", "talk-terminal-mention-sent":
		return terminalMentionCase(t, scene, size[0], size[1])
	case "run-command", "run-command-running", "run-command-result", "run-command-kept", "run-command-moving":
		return runCommandCase(t, scene, look)
	case "talk-run-marker", "talk-run-running", "talk-run-result", "talk-run-failed-stderr", "talk-run-long-scrolled", "talk-run-closed":
		return talkRunCase(t, scene, look, size[0])
	case "kept-reply-draft", "kept-reply-list", "kept-reply-expanded", "kept-reply-jumped", "kept-reply-unpin", "kept-reply-not-kept", "kept-reply-yield":
		return keptHomeCase(t, scene, look)
	case "kept-reply-keep-hover", "kept-reply-keep-picker", "kept-reply-keep-done", "kept-reply-keep-refused":
		return keepCase(t, scene, look)
	case "unread-overlay-all", "unread-overlay-agent", "unread-overlay-loading", "unread-overlay-failed", "unread-overlay-unavailable", "unread-overlay-older", "unread-overlay-detail", "unread-overlay-read", "unread-overlay-confirm", "unread-overlay-empty", "unread-overlay-hover", "unread-overlay-local-marked", "unread-overlay-local-reopened", "unread-overlay-local-cap":
		return unreadOverlayCase(t, scene, look)
	case "squads-eight":
		app = populatedBoard(t, look, 8, 150)
	case "squads-thirty-six":
		app = populatedBoard(t, look, 36, 150)
	case "activity-1m", "activity-5m", "activity-10m", "activity-1h", "activity-working", "activity-squad", "activity-partial", "tokens-10m-quiet", "tokens-5m-burning", "activity-motion-off", "activity-row-flash", "activity-count-mid", "activity-count-settled":
		return activityScene(t, scene, look, size)
	case "measure-exchanges-one", "measure-exchanges-three", "measure-exchanges-many":
		app = sceneCaseAt(t, "agents", look, size)
		switch scene {
		case "measure-exchanges-one":
			measureExchanges(t, app, 0, nil)
		case "measure-exchanges-three":
			measureExchanges(t, app, 2, [][3]uint64{{1, 2, 7}, {2, 0, 3}, {0, 1, 12}})
		default:
			measureExchanges(t, app, 8, [][3]uint64{{8, 7, 90}, {7, 8, 80}, {1, 2, 1}, {0, 3, 4000}, {3, 0, 2}})
		}
		return app
	case "usage-auto", "usage-newest", "usage-short-range", "usage-middle", "usage-dropdowns", "usage-hover", "usage-pinned", "usage-each-menu", "usage-disabled-each":
		return chartCase(t, scene, look, size[0])
	case "help-versions":
		// The versions close Help: one frame sets the scroll limit, then End.
		app = sceneBoard(t, look)
		app.view.home.workspace.SquadLooks = nil
		app.versions = &boardVersions{"5.0.0-alpha.378", "0.1.0-alpha.4"}
		app.help, app.modal = newBoardHelp(false), true
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], 36)))
		app.help.ui.list.Scroll.Step(tui.BottomStep())
		return app
	case "header-version-same", "header-version-differs":
		app = sceneBoard(t, look)
		app.view.home.workspace.SquadLooks = nil
		app.versions = &boardVersions{"5.0.0-alpha.378", "0.1.0-alpha.4"}
		if scene == "header-version-same" {
			app.versions.ops = "5.0.0-alpha.378"
		}
		return app
	case "quota-details", "quota-details-week":
		return quotaCase(t, scene, look)
	case "idle-editor-list-on", "idle-editor-list-off", "idle-editor-hover":
		app = sceneCaseAt(t, "idle-alert-overview", look, size)
		squad := &app.view.home.workspace.Roster.Squads[0]
		if scene == "idle-editor-list-off" {
			squad.IdleAlert = &IdleAlertSetting{Enabled: false, AfterMS: 1_800_000}
			for id, state := range squad.MemberStates {
				state.IdleOver = false
				squad.MemberStates[id] = state
			}
		}
		target := squadTarget(squad.RoomID)
		app.workspace.Selected = &target
		if scene == "idle-editor-hover" {
			app.idleAlertHover = ptr(squad.RoomID)
		}
		return app
	case "idle-editor-form", "idle-editor-off", "idle-editor-impact", "idle-editor-invalid", "idle-editor-saving", "idle-editor-saved", "idle-editor-refused", "idle-editor-partial", "idle-editor-loading", "idle-editor-unavailable", "idle-editor-pool", "idle-editor-unknown":
		return idleEditorCase(t, scene, look)
	case "settings-providers":
		app = sceneCaseAt(t, "agents", look, size)
		overlay := newSettingsOverlay(&BoardSettings{Path: "/fixture/ops.toml", Host: "tmux", Entries: []BoardSetting{}})
		overlay.providers = &providerSection{loading: true}
		document, _ := Decode([]byte(`{"providers":[
			{"provider":"codex","command":{"value":["codex"],"source":"detected"},"env":{"CODEX_TOKEN":{"value":"never-print-test-value","source":"detected"}}},
			{"provider":"agy","command":{"value":["agy","--model","name with spaces"],"source":"file"},"env":{"LIMIT":{"value":"never-print-test-value","source":"file"}}}]}`))
		providers, ok := decodeProviders(document)
		if !ok || !overlay.finishProviders(providers, "") {
			t.Fatal("provider fixture")
		}
		app.settings, app.modal = overlay, true
		return app
	case "bindings-list", "bindings-punctuation", "bindings-preview", "bindings-unavailable", "bindings-masked", "bindings-j-preset", "bindings-inventory-scrolled":
		return bindingCase(t, scene, look, size)
	case "agents-label-none", "agents-label-assigned", "agents-label-mixed", "agents-label-stack", "agents-label-menu", "agents-label-editor", "agents-label-form":
		return labelCase(t, scene, look)
	case "agents-multi-squad", "agents-move-leave-review", "agents-move-left":
		return multiSquadCase(t, scene, look)
	case "agents-nesting-lifted", "agents-moving-across-squads", "agents-nesting-expanded", "agents-nesting-folded":
		return nestingCase(t, scene, look)
	case "account-known", "account-waiting", "account-expired", "account-short", "account-multi", "account-details":
		return accountCase(t, scene, look)
	case "terminal-keys-before", "hosted-chip", "tmux-chip", "herdr-chip", "hosted-keys", "tmux-keys", "tmux-taken", "herdr-keys", "hosted-edit", "tmux-edit", "herdr-edit", "hosted-setup-return", "tmux-setup-return", "tmux-setup-z", "tmux-setup-copy", "herdr-setup-return", "herdr-setup-z", "herdr-setup-copy":
		return driverCase(t, scene, look, size)
	case "restore-where", "restore-preview", "restore-results":
		return restoreCase(t, scene, look)
	case "snapshots-generations", "snapshots-generation-preview", "snapshots-save-latest", "snapshots-save-reopened", "action-needed":
		return recoveryCase(t, scene, look)
	case "crud-member", "crud-squad", "crud-pool", "crud-rename-fields", "crud-rename-reopened", "crud-rename-review", "crud-rename-pending", "crud-rename-success", "crud-rename-conflict", "crud-leave-squad", "crud-remove-choice", "crud-remove-choice-delete", "crud-moving", "crud-moving-pool", "close-member-confirm", "close-member-delete-focused", "close-member-refused", "close-member-signalled", "close-member-unavailable", "close-member-running", "close-member-pending", "close-member-pane-kept", "delete-squad-confirm", "delete-squad-empty", "delete-squad-pending", "delete-squad-deleted", "delete-squad-refused", "delete-squad-partial", "leads-publication-preview", "leads-publication-empty", "leads-publication-conflict", "leads-publication-denied", "leads-publication-pending":
		return crudCase(t, scene, look)
	case "new-member-loading", "new-member-form", "new-member-reopened", "new-member-temporary", "new-member-list", "new-member-list-filtered", "new-member-built-in", "new-member-copy-only", "new-member-copy-temporary", "new-member-template", "new-member-template-reset", "new-member-template-error", "new-member-settings", "new-member-pending", "new-member-success", "new-member-partial", "new-member-refused", "new-member-load-failed", "new-member-tool-list", "new-member-plain", "new-member-plain-command":
		return newMemberCase(t, scene, look)
	case "edit-member-changes", "edit-member-new-conversation", "edit-member-retry", "edit-member-working", "edit-member-tool", "edit-member-form", "edit-member-kept", "edit-member-list", "edit-member-partial", "edit-member-pending", "edit-member-rename-review", "edit-member-rename", "edit-member-stale", "edit-squad-after-list", "edit-squad-changes", "edit-squad-form", "edit-squad-invalid", "edit-squad-rename":
		return editCase(t, scene, look)
	case "offline-resume-ask", "offline-resume-pending", "offline-resume-results":
		return offlineCase(t, scene, look)
	case "restart-agents", "restart-agents-effort", "restart-agents-mixed", "restart-agents-refused", "restart-rows", "restart-rows-login", "restart-rows-done", "restart-rows-waiting":
		return restartCase(t, scene, look, size)
	case "frame-connecting", "frame-live", "frame-reconnecting", "frame-paused", "frame-ended", "frame-ended-dismissed", "frame-shell", "frame-session-menu", "frame-members-menu", "frame-checklist-menu":
		return frameCase(t, scene, look)
	case "terminals-panel", "terminals-panel-focused", "terminals-panel-selected", "terminals-panel-switching", "terminals-close-confirm", "terminals-row-roles":
		return terminalsCase(t, scene, look, size)
	case "header-usage":
		return metered(t, look, meteredNow)
	case "session-loading", "session-remembered", "session-stale", "session-basic", "session-no-memory", "session-failed", "session-unknown-host", "session-resume", "session-move", "session-unbound", "session-unbound-external", "session-rows-tree", "session-rows-unbound-tree", "session-rows-unbound-external-tree":
		return sessionScene(t, scene, look)
	case "measure-agent", "measure-squad":
		// measure_frames: one squad of 24 with Digest rows, timers and rates.
		app = populatedBoard(t, look, 1, 24)
		publishTestHues(app)
		app.rightTab = RightMeasure
		populateLowerBand(t, app)
		populateFinal(t, app)
		room := app.view.home.workspace.Roster.Squads[0].RoomID
		target := memberTarget(&room, "66666666-6666-4666-8666-000000000000")
		if scene == "measure-squad" {
			target = squadTarget(room)
		}
		app.workspace.Selected = &target
		app.view.home.workspace.ShellCounts = app.view.home.workspace.Roster.counts(nil)
		return app
	case "search-tree-matches", "search-tree-empty":
		// search_frames: a committed search over eight squads of 28 agents.
		app = populatedBoard(t, look, 8, 28)
		app.workspace.Query = "no-such-agent"
		app.searchPreviewTab = ptr(TabAgents)
		if scene == "search-tree-matches" {
			// Committing a search selects its first match.
			app.workspace.Query = "agent-00007"
			match := memberTarget(&app.view.home.workspace.Roster.Squads[7].RoomID, "66666666-6666-4666-8666-000000000007")
			app.workspace.Selected = &match
		}
		app.view.home.workspace.ShellCounts = app.view.home.workspace.Roster.counts(nil)
		return app
	case "hidden-group", "hidden-group-open", "scope-agents":
		// visibility_capture_case: the first of three squads is hidden.
		app = populatedBoard(t, look, 3, 4)
		snapshot := &app.view.home.workspace
		preferences := snapshot.Preferences
		preferences.Hidden = map[string]bool{snapshot.Roster.Squads[0].RoomID: true}
		snapshot.setPreferences(preferences)
		snapshot.ShellCounts = snapshot.Roster.counts(nil)
		hidden := OpsTarget{Kind: TargetHidden}
		app.workspace.Selected = &hidden
		switch scene {
		case "hidden-group-open":
			app.workspace.Visibility.RevealHidden = true
		case "scope-agents":
			room := snapshot.Roster.Squads[1].RoomID
			app.workspace.Visibility.Scope = []string{room}
			squad := squadTarget(room)
			app.workspace.Selected = &squad
		}
		return app
	default:
		app = sceneBoard(t, look)
	}
	home := app.view.home
	switch scene {
	case "squads-eight", "squads-thirty-six":
	case "overview", "agents":
	case "agents-header-hover":
		app.headerHover = headerSortName
	case "agents-state-sorted":
		app.workspace.order = &boardOrder{agents: SortAttention}
	case "dense":
		squad := &home.workspace.Roster.Squads[0]
		for ordinal := 1; ordinal <= 150; ordinal++ {
			id, name := fmt.Sprintf("44444444-4444-4444-8444-%012d", ordinal), fmt.Sprintf("worker-%03d", ordinal)
			home.workspace.Roster.Members[id] = &OpsMember{ID: id, Name: name, State: ptr("idle"), Presence: ptr(true)}
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{State: ptr("idle")}
			row, _ := Decode([]byte(fmt.Sprintf(`{"id":%q,"name":%q,"state":"idle"}`, id, name)))
			home.workspace.Rows[memberTarget(&squad.RoomID, id)] = row.(*Object)
		}
		selected := memberTarget(&squad.RoomID, "44444444-4444-4444-8444-000000000150")
		app.workspace.Selected = &selected
	case "idle-alert", "idle-alert-overview":
		// idle_alert::populate: five members of product, ages from the frame clock.
		const minute = uint64(60_000)
		squad := &home.workspace.Roster.Squads[0]
		for index, person := range []struct {
			name          string
			phase         Phase
			ago           uint64
			state         string
			waiting, over bool
		}{
			{"lead", PhaseIdle, 35 * minute, "idle", false, true},
			{"worker-2", PhaseWorking, 4 * minute, "working", false, false},
			{"worker-3", PhaseIdle, 32 * minute, "review", false, true},
			{"worker-4", PhaseIdle, 41 * minute, "blocked", true, false},
			{"night-1", PhaseIdle, 9 * 60 * minute, "hold", false, false},
		} {
			id := fmt.Sprintf("55555555-5555-4555-8555-%012d", index+1)
			home.workspace.Roster.Members[id] = &OpsMember{ID: id, Name: person.name, State: ptr(person.state), Waiting: person.waiting,
				Presence: ptr(true), Activity: ObservedActivity{Phase: person.phase, SinceMS: ptr(app.nowMS - person.ago)}}
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{State: ptr(person.state), Waiting: person.waiting, IdleOver: person.over}
			if index == 0 {
				squad.Lead = ptr(id)
			}
			row, _ := Decode([]byte(fmt.Sprintf(`{"id":%q,"name":%q,"state":%q,"presence":"active","pane":{"location":{"host":"tmux"}}}`, id, person.name, person.state)))
			home.workspace.Rows[memberTarget(&squad.RoomID, id)] = row.(*Object)
		}
		squad.IdleAlert = &IdleAlertSetting{Enabled: true, AfterMS: 30 * minute}
	case "help":
		app.help, app.modal = newBoardHelp(false), true
	case "hosts":
		app.help, app.modal = newBoardHelp(true), true
		app.driver = "rex"
		p := &hostsPanel{rows: decodeHostStatuses(decodeText(t, hostReportFixture))}
		p.reconcile()
		p.list.Select("rex")
		app.help.hosts = p
	case "settings-menu":
		app.help, app.modal = newBoardHelp(true), true
	case "agents-work":
		return agentsWorkCase(t, look)
	case "mention-picker":
		return mentionPickerCase(t, look)
	case "colab-page-picker", "colab-todo-picker":
		return pagePickerCase(t, scene, look)
	case "markdown-reported-quote":
		return reportedMarkdownCase(t, scene, look)
	case "answer-older-page", "answer-truncated", "answer-dropped", "answer-capture-disabled", "answer-capture-disabled-empty", "answer-page-failed":
		return answerPagingCase(t, scene, look)
	case "timeline-incident-live", "timeline-incident-restored", "timeline-pruned", "timeline-uncertain", "timeline-failure", "timeline-input-unavailable", "timeline-mixed", "timeline-page-start":
		return timelineCase(t, scene, look)
	case "sent-sending", "sent-working", "sent-earlier", "sent-replied", "sent-finished", "sent-unknown":
		return sentCase(t, scene, look)
	case "chat-pending", "chat-bound", "chat-answered", "chat-no-answer", "chat-truncated", "chat-fallback", "chat-unbound":
		return chatCase(t, scene, look)
	case "chat-reconciled", "chat-reconciled-restored", "chat-linked-different-text", "chat-unlinked-identical", "chat-distinct-identical", "chat-pruned-final", "chat-joined-answer":
		return chatWindowCase(t, scene, look)
	case "chat-one-turn", "chat-one-turn-restored", "chat-block-working", "chat-block-paragraphs", "chat-block-failed":
		return oneTurnCase(t, scene, look)
	case "paste-single", "paste-mixed", "paste-selected", "paste-retained", "paste-ascii", "paste-tiny", "paste-terminal-ten", "paste-terminal-eleven", "paste-removed", "paste-preview", "paste-scrolled", "paste-preview-insert", "paste-preview-refused", "paste-preview-insert-tiny", "paste-form-folded", "paste-form-expanded", "paste-form-tiny":
		return pasteCase(t, scene, look, size[0], size[1])
	case "quote-empty", "quote-caret-middle", "quote-two", "quote-three", "quote-exact", "quote-preview", "quote-remove-middle", "quote-tiny", "quote-mixed":
		return quoteCase(t, scene, look, size[0], size[1])
	case "file-pending", "file-single", "file-mixed", "file-ascii", "file-tiny":
		return fileCase(t, scene, look, size[0], size[1])
	case "screen-live", "screen-clipped", "screen-reading", "screen-gone", "screen-stale":
		return liveScreenCase(t, scene, look, size[0], size[1])
	case "selection-menu-middle", "selection-menu-right-edge", "selection-menu-bottom":
		return selectionCase(t, scene, look)
	case "form-question", "form-plan", "form-permission", "form-truncated", "form-two":
		return providerFormCase(t, scene, look)
	case "command-popover", "command-forms", "command-prefilled":
		return commandCase(t, scene, look, size[0], size[1])
	case "talk-fence-copy", "talk-fence-copy-focus", "talk-fence-copied":
		return fenceCase(t, scene, look, size[0], size[1])
	case "link-popover", "link-no-browser", "link-full":
		return linkPopoverCase(t, scene, look, size[0], size[1])
	case "file-message", "file-inert", "file-sent", "file-popover", "file-full":
		return fileLinkCase(t, scene, look, size[0], size[1])
	case "jump-latest-new", "jump-latest-short":
		return jumpCase(t, scene, look)
	case "working-tool", "working-between":
		return workingCase(t, scene, look)
	case "conversation-loading", "conversation-refreshing", "conversation-refreshed":
		return conversationRefreshCase(t, scene, look, size)
	case "skills-claude", "skills-codex", "skills-filtered", "skills-unsupported", "skills-loading", "skills-empty", "skills-dismissed", "skills-mid-message", "skills-project":
		return skillsCase(t, scene, look)
	case "conversation", "composer-empty", "composer-2", "composer-6", "composer-8":
		target := *app.workspace.Selected
		app.composeTalk(target, "worker", "product")
		rows := func(count int) string {
			var lines []string
			for line := 1; line <= count; line++ {
				lines = append(lines, "draft line "+strconv.Itoa(line))
			}
			return strings.Join(lines, "\n")
		}
		text := map[string]string{"composer-empty": "", "composer-2": rows(2), "composer-6": rows(6), "composer-8": rows(8)}[scene]
		if scene == "conversation" {
			text = "Draft remains with the exact recipient while the workspace resizes."
		}
		app.input.text.Insert(text, 1<<20)
	case "review", "result":
		app.workspaceBegin(kindRemove)
		if scene == "result" {
			app.form.stage, app.form.result = stageResult, "Source timers paused. Membership removal was not confirmed. Refresh before another operation; no automatic retry."
		}
	case "theme-picker", "theme-picker-preview", "theme-picker-masked", "theme-picker-squad":
		// The picker over the squad's board: all boards on tmt; masked when the
		// squad keeps its own base, and its own scope after →.
		text := "[board.theme]\nbase = \"tmt\"\n"
		if scene == "theme-picker-masked" || scene == "theme-picker-squad" {
			text += "[squad.product.theme]\nbase = \"terminal\"\n"
		}
		path := filepath.Join(t.TempDir(), "ops-theme-oracle.toml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		config, err := ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		picker, squadErr := newThemePicker(config, "product", app.look)
		if squadErr != nil {
			t.Fatal(squadErr)
		}
		app.openPicker(picker)
		switch scene {
		case "theme-picker-preview":
			app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
			app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		case "theme-picker-squad":
			app.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
		}
	case "squad-settings", "squad-settings-keys", "squad-settings-key-edit":
		// Squad settings: product, chosen from the Workspace menu.
		app.help, app.modal = newBoardHelp(true), true
		path := filepath.Join(t.TempDir(), "ops-idle-oracle.toml")
		if err := os.WriteFile(path, []byte("[squad.product.idle_alert]\nenabled = true\nafter = \"30m\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		config, err := ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		overlay, err := openSettingsOverlay(config, ptr("product"), nil, nil, false, "")
		if err != nil {
			t.Fatal(err)
		}
		overlay.fromMenu, overlay.revealIdle = true, true
		overlay.ui.list.Select("idle_alert.enabled")
		app.settings = overlay
		if scene != "squad-settings" {
			overlay.ui.list.Select("keys.member-checklist")
		}
		if scene == "squad-settings-key-edit" {
			// Enter on the key: its editor starts with the bound key.
			overlay.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			if overlay.editing == nil || overlay.draft == nil {
				t.Fatalf("key preview: %+v", overlay.notice)
			}
		}
	case "settings-menu-pool":
		pool := poolTarget()
		app.workspace.Selected = &pool
		app.help, app.modal = newBoardHelp(true), true
	case "pool":
		home.workspace.Roster.Squads[0].Members = nil
		pool := OpsTarget{Kind: TargetMember, Identity: sceneMember}
		row, _ := Decode([]byte(`{"id":"` + sceneMember + `","name":"worker","state":"working"}`))
		home.workspace.Rows[pool] = row.(*Object)
		app.workspace.PoolExpanded = true
		app.workspace.Selected = &pool
	case "partial":
		home.workspace.Roster.Observation = ObservationPartial
		home.workspace.Roster.MembershipComplete = false
		home.workspace.Roster.Squads[0].Observation = ObservationPartial
	case "stale":
		home.workspace.Roster.Observation = ObservationStale
		message := "Roster read failed; retained data is stale"
		app.err = &message
	case "empty":
		home.workspace.Roster.Members = map[string]*OpsMember{}
		home.workspace.Roster.Squads = nil
		for target := range home.workspace.Rows {
			if target != poolTarget() {
				delete(home.workspace.Rows, target)
			}
		}
		pool := poolTarget()
		app.workspace.Selected = &pool
	case "unread-working", "unread-idle", "unread-waiting", "unread-squads", "unread-cleared", "unread-turn", "unread-core-final", "unread-core-conflict", "unread-chip-hover":
	default:
		t.Fatalf("scene %s is not ported", scene)
	}
	home.workspace.ShellCounts = home.workspace.Roster.counts(nil)
	if strings.HasPrefix(scene, "unread-") {
		unreadScene(t, app, scene)
	}
	return app
}

// sceneCanvas belongs to one replay. Only the cells are reused, never
// the board state. The previous paint expires on the next call to blank.
type sceneCanvas struct{ cells []tui.BufferCell }

func (c *sceneCanvas) blank(size [2]uint16) *tui.Buffer {
	area := tui.NewRect(0, 0, size[0], size[1])
	n := int(size[0]) * int(size[1])
	if cap(c.cells) < n {
		b := tui.EmptyBuffer(area)
		c.cells = b.Content
		return b
	}
	cells := c.cells[:n:n]
	for i := range cells {
		cells[i].Reset()
	}
	return &tui.Buffer{Area: area, Content: cells}
}

func TestSceneCanvasResetsAfterResize(t *testing.T) {
	var canvas sceneCanvas
	for _, size := range [][2]uint16{{160, 36}, {60, 24}, {100, 36}, {160, 36}} {
		got := canvas.blank(size)
		want := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
		if got.Area != want.Area || !slices.Equal(got.Content, want.Content) {
			t.Fatalf("dirty replay canvas at %dx%d", size[0], size[1])
		}
		for i := range got.Content {
			got.Content[i] = tui.BufferCell{Symbol: "x", Fg: tui.BlueColor, Bg: tui.RedColor, Modifier: tui.ModifierBold, Skip: true}
		}
	}
}

func TestSceneFramesMatchTheNativeBoard(t *testing.T) {
	// The oracle records every scene at one frozen clock.
	frozenNowMS = 1_791_600_000_000
	t.Cleanup(func() { frozenNowMS = 0 })
	for _, scene := range oracleScenes {
		t.Run(scene, func(t *testing.T) {
			// Conversation sends and screen reads temporarily advance the
			// frozen clock. Finish those before the read-only scenes resume.
			family, _, _ := strings.Cut(scene, "-")
			if family != "sent" && family != "chat" && family != "timeline" && family != "screen" && family != "working" && scene != "unread-core-capture" {
				t.Parallel()
			}
			var canvas sceneCanvas
			for _, look := range boardLooks() {
				for _, size := range oracleSizes(t, scene, look.name) {
					app := sceneCaseAt(t, scene, look.look, size)
					buffer := canvas.blank(size)
					app.renderFrame(buffer)
					assertFrame(t, scene, look.name, buffer)
					assertBoardState(t, scene, look.name, size[0], size[1], app)
				}
			}
		})
	}
}

// oracleSizes are the recorded sizes of a scene in a look.
func oracleSizes(t *testing.T, state, look string) [][2]uint16 {
	t.Helper()
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	sizes := oracle.sizesByStateLook[sceneLook{state, look}]
	if len(sizes) == 0 {
		t.Fatalf("no recorded %s frames in %s", state, look)
	}
	return sizes
}

// oracleScenes are the board states the native oracle recorded.
var oracleScenes = []string{"empty", "squads-eight", "squads-thirty-six", "hidden-group", "hidden-group-open", "scope-agents", "overview", "pool", "partial", "stale", "agents", "agents-state-sorted", "dense", "idle-alert", "idle-alert-overview", "agents-header-hover", "search-tree-matches", "search-tree-empty", "measure-agent", "measure-squad", "activity-1h", "activity-1m", "activity-5m", "activity-10m", "activity-working", "activity-squad", "activity-partial", "tokens-10m-quiet", "tokens-5m-burning", "activity-motion-off", "activity-row-flash", "activity-count-mid", "activity-count-settled", "session-rows-tree", "session-rows-unbound-tree", "session-rows-unbound-external-tree", "header-usage", "measure-exchanges-one", "measure-exchanges-three", "measure-exchanges-many", "usage-auto", "usage-short-range", "usage-newest", "usage-middle", "usage-dropdowns", "usage-hover", "usage-pinned", "usage-each-menu", "usage-disabled-each", "header-version-same", "header-version-differs", "help", "help-versions", "settings-menu", "settings-menu-pool", "hosts", "squad-settings", "squad-settings-keys", "squad-settings-key-edit", "settings-providers", "agents-label-none", "agents-label-assigned", "agents-label-mixed", "agents-label-stack", "agents-label-menu", "agents-label-editor", "agents-label-form", "agents-nesting-lifted", "agents-moving-across-squads", "terminal-keys-before", "hosted-chip", "tmux-chip", "herdr-chip", "hosted-keys", "tmux-keys", "tmux-taken", "herdr-keys", "restore-where", "restore-preview", "restore-results", "snapshots-generations", "snapshots-generation-preview", "snapshots-save-latest", "snapshots-save-reopened", "action-needed", "hosted-edit", "tmux-edit", "herdr-edit", "hosted-setup-return", "tmux-setup-return", "tmux-setup-z", "tmux-setup-copy", "herdr-setup-return", "herdr-setup-z", "herdr-setup-copy", "account-known", "account-waiting", "account-expired", "account-short", "account-multi", "account-details", "bindings-list", "bindings-punctuation", "bindings-preview", "bindings-unavailable", "bindings-masked", "bindings-j-preset", "bindings-inventory-scrolled", "quota-details", "quota-details-week", "idle-editor-list-on", "idle-editor-list-off", "idle-editor-hover", "idle-editor-form", "idle-editor-off", "idle-editor-impact", "idle-editor-invalid", "idle-editor-saving", "idle-editor-saved", "idle-editor-refused", "idle-editor-partial", "idle-editor-loading", "idle-editor-unavailable", "idle-editor-pool", "idle-editor-unknown", "session-loading", "session-remembered", "session-stale", "session-basic", "session-no-memory", "session-failed", "session-unknown-host", "session-resume", "session-move", "session-unbound", "session-unbound-external", "crud-member", "crud-squad", "crud-pool", "crud-rename-fields", "crud-rename-reopened", "crud-rename-review", "crud-rename-pending", "crud-rename-success", "crud-rename-conflict", "crud-leave-squad", "crud-remove-choice", "crud-remove-choice-delete", "crud-moving", "crud-moving-pool", "close-member-confirm", "close-member-delete-focused", "close-member-refused", "close-member-signalled", "close-member-unavailable", "close-member-running", "close-member-pending", "close-member-pane-kept", "delete-squad-confirm", "delete-squad-empty", "delete-squad-pending", "delete-squad-deleted", "delete-squad-refused", "delete-squad-partial", "leads-publication-preview", "leads-publication-empty", "leads-publication-conflict", "leads-publication-denied", "leads-publication-pending", "new-member-loading", "new-member-form", "new-member-reopened", "new-member-temporary", "new-member-list", "new-member-list-filtered", "new-member-built-in", "new-member-copy-only", "new-member-copy-temporary", "new-member-template", "new-member-template-reset", "new-member-template-error", "new-member-settings", "new-member-pending", "new-member-success", "new-member-partial", "new-member-refused", "new-member-load-failed", "new-member-tool-list", "new-member-plain", "new-member-plain-command", "edit-member-changes", "edit-member-new-conversation", "edit-member-retry", "edit-member-working", "edit-member-tool", "edit-member-form", "edit-member-kept", "edit-member-list", "edit-member-partial", "edit-member-pending", "edit-member-rename-review", "edit-member-rename", "edit-member-stale", "edit-squad-after-list", "edit-squad-changes", "edit-squad-form", "edit-squad-invalid", "edit-squad-rename", "offline-resume-ask", "offline-resume-pending", "offline-resume-results", "restart-agents", "restart-agents-effort", "restart-agents-mixed", "restart-agents-refused", "restart-rows", "restart-rows-login", "restart-rows-done", "restart-rows-waiting", "frame-connecting", "frame-live", "frame-reconnecting", "frame-paused", "frame-ended", "frame-ended-dismissed", "frame-shell", "frame-session-menu", "frame-members-menu", "terminals-panel", "terminals-panel-focused", "terminals-panel-selected", "terminals-panel-switching", "terminals-close-confirm", "terminals-row-roles", "agents-nesting-expanded", "agents-nesting-folded", "theme-picker", "theme-picker-preview", "theme-picker-masked", "theme-picker-squad", "review", "result", "agents-work", "agents-multi-squad", "agents-move-leave-review", "agents-move-left", "conversation", "composer-empty", "composer-2", "composer-6", "composer-8", "mention-picker", "colab-page-picker", "colab-todo-picker", "skills-claude", "skills-codex", "skills-filtered", "skills-unsupported", "skills-loading", "skills-empty", "skills-dismissed", "skills-mid-message", "skills-project", "markdown-reported-quote", "conversation-loading", "conversation-refreshing", "conversation-refreshed", "answer-older-page", "answer-truncated", "answer-dropped", "answer-capture-disabled", "answer-capture-disabled-empty", "answer-page-failed", "timeline-incident-restored", "timeline-pruned", "timeline-uncertain", "timeline-failure", "timeline-input-unavailable", "timeline-mixed", "timeline-page-start", "timeline-incident-live", "jump-latest-new", "jump-latest-short", "sent-sending", "sent-working", "sent-earlier", "sent-replied", "sent-finished", "sent-unknown", "chat-pending", "chat-bound", "chat-answered", "chat-no-answer", "chat-truncated", "chat-fallback", "chat-unbound", "chat-reconciled", "chat-reconciled-restored", "chat-linked-different-text", "chat-unlinked-identical", "chat-distinct-identical", "chat-pruned-final", "chat-joined-answer", "chat-one-turn", "chat-one-turn-restored", "chat-block-working", "chat-block-paragraphs", "chat-block-failed", "paste-single", "paste-mixed", "paste-selected", "paste-retained", "paste-ascii", "paste-tiny", "paste-terminal-ten", "paste-terminal-eleven", "paste-removed", "paste-preview", "paste-scrolled", "paste-preview-insert", "paste-preview-refused", "paste-preview-insert-tiny", "paste-form-folded", "paste-form-expanded", "paste-form-tiny", "quote-empty", "quote-caret-middle", "quote-two", "quote-three", "quote-exact", "quote-preview", "quote-remove-middle", "quote-tiny", "quote-mixed", "file-pending", "file-single", "file-mixed", "file-ascii", "file-tiny", "file-message", "file-inert", "file-sent", "file-popover", "file-full", "link-popover", "link-no-browser", "link-full", "talk-fence-copy", "talk-fence-copy-focus", "talk-fence-copied", "command-popover", "command-forms", "unread-working", "unread-idle", "unread-waiting", "unread-squads", "unread-cleared", "unread-turn", "unread-core-final", "unread-core-conflict", "unread-core-capture", "unread-overlay-all", "unread-overlay-agent", "unread-overlay-loading", "unread-overlay-failed", "unread-overlay-unavailable", "unread-overlay-older", "unread-overlay-detail", "unread-overlay-read", "unread-overlay-confirm", "unread-overlay-empty", "unread-overlay-hover", "unread-overlay-local-marked", "unread-overlay-local-reopened", "unread-overlay-local-cap", "unread-chip-hover", "kept-reply-draft", "kept-reply-list", "kept-reply-expanded", "kept-reply-jumped", "kept-reply-unpin", "kept-reply-not-kept", "kept-reply-yield", "kept-reply-keep-hover", "kept-reply-keep-picker", "kept-reply-keep-done", "kept-reply-keep-refused", "terminal-send-pending", "terminal-send-folded", "terminal-send-answering", "terminal-send-refused", "terminal-send-settled", "talk-terminal-mention-menu", "talk-terminal-mention-sent", "run-command", "run-command-running", "run-command-result", "talk-run-marker", "talk-run-running", "talk-run-result", "talk-run-failed-stderr", "talk-run-long-scrolled", "talk-run-closed", "command-prefilled", "screen-live", "screen-clipped", "screen-reading", "screen-gone", "screen-stale", "selection-menu-middle", "selection-menu-right-edge", "selection-menu-bottom", "form-question", "form-plan", "form-permission", "form-truncated", "form-two", "run-command-kept", "run-command-moving", "notes-counts", "notes-empty", "notes-unavailable", "notes-list", "notes-list-empty", "notes-list-completed", "notes-list-retired", "notes-list-conflict", "notes-form-reopened", "notes-ask-waiting", "notes-ask-updated", "notes-add-link", "notes-add-todo", "notes-add-mixed", "notes-add-unavailable", "notes-add-conflict", "notes-reference-completion", "notes-reference-menu", "work-reference-menu", "notes-reference-draft", "todo-pending", "todo-known", "todo-zero", "todo-partial", "todo-unavailable", "todo-done", "room-todo-known", "room-todo-empty", "room-todo-pending", "room-todo-partial", "room-todo-unavailable", "room-todo-done", "room-todo-unread", "checklist-activity", "checklist-activity-lifecycle", "checklist-activity-legacy", "checklist-activity-pruned", "checklist-activity-failed", "checklist-activity-unresolved", "frame-checklist-menu", "room-checklist-list", "working-tool", "working-between"}
