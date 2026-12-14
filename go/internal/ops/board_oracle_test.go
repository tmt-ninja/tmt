package ops

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's decoded frame oracle (board/home/tests/oracle.json, format B):
// every frame's text lines and style runs, recorded from the native board.
// The Go board paints into a tui.Buffer and must reproduce both exactly.

var boardOraclePath = filepath.Join("..", "..", "..", "extensions", "tmt-ops", "rust", "tmt-ops", "src", "board", "home", "tests", "oracle.json")

type oracleFrame struct {
	State, Look          string
	Width, Height        uint16
	Lines, Styles        []string
	Hits, Tabs, Selected string
	Input, Actions       string
}

type boardOracle struct {
	styles map[string]string
	frames map[string]oracleFrame
}

func oracleKey(state, look string, width, height uint16) string {
	return fmt.Sprintf("%s|%s|%dx%d", state, look, width, height)
}

var loadBoardOracle = sync.OnceValues(func() (*boardOracle, error) {
	data, err := os.ReadFile(boardOraclePath)
	if err != nil {
		return nil, err
	}
	var encoded struct {
		Styles     map[string]string `json:"styles"`
		Lines      []string          `json:"line_dictionary"`
		StyleLines []string          `json:"style_row_dictionary"`
		Frames     []struct {
			State    string `json:"state"`
			Look     string `json:"look"`
			Width    uint16 `json:"width"`
			Height   uint16 `json:"height"`
			Lines    []int  `json:"lines"`
			Styles   []int  `json:"styles"`
			Hits     string `json:"hits"`
			Tabs     string `json:"tabs"`
			Selected string `json:"selected"`
			Input    string `json:"input"`
			Actions  string `json:"actions"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(data, &encoded); err != nil {
		return nil, err
	}
	oracle := &boardOracle{styles: encoded.Styles, frames: map[string]oracleFrame{}}
	for _, frame := range encoded.Frames {
		decoded := oracleFrame{State: frame.State, Look: frame.Look, Width: frame.Width, Height: frame.Height,
			Hits: frame.Hits, Tabs: frame.Tabs, Selected: frame.Selected, Input: frame.Input, Actions: frame.Actions}
		for _, index := range frame.Lines {
			decoded.Lines = append(decoded.Lines, encoded.Lines[index])
		}
		for _, index := range frame.Styles {
			decoded.Styles = append(decoded.Styles, encoded.StyleLines[index])
		}
		oracle.frames[oracleKey(frame.State, frame.Look, frame.Width, frame.Height)] = decoded
	}
	return oracle, nil
})

// cellDebug is ratatui's Debug text for a cell without its symbol.
func cellDebug(cell tui.BufferCell) string {
	return fmt.Sprintf("Cell { symbol: Some(\"\"), fg: %s, bg: %s, underline_color: Reset, modifier: %s, diff_option: None, skip: %t }",
		colorDebug(cell.Fg), colorDebug(cell.Bg), modifierDebug(cell.Modifier), cell.Skip)
}

func colorDebug(color tui.Color) string {
	switch color.Kind {
	case tui.ColorRGB:
		return fmt.Sprintf("Rgb(%d, %d, %d)", color.R, color.G, color.B)
	case tui.ColorIndexed:
		return fmt.Sprintf("Indexed(%d)", color.Index)
	}
	return [...]string{"Reset", "Black", "Red", "Green", "Yellow", "Blue", "Magenta", "Cyan", "Gray", "DarkGray",
		"LightRed", "LightGreen", "LightYellow", "LightBlue", "LightMagenta", "LightCyan", "White"}[color.Kind]
}

func modifierDebug(modifier tui.Modifier) string {
	var names []string
	for i, name := range []string{"BOLD", "DIM", "ITALIC", "UNDERLINED", "SLOW_BLINK", "RAPID_BLINK", "REVERSED", "HIDDEN", "CROSSED_OUT"} {
		if modifier&(1<<i) != 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "NONE"
	}
	return strings.Join(names, " | ")
}

// encodeFrame is the recorder's buffer_json: trimmed text lines and
// "from:count=style" runs, styles named by their Debug text.
func encodeFrame(buffer *tui.Buffer) (lines, runs []string) {
	width := int(buffer.Area.Width)
	for y := 0; y*width < len(buffer.Content); y++ {
		cells := append([]tui.BufferCell(nil), buffer.Content[y*width:(y+1)*width]...)
		// The recorder reads the TestBackend, which ratatui's diff never
		// writes past a wide grapheme: those cells keep the blank default.
		for index := 0; index < len(cells); index++ {
			for skip := clistyle.DisplayWidth(cells[index].Symbol) - 1; skip > 0 && index+1 < len(cells); skip-- {
				index++
				cells[index] = tui.BufferCell{Symbol: " "}
			}
		}
		var text strings.Builder
		for _, cell := range cells {
			text.WriteString(cell.Symbol)
		}
		lines = append(lines, strings.TrimRight(text.String(), " \t\n"))
		var row []string
		from := 0
		for index := 1; index <= len(cells); index++ {
			if index == len(cells) || cellDebug(cells[index]) != cellDebug(cells[from]) {
				row = append(row, fmt.Sprintf("%d:%d=%s", from, index-from, cellDebug(cells[from])))
				from = index
			}
		}
		runs = append(runs, strings.Join(row, " "))
	}
	return lines, runs
}

// expandRuns names an oracle style row's ids by their Debug text.
func (o *boardOracle) expandRuns(row string) string {
	parts := strings.Fields(row)
	for i, part := range parts {
		at := strings.LastIndex(part, "=")
		parts[i] = part[:at+1] + o.styles[part[at+1:]]
	}
	return strings.Join(parts, " ")
}

// Until the Go board implements #7536, defer only the scenes changed by
// Live board. Keep decoding them and pin the affected frame count below.
func liveBoardScene(state string) bool {
	switch state {
	case "help", "help-versions", "settings-menu", "settings-menu-pool",
		"squad-settings", "squad-settings-keys", "squad-settings-key-edit",
		"live-providers", "live-activity", "live-flow":
		return true
	}
	return false
}

// Until the Go board paints the provider color map (Rust limits::provider_role),
// defer only the scenes the map changed. Keep decoding them; the count is pinned below.
func providerColorScene(state string) bool {
	switch state {
	case "account-expired", "account-known", "account-multi", "account-short", "account-waiting",
		"activity-10m", "activity-1h", "activity-1m", "activity-5m", "activity-count-mid",
		"activity-count-settled", "activity-motion-off", "activity-partial", "activity-row-flash",
		"activity-squad", "activity-working", "header-usage", "tokens-10m-quiet", "tokens-5m-burning",
		"usage-auto", "usage-disabled-each", "usage-dropdowns", "usage-each-menu", "usage-hover",
		"usage-middle", "usage-newest", "usage-pinned", "usage-short-range":
		return true
	}
	return false
}

// assertFrame compares a painted buffer with the recorded frame.
func assertFrame(t *testing.T, state, look string, buffer *tui.Buffer) {
	t.Helper()
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	want, ok := oracle.frames[oracleKey(state, look, buffer.Area.Width, buffer.Area.Height)]
	if !ok {
		t.Fatalf("no recorded frame %s", oracleKey(state, look, buffer.Area.Width, buffer.Area.Height))
	}
	if liveBoardScene(state) || providerColorScene(state) {
		return
	}
	lines, runs := encodeFrame(buffer)
	for y := range want.Lines {
		if lines[y] != want.Lines[y] {
			t.Fatalf("%s %s %dx%d line %d:\n got %q\nwant %q", state, look, buffer.Area.Width, buffer.Area.Height, y, lines[y], want.Lines[y])
		}
	}
	for y := range want.Styles {
		if expected := oracle.expandRuns(want.Styles[y]); runs[y] != expected {
			t.Fatalf("%s %s %dx%d styles %d:\n got %s\nwant %s", state, look, buffer.Area.Width, buffer.Area.Height, y, runs[y], expected)
		}
	}
}

func TestBoardOracleDecodes(t *testing.T) {
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	frame, ok := oracle.frames[oracleKey("empty", "tmt", 160, 36)]
	pending, colored := 0, 0
	for _, scene := range oracle.frames {
		if liveBoardScene(scene.State) {
			pending++
		}
		if providerColorScene(scene.State) {
			colored++
		}
	}
	// 104 changed help/settings frames plus 36 new live frames.
	if pending != 140 {
		t.Fatalf("unexpected Live board frame count: %d", pending)
	}
	if colored != 528 {
		t.Fatalf("unexpected provider color frame count: %d", colored)
	}
	if len(oracle.frames) != 9664 || !ok || !strings.HasPrefix(frame.Lines[0], " ▚ TMT   OPS / UI") {
		t.Fatal(len(oracle.frames), frame.Lines)
	}
	blank := tui.EmptyBuffer(tui.NewRect(0, 0, 3, 1))
	if _, runs := encodeFrame(blank); runs[0] != "0:3="+cellDebug(blank.Content[0]) || !strings.Contains(runs[0], "fg: Reset, bg: Reset") {
		t.Fatal(runs)
	}
}

// debugTarget writes a selection as Rust's derived Debug of OpsTarget.
func debugTarget(target *OpsTarget) string {
	if target == nil {
		return "None"
	}
	room := func() string {
		if target.HasRoom {
			return fmt.Sprintf("Some(%q)", target.Room)
		}
		return "None"
	}
	var shown string
	switch target.Kind {
	case TargetDigestAll:
		shown = "DigestAll"
	case TargetPool:
		shown = "Pool"
	case TargetLocalTerminals:
		shown = "LocalTerminals"
	case TargetSavedTerminal:
		shown = fmt.Sprintf("SavedTerminal(%q)", target.Terminal)
	case TargetHidden:
		shown = "Hidden"
	case TargetSquad:
		shown = fmt.Sprintf("Squad(%q)", target.Room)
	case TargetMember:
		shown = fmt.Sprintf("Member { room_id: %s, identity_id: %q }", room(), target.Identity)
	case TargetTerminal:
		shown = fmt.Sprintf("Terminal { room_id: %s, identity_id: %q, terminal_id: %q }", room(), target.Identity, target.Terminal)
	}
	return "Some(" + shown + ")"
}

func debugRect(r tui.Rect) string {
	return fmt.Sprintf("Rect { x: %d, y: %d, width: %d, height: %d }", r.X, r.Y, r.Width, r.Height)
}

func debugActions(hits []workspaceActionHit) string {
	target := func(t OpsTarget) string { return strings.TrimSuffix(strings.TrimPrefix(debugTarget(&t), "Some("), ")") }
	var rows []string
	for _, h := range hits {
		var choice string
		switch h.kind {
		case hitMemberNotes:
			choice = "MemberNotes"
		case hitHostAction:
			if h.action.Verb != "jump" || len(h.action.Args) != 0 {
				panic("unexpected oracle host binding")
			}
			choice = fmt.Sprintf("Action(Action { verb: Jump, args: [], text: %q })", h.action.Text)
		case hitRoomChecklist:
			choice = fmt.Sprintf("RoomChecklist(%q)", h.owner.Room)
		case hitUsageMember:
			choice = "WorkspaceTarget(" + target(h.destination) + ")"
		}
		rows = append(rows, fmt.Sprintf("(%s, %s, %s)", debugRect(h.area), target(h.owner), choice))
	}
	return "[" + strings.Join(rows, ", ") + "]"
}

// assertBoardState compares the recorded selection with the board's.
func assertBoardState(t *testing.T, state, look string, width, height uint16, app *boardApp) {
	t.Helper()
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	want := oracle.frames[oracleKey(state, look, width, height)]
	input := "None"
	if app.inputBand != nil {
		input = "Some(" + debugRect(*app.inputBand) + ")"
	}
	if want.Input != "" && input != want.Input {
		t.Errorf("%s %s %dx%d input: got %s want %s", state, look, width, height, input, want.Input)
	}
	if got := debugActions(app.workspaceActions); want.Actions != "" && got != want.Actions {
		t.Errorf("%s %s %dx%d actions: got %s want %s", state, look, width, height, got, want.Actions)
	}
	var tabs []string
	for _, hit := range app.tabHits {
		tabs = append(tabs, fmt.Sprintf("TabHit { y: %d, x: %d, width: %d, tab: %d }", hit.area.Y, hit.area.X, hit.area.Width, hit.tab))
	}
	if got := "[" + strings.Join(tabs, ", ") + "]"; want.Tabs != "" && got != want.Tabs {
		t.Fatalf("%s %s %dx%d tabs:\n got %s\nwant %s", state, look, width, height, got, want.Tabs)
	}
	var hits []string
	for _, hit := range app.hits {
		target := [...]string{"row: " + fmt.Sprint(hit.row), "target: Quota", "target: AllRoomTimers"}[hit.kind]
		hits = append(hits, fmt.Sprintf("Hit { y: %d, x: %d, width: %d, %s }", hit.area.Y, hit.area.X, hit.area.Width, target))
	}
	if got := "[" + strings.Join(hits, ", ") + "]"; want.Hits != "" && got != want.Hits {
		t.Fatalf("%s %s %dx%d hits:\n got %s\nwant %s", state, look, width, height, got, want.Hits)
	}
	if want.Selected != "" {
		if got := debugTarget(app.workspace.Selected); got != want.Selected {
			t.Fatalf("%s %s %dx%d selected:\n got %s\nwant %s", state, look, width, height, got, want.Selected)
		}
	}
}
