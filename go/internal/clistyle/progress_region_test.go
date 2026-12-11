package clistyle

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The rows mirror native tmt-cli-style's screen tests of the live region
// (rust tmt-cli native_progress/screen_tests.rs), which replay each frame
// through a terminal model: plan order and "once on screen" are facts about
// the screen, not about one frame's bytes, so the escapes alone cannot carry
// them. progressScreen is the least model that can: lines, a cursor, and the
// top of the visible screen that the cursor cannot pass.

var regionPlan = [...]string{
	"Upgrading tmt 5.0.0-alpha.705",
	"Upgrading ops 0.1.0-alpha.355",
	"Upgrading colab 0.1.0-alpha.552",
	"Upgrading remote 0.1.0-alpha.343",
	"Upgrading digest 0.1.0-alpha.68",
}

type progressScreen struct {
	rows   int
	lines  []string
	cursor int
}

var progressEscape = regexp.MustCompile(`^\x1b\[(\??)([0-9;]*)([A-Za-z])`)

func (s *progressScreen) Write(data []byte) (int, error) {
	if s.lines == nil {
		s.lines = []string{""}
	}
	text := string(data)
	for text != "" {
		switch {
		case text[0] == '\n':
			s.cursor++
			if s.cursor == len(s.lines) {
				s.lines = append(s.lines, "")
			}
			text = text[1:]
		case text[0] == '\r':
			text = text[1:]
		case text[0] == '\x1b':
			match := progressEscape.FindStringSubmatch(text)
			if match == nil {
				panic("unexpected escape: " + strconv.Quote(text))
			}
			text = text[len(match[0]):]
			if match[1] == "?" || match[3] == "m" {
				continue
			}
			switch match[3] {
			case "A":
				up, _ := strconv.Atoi(match[2])
				// The terminal stops the cursor at the top of the screen.
				s.cursor = max(s.cursor-up, max(0, len(s.lines)-s.rows))
			case "K":
				s.lines[s.cursor] = ""
			case "J":
				for line := s.cursor; line < len(s.lines); line++ {
					s.lines[line] = ""
				}
			default:
				panic("unexpected escape: " + strconv.Quote(match[0]))
			}
		default:
			end := strings.IndexAny(text, "\n\r\x1b")
			if end < 0 {
				end = len(text)
			}
			s.lines[s.cursor] += text[:end]
			text = text[end:]
		}
	}
	return len(data), nil
}

func regionStep(block *Progress, step Step, state ProgressState, received uint64) {
	update := StepProgress{Step: step, State: state}
	if step == StepDownload {
		update.Transfer = &Transfer{ReceivedBytes: received, TotalBytes: 10_000_000, Elapsed: time.Second}
	}
	if state == ProgressDone {
		update.Detail = "ready"
	}
	block.Update(update)
}

// regionUpgrade is screen_tests.rs upgrade(rows): the CLI finishes alone,
// then four extensions download together, started out of plan order, and
// finish in another order. It returns the screen after every frame.
func regionUpgrade(t *testing.T, rows int) (*progressScreen, [][]string) {
	t.Helper()
	screen := &progressScreen{rows: rows}
	region := &ProgressRegion{Live: true}
	width := 100
	var frames [][]string
	draw := func() {
		t.Helper()
		region.SetHeight(rows)
		if err := region.Write(screen, Terminal{Width: &width}); err != nil {
			t.Fatal(err)
		}
		frames = append(frames, append([]string(nil), screen.lines...))
	}
	var blocks [len(regionPlan)]*Progress
	blocks[0] = region.AddRanked(regionPlan[0], 0)
	regionStep(blocks[0], StepDownload, ProgressRunning, 0)
	draw()
	regionStep(blocks[0], StepDownload, ProgressDone, 10_000_000)
	regionStep(blocks[0], StepActivate, ProgressDone, 0)
	draw()
	for _, planned := range []int{2, 1, 4, 3} {
		blocks[planned] = region.AddRanked(regionPlan[planned], planned)
		regionStep(blocks[planned], StepDownload, ProgressRunning, 0)
		draw()
	}
	for tick := uint64(1); tick <= 4; tick++ {
		region.SetFrame(uint(tick))
		for _, block := range blocks[1:] {
			regionStep(block, StepDownload, ProgressRunning, tick*2_500_000)
		}
		draw()
	}
	for _, planned := range []int{3, 1, 4, 2} {
		regionStep(blocks[planned], StepDownload, ProgressDone, 10_000_000)
		regionStep(blocks[planned], StepActivate, ProgressDone, 0)
		draw()
	}
	return screen, frames
}

// screen_tests.rs a_short_screen_shows_each_product_once_in_plan_order_on_every_frame (:107-138).
func TestShortRegionShowsEachProductOnceInPlanOrder(t *testing.T) {
	for _, rows := range []int{8, 12} {
		_, frames := regionUpgrade(t, rows)
		for index, frame := range frames {
			for _, title := range regionPlan {
				name := strings.Fields(title)[1]
				shown := 0
				for _, line := range frame {
					if strings.Contains(line, "Upgrading "+name+" ") {
						shown++
					}
				}
				if shown > 1 {
					t.Fatalf("%d rows, frame %d: %s shown %d times\n%s", rows, index, title, shown, strings.Join(frame, "\n"))
				}
			}
		}
		last := frames[len(frames)-1]
		previous, ready := -1, 0
		for _, title := range regionPlan {
			at := -1
			for position, line := range last {
				if strings.Contains(line, title) {
					at = position
					break
				}
			}
			if at <= previous {
				t.Fatalf("%d rows: %s at line %d after line %d\n%s", rows, title, at, previous, strings.Join(last, "\n"))
			}
			previous = at
		}
		for _, line := range last {
			if strings.Contains(line, "ready") {
				ready++
			}
		}
		if ready < 5 {
			t.Fatalf("%d rows: %d products end finished\n%s", rows, ready, strings.Join(last, "\n"))
		}
	}
}

// screen_tests.rs a_tall_screen_keeps_the_full_blocks (:140-150).
func TestTallRegionKeepsTheFullBlocks(t *testing.T) {
	screen, _ := regionUpgrade(t, 40)
	if len(screen.lines) > 40 {
		t.Fatalf("a tall screen scrolled: %d lines", len(screen.lines))
	}
	for _, title := range regionPlan {
		at := -1
		for position, line := range screen.lines {
			if strings.Contains(line, title) {
				at = position
				break
			}
		}
		if at < 0 || !strings.Contains(screen.lines[at+1], "Download") || !strings.Contains(screen.lines[at+3], "Activate") {
			t.Fatalf("%s is not a full block\n%s", title, strings.Join(screen.lines, "\n"))
		}
	}
}

// screen_tests.rs a_screen_too_short_for_one_row_each_or_of_unknown_height_appends (:152-179).
func TestRegionTooShortOrOfUnknownHeightAppends(t *testing.T) {
	for _, rows := range []int{4, 0} {
		region := &ProgressRegion{Live: true}
		region.SetHeight(rows)
		var blocks []*Progress
		for rank, title := range regionPlan {
			blocks = append(blocks, region.AddRanked(title, rank))
		}
		var out strings.Builder
		for tick := uint64(0); tick < 3; tick++ {
			region.SetFrame(uint(tick))
			for _, block := range blocks {
				regionStep(block, StepDownload, ProgressRunning, tick)
			}
			if err := region.Write(&out, Terminal{}); err != nil {
				t.Fatal(err)
			}
		}
		text := out.String()
		if strings.Contains(text, "\x1b[") {
			t.Fatalf("%d rows: cursor movement: %q", rows, text)
		}
		for _, title := range regionPlan {
			if strings.Count(text, title) != 1 {
				t.Fatalf("%d rows: %s appears %d times: %s", rows, title, strings.Count(text, title), text)
			}
		}
	}
}
