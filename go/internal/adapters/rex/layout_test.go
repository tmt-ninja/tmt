package rex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	blockA, paneA = "block:00000000-0000-7000-8000-00000000000a", "rex_0000000000007000800000000000000a"
	blockB, paneB = "block:00000000-0000-7000-8000-00000000000b", "rex_0000000000007000800000000000000b"
	blockC, paneC = "block:00000000-0000-7000-8000-00000000000c", "rex_0000000000007000800000000000000c"
	blockD, paneD = "block:00000000-0000-7000-8000-00000000000d", "rex_0000000000007000800000000000000d"
)

func terminal(id, placement string) string {
	return `{"block_id":"` + id + `","creator_name":"T","host_id":"h1","placement":"` + placement + `"}`
}

func leafNode(id string) string { return `{"block_id":"` + id + `"}` }

func splitNode(direction, before, after string) string {
	return `{"split":{"direction":"` + direction + `","ratio":0.25,"before":` + before + `,"after":` + after + `}}`
}

func scriptLayout(blocks, layers, extra string) string {
	return `{"ok":{"status":{"host_id":"h1"},"creator":"T","sessions":[{"id":"session:s1","blocks":[` + blocks +
		`],"view":{"label":"work","active_window_id":"window:w1","windows":[{"window_id":"window:w1","label":"a\u001bb"` + extra +
		`,"layers":[` + layers + `]}]}}]}}`
}

func TestLayoutLeavesOutWhatIsNoTerminal(t *testing.T) {
	other := `{"block_id":"` + blockB + `","creator_name":"browser","host_id":"h1","placement":"placed"}`
	remote := `{"block_id":"` + blockC + `","creator_name":"T","host_id":"h2","placement":"placed"}`
	d, _ := scriptedDriver(t, ports.Bounded{Stdout: []byte(scriptLayout(
		strings.Join([]string{terminal(blockA, "placed"), other, remote, terminal(blockD, "detached")}, ","),
		`{"kind":"tiled","layout":`+splitNode("vertical", leafNode(blockB), splitNode("horizontal", leafNode(blockA), leafNode(blockC)))+`}`, ""))})
	got, err := d.Layout(ask(driverprotocol.LayoutRequest{Socket: "/tmp/s"}))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(got)
	want := `{"serverId":"h1","sessions":[{"id":"s1","name":"work","windows":[{"id":"w1","name":"ab","active":true,"focused":null,"zoomed":false,` +
		`"root":{"pane":"` + paneA + `"},"floating":[]}],"detached":["` + paneD + `"]}]}`
	if string(text) != want {
		t.Fatalf("layout\n%s\nwant\n%s", text, want)
	}
}

func TestLayoutNamesFloatingPanesFromTheFrontAndTheZoomedOne(t *testing.T) {
	d, _ := scriptedDriver(t, ports.Bounded{Stdout: []byte(scriptLayout(
		strings.Join([]string{terminal(blockA, "placed"), terminal(blockB, "placed"), terminal(blockC, "placed"), terminal(blockD, "placed")}, ","),
		`{"kind":"tiled","layout":`+splitNode("horizontal", leafNode(blockA), leafNode(blockB))+`},{"kind":"floating","layout":`+leafNode(blockC)+
			`},{"kind":"floating","layout":`+leafNode(blockD)+`}`,
		`,"focused_block_id":"`+blockD+`","tiled_zoomed_block_id":"`+blockB+`"`))})
	got, err := d.Layout(ask(driverprotocol.LayoutRequest{Socket: "/tmp/s"}))
	if err != nil {
		t.Fatal(err)
	}
	window := got.Sessions[0].Windows[0]
	if window.Focused == nil || *window.Focused != paneB || !window.Zoomed || strings.Join(window.Floating, " ") != paneD+" "+paneC ||
		window.Root.Split != driverprotocol.LayoutColumns || window.Root.Ratio != 0.25 {
		t.Fatalf("window %+v", window)
	}
}

// A save made from a short answer would lose members.
func TestLayoutIsWholeOrAnError(t *testing.T) {
	for name, output := range map[string]string{
		"a placed block that no window shows": scriptLayout(terminal(blockA, "placed")+","+terminal(blockB, "placed"),
			`{"kind":"tiled","layout":`+leafNode(blockA)+`}`, ""),
		"no server name":   `{"ok":{"status":{},"creator":"T","sessions":{}}}`,
		"a failed read":    `{"err":"internal"}`,
		"an unknown block": scriptLayout(`{"block_id":"block:x","creator_name":"T","host_id":"h1","placement":"detached"}`, "", ""),
	} {
		d, _ := scriptedDriver(t, ports.Bounded{Stdout: []byte(output)})
		if got, err := d.Layout(ask(driverprotocol.LayoutRequest{Socket: "/tmp/s"})); err == nil {
			t.Errorf("%s gave %+v", name, got)
		}
	}
}
