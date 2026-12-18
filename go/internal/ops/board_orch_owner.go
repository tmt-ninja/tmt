package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Digest owner page in Activity's deck (board/digest_owner.rs): who
// tunes Digest, the last exchanges with it and its open suggestion cards.
// Apply goes through the orchestration preview, confirm and apply.

// ownerValue is a plan field's value as the plans list words it.
func ownerValue(field string, value any) string {
	if text, ok := value.(string); ok && text == "inherit" {
		return "inherit"
	}
	return orchFieldValue(field, value)
}

// ownerCardLines is what one card changes, then whom it affects.
func ownerCardLines(card *DigestSuggestion) (string, string) {
	var changes []string
	for _, change := range card.Changes {
		label := change.Field
		if label == "talkLimit" {
			label = "talk limit"
		}
		changes = append(changes, label+" "+ownerValue(change.Field, change.From)+" → "+ownerValue(change.Field, change.To))
	}
	affects := "affects no agent right now"
	if len(card.Affects) > 0 {
		var names []string
		for _, entry := range card.Affects {
			names = append(names, entry[1])
		}
		affects = "affects " + strings.Join(names, " ")
	}
	return strings.Join(changes, "   "), affects
}

// ownerDocument is the held document, or why there is none.
func (a *boardApp) ownerDocument() (*DigestOwnerDocument, *string, bool) {
	snapshot := a.orch.snapshot()
	if snapshot == nil || !snapshot.ownerRead {
		return nil, nil, false
	}
	return snapshot.owner, snapshot.ownerErr, true
}

func (a *boardApp) ownerOpenCards() []*DigestSuggestion {
	document, failure, ok := a.ownerDocument()
	if !ok || failure != nil || document == nil {
		return nil
	}
	var cards []*DigestSuggestion
	for i := range document.Suggestions {
		if document.Suggestions[i].State == "open" {
			cards = append(cards, &document.Suggestions[i])
		}
	}
	return cards
}

// ownerStatus is the Owner page status for the deck heading.
func (a *boardApp) ownerStatus() string {
	document, failure, ok := a.ownerDocument()
	switch {
	case !ok:
		return "loading"
	case failure != nil:
		return "unavailable"
	case document == nil || document.Owner == nil:
		return "no owner"
	}
	owner := document.Owner
	online := false
	if snapshot := a.snapshot(); snapshot != nil {
		if member := snapshot.Roster.Members[owner.ID]; member != nil && member.Presence != nil && *member.Presence {
			online = true
		}
	}
	if online {
		return owner.Name + " ✓ online"
	}
	return owner.Name + " offline"
}

// paintOwnerPage is the Owner page body under the deck heading.
func (a *boardApp) paintOwnerPage(buffer *tui.Buffer, body tui.Rect) {
	if body.Height == 0 || body.Width < 8 {
		return
	}
	look, state := a.look, &a.orch
	focused := state.section == sectionDeck
	text := func(y uint16, line tui.Line) {
		if y < body.Bottom() {
			tui.PaintLeft(buffer, tui.NewRect(body.X, y, body.Width, 1), line)
		}
	}
	document, failure, ok := a.ownerDocument()
	if !ok {
		text(body.Y, tui.StyledLine("Reading Digest owner…", look.role(clistyle.RoleMuted)))
		return
	}
	if failure != nil {
		text(body.Y, tui.StyledLine("✕ Could not read the Digest owner · "+*failure, look.role(clistyle.RoleBlocked)))
		return
	}
	if document == nil || document.Owner == nil {
		text(body.Y, tui.StyledLine("No agent is tuning Digest yet.", look.role(clistyle.RoleText)))
		text(body.Y+1, tui.StyledLine("Pick an agent to review delivery patterns.", look.role(clistyle.RoleMuted)))
		if y := body.Y + 3; y < body.Bottom() && a.orch.followNow {
			if body.Height >= 10 {
				guide := body
				takeTop(&guide, 6)
				paintSectionRule(buffer, takeTop(&guide, 1), "Handoff draft", tui.RawLine("Review before sending"), false, look)
				for _, line := range noteWrap(ownerGuide, int(guide.Width)-4) {
					if guide.Height == 0 {
						break
					}
					a.deckText(buffer, takeTop(&guide, 1), "  "+line, clistyle.RoleMuted)
				}
			}
			button := " Choose agent… "
			text(y, tui.LineFromSpans(tui.StyledSpan(button, look.role(clistyle.RoleSelection)), tui.RawSpan("   "),
				tui.StyledSpan("o", look.role(clistyle.RoleAccent)), tui.StyledSpan(" choose", look.role(clistyle.RoleMuted))))
			state.hits = append(state.hits, orchHit{tui.NewRect(body.X, y, uint16(len([]rune(button))), 1), orchControl{kind: controlOwnerChoose}})
		}
		return
	}
	owner := document.Owner
	var me *string
	if a.view != nil {
		me = a.view.meID
	}
	bold := func(style tui.Style) tui.Style { return style.WithModifier(tui.ModifierBold) }
	wide := max(int(satSub16(body.Width, 4)), 8)
	var said []tui.Line
	var talk []ownerSaid
	if snapshot := state.snapshot(); snapshot != nil {
		talk = snapshot.ownerTalk
	}
	for _, entry := range talk {
		var who tui.Span
		switch {
		case entry.sender == nil:
			who = tui.StyledSpan(owner.Name, bold(look.role(clistyle.RoleText)))
		case me != nil && *entry.sender == *me:
			who = tui.StyledSpan("You", bold(look.role(clistyle.RoleAccent)))
		default:
			name := "someone"
			if entry.senderName != nil {
				name = *entry.senderName
			}
			who = tui.StyledSpan(name, bold(look.role(clistyle.RoleMuted)))
		}
		said = append(said, tui.LineFromSpans(tui.StyledSpan("│ ", look.role(clistyle.RoleDim)), who))
		lines := noteWrap(safe(entry.text), wide)
		for _, line := range lines[:min(len(lines), 3)] {
			said = append(said, tui.LineFromSpans(tui.StyledSpan("│   ", look.role(clistyle.RoleDim)), tui.StyledSpan(line, look.role(clistyle.RoleText))))
		}
	}
	inner := max(int(satSub16(body.Width, 7)), 8)
	open := a.ownerOpenCards()
	cards := make([][]string, len(open))
	for i, card := range open {
		changes, affects := ownerCardLines(card)
		cards[i] = append(noteWrap(changes, inner), noteWrap(affects, inner)...)
	}
	height := func(lines []string) uint16 { return uint16(len(lines)) + 3 }
	selected := min(state.ownerCard, max(len(cards)-1, 0))
	// The selected card keeps its rows; the conversation shows its latest lines above it.
	if len(cards) == 0 && len(said) == 0 {
		text(body.Y, tui.StyledLine("No open suggestions.", look.role(clistyle.RoleMuted)))
		text(body.Y+2, tui.StyledLine("Enter   Message "+singleLine(owner.Name), look.role(clistyle.RoleAccent)))
	}
	var cardRows uint16
	if len(cards) > 0 {
		cardRows = height(cards[selected])
	}
	saidRows := int(satSub16(body.Height, cardRows))
	y := body.Y
	for _, line := range said[max(len(said)-saidRows, 0):] {
		text(y, line)
		y++
	}
	// Start late enough that the selected card is drawn whole, with a line for those above.
	room := satSub16(body.Bottom(), y)
	start := 0
	for start < selected {
		var used uint16
		if start > 0 {
			used = 1
		}
		for _, lines := range cards[start : selected+1] {
			used += height(lines)
		}
		if used <= room {
			break
		}
		start++
	}
	if start > 0 && height(cards[selected]) < room {
		text(y, tui.StyledLine(fmt.Sprintf("   … %d earlier suggestions above", start), look.role(clistyle.RoleMuted)))
		y++
	}
	for index := start; index < len(cards); index++ {
		lines := cards[index]
		h := height(lines)
		if y+h > body.Bottom() {
			if y < body.Bottom() {
				text(y, tui.StyledLine(fmt.Sprintf("   … %d more suggestions below", len(cards)-index), look.role(clistyle.RoleMuted)))
			}
			break
		}
		area := tui.NewRect(body.X+3, y, satSub16(body.Width, 3), h)
		chosen := focused && index == selected
		border := look.role(clistyle.RoleDim)
		if chosen {
			border = look.role(clistyle.RoleAccent)
		}
		tui.Outline{Title: tui.LineFromSpans(tui.RawSpan(" Suggested change · "), tui.RawSpan(safe(open[index].PlanName)), tui.RawSpan(" ")),
			Border: border, TitleStyle: look.role(clistyle.RoleText)}.Paint(area, buffer)
		for offset, line := range lines {
			tui.PaintLeft(buffer, tui.NewRect(area.X+2, y+1+uint16(offset), satSub16(area.Width, 4), 1), tui.StyledLine(line, look.role(clistyle.RoleText)))
		}
		buttons := y + h - 2
		apply := tui.NewRect(area.X+2, buttons, 10, 1)
		dismiss := tui.NewRect(apply.Right()+2, buttons, 9, 1)
		button := func(rect tui.Rect) tui.Style {
			if rect == a.pointerCue {
				return look.focusStyle()
			}
			if rect == apply && chosen {
				return look.role(clistyle.RoleSelection)
			}
			return look.role(clistyle.RoleKeycap)
		}
		tui.PaintLeft(buffer, apply, tui.StyledLine(" Preview… ", button(apply)))
		tui.PaintLeft(buffer, dismiss, tui.StyledLine(" Dismiss ", button(dismiss)))
		// Pointer lookup is first-match. Buttons must precede the card.
		state.hits = append(state.hits, orchHit{apply, orchControl{kind: controlOwnerApply, index: index}},
			orchHit{dismiss, orchControl{kind: controlOwnerDismiss, index: index}},
			orchHit{area, orchControl{kind: controlOwnerCard, index: index}})
		y += h
	}
}

// ownerGuide is what the person sends the owner after choosing it.
const ownerGuide = "You are now the Digest owner. Read `tmt digest usage`, `tmt digest decisions` and " +
	"`tmt digest status`, and when a plan change would help, propose it with " +
	"`tmt ops squad digest suggest --plan <plan> --set FIELD=VALUE --note <why>`. It shows up as a " +
	"card in Ops Activity; nothing changes until I press Apply. Never change Digest or plan settings " +
	"yourself. You may review on a schedule with an Ops timer and only leave suggestions."

// ownerToggle is c: the deck opens its Owner page and takes focus.
func (a *boardApp) ownerToggle() {
	a.orch.deck, a.orch.section = deckOwner, sectionDeck
}

// ownerBound is a key on the Owner page; false keeps its usual meaning.
func (a *boardApp) ownerBound(name string) bool {
	count := len(a.ownerOpenCards())
	card := min(a.orch.ownerCard, max(count-1, 0))
	switch name {
	case "AllowOnce":
		a.ownerControl(orchControl{kind: controlOwnerApply, index: card})
	case "DismissSuggestion":
		a.ownerControl(orchControl{kind: controlOwnerDismiss, index: card})
	case "PlanOnly":
		a.ownerTalk("")
	case "Previous":
		a.orch.ownerCard = max(card-1, 0)
	case "Next":
		a.orch.ownerCard = min(card+1, max(count-1, 0))
	case "First":
		a.orch.ownerCard = 0
	case "Last":
		a.orch.ownerCard = max(count-1, 0)
	case "ReleaseHeld", "JobPause", "JobRun", "JobNew", "OrchestrationEdit", "PlanToggle", "FocusHour", "EndFocus":
	default:
		return false
	}
	return true
}

func (a *boardApp) ownerControl(control orchControl) {
	a.orch.section, a.orch.deck = sectionDeck, deckOwner
	if !a.orch.followNow && control.kind != controlOwnerCard {
		a.say("Return to Now before changing the Digest owner or suggestions.")
		return
	}
	document, failure, ok := a.ownerDocument()
	if !ok || failure != nil || document == nil {
		a.say("The Digest owner is not read yet; refresh first.")
		return
	}
	revision, owner := document.Revision, document.Owner
	cards := a.ownerOpenCards()
	card := func(index int) *DigestSuggestion {
		if index < 0 || index >= len(cards) {
			return nil
		}
		return cards[index]
	}
	switch control.kind {
	case controlOwnerChoose:
		snapshot := a.snapshot()
		if snapshot == nil {
			a.say("The workspace has not loaded.")
			return
		}
		var members []*OpsMember
		for _, member := range snapshot.Roster.Members {
			if owner == nil || owner.ID != member.ID {
				members = append(members, member)
			}
		}
		slices.SortFunc(members, func(x, y *OpsMember) int {
			return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.ID, y.ID))
		})
		var entries []boardMenuEntry
		for _, member := range members {
			entries = append(entries, boardMenuEntry{label: safe(member.Name), kind: choiceAction,
				id: fmt.Sprintf("digest-owner:%d:%s\x00%s", revision, member.ID, member.Name)})
		}
		if owner != nil {
			entries = append(entries, boardMenuEntry{label: "Remove current owner…", kind: choiceAction, id: fmt.Sprintf("digest-owner:%d:", revision)})
		}
		if len(entries) == 0 {
			a.say("No agent is observed to choose.")
			return
		}
		a.menu = &boardMenu{title: "Digest owner · choose agent", entries: entries}
		a.menu.allowFilter(nil)
	case controlOwnerCard:
		a.orch.ownerCard = control.index
	case controlOwnerApply:
		chosen := card(control.index)
		if chosen == nil {
			a.say("No suggestion is selected.")
			return
		}
		a.orch.ownerCard = control.index
		a.orch.ownerPending = &ownerPending{id: chosen.ID, mutation: Encode(chosen.Mutation)}
		mutation, _ := Decode([]byte(Encode(chosen.Mutation)))
		object, _ := mutation.(*Object)
		a.orchPreview("Suggested change · "+chosen.PlanName, object)
	case controlOwnerDismiss:
		chosen := card(control.index)
		if chosen == nil {
			a.say("No suggestion is selected.")
			return
		}
		id, rev := chosen.ID, document.Revision
		a.confirmWith("Dismiss suggestion?", []string{singleLine(chosen.PlanName) + "  ·  " + singleLine(chosen.ByName), "The rule will not change."}, "Dismiss", false, func(a *boardApp) {
			doc, err, ok := a.ownerDocument()
			if !ok || err != nil || doc == nil || doc.Revision != rev || !a.orch.followNow || !slices.ContainsFunc(a.ownerOpenCards(), func(c *DigestSuggestion) bool { return c.ID == id }) {
				a.say("Suggestions changed. Check the current list.")
				return
			}
			a.ownerSettle(id, nil)
		})
	}
}

// ownerPending is the card whose reviewed change is being applied.
type ownerPending struct{ id, mutation string }

// ownerChosen applies a choice from the owner menu.
func (a *boardApp) ownerChosen(choice string) {
	revisionText, rest, _ := strings.Cut(choice, ":")
	var revision uint64
	if _, err := fmt.Sscan(revisionText, &revision); err != nil {
		return
	}
	var owner *DigestOwner
	if id, name, ok := strings.Cut(rest, "\x00"); ok {
		owner = &DigestOwner{ID: id, Name: name}
	}
	title, action := "Remove Digest owner?", "Remove"
	lines := []string{"No agent will be assigned. Delivery rules stay in effect."}
	if owner != nil {
		title, action = "Assign "+singleLine(owner.Name)+"?", "Assign"
		lines = []string{"This agent will suggest Digest changes for your review.", "You still approve the rules. No message is sent now."}
	}
	a.confirmWith(title, lines, action, false, func(a *boardApp) {
		doc, err, ok := a.ownerDocument()
		if !ok || err != nil || doc == nil || doc.Revision != revision || !a.orch.followNow {
			a.say("Owner changed. Refresh and choose again.")
			return
		}
		if owner != nil {
			snap := a.snapshot()
			if snap == nil || snap.Roster.Members[owner.ID] == nil || snap.Roster.Members[owner.ID].Name != owner.Name {
				a.say("This agent changed. Refresh and choose again.")
				return
			}
		}
		a.assignOwner(revision, owner)
	})
}

func (a *boardApp) assignOwner(revision uint64, owner *DigestOwner) {
	a.submit("", func(core *Core) func(*boardApp) {
		person, err := digestPerson(core)
		if err == nil {
			var root string
			if root, err = stateRoot(core); err == nil {
				_, err = assignDigestOwner(root, revision, owner, person, uint64(time.Now().UnixMilli()))
			}
		}
		return func(a *boardApp) {
			a.refreshWanted = true
			a.orch.requested = nil
			if err != nil {
				a.notice = &boardNotice{text: a.noticeNames(err.Message), failed: true}
				return
			}
			a.orch.ownerCard = 0
			if owner == nil {
				a.say("No agent tunes Digest now.")
				return
			}
			a.say(owner.Name + " now tunes Digest.")
			a.ownerTalkTo(owner, ownerGuide)
		}
	})
}

// ownerSettle closes a card: applied with Core's revision, or dismissed.
func (a *boardApp) ownerSettle(id string, applied *uint64) {
	a.submit("", func(core *Core) func(*boardApp) {
		person, err := digestPerson(core)
		if err == nil {
			var root string
			if root, err = stateRoot(core); err == nil {
				state := "dismissed"
				if applied != nil {
					state = "applied"
				}
				_, err = settleDigestSuggestion(root, id, state, person, applied, uint64(time.Now().UnixMilli()))
			}
		}
		return func(a *boardApp) {
			a.refreshWanted = true
			a.orch.requested = nil
			switch {
			case err != nil:
				a.notice = &boardNotice{text: a.noticeNames(err.Message), failed: true}
			case applied == nil:
				a.say("Suggestion dismissed; nothing changed.")
			}
		}
	})
}

// ownerTalk is Enter: the Talk composer, addressed to the owner.
func (a *boardApp) ownerTalk(guide string) {
	document, failure, ok := a.ownerDocument()
	if !ok || failure != nil || document == nil {
		return
	}
	if document.Owner == nil {
		a.ownerControl(orchControl{kind: controlOwnerChoose})
		return
	}
	a.ownerTalkTo(document.Owner, guide)
}

func (a *boardApp) ownerTalkTo(owner *DigestOwner, guide string) {
	snapshot := a.snapshot()
	var target *OpsTarget
	if snapshot != nil {
		for row := range snapshot.Rows {
			if row.Kind != TargetMember || row.Identity != owner.ID {
				continue
			}
			if a.workspace.Selected != nil && row == *a.workspace.Selected {
				target = &row
				break
			}
			if target == nil || row.Room < target.Room {
				target = &row
			}
		}
	}
	if target == nil {
		a.say(owner.Name + " is not observed in Agents.")
		return
	}
	if a.modalOpen() || a.input != nil {
		a.say("Finish the open editor before messaging the owner.")
		return
	}
	fromActivity := a.tab == TabActivity
	a.showConversation(*target)
	a.returnToActivity = fromActivity
	a.composeMessage()
	if guide != "" && a.input != nil && a.input.target != nil && *a.input.target == *target {
		if a.input.text.String() != "" || len(a.input.inlineQuotes) > 0 {
			a.say("Your saved draft is open. The owner guide was not inserted.")
			return
		}
		a.input.text = tui.NewEditor(guide)
	}
}

// ownerApplied settles the card whose reviewed change was applied; false
// when the apply was not a card's.
func (a *boardApp) ownerApplied(preview, result any) bool {
	pending := a.orch.ownerPending
	if pending == nil || Encode(Path(preview, "mutation")) != pending.mutation {
		return false
	}
	a.orch.ownerPending = nil
	for _, card := range a.ownerOpenCards() {
		if card.ID == pending.id {
			// The card keeps what changed; the notice fits a narrow footer.
			a.say("✓ Applied " + card.PlanName + " (suggested by " + card.ByName + ").")
		}
	}
	revision, _ := U64(Path(result, "configurationRevision"))
	a.ownerSettle(pending.id, &revision)
	return true
}

// ownerConflict words a card's stale change; false when the failure was
// not a card's.
func (a *boardApp) ownerConflict(err *SquadError, mutation any) bool {
	pending := a.orch.ownerPending
	if err.Code != "ORCH_CONFLICT" || pending == nil || Encode(mutation) != pending.mutation {
		return false
	}
	a.orch.ownerPending = nil
	name := "the owner"
	if document, _, _ := a.ownerDocument(); document != nil && document.Owner != nil {
		name = document.Owner.Name
	}
	a.notice = &boardNotice{text: a.noticeNames("Rule changed since this suggestion; ask " + name + " again."), failed: true}
	a.refreshWanted = true
	return true
}
