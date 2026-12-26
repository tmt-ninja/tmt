package working

import (
	"time"
	"unicode/utf8"
)

const (
	// MaxItems, MaxItemText and MaxItemBytes bound the preamble one
	// identity holds in memory.
	MaxItems     = 64
	MaxItemText  = 2048
	MaxItemBytes = 32 * 1024
)

// EventKind is what one transcript line says about the main agent.
type EventKind int

const (
	// TurnStart: a new prompt; the running tool, if any, is over.
	TurnStart EventKind = iota
	// Preamble: text the agent wrote before its final answer.
	Preamble
	// ToolStart: the agent began a tool (ID pairs it with its end).
	ToolStart
	// ToolEnd: the tool with ID finished.
	ToolEnd
	// TurnEnd: the final answer or turn completion; no tool runs.
	TurnEnd
	// Text: agent text that is preamble only if a tool starts after it in
	// the same turn; a turn start or end first makes it the final answer.
	Text
)

// Event is one driver-parsed observation, in transcript order.
type Event struct {
	Kind EventKind
	// ID is the provider's own key: the item for Preamble, the call for
	// ToolStart/ToolEnd. A repeated Preamble ID is ignored.
	ID   string
	Text string
	Tool Tool
	AtMs uint64
}

// Tool is the running tool as Ops may show it.
type Tool struct {
	Name, Label string
	StartedAtMs uint64
	id          string
}

// Item is one held preamble entry. Turn counts TurnStart events since the
// state's last reset, so a caller can map the current turn to its batch.
type Item struct {
	ID        string
	Seq       uint64
	Turn      uint64
	Text      string
	Truncated bool
	// AtMs is when the provider wrote it, 0 when it does not say.
	AtMs uint64
	// TurnMs is when its turn started, 0 when that was not read.
	TurnMs uint64
}

// State is one identity's working state. It lives only in the reading
// process's memory.
type State struct {
	Cursor  *Cursor
	Items   []Item
	Dropped bool
	Tool    *Tool
	// Draft is the newest text no tool has followed yet: it may still be
	// the final answer, so it is never an item.
	Draft string
	Turn  uint64
	// started is when the current turn started, 0 when that was not read.
	started uint64
	// Steps counts the tools the current turn has started.
	Steps uint64
	// Seq numbers items; Generation changes on every reset, so a client
	// token from before a reset is recognised as stale.
	Seq, Generation uint64
	seen            map[string]bool
	pending         []Event
}

// Apply folds one read's events into the state.
func (s *State) Apply(read *Appended, events []Event) {
	if read == nil {
		return
	}
	if read.Reset || s.Cursor == nil {
		s.Items, s.Dropped, s.Tool, s.Turn, s.started, s.Steps, s.seen, s.pending = nil, false, nil, 0, 0, 0, nil, nil
		s.Generation++
	}
	next := read.Next
	s.Cursor = &next
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	for _, event := range events {
		switch event.Kind {
		case TurnStart:
			s.Turn++
			s.started = event.AtMs
			s.Steps = 0
			s.Tool, s.pending = nil, nil
		case TurnEnd:
			s.Tool, s.pending = nil, nil
		case Text:
			if len(s.pending) < MaxItems {
				s.pending = append(s.pending, event)
			}
		case ToolStart:
			for _, text := range s.pending {
				s.add(text)
			}
			s.pending = nil
			s.Steps++
			if name := ToolName(event.Tool.Name); name != "" {
				s.Tool = &Tool{Name: name, Label: event.Tool.Label, StartedAtMs: event.AtMs, id: event.ID}
			}
		case ToolEnd:
			if s.Tool != nil && (event.ID == "" || s.Tool.id == event.ID) {
				s.Tool = nil
			}
		case Preamble:
			s.add(event)
		}
	}
	s.Draft = ""
	if len(s.pending) > 0 {
		s.Draft, _ = capText(s.pending[len(s.pending)-1].Text, MaxItemText)
	}
}

// Compacted is the item that marks where the provider compacted its context.
const Compacted = "◇ Context compacted"

func (s *State) add(event Event) {
	if event.ID == "" || s.seen[event.ID] {
		return
	}
	text, truncated := capText(event.Text, MaxItemText)
	if text == "" {
		return
	}
	s.seen[event.ID] = true
	s.Seq++
	s.Items = append(s.Items, Item{ID: event.ID, Seq: s.Seq, Turn: s.Turn, Text: text, Truncated: truncated, AtMs: event.AtMs, TurnMs: s.started})
	for len(s.Items) > MaxItems || s.itemBytes() > MaxItemBytes {
		delete(s.seen, s.Items[0].ID)
		s.Items, s.Dropped = s.Items[1:], true
	}
}

func (s *State) itemBytes() int {
	total := 0
	for _, item := range s.Items {
		total += len(item.Text)
	}
	return total
}

// Since is the held items newer than seq, in order.
func (s *State) Since(seq uint64) []Item {
	for index, item := range s.Items {
		if item.Seq > seq {
			return s.Items[index:]
		}
	}
	return nil
}

// capText trims surrounding blank space and cuts on a scalar boundary.
func capText(text string, limit int) (string, bool) {
	start, end := 0, len(text)
	for start < end && (text[start] == ' ' || text[start] == '\n' || text[start] == '\t' || text[start] == '\r') {
		start++
	}
	for end > start && (text[end-1] == ' ' || text[end-1] == '\n' || text[end-1] == '\t' || text[end-1] == '\r') {
		end--
	}
	text = text[start:end]
	if !utf8.ValidString(text) {
		text = string([]rune(text))
	}
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}

// TimeMs is an RFC 3339 transcript timestamp in Unix milliseconds, 0 when
// it does not parse.
func TimeMs(stamp string) uint64 {
	parsed, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || parsed.UnixMilli() <= 0 {
		return 0
	}
	return uint64(parsed.UnixMilli())
}
