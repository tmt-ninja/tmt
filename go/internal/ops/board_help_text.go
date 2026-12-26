package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// Help's fixed reference sections (board/help.rs), in its order.
var (
	helpWorkspace = helpSection("workspace", "workspace navigation", [][2]string{
		{"shell", "effective bindings above select Overview / Agents / Digest from any non-typing pane or overlay; active editors, search and completion keep their input"},
		{"tree", "effective bindings above collapse/expand the selected squad; no squad-tab switching"},
		{"@", "selected row names: one opens its menu; several focus the first, Left/Right chooses, Enter opens, Esc or row movement leaves; authored @ keeps priority"},
		{"Shift-Left/Right", "old tab reorder is removed; use squad pins/sort instead"},
		{"wheel", "scroll the pane under the pointer without moving the selected target; if the wheel scrolls tmux instead, run tmux set -g mouse on"},
		{"right-click row", "select a visible Agents row and open Actions; the settings menu also offers Actions"},
		{"Member session", "open Actions → Member session to inspect the selected agent's host/session and review Resume here or Move here; no default key"},
		{"divider drag", "drag a visible separator to resize; hover shows the axis; double-click restores its default"},
		{"resize-pane", "optional authored action: resize-pane <boundary> <left|right|up|down|reset>; no default binding"},
		{"Esc", "step back one level; at the list stay in Ops UI"},
		{"quit", "use the effective quit binding above (default q) or Ctrl-C; q closes an overlay and types in an editor"},
	})
	helpReader = helpSection("reader", "conversation reader", [][2]string{
		{"scoped keys", "Reader uses its own effective bindings above; defaults scroll without jumping, and explicit compatible overrides win"},
		{"Esc", "return focus to the list"},
		{"pane focus", "use the effective next-pane binding to move between visible list and conversation panes"},
		{"unread", "moving the selection onto an agent never marks its replies read; they turn read when the reader holds focus on the shown reply or after a successful jump; u or a click on any unread count opens the Unread overlay, whose shown answers turn read"},
	})
	helpUsageChart = helpSection("usage-chart", "usage chart", [][2]string{
		{"controls", "focus the chart control with its effective binding; ↑↓ change the control, ←→ choose a value or bar, Enter opens Range or Each and applies; Esc closes"},
		{"Auto", "uses the finest interval fitting the plot width and 720 buckets; fixed intervals survive resize; disabled choices explain the minimum interval"},
		{"history", "arrows or wheel scroll; Home/End reach oldest/newest; hover or keyboard selection shows interval tokens and provider shares inline"},
		{"readout", "click or Enter pins the selected interval; click again or Esc unpins; no Details window"},
	})
	helpProviderLimits = helpSection("provider-limits", "provider limits", [][2]string{
		{"balance", "remaining share inside each reported window bar; (7d)/(5h) are provider quota windows, separate from token usage windows"},
		{"freshness", "missing or invalid readings, or readings older than 2 hours, remain unknown; they are never zero"},
		{"warning", "a depletion estimate is shown only from measured weekly use; reset countdown, pace and trend fit only when reported and space permits"},
		{"details", "click a quota row or choose Quota details from Actions for source timestamps, reset and pace; no new default key"},
	})
	helpDigestEstimate = helpSection("digest-estimate", "Digest estimate", [][2]string{
		{"window", "In Rules, V lists the selected schedule and other rules active at the same time. Preview a period, then press 0 for live. Compare 1d, 7d or 30d in Savings. The live board window is independent. V or a column heading orders Savings. Full records precede partial records, then unknowns."},
		{"Est. ctx avoided", "Estimated context input tokens avoided by delivering messages together. Assumes each message would otherwise have been delivered on its own. Not billed tokens, not cost, not turns saved."},
		{"coverage", "— means unavailable; known zero is 0. (N of M) counts included members."},
		{"unit", "Click the estimate, choose Savings unit in the Actions menu, or press a key bound to savings-unit, to switch between tokens and cost; the choice is shared by Agents views; Digest u changes window totals only and its chart stays TOK. In Agents, click the TOK or ≈$ word of the column heading (hover shows the unit it switches to), or any TOK figure, to switch the column between tokens and cost; the sort for that column is the one mark cell before the word. Cost is an estimate at list price for uncached input, never money saved or a bill; Estimate basis lists the price table behind it."},
	})
	helpLiveBoard = helpSection("live-board", "Live board", [][2]string{
		{",", "Settings → Live board is on by default (board.live_board). Turn it off for the classic layout. Motion is separate."},
		{"Providers", "Click Providers or Agents to switch. W changes the live window across all tabs and saves it."},
		{"3", "Open Flow on Unicode terminals. Space or [ ] switches Lines and Globe, v opens the picker. H changes live/history order, W changes range, ↑↓ rotates Globe, c hides or shows short message previews. Click an agent to talk, ←/→ pages routes and Esc returns."},
	})
	helpActivityTab = helpSection("activity-tab", "Activity tab", [][2]string{
		{"pages", "Cycle visible pages with [ ] or Tab and Shift+Tab. Up and Down move within a page."},
		{"delivery", "People shows effective receiving settings and their sources. Enter adjusts one recipient. Use the action menu to change the base mode or prepare a rule."},
		{"routes", "Rows send to columns. In a narrow view the sender is at the top. Space finds a sender and recipient. Enter inspects actions. / selects a squad."},
		{"heat", "Talk counts cover both directions together over one hour. Each permission applies in one direction. Left and Right choose direction in Hot pairs."},
		{"rules", "Enter edits the selected rule. Ctrl+P picks recipients. Ctrl+T picks a schedule. Press e there for custom weekdays and hours. Check the impact preview before confirming."},
		{"savings", "Compare periods with Left and Right. Negative wake changes mean fewer interruptions. Avoided input and list prices are estimates."},
		{"usage", "Space switches between delivery history and token usage. Usage combines whole hourly or daily buckets."},
	})
	helpCheckJobs = helpSection("check-jobs", "check jobs", [][2]string{
		{"late", "The time passed and no run is recorded yet."},
		{"unapproved", "Approval is off for all check jobs, so this one runs without yours. tmt orch job approval on requires it again."},
	})
	helpChatDelivery = helpSection("chat-delivery", "chat delivery", [][2]string{
		{"direct message", "A person's eligible message goes straight to the agent's pane. Core settles the oldest open request after delivery; capture hooks do not decide eligibility."},
		{"request fallback", "If Core cannot offer direct input, the composer explains that it sent a request instead. A refusal keeps the draft; uncertain acceptance never resends."},
		{"Send now", "While a message you sent waits and Core says it can go now (held for a Digest checklist, or waiting to be typed), a Send now chip and Ctrl-S type it at once. With more than one it says Send N waiting: they go oldest first, and it stops at the first that cannot be sent. Core decides who may and what the state allows; its sentence is the result, and nothing is sent again by itself."},
		{"turn output", "Captured output appears under its message, marked truncated when needed. working… follows Core's pending or bound capture; Missing capture says no turn output was captured; it is never presented as a reply."},
	})
	helpEditor = helpSection("editor", "message editor", [][2]string{
		{"Enter", "while typing, send to the displayed recipient; while the @ or tmt/ picker is open, Enter/Tab insert the selected agent or terminal instead"},
		{"Shift+Enter / Ctrl+N", "Ctrl+N always inserts a new line; Alt+Enter and Ctrl+J do too; Shift+Enter needs enhanced key reporting (in tmux: extended-keys on and extended-keys-format csi-u)"},
		{"Esc", "leave the editor and keep its draft; drafts and folded pastes are session-only and do not survive restart"},
		{"arrows / Home / End", "move by grapheme or wrapped line; Shift selects; Ctrl-A/E: line edges"},
		{"^C / ^X / ^V", "copy, cut, paste; Cmd too where your terminal sends it (inside tmux most do not). ^C without a selection quits, or interrupts a terminal's program"},
		{"Cmd+A", "select all, where Cmd arrives; else triple-click or Shift+Home/End"},
		{"click / drag", "place the caret or select; double-click a word, triple-click a line; the release copies"},
		{"paste / Ctrl-P", "bracketed paste never sends; large pastes fold, Ctrl-P previews the range at the caret, Backspace/Delete removes a folded range"},
		{"@ / tmt/", "at a word start, pick an agent or a member terminal to mention; the sent text is tmt/<name> or tmt/terminal/<id>, shown as member > name, and never broadcasts"},
		{"response: s", "select exact response source with Shift-arrows or drag; y copies, a attaches its request and byte range to a draft without acknowledging it"},
		{"Alt-Backspace", "delete the word before the draft cursor"},
		{"native selection", "use the terminal emulator's selection override modifier, or use source selection inside the response reader"},
	})
	helpStaticSections = []tui.KeyHelpSection{helpWorkspace, helpReader}
)
