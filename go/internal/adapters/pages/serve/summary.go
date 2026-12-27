package serve

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Emit a display row only for a verified block page. Pages requiring an
// answer-form binding must not appear to have no pending questions: with
// no verified count (open is nil) a page with questions has no row.
func blockSummary(v *page.View, ids []string, numbers map[string]string, open *int) json.RawMessage {
	needsYou := 0
	if open != nil {
		needsYou = *open
	} else if hasQuestions(v) {
		return nil
	}
	raw, err := json.Marshal(blockActivity(v, ids, numbers, needsYou))
	if err != nil {
		return nil
	}
	return raw
}

// blockActivity is a block page's display row, with the questions still
// waiting for the reader counted by the caller from verified states.
func blockActivity(v *page.View, ids []string, numbers map[string]string, needsYou int) object {
	meta, _ := v.Content["meta"].(object)
	blocks, _ := v.Content["blocks"].(object)
	discussion := v.Conversations()
	comments := 0
	for _, thread := range discussion.Threads {
		if thread.Deleted || thread.Anchor == nil {
			continue
		}
		for _, comment := range thread.Comments {
			if !comment.Deleted && !strings.HasPrefix(comment.Body, "Answer to \u201c") {
				comments++
			}
		}
	}
	row := object{"comments": comments, "waiting": needsYou > 0, "needsYou": needsYou}
	if author, ok := meta["originalAuthor"].(string); ok {
		row["author"] = author
	}
	if icon, ok := meta["icon"].(string); ok {
		row["icon"] = icon
	}
	fields := object{}
	if owner := colabschema.PageOwner(meta); owner != nil {
		fields["owner"] = owner
	}
	for _, key := range []string{"priority", "next", "blocked", "team", "agent"} {
		if value, ok := meta[key]; ok {
			fields[key] = value
		}
	}
	if len(fields) > 0 {
		row["fields"] = fields
	}
	done, total := 0, 0
	var todos []object
	for _, id := range ids {
		block, _ := blocks[id].(object)
		if colabschema.BlockHidden(blocks, id) {
			continue
		}
		props, _ := block["props"].(object)
		checked := props["checked"] == true
		total++
		if checked {
			done++
		}
		if len(todos) >= 64 {
			continue
		}
		text, _ := block["text"].(object)
		line, _ := text["s"].(string)
		if len(line) > 256 {
			end := 256
			for !utf8.RuneStart(line[end]) {
				end--
			}
			line = line[:end]
		}
		item := object{"id": id, "text": line, "checked": checked}
		if number := numbers[id]; number != "" {
			item["number"] = number
		}
		for _, key := range []string{"assignee", "due"} {
			if value, _ := props[key].(string); value != "" {
				item[key] = value
			}
		}
		todos = append(todos, item)
	}
	if total > 0 {
		row["todoCount"] = object{"done": done, "total": total}
		row["todos"] = todos
	}
	return row
}

// ListSummary is the page list's display row for a verified block page, as a
// read-only caller sees it: no work numbers are issued for it.
func ListSummary(v *page.View) json.RawMessage {
	if meta, _ := v.Content["meta"].(object); meta["pageType"] != "blocks" {
		if progress := SectionProgress(v); progress != nil {
			raw, _ := json.Marshal(object{"sectionProgress": progress})
			return raw
		}
		return nil
	}
	return blockSummary(v, v.TodoIDs(), nil, nil)
}

func hasQuestions(v *page.View) bool {
	meta, _ := v.Content["meta"].(object)
	if questions, _ := meta["questions"].([]any); len(questions) > 0 {
		return true
	}
	blocks, _ := v.Content["blocks"].(object)
	for id, raw := range blocks {
		if block, _ := raw.(object); block["type"] == "question" && !colabschema.BlockHidden(blocks, id) {
			return true
		}
	}
	return false
}

// openQuestions counts the verified question states still open for the
// reader, as the page's summary details count them. One that is not on the page
// now, as in an archived topic, waits for nobody.
func openQuestions(v *page.View, states []any) int {
	blocks, structured := v.Content["blocks"].(object)
	open := 0
	for _, item := range states {
		q, _ := item.(object)
		if id := str(q["id"]); q["state"] == "open" && (!structured || blocks[id] != nil && !colabschema.BlockHidden(blocks, id)) {
			open++
		}
	}
	return open
}
