package run

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A committed IME string arrives as one terminal read. Typed into the open
// composer it paints exactly one frame, and that frame's draft holds every
// character in order (#7784; Ben on alpha.395: CJK text drew character by
// character).
func TestOneReadOfCJKTextPaintsOneFrameIntoTheComposer(t *testing.T) {
	fakeBoardCore(t)
	core, failure := ops.DiscoverCore()
	if failure != nil {
		t.Fatal(failure.Message)
	}
	launch, failure := ops.AdmitBoard(core, ops.BoardOptions{})
	if failure != nil {
		t.Fatal(failure.Message)
	}
	// No program starts here: a launch the test reaches fails it.
	board, failure := launch.Configure(core, func(argv []string) error {
		t.Errorf("the board started %v", argv)
		return nil
	})
	if failure != nil {
		t.Fatal(failure.Message)
	}
	job, ok := board.Reload()
	if !ok {
		t.Fatal("the first reload is due")
	}
	board.Apply(job.Run(core))
	const text = "中文輸入法一次送出字"
	typed := make([]tui.Event, 0, len([]rune(text)))
	for _, r := range text {
		typed = append(typed, tui.KeyInputEvent(tui.CharKey(r), tui.KeyModNone))
	}
	key := func(kind tui.KeyCodeKind) tui.Event {
		return tui.KeyInputEvent(tui.KeyCode{Kind: kind}, tui.KeyModNone)
	}
	// Select the squad's member, open its composer, type, close, quit.
	steps := [][]tui.Event{
		{key(tui.KeyDown)},
		{key(tui.KeyRight)},
		{key(tui.KeyDown)},
		{key(tui.KeyEnter)},
		typed, // one read: the committed string
		{key(tui.KeyEsc)},
		{tui.KeyInputEvent(tui.CharKey('q'), tui.KeyModNone)},
	}
	const typedStep = 4
	input := make(chan []tui.Event, len(steps))
	var frames []string
	var drawsAt []int
	step := 0
	loop := &boardLoop{
		board: board,
		input: input,
		size:  func() (int, int, error) { return 120, 36, nil },
		frame: func(width, height uint16) error {
			frames = append(frames, bufferText(board.Draw(width, height)))
			return nil
		},
		apply: board.Input,
		afterIdle: func() bool {
			drawsAt = append(drawsAt, len(frames))
			if step == typedStep && !board.TakesText() {
				t.Errorf("Enter did not open a composer that takes text:\n%s", frames[len(frames)-1])
			}
			if step == len(steps) {
				return false
			}
			input <- steps[step]
			step++
			return true
		},
	}
	done := make(chan int, 1)
	go func() { done <- loop.run() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not quit")
	}
	if len(drawsAt) <= typedStep+1 {
		t.Fatalf("idle points %v", drawsAt)
	}
	before, after := drawsAt[typedStep], drawsAt[typedStep+1]
	if got := after - before; got != 1 {
		t.Fatalf("one read of %d characters painted %d frames (frames at idle %v)", len([]rune(text)), got, drawsAt)
	}
	// A wide character's second cell reads as a blank: compare without them.
	if frame := frames[after-1]; !strings.Contains(strings.ReplaceAll(frame, " ", ""), text) {
		t.Fatalf("the frame after the read does not show %q in order:\n%s", text, frame)
	}
}

// bufferText is a buffer's rows as text.
func bufferText(buffer *tui.Buffer) string {
	var b strings.Builder
	width := int(buffer.Area.Width)
	for i, cell := range buffer.Content {
		if i > 0 && i%width == 0 {
			b.WriteByte('\n')
		}
		if !cell.Skip {
			b.WriteString(cell.Symbol)
		}
	}
	return b.String()
}
