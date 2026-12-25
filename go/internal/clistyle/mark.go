package clistyle

// Mark is a glyph with one shared meaning across command output.
type Mark uint8

const (
	MarkRunning Mark = iota
	MarkOffline
	MarkIdle
	MarkResumable
	MarkDone
	MarkFailed
	MarkWarning
	MarkDecision
	// MarkReview is in review, waiting on someone else.
	MarkReview
	// MarkShell is a plain program in a pane, not an agent.
	MarkShell
	// MarkKeepReply keeps the reply to this message.
	MarkKeepReply
	// MarkPaused is an agent that job control suspended, as Ctrl-Z does.
	MarkPaused
)

// Native tmt-cli-style mark.rs: symbol, its one-character ASCII form, meaning and token.
var marks = [...]struct {
	symbol, ascii, description string
	token                      Token
}{
	MarkRunning:   {"●", "*", "running or active", TokenAccent},
	MarkOffline:   {"○", "o", "offline or ended", TokenDim},
	MarkIdle:      {"◌", ".", "bound to a pane, no agent running", TokenDim},
	MarkResumable: {"↻", "@", "leads a resume action, never a row's state", TokenAccent},
	MarkDone:      {"✓", "+", "done", TokenOK},
	MarkFailed:    {"✕", "x", "failed or blocked", TokenError},
	MarkWarning:   {"!", "!", "warning", TokenWarn},
	MarkDecision:  {"◆", "#", "waits on your decision", TokenAccent},
	MarkReview:    {"◐", "%", "in review, waiting on someone else", TokenDim},
	MarkShell:     {"▪", "$", "a plain program, not an agent", TokenDim},
	MarkKeepReply: {"⚑", "&", "keep the reply to this message", TokenAccent},
	MarkPaused:    {"■", "=", "paused by Ctrl-Z, until it goes on", TokenWarn},
}

func (mark Mark) Symbol() string {
	return marks[mark].symbol
}

// ASCII is one printable ASCII character per mark, distinct from every other mark's
// form, for terminals whose locale is not UTF-8.
func (mark Mark) ASCII() string {
	return marks[mark].ascii
}

// Glyph is the mark as glyphs draws it: Symbol or ASCII.
func (mark Mark) Glyph(glyphs Glyphs) string {
	if glyphs == GlyphsASCII {
		return mark.ASCII()
	}
	return mark.Symbol()
}

func (mark Mark) Description() string {
	return marks[mark].description
}

func (mark Mark) Token() Token {
	return marks[mark].token
}
