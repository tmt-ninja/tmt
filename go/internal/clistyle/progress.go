package clistyle

import (
	"fmt"
	"io"
	"math"
	"math/bits"
	"slices"
	"strings"
	"time"
	"unicode"
)

type Step uint8

const (
	StepDownload Step = iota
	StepVerify
	StepActivate
)

type ProgressState uint8

const (
	ProgressWaiting ProgressState = iota
	ProgressRunning
	ProgressDone
	ProgressFailed
	ProgressWarning
)

// Transfer is a caller-observed byte count and elapsed time. A zero total
// means the transfer's full size is unknown.
type Transfer struct {
	ReceivedBytes uint64
	TotalBytes    uint64
	Elapsed       time.Duration
}

type StepProgress struct {
	Step     Step
	State    ProgressState
	Transfer *Transfer
	Detail   string
}

type progressRow struct {
	state       ProgressState
	transfer    Transfer
	hasTransfer bool
	detail      string
}

var progressLabels = [...]string{"Download", "Verify", "Activate"}
var spinner = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// SpinnerTick is the interval between caller-driven spinner frames.
const SpinnerTick = 80 * time.Millisecond

// Progress is one product's four rows. It knows nothing about the screen:
// its caller owns the clock and a ProgressRegion owns the live repaint.
type Progress struct {
	title string
	rows  [len(progressLabels)]progressRow
	frame string
}

func NewProgress(title string) *Progress {
	return &Progress{title: Escape(title), frame: "⠹"}
}

func (p *Progress) SetFrame(frame uint) {
	p.frame = spinner[frame%uint(len(spinner))]
}

func (p *Progress) Running() bool {
	for _, row := range p.rows {
		if row.state == ProgressRunning {
			return true
		}
	}
	return false
}

func (p *Progress) SetTitle(title string) {
	p.title = Escape(title)
}

func (p *Progress) Update(update StepProgress) {
	row := progressRow{state: update.State, detail: Escape(update.Detail)}
	if update.Transfer != nil {
		row.transfer = *update.Transfer
		row.hasTransfer = true
	}
	p.rows[update.Step] = row
}

// Write writes the four rows once, with no cursor movement: a still capture.
// A ProgressRegion owns where rows go and how a later frame replaces them.
func (p *Progress) Write(out io.Writer, terminal Terminal) error {
	var b strings.Builder
	p.render(&b, terminal, false)
	if err := writeProgress(out, b.String()); err != nil {
		return err
	}
	return flushProgress(out)
}

func (p *Progress) render(b *strings.Builder, terminal Terminal, live bool) {
	p.writeLine(b, terminal, live, p.title, TokenTitle)
	for i, row := range p.rows {
		mark, token := p.mark(row.state)
		detail := row.detail
		if row.hasTransfer {
			detail = transferText(row.transfer, row.state == ProgressRunning)
		}
		p.writeLine(b, terminal, live, fmt.Sprintf("%s %-12s %s", mark, progressLabels[i], detail), token)
	}
}

func (p *Progress) finished() bool {
	return p.rows[StepActivate].state == ProgressDone || p.rows[StepActivate].state == ProgressWarning ||
		slices.ContainsFunc(p.rows[:], func(row progressRow) bool { return row.state == ProgressFailed })
}

// current is the step a one-line row shows: the furthest one that has started.
func (p *Progress) current() Step {
	for _, step := range []Step{StepActivate, StepVerify, StepDownload} {
		if p.rows[step].state != ProgressWaiting {
			return step
		}
	}
	return StepDownload
}

type progressReached struct {
	shown bool
	step  Step
	state ProgressState
}

func (p *Progress) reached() progressReached {
	step := p.current()
	return progressReached{shown: true, step: step, state: p.rows[step].state}
}

// renderRow is the block as one line: its title, then the step it has
// reached. A still row keeps the still running mark.
func (p *Progress) renderRow(b *strings.Builder, terminal Terminal, live, still bool) {
	step := p.current()
	row := p.rows[step]
	mark, token := p.mark(row.state)
	if still && row.state == ProgressRunning {
		mark = "⠹"
	}
	detail := row.detail
	if row.hasTransfer {
		detail = transferText(row.transfer, row.state == ProgressRunning)
	}
	p.writeLine(b, terminal, live, fmt.Sprintf("%s %s  %s %s", mark, p.title, progressLabels[step], detail), token)
}

// progressBlockLines is a block's lines: its title and one row per step.
const progressBlockLines = 4

// ProgressRegion owns the progress blocks that share one output region, as
// native tmt-cli-style progress.rs Live does.
//
// Blocks draw in rank order; blocks of one rank keep the order they were
// added. A live frame moves up exactly the lines this region last drew and
// replaces every block still in progress. Once the leading blocks are final
// they leave the region and are never redrawn.
//
// The region never moves above the top of the screen, because the terminal
// stops the cursor there and the next frame would scroll a stale copy away.
// When the blocks do not fit in the height, each block is drawn as one row;
// when even those rows do not fit, or the height is unknown, the region stops
// redrawing and appends one line whenever a block reaches another step.
//
// Without Live each block is written whole, with no escapes, when it changed.
type ProgressRegion struct {
	Live   bool
	blocks []*Progress
	ranks  []int
	// order holds block indices in drawing order.
	order  []int
	height int
	// appending: the region gave up redrawing and only appends from now on.
	appending bool
	// Entries of order before settled are printed in their final form.
	settled int
	// Each live entry's text as last written, and the lines it took.
	written []string
	lines   []int
	// The step and state each block last displayed in a frame or an append.
	displayed []progressReached
}

// Add adds a block below the others.
func (r *ProgressRegion) Add(title string) *Progress {
	return r.AddRanked(title, math.MaxInt)
}

// AddRanked adds a block before every block still in progress with a higher
// rank, so the blocks keep a planned order whatever order they start in. A
// block never moves above one already printed in its final form.
func (r *ProgressRegion) AddRanked(title string, rank int) *Progress {
	index := len(r.blocks)
	block := NewProgress(title)
	r.blocks = append(r.blocks, block)
	r.ranks = append(r.ranks, rank)
	r.displayed = append(r.displayed, progressReached{})
	position := len(r.order)
	for offset, other := range r.order[r.settled:] {
		if r.ranks[other] > rank {
			position = r.settled + offset
			break
		}
	}
	r.order = slices.Insert(r.order, position, index)
	// A new entry takes no lines until it is drawn.
	if entry := position - r.settled; !r.appending && entry <= len(r.written) {
		r.written = slices.Insert(r.written, entry, "")
		r.lines = slices.Insert(r.lines, entry, 0)
	}
	return block
}

// SetHeight records the terminal's rows, read by the caller before each
// frame; zero or less means unknown. A live region of unknown height appends
// instead of redrawing.
func (r *ProgressRegion) SetHeight(rows int) {
	r.height = max(rows, 0)
}

func (r *ProgressRegion) Running() bool {
	return slices.ContainsFunc(r.blocks, func(block *Progress) bool {
		return !block.finished() && block.Running()
	})
}

func (r *ProgressRegion) SetFrame(frame uint) {
	for _, block := range r.blocks {
		block.SetFrame(frame)
	}
}

type progressLayout uint8

const (
	progressLayoutBlocks progressLayout = iota
	progressLayoutRows
	progressLayoutAppend
)

func (r *ProgressRegion) layout() progressLayout {
	entries := len(r.order) - r.settled
	drawn := 0
	for _, lines := range r.lines {
		drawn += lines
	}
	// The cursor rests on the line below the region, so the region gets one
	// row less. A terminal made shorter than what is drawn can no longer
	// reach its top.
	room := r.height - 1
	switch {
	case r.appending || r.height == 0 || drawn > room:
		return progressLayoutAppend
	case entries*progressBlockLines <= room:
		return progressLayoutBlocks
	case entries <= room:
		return progressLayoutRows
	default:
		return progressLayoutAppend
	}
}

func (r *ProgressRegion) Write(out io.Writer, terminal Terminal) error {
	var output strings.Builder
	if !r.Live {
		r.plain(&output, terminal)
	} else {
		switch r.layout() {
		case progressLayoutBlocks:
			r.redraw(&output, terminal, false)
		case progressLayoutRows:
			r.redraw(&output, terminal, true)
		default:
			r.append(&output, terminal)
		}
	}
	if output.Len() > 0 {
		if err := writeProgress(out, output.String()); err != nil {
			return err
		}
	}
	for r.settled < len(r.order) && r.blocks[r.order[r.settled]].finished() {
		r.settled++
		if len(r.written) > 0 {
			r.written = r.written[1:]
			r.lines = r.lines[1:]
		}
	}
	return flushProgress(out)
}

func (r *ProgressRegion) redraw(output *strings.Builder, terminal Terminal, rows bool) {
	frames := make([]string, 0, len(r.order)-r.settled)
	for _, index := range r.order[r.settled:] {
		var b strings.Builder
		if rows {
			r.blocks[index].renderRow(&b, terminal, true, false)
		} else {
			r.blocks[index].render(&b, terminal, true)
		}
		frames = append(frames, b.String())
	}
	if slices.Equal(frames, r.written) {
		return
	}
	drawn := 0
	for _, lines := range r.lines {
		drawn += lines
	}
	output.WriteString("\x1b[?2026h")
	if drawn > 0 {
		fmt.Fprintf(output, "\x1b[%dA", drawn)
	}
	output.WriteString("\x1b[?7l")
	for _, frame := range frames {
		output.WriteString(frame)
	}
	lines := progressBlockLines
	if rows {
		lines = 1
	}
	if len(frames)*lines < drawn {
		// A shorter frame clears what the taller one left below it.
		output.WriteString("\x1b[J")
	}
	output.WriteString("\x1b[?7h\x1b[?2026l")
	r.lines = slices.Repeat([]int{lines}, len(frames))
	r.written = frames
	for _, index := range r.order[r.settled:] {
		r.displayed[index] = r.blocks[index].reached()
	}
}

// append leaves whatever is on screen and adds one plain row per step a
// block reaches.
func (r *ProgressRegion) append(output *strings.Builder, terminal Terminal) {
	r.appending = true
	r.written, r.lines = nil, nil
	for _, index := range r.order[r.settled:] {
		block := r.blocks[index]
		if reached := block.reached(); r.displayed[index] != reached {
			block.renderRow(output, terminal, false, true)
			r.displayed[index] = reached
		}
	}
}

func (r *ProgressRegion) plain(output *strings.Builder, terminal Terminal) {
	frames := make([]string, 0, len(r.order)-r.settled)
	for _, index := range r.order[r.settled:] {
		var b strings.Builder
		r.blocks[index].render(&b, terminal, false)
		frames = append(frames, b.String())
	}
	for entry, frame := range frames {
		if entry >= len(r.written) || r.written[entry] != frame {
			output.WriteString(frame)
		}
	}
	r.lines = slices.Repeat([]int{progressBlockLines}, len(frames))
	r.written = frames
}

func (p *Progress) mark(state ProgressState) (string, Token) {
	switch state {
	case ProgressRunning:
		if p.frame != "" {
			return p.frame, TokenAccent
		}
		return "⠹", TokenAccent
	case ProgressDone:
		return MarkDone.Glyph(CurrentGlyphs()), MarkDone.Token()
	case ProgressFailed:
		return MarkFailed.Glyph(CurrentGlyphs()), MarkFailed.Token()
	case ProgressWarning:
		return MarkWarning.Glyph(CurrentGlyphs()), MarkWarning.Token()
	default:
		return "·", TokenDim
	}
}

func transferText(transfer Transfer, running bool) string {
	received := FormatBytes(transfer.ReceivedBytes)
	text := received + " downloaded"
	if total := transfer.TotalBytes; total > 0 {
		hi, lo := bits.Mul64(min(transfer.ReceivedBytes, total), 24)
		filled, _ := bits.Div64(hi, lo, total)
		text = strings.Repeat("━", int(filled)) + strings.Repeat("─", 24-int(filled)) + "  " + received + " of " + FormatBytes(total)
	}
	if running && transfer.Elapsed > 0 {
		rate := float64(transfer.ReceivedBytes) / transfer.Elapsed.Seconds()
		rateBytes := uint64(math.MaxUint64)
		if rate < float64(rateBytes) {
			rateBytes = uint64(rate)
		}
		text += " · " + FormatBytes(rateBytes) + "/s"
	}
	return text
}

func (p *Progress) writeLine(b *strings.Builder, terminal Terminal, live bool, text string, token Token) {
	if live {
		b.WriteString("\r\x1b[2K")
	}
	if terminal.Width != nil {
		text = Fit(text, *terminal.Width-2, AlignLeft, TruncateEnd)
	}
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	b.WriteString("  ")
	mark, rest, ok := strings.Cut(text, " ")
	if token == TokenTitle || !ok {
		b.WriteString(terminal.Paint(token, text))
	} else {
		b.WriteString(terminal.Paint(token, mark))
		b.WriteByte(' ')
		label, detail, hasDetail := strings.Cut(rest, "  ")
		b.WriteString(label)
		if hasDetail {
			b.WriteString("  ")
			for i, ch := range detail {
				if !unicode.IsSpace(ch) && ch != '━' && ch != '─' {
					b.WriteString(terminal.Paint(TokenDim, detail[i:]))
					break
				}
				style := TokenDim
				if ch == '━' {
					style = TokenAccent
				}
				b.WriteString(terminal.Paint(style, string(ch)))
			}
		}
	}
	b.WriteByte('\n')
}

// HideCursor begins a live progress region. Callers pair it with ShowCursor.
func HideCursor(out io.Writer) error {
	return writeCursor(out, "\x1b[?25l")
}

// ShowCursor restores the cursor after the live progress region.
func ShowCursor(out io.Writer) error {
	return writeCursor(out, "\x1b[?25h")
}

func writeCursor(out io.Writer, sequence string) error {
	if err := writeProgress(out, sequence); err != nil {
		return err
	}
	return flushProgress(out)
}

func writeProgress(out io.Writer, text string) error {
	written, err := io.WriteString(out, text)
	if err == nil && written != len(text) {
		return io.ErrShortWrite
	}
	return err
}

func flushProgress(out io.Writer) error {
	if flusher, ok := out.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

// FormatBytes uses decimal units and one fractional digit for kB and MB.
func FormatBytes(bytes uint64) string {
	switch {
	case bytes >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(bytes)/1_000_000)
	case bytes >= 1_000:
		return fmt.Sprintf("%.1f kB", float64(bytes)/1_000)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
