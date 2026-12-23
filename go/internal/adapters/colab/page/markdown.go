package page

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

func when(ms uint64) string {
	if ms >= 253402300800000 {
		return "unix ms " + number(ms)
	}
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02 15:04:05 UTC")
}
func code(value string, block bool) string {
	var b strings.Builder
	run, longest := 0, 0
	for _, r := range value {
		if r == 96 {
			run++
			longest = max(run, longest)
		} else {
			run = 0
		}
		if !(block && (r == '\n' || r == '\t')) && (unicode.IsControl(r) || r == 0xfeff || r == 0x200e || r == 0x200f || r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069) {
			fmt.Fprintf(&b, "\\u{%x}", r)
		} else {
			b.WriteRune(r)
		}
	}
	text := b.String()
	if block {
		ticks := strings.Repeat("`", max(3, longest+1))
		return ticks + "\n" + text + "\n" + ticks
	}
	if text == "" {
		return "(none)"
	}
	ticks := strings.Repeat("`", longest+1)
	if strings.Trim(text, "` ") != text {
		text = " " + text + " "
	}
	return ticks + text + ticks
}
func (c Conversations) Markdown() string {
	var b strings.Builder
	line := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	line("# Conversations\n")
	line("- Page: %s", code(c.Title, false))
	line("- Page ID: %s", c.PageID)
	line("- Space: %s", c.SpaceID)
	line("- Epoch: %s", c.Epoch)
	line("- Membership head: revision %s, %s\n", c.MembershipHead.Revision, c.MembershipHead.StatementHash)
	line("Names and times are labels asserted by each writer. They are not verified identities or clocks.\n")
	line("## Threads (%d)\n", len(c.Threads))
	if len(c.Threads) == 0 {
		line("No threads.\n")
	}
	threads := slices.Clone(c.Threads)
	slices.SortStableFunc(threads, func(a, b Thread) int { return cmp.Compare(integer(a.At), integer(b.At)) })
	for i, t := range threads {
		status := "open"
		if t.Resolved {
			status = "resolved"
		}
		if t.Deleted {
			status = "deleted"
		}
		line("### Thread %d\n", i+1)
		line("- Thread ID: %s:%s", t.Writer, t.Id)
		line("- Status: %s", status)
		line("- Started by: %s%s at %s\n", code(t.DeviceName, false), guestNote(t.Guest), when(integer(t.At)))
		if s := t.Status; s != nil {
			label := "Reopened"
			if t.Resolved {
				label = "Resolved"
			}
			actor := str(s["deviceName"])
			if s["actor"] == "agent" {
				actor = cmp.Or(str(s["agentName"]), "Agent")
			}
			line("- %s by: %s at %s\n", label, code(actor, false), when(integer(s["at"])))
			for _, n := range t.Notifications {
				line("- Notification %s: %s\n", n["operationId"], n["reason"])
			}
		}
		q, _ := t.Anchor.(*Quote)
		if block, ok := t.Anchor.(BlockAnchor); ok {
			line("Block: %s\n", code(block.Block, false))
			q = block.Quote
		}
		if q == nil {
			line("Quoted text: none\n")
		} else {
			line("Quoted text:\n\n%s\n", code(q.Exact, true))
		}
		for j, m := range t.Comments {
			line("#### Comment %d\n", j+1)
			line("- Comment ID: %s:%s", m.Writer, m.Id)
			line("- By: %s%s at %s (writer %s)", code(m.DeviceName, false), guestNote(m.Guest), when(integer(m.At)), m.Writer)
			line("- Revision: %s", m.Revision)
			for _, a := range m.Attachments {
				line("- Attachment: %s %s (%s, %d bytes)", a.Id, code(a.Name, false), a.MediaType, a.SizeBytes)
			}
			if m.Deleted {
				line("\nDeleted.\n")
			} else {
				line("\n%s\n", code(m.Body, true))
			}
		}
	}
	line("## Asks (%d)\n", len(c.Asks))
	if len(c.Asks) == 0 {
		line("No asks.\n")
	}
	asks := slices.Clone(c.Asks)
	slices.SortStableFunc(asks, func(a, b Ask) int { return cmp.Compare(a.IssuedAt, b.IssuedAt) })
	for i, a := range asks {
		line("### Ask %d\n", i+1)
		line("- Operation ID: %s", a.OperationID)
		line("- Asked by: %s at %s (writer %s)", code(a.DeviceName, false), when(a.IssuedAt), a.Writer)
		line("- Agent: %s (%s) on machine %s", code(a.AgentName, false), a.Agent, a.Machine)
		line("- Thread: %s", a.Thread)
		state := a.State
		if a.Reason != nil {
			state += " (" + str(a.Reason) + ")"
		}
		line("- State: %s", state)
		line("- Request ID: %s\n", cmp.Or(str(a.RequestID), "none"))
		line("Message sent:\n\n%s\n", code(a.Message, true))
		if a.Reply != nil {
			line("Reply:\n\n%s\n", code(a.Reply.Body, true))
		} else {
			line("No reply recorded.\n")
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// guestNote marks what the owner did not write.
func guestNote(guest bool) string {
	if guest {
		return " (guest, not the owner)"
	}
	return ""
}
