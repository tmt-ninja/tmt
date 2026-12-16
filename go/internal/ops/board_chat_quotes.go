package ops

import (
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Inline quote folds (composer/chat_quotes.rs): the editor owns every
// source byte; inputs keep only each quote fold's provenance.

// quoteSource is a quote's provenance: literal text, or an exact range of
// a known message.
type quoteSource struct {
	exact bool
	key   messageKey
	start int
	end   int
}

func lineBreaks(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func normalizedQuote(text string) string { return strings.TrimSuffix(lineBreaks(text), "\n") }

// quoteEnd is what a sent quote needs before the text after it so Markdown
// does not continue the quote: nothing when an empty line or nothing follows.
func quoteEnd(rest string) string {
	rest = lineBreaks(rest)
	if strings.TrimSpace(rest) == "" {
		return ""
	}
	same, next, found := strings.Cut(rest, "\n")
	if found && strings.TrimSpace(same) == "" {
		first, _, _ := strings.Cut(next, "\n")
		if next == "" || strings.TrimSpace(first) == "" {
			return ""
		}
		return "\n"
	}
	return "\n\n"
}

func quoteExcerpt(text string) string {
	raw := text
	if utf8.RuneCountInString(raw) > 120 {
		raw = string([]rune(raw)[:120])
	}
	excerpt := singleLine(lineBreaks(raw))
	if utf8.RuneCountInString(excerpt) > 60 {
		excerpt = string([]rune(excerpt)[:59]) + "…"
	}
	return excerpt
}

// blockquote quotes every source line without escaping (message.rs).
func blockquote(passage string) string {
	lines := strings.Split(passage, "\n")
	for index, line := range lines {
		if line == "" {
			lines[index] = ">"
		} else {
			lines[index] = "> " + line
		}
	}
	return strings.Join(lines, "\n")
}

// inlineQuote is one quoted line of at most 200 characters (message.rs).
func inlineQuote(passage string) string {
	flattened := strings.TrimRight(passage, "\r\n")
	flattened = strings.ReplaceAll(flattened, "\r\n", " ")
	flattened = strings.NewReplacer("\r", " ", "\n", " ").Replace(flattened)
	if runes := []rune(flattened); len(runes) > 200 {
		flattened = string(runes[:199]) + "…"
	}
	return `> "` + flattened + `"`
}

func foldAt(text *tui.Editor, at int) *tui.Fold {
	for index, fold := range text.Folds() {
		if fold.Source.Start <= at && at < fold.Source.End {
			return &text.Folds()[index]
		}
	}
	return nil
}

// insertQuote inserts a quote after the caret's logical line; a fold stays
// one unit, so no insertion splits its source.
func (input *boardInput) insertQuote(raw, author string, source quoteSource) bool {
	text := normalizedQuote(raw)
	if text == "" {
		return false
	}
	draft := input.text.String()
	end := input.text.Cursor()
	for {
		if fold := foldAt(&input.text, end); fold != nil {
			end = fold.Source.End
		}
		at := strings.IndexAny(draft[end:], "\r\n")
		if at < 0 {
			end = len(draft)
			break
		}
		at += end
		if fold := foldAt(&input.text, at); fold != nil {
			end = fold.Source.End
			continue
		}
		end = at
		break
	}
	afterBreak := end > 0 && strings.ContainsAny(draft[end-1:end], "\r\n") && foldAt(&input.text, end-1) == nil
	prefix := "\n"
	if end == 0 || afterBreak {
		prefix = ""
	}
	atEnd := end == len(draft)
	if len(draft)+len(prefix)+len(text)+1 > messageLimit {
		return false
	}
	name := author
	if runes := []rune(name); len(runes) > 40 {
		name = string(runes[:40])
	}
	label := "Quote · " + singleLine(name) + ": " + quoteExcerpt(raw) + " ×"
	editor := input.text.Clone()
	if !editor.ReplaceRange(tui.ByteRange{Start: end, End: end}, prefix, messageLimit) || !editor.InsertFolded(text, label, messageLimit) {
		return false
	}
	var id uint64
	found := false
	for _, fold := range editor.Folds() {
		if fold.Source.Start == end+len(prefix) {
			id, found = fold.ID, true
			break
		}
	}
	if !found {
		return false
	}
	// At the draft's end an empty line ends the quote; inside it the line
	// break that follows already does.
	if !(atEnd && editor.Insert("\n\n", messageLimit)) && !editor.Insert("\n", messageLimit) {
		return false
	}
	input.text = editor
	if input.inlineQuotes == nil {
		input.inlineQuotes = map[uint64]quoteSource{}
	}
	input.inlineQuotes[id] = source
	return true
}

// removeFold removes a fold's source; a quote also takes the empty line its
// insertion added while that line is still empty.
func (input *boardInput) removeFold(id uint64, source tui.ByteRange) {
	end := source.End
	if _, quote := input.inlineQuotes[id]; quote && strings.HasPrefix(input.text.String()[min(source.End, input.text.Len()):], "\n\n") {
		end += 2
	}
	input.text.ReplaceRange(tui.ByteRange{Start: source.Start, End: end}, "", messageLimit)
}

// retainQuoteSources drops provenance for folds the editor no longer has.
func (input *boardInput) retainQuoteSources() {
	for id := range input.inlineQuotes {
		kept := false
		for _, fold := range input.text.Folds() {
			kept = kept || fold.ID == id
		}
		if !kept {
			delete(input.inlineQuotes, id)
		}
	}
}

func cloneQuotes(quotes map[uint64]quoteSource) map[uint64]quoteSource {
	if len(quotes) == 0 {
		return nil
	}
	out := make(map[uint64]quoteSource, len(quotes))
	for id, source := range quotes {
		out[id] = source
	}
	return out
}

// quoteAuthor is a member's name for a quote's label.
func (a *boardApp) quoteAuthor(identity string) (string, bool) {
	snapshot := a.snapshot()
	if snapshot == nil || snapshot.Roster.Members[identity] == nil {
		return "", false
	}
	return snapshot.Roster.Members[identity].Name, true
}

// addChatQuote quotes text by author into the selected member's draft.
func (a *boardApp) addChatQuote(author, text string) {
	if text == "" {
		return
	}
	if len(text) > messageLimit {
		a.say("Quote exceeds the 1 MiB attachment limit; draft unchanged.")
		return
	}
	target := a.conversationTarget()
	if target == nil {
		a.say("Select a member before quoting into chat.")
		return
	}
	if a.input == nil || a.input.target == nil || *a.input.target != *target {
		name, ok := Str(a.targetRow(*target).Get("name"))
		if !ok {
			a.say("This member is no longer available; draft retained.")
			return
		}
		squad, _ := a.targetSquad(*target)
		a.composeTalk(*target, name, squad)
	}
	if a.input == nil {
		return
	}
	if !a.input.insertQuote(text, author, quoteSource{}) {
		a.say("Quote exceeds the 1 MiB attachment limit; draft unchanged.")
		return
	}
	a.rememberDraft()
	if message := a.messageTarget(); message != nil && a.input.target != nil && *message == *a.input.target {
		a.focus = 1
	}
}

// Exact response quotes retain byte ranges in the acquired source. A
// question stays tied to its request even when a newer reply is shown.
func (a *boardApp) quotesCurrent(target OpsTarget, input *boardInput) bool {
	var latest *convDetail
	for _, fold := range input.text.Folds() {
		q := input.inlineQuotes[fold.ID]
		if !q.exact {
			continue
		}
		var reply *convReply
		if q.key.kind == exchangeQuestion {
			reply = a.pendingQuestion(target, &q.key.request)
		} else {
			if latest == nil {
				latest = a.conversationDetail(target)
			}
			if latest != nil {
				reply = latest.reply
			}
		}
		if reply == nil || !reply.acquired || !reply.source || reply.key == nil || !reply.key.sameSource(q.key) || q.start < 0 || q.start >= q.end || q.end > len(reply.body) {
			return false
		}
		source := reply.body[q.start:q.end]
		text := input.text.String()[fold.Source.Start:fold.Source.End]
		if source != text && normalizedQuote(source) != text {
			return false
		}
	}
	return true
}
