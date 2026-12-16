package ops

import (
	"sort"
	"strings"
)

// What the list overlay shows of each item: its status, its title, its
// link and who added it when (board/conversation_checklist/rows.rs).

const (
	// notesOpenMark is an open item's box to tick; ○ stays "off" (#7256).
	notesOpenMark = "□"
	notesDoneMark = "✓"
	// notesLinkMark leads a link, so a link never rests on its colour alone.
	notesLinkMark = "↗"
)

type notesRow struct {
	id        ChecklistID
	link      bool
	title     string
	completed bool
	reference *string
	// address is the reference as the second line shows it, whole; empty
	// for a todo.
	address string
	// byline is `who · age`; empty when nothing is known.
	byline string
}

// notesRows are the nonarchived items, open before completed, each in
// stored order.
func notesRows(preview *ChecklistPreview, nowMS uint64, clock *frameClock) []notesRow {
	var rows []notesRow
	for _, view := range preview.Current.Items {
		item := view.Item
		if item.Archived {
			continue
		}
		row := notesRow{id: item.ID, link: item.Content.Reference != nil, title: item.Content.Title, completed: item.Complete,
			reference: item.Content.Reference}
		if item.Added != nil {
			row.byline = notesWho(preview, *item.Added) + " · " + clock.age(nowMS, item.Added.AtMS)
		}
		if item.Content.Reference != nil {
			row.address = notesAddress(*item.Content.Reference)
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return !rows[i].completed && rows[j].completed })
	return rows
}

// notesWho is you, a member of the room by name, or the start of an
// identity the room no longer lists.
func notesWho(preview *ChecklistPreview, stamp ChecklistStamp) string {
	if stamp.By == preview.ActorID {
		return "you"
	}
	for _, member := range preview.Members {
		if member.ID == stamp.By {
			return member.Name
		}
	}
	return firstChars(string(stamp.By), 8)
}

func firstChars(text string, n int) string {
	runes := []rune(text)
	return string(runes[:min(n, len(runes))])
}

// notesAddress never shortens a reference past what names its target: a
// GitHub issue or pull request reads `owner/repo#N`; any other address
// reads whole, without its scheme.
func notesAddress(reference string) string {
	rest := reference
	if _, after, ok := strings.Cut(reference, "://"); ok {
		rest = after
	}
	path := rest
	if at := strings.IndexAny(rest, "?#"); at >= 0 {
		path = rest[:at]
	}
	var parts []string
	for _, part := range strings.Split(path, "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 5 && strings.EqualFold(parts[0], "github.com") && (parts[3] == "issues" || parts[3] == "pull") &&
		strings.Trim(parts[4], "0123456789") == "" && len(path) == len(rest) {
		return parts[1] + "/" + parts[2] + "#" + parts[4]
	}
	return rest
}
