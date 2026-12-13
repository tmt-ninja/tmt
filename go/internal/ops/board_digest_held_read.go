package ops

import (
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
		msg, err := sendNow(core, actor, request, name)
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
