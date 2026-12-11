package workspace

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Producer fixtures from the native workspace layout tests.
const (
	tmux38layout          = `{"V":2,"L":{"t":"v","w":120,"h":40,"x":0,"y":0,"c":[{"t":"h","w":120,"h":19,"x":0,"y":0,"c":[{"t":"p","w":59,"h":19,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"p","w":60,"h":19,"x":60,"y":0,"i":1,"I":"%3"}]},{"t":"h","w":120,"h":20,"x":0,"y":20,"c":[{"t":"p","w":59,"h":20,"x":0,"y":20,"i":2,"I":"%2"},{"t":"p","w":60,"h":20,"x":60,"y":20,"i":3,"I":"%1"}]}]}}`
	tmux38twofloats       = `{"V":2,"L":{"t":"h","w":120,"h":40,"x":0,"y":0,"c":[{"t":"p","w":60,"h":40,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"p","w":28,"h":8,"x":6,"y":4,"i":3,"z":0,"I":"%3"},{"t":"p","w":60,"h":10,"x":4,"y":2,"i":2,"z":1,"I":"%2"},{"t":"p","w":59,"h":40,"x":61,"y":0,"i":1,"I":"%1"}]}}`
	tmux38singleplusfloat = `{"V":2,"L":{"t":"v","w":120,"h":40,"x":0,"y":0,"c":[{"t":"p","w":120,"h":40,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"p","w":28,"h":8,"x":6,"y":4,"i":1,"z":0,"I":"%1"}]}}`
)

func TestSavedTmuxLayoutKeepsGeometryAndProjectsFloatingPanes(t *testing.T) {
	for _, test := range []struct {
		name, text      string
		width, height   uint16
		tiled, floating []uint32
	}{
		{"native tree", tmux38layout, 120, 40, []uint32{0, 3, 2, 1}, nil},
		{"native floats", tmux38twofloats, 120, 40, []uint32{0, 1}, []uint32{3, 2}},
		{"single tiled pane with float", tmux38singleplusfloat, 120, 40, []uint32{0}, []uint32{1}},
		{"legacy split", layoutWithChecksum("80x24,0,0{39x24,0,0,7,40x24,40,0,8}"), 80, 24, []uint32{7, 8}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			layout, err := parseSavedLayout(test.text)
			if err != nil {
				t.Fatal(err)
			}
			var ids []uint32
			rectangles := make(map[uint32][4]uint16)
			var visit func(layoutCell)
			visit = func(cell layoutCell) {
				if cell.kind == 'p' {
					ids = append(ids, cell.pane)
					rectangles[cell.pane] = [4]uint16{cell.width, cell.height, cell.left, cell.top}
				}
				for _, child := range cell.children {
					visit(child)
				}
			}
			visit(layout.tiled)
			if layout.tiled.width != test.width || layout.tiled.height != test.height ||
				!slices.Equal(ids, test.tiled) || !slices.Equal(layout.floating, test.floating) {
				t.Fatalf("unexpected layout: %+v, tiled %v", layout, ids)
			}
			if test.name == "native tree" {
				for id, want := range map[uint32][4]uint16{
					0: {59, 19, 0, 0}, 3: {60, 19, 60, 0},
					2: {59, 20, 0, 20}, 1: {60, 20, 60, 20},
				} {
					if got := rectangles[id]; got != want {
						t.Errorf("pane %%%d geometry = %v, want %v", id, got, want)
					}
				}
			}
		})
	}
}

func TestSavedTmuxLayoutRefusesMalformedMetadataAndGeometry(t *testing.T) {
	valid := `{"V":2,"L":{"t":"p","w":80,"h":24,"x":0,"y":0,"i":0,"I":"%7"}}`
	for _, invalid := range []string{
		strings.Replace(valid, `"V":2`, `"V":2,"V":2`, 1),
		strings.Replace(valid, `"w":80`, `"w":80.0`, 1),
		strings.Replace(valid, `"w":80`, `"w":65536`, 1),
		strings.Replace(valid, `"x":0`, `"x":1`, 1),
		strings.Replace(valid, `"i":0`, `"i":2147483648`, 1),
		strings.Replace(valid, `"i":0`, `"z":0,"i":0`, 1),
		strings.Replace(valid, `"i":0`, `"a":true,"l":0,"i":0`, 1),
		strings.Replace(valid, `"I":"%7"`, `"I":"%07"`, 1),
		strings.Replace(valid, `"I":"%7"`, `"I":"%\u0037"`, 1),
		strings.Replace(tmux38twofloats, `"z":1`, `"z":0`, 1),
		strings.Replace(tmux38singleplusfloat, `"w":120,"h":40,"x":0,"y":0,"a"`, `"w":119,"h":40,"x":0,"y":0,"a"`, 1),
		"0000,80x24,0,0,7",
		layoutWithChecksum("80x24,0,0{39x24,0,0,7,40x24,40,0,7}"),
		layoutWithChecksum("80x24,0,0{39x24,0,0,7,40x24,39,0,8}"),
		layoutWithChecksum(strings.Repeat("80x24,0,0{", maxLayoutDepth) + "80x24,0,0,7" + strings.Repeat("}", maxLayoutDepth)),
		valid + strings.Repeat(" ", maxLayoutBytes),
	} {
		if _, err := parseSavedLayout(invalid); err == nil {
			t.Errorf("accepted malformed layout: %.120q", invalid)
		}
	}
}

func layoutWithChecksum(body string) string {
	var checksum uint16
	for i := range len(body) {
		checksum = (checksum >> 1) | ((checksum & 1) << 15)
		checksum += uint16(body[i])
	}
	return fmt.Sprintf("%04x,%s", checksum, body)
}
