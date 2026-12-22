package ops

import (
	"fmt"
	"strings"
	"time"
)

type heldItem struct {
	request, sender, preview string
	at                       uint64
}

type heldPage struct {
	items   []heldItem
	more    bool
	problem string
}

// The effective policy is display-only. If the overview is unavailable,
// the panel still shows the member's configured Digest setting.
type heldReceiving struct {
	mode, source string
	nextChange   *uint64
}

func readHeldReceiving(core *Core, id, name string) *heldReceiving {
	doc, err := core.APIWithin("orchestration.read", Obj("view", "overview", "rangeDays", Num(1), "memberQuery", name), time.Second)
	if err != nil {
		return nil
	}
	members, _ := Arr(Path(doc, "members"))
	for _, member := range members {
		if Path(member, "identityId") != id {
			continue
		}
		field := Path(member, "effective", "receiving")
		mode, _ := Str(Path(field, "value", "mode"))
		switch mode {
		case "direct", "auto":
		case "hold":
			mode = "hold all"
		case "urgent":
			mode = "urgent only"
		case "batch":
			ms, ok := U64(Path(field, "value", "intervalMs"))
			if !ok || ms == 0 {
				return nil
			}
			for _, unit := range []struct {
				ms    uint64
				label string
			}{{3600000, "h"}, {60000, "m"}, {1000, "s"}, {1, "ms"}} {
				if ms%unit.ms == 0 {
					mode = fmt.Sprintf("batch %d%s", ms/unit.ms, unit.label)
					break
				}
			}
		default:
			return nil
		}
		source, _ := Str(Path(field, "source", "kind"))
		if source == "" {
			return nil
		}
		if planID, ok := Str(Path(field, "source", "planId")); ok {
			plans, _ := Arr(Path(doc, "plans"))
			for _, plan := range plans {
				if Path(plan, "id") == planID {
					if title, ok := Str(Path(plan, "name")); ok && title != "" {
						source = title
					}
					break
				}
			}
		}
		next, _ := digestNullable(member, "nextChangeAtMs")
		return &heldReceiving{mode, singleLine(source), next}
	}
	return nil
}

// Only incoming requests in the recipient's unassigned batch are actionable.
// All eight pages share one deadline. Discard partial results on any failure.
func readHeld(core *Core, id string) heldPage {
	deadline := time.Now().Add(4 * time.Second)
	invalid := heldPage{problem: "Could not verify the held messages."}
	var page heldPage
	var after uint64
	for range 8 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return heldPage{problem: "Timed out reading held messages."}
		}
		doc, err := core.APIWithin("digest.checklist.read", Obj("identityId", id, "limit", Num(32), "after", Num(after)), remaining)
		if err != nil {
			return heldPage{problem: err.Message}
		}
		rows, ok := Arr(Path(doc, "items"))
		if !ok || len(rows) > 32 || Path(doc, "identityId") != id || Path(doc, "checklistId") != nil {
			return invalid
		}
		for _, row := range rows {
			if Path(row, "source") != "incoming" {
				continue
			}
			request, _ := Str(Path(row, "requestId"))
			at, valid := U64(Path(row, "createdAtMs"))
			if !valid || !strings.HasPrefix(request, "req_") {
				return invalid
			}
			sender, ok := Str(Path(row, "sender", "name"))
			if !ok {
				sender = "Unknown sender"
			}
			preview, ok := Str(Path(row, "preview"))
			if !ok {
				preview = "Preview unavailable"
			}
			page.items = append(page.items, heldItem{request, singleLine(sender), singleLine(preview), at})
		}
		next, present := digestField(doc, "nextAfter")
		if present && next == nil {
			return page
		}
		cursor, ok := U64(next)
		if !ok || cursor <= after {
			return invalid
		}
		after = cursor
	}
	page.more = true
	return page
}

func deliverHeld(core *Core, actor, id, name, request string) (string, bool) {
	person, err := Person(core)
	if err != nil {
		return err.Message, false
	}
	if person == nil || person.ID != actor {
		return "The sender changed. Open held messages again.", false
	}
	if request != "" {
		msg, _, err := sendNow(core, actor, request, name)
		if err != nil {
			return err.Message, false
		}
		return msg, true
	}
	input := Obj("identityId", id)
	due, err := core.API("digest.checklist.dueNow", input)
	if err != nil {
		return err.Message, false
	}
	count, ok := U64(Path(due, "heldCount"))
	if !ok || Path(due, "identityId") != id {
		return "Could not confirm the held batch.", false
	}
	if count == 0 {
		return "No unclaimed batch remains for " + name + ".", true
	}
	result, err := core.API("digest.checklist.flush", input)
	if err != nil {
		return err.Message, false
	}
	if Path(result, "identityId") != id {
		return "Could not confirm the recipient.", false
	}
	switch Path(result, "state") {
	case "delivered":
		return "Delivered a Digest batch to " + name + ".", true
	case "not_idle", "nothing_due", "unavailable":
		return name + " cannot receive this batch yet. It remains due.", false
	case "uncertain":
		return "Batch delivery is uncertain. It was not offered again.", false
	default:
		return "Could not confirm batch delivery.", false
	}
}
