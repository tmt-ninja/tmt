package ops

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Resolved member references over the held identity inventory
// (member_links.rs): display keeps its own geometry; the raw source stays.

// resolvedMention is one member or terminal reference in a text.
type resolvedMention struct {
	start, end int
	// identity is the member, or a live terminal's owner; empty for an ended terminal.
	identity string
	name     string
	terminal string
}

// terminalUnlisted is a terminal reference no list has named yet.
const terminalUnlisted = "terminal not listed yet"

// terminalReference is how a message names one member terminal (#7184).
const terminalReference = "tmt/terminal/"

// terminalLink is a listed terminal's owner and its member > name label.
type terminalLink struct{ identity, label string }

func terminalIDPrefix(text string) (string, bool) {
	if len(text) < 37 || !strings.HasPrefix(text, "term_") {
		return "", false
	}
	for _, b := range []byte(text[5:37]) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return "", false
		}
	}
	return text[:37], true
}

// fullWidthStops end a link: CJK prose puts them right after an address.
var fullWidthStops = []rune{'。', '，', '、', '）', '」', '』', '！', '？', '；', '：'}

// wordToken is a word without trailing spaces and closing punctuation.
func wordToken(word string) string {
	return strings.TrimRightFunc(word, func(c rune) bool {
		return unicode.IsSpace(c) || strings.ContainsRune(".,!)]:;", c) || slices.Contains(fullWidthStops, c)
	})
}

// linkRange is where a bare link sits in a token: at its start, or after
// prose glued to it with no space; it ends at full-width punctuation.
func linkRange(token string) (int, int) {
	start := 0
	for at := 0; at < len(token); {
		index := strings.Index(token[at:], "http")
		if index < 0 {
			break
		}
		index += at
		rest := token[index:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			if before, _ := utf8.DecodeLastRuneInString(token[:index]); index > 0 && !(before < 128 && (unicode.IsLetter(before) || unicode.IsDigit(before))) {
				start = index
				break
			}
		}
		at = index + 4
	}
	rest := token[start:]
	if stop := strings.IndexFunc(rest, func(c rune) bool { return slices.Contains(fullWidthStops, c) }); stop >= 0 {
		rest = rest[:stop]
	}
	return start, start + len(wordToken(rest))
}

// isBareURL is a bare web link the board opens.
func isBareURL(token string) bool {
	if !strings.HasPrefix(token, "http") || len(token) > 4096 {
		return false
	}
	_, err := webLink(token)
	return err == nil
}

// bareURLs are the byte ranges of bare web links in plain text.
func bareURLs(text string) [][2]int {
	var found [][2]int
	offset := 0
	for _, word := range splitInclusiveSpace(text) {
		token := wordToken(word)
		start, end := linkRange(token)
		if isBareURL(token[start:end]) {
			found = append(found, [2]int{offset + start, offset + end})
		}
		offset += len(word)
	}
	return found
}

// splitInclusiveSpace splits after each whitespace character, keeping it.
func splitInclusiveSpace(text string) []string {
	var words []string
	start := 0
	for index, r := range text {
		if unicode.IsSpace(r) {
			end := index + utf8.RuneLen(r)
			words = append(words, text[start:end])
			start = end
		}
	}
	if start < len(text) {
		words = append(words, text[start:])
	}
	return words
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_' }

func lastRune(text string) (rune, bool) {
	if text == "" {
		return 0, false
	}
	r, _ := utf8.DecodeLastRuneInString(text)
	return r, true
}

func firstRuneOf(text string) (rune, bool) {
	if text == "" {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(text)
	return r, true
}

// Names are byte-exact. Search longer spellings first, and reject ties
// between identities even if one spelling is a legacy ID.
type mentionName struct {
	key, id          string
	legacyOnly, bare bool
}

func indexMentionNames(agents map[string]inventoryAgent) map[byte][]mentionName {
	names := make(map[byte][]mentionName)
	for id, agent := range agents {
		if key := agent.canonical; key != "" {
			bare := strings.IndexFunc(key, func(c rune) bool { return unicode.IsNumber(c) || c == '-' || c == '_' }) >= 0
			names[key[0]] = append(names[key[0]], mentionName{key: key, id: id, bare: bare})
		}
		if id != "" {
			names[id[0]] = append(names[id[0]], mentionName{key: id, id: id, legacyOnly: true})
		}
	}
	for _, group := range names {
		slices.SortFunc(group, func(a, b mentionName) int { return len(b.key) - len(a.key) })
	}
	return names
}

func (inventory *boardInventory) matchMention(tail string, bare, legacy bool) (mentionName, bool) {
	if tail == "" {
		return mentionName{}, false
	}
	if inventory.names == nil {
		inventory.names = indexMentionNames(inventory.agents)
	}
	var best mentionName
	for _, candidate := range inventory.names[tail[0]] {
		if len(candidate.key) < len(best.key) {
			break
		}
		if bare && !candidate.bare || candidate.legacyOnly && !legacy || !strings.HasPrefix(tail, candidate.key) {
			continue
		}
		if after, ok := firstRuneOf(tail[len(candidate.key):]); ok && wordRune(after) {
			continue
		}
		if best.key != "" && best.id != candidate.id {
			return mentionName{}, false
		}
		best = candidate
	}
	return best, best.key != ""
}

// resolveMentions finds the members and terminals a text names: a bare
// identity UUID, tmt/terminal/<id>, tmt/<name>, @name and #tmt:<name>.
func resolveMentions(text string, inventory *boardInventory) []resolvedMention {
	if inventory == nil || inventory.err != nil {
		return nil
	}
	var found []resolvedMention
	end := 0
	for start, r := range text {
		if start < end {
			continue
		}
		before, hasBefore := lastRune(text[:start])
		if start+36 <= len(text) && uuidLike(text[start:start+36]) {
			id := text[start : start+36]
			after, hasAfter := firstRuneOf(text[start+36:])
			if agent, ok := inventory.agents[id]; ok && !(hasBefore && (wordRune(before) || before == '@')) && !(hasAfter && wordRune(after)) {
				end = start + 36
				found = append(found, resolvedMention{start: start, end: end, identity: id, name: sanitize(agent.name)})
				continue
			}
		}
		if rest, ok := strings.CutPrefix(text[start:], terminalReference); ok {
			if id, ok := terminalIDPrefix(rest); ok {
				after, hasAfter := firstRuneOf(rest[len(id):])
				if !(hasBefore && (wordRune(before) || strings.ContainsRune("@/.~", before))) && !(hasAfter && wordRune(after)) {
					end = start + len(terminalReference) + len(id)
					resolved := resolvedMention{start: start, end: end, terminal: id, name: terminalUnlisted}
					if link, listed := inventory.terminals[id]; listed {
						resolved.identity, resolved.name = link.identity, link.label
					} else if inventory.endedTerminals[id] {
						resolved.name = "terminal ended"
					}
					found = append(found, resolved)
					continue
				}
			}
		}
		legacy := strings.HasPrefix(text[start:], legacyLinkTrigger)
		mention := strings.HasPrefix(text[start:], mentionTrigger)
		prefix := 0
		switch {
		case legacy:
			prefix = len(legacyLinkTrigger)
		case mention:
			prefix = len(mentionTrigger)
		case r == '@':
			prefix = 1
		}
		if !legacy && hasBefore && (wordRune(before) || before == '@' || mention && strings.ContainsRune("/.~", before)) {
			continue
		}
		best, ok := inventory.matchMention(text[start+prefix:], prefix == 0, legacy)
		if !ok {
			continue
		}
		end = start + prefix + len(best.key)
		name := text[start:end]
		if legacy {
			name = sanitize(inventory.agents[best.id].name)
		}
		found = append(found, resolvedMention{start: start, end: end, identity: best.id, name: name})
	}
	return found
}

// linkKind is what a painted reference stands for.
type linkKind int

const (
	linkMember linkKind = iota
	linkTerminal
	linkChecklist
	linkWork
	linkURL
	linkFile
	linkCommand
	linkFenceRun
	linkFenceCopy
	// linkTerminalSend is a terminal send card's action: value is the
	// request, actionID the action.
	linkTerminalSend
	// linkTalkRun is a run card's action: actionID is the run, value the action.
	linkTalkRun
	// linkAnswer goes to the answer of a message: value is its entry.
	linkAnswer
	// linkReport opens or closes a report: value is its entry.
	linkReport
)

// linkTarget is a member, address, inert path or command (member_links.rs Target).
type linkTarget struct {
	kind  linkKind
	value string
	// command is a Command target's shown and sent text.
	command *shownCommand
	// fence is a fence strip's key; talk runs the fence from Talk.
	fence    *fenceKey
	actionID uint64
	talk     bool
}

func (t linkTarget) equal(other linkTarget) bool {
	if t.kind != other.kind || t.value != other.value || !t.fence.same(other.fence) || t.actionID != other.actionID || t.talk != other.talk || (t.command == nil) != (other.command == nil) {
		return false
	}
	return t.command == nil || *t.command == *other.command
}

// shownCommand is a command mention: what the message shows and what runs.
type shownCommand struct{ shown, text string }

// linkOrigin is the message bytes an atomic caption replaced, and where the
// caption sits in its row.
type linkOrigin struct {
	source, shown [2]int
}

// paintedLink is one link's cells in a projected row.
type paintedLink struct {
	column, width int
	target        linkTarget
	occurrence    int
	source        *linkOrigin
}

// commandReference is a command mention's source range and bytes (commands.rs).
type commandReference struct {
	start, end   int
	contentStart int
	contentEnd   int
	command      shownCommand
	console      bool
}

func commandMarked(shown string) (string, bool) {
	if text, ok := strings.CutPrefix(shown, "! "); ok {
		return text, true
	}
	return strings.CutPrefix(shown, "！ ")
}

func newCommandReference(start, end, contentStart int, shown, text string, console bool) *commandReference {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return &commandReference{start: start, end: end, contentStart: contentStart, contentEnd: contentStart + len(shown),
		command: shownCommand{shown: shown, text: text}, console: console}
}

func scanFence(source string, start, end int, found *[]commandReference) {
	raw := strings.TrimRight(source[start:end], "\r\n")
	opening, rest, ok := strings.Cut(raw, "\n")
	if !ok {
		return
	}
	cut := strings.LastIndexByte(rest, '\n')
	if cut < 0 {
		return
	}
	body, closing := rest[:cut], rest[cut+1:]
	opening = strings.TrimLeft(opening, " ")
	if opening == "" || opening[0] != '`' && opening[0] != '~' {
		return
	}
	marker := opening[0]
	count := 0
	for count < len(opening) && opening[count] == marker {
		count++
	}
	closing = strings.Trim(closing, " \t")
	if len(closing) < count || strings.Trim(closing, string(marker)) != "" {
		return
	}
	label := ""
	if fields := strings.Fields(opening[count:]); len(fields) > 0 {
		label = strings.ToLower(fields[0])
	}
	body = strings.TrimSuffix(body, "\r")
	contentStart := start + strings.IndexByte(raw, '\n') + 1
	end = start + len(raw)
	console := label == "console" || label == "shell-session"
	add := func(reference *commandReference) {
		if reference != nil {
			*found = append(*found, *reference)
		}
	}
	// Only the initial body marker designates an entire fence.
	if text, marked := commandMarked(body); marked {
		add(newCommandReference(start, end, contentStart, body, text, false))
	} else if label == "sh" || label == "bash" || label == "shell" || label == "zsh" {
		add(newCommandReference(start, end, contentStart, body, body, false))
	} else if console {
		at := contentStart
		for _, line := range strings.SplitAfter(body, "\n") {
			shown := strings.TrimRight(line, "\r\n")
			if text, ok := strings.CutPrefix(shown, "$ "); ok {
				add(newCommandReference(at, at+len(shown), at, shown, text, true))
			}
			at += len(line)
		}
	}
}

// scanCommands finds the command mentions: ! in a code span or a fence's
// first body line, shell fences and console $ lines.
func scanCommands(source string) []commandReference {
	var found []commandReference
	for _, event := range plainMarkdownEvents(source) {
		switch {
		case event.kind == mdStart && event.tag == mdCodeBlock && event.fenced:
			scanFence(source, event.start, event.end, &found)
		case event.kind == mdCode:
			raw := source[event.start:event.end]
			ticks := len(raw) - len(strings.TrimLeft(raw, "`"))
			shown := raw[ticks : len(raw)-ticks]
			if text, marked := commandMarked(shown); marked {
				if reference := newCommandReference(event.start, event.end, event.start+ticks, shown, text, false); reference != nil {
					found = append(found, *reference)
				}
			}
		}
	}
	return found
}
