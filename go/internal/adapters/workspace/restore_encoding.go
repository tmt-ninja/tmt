package workspace

import (
	"fmt"
	"strings"
)

// layoutForServer chooses the current server's layout encoding. It preserves
// original bytes only when native pane assignment agrees with creation order.
func (w restoreWindow) layoutForServer(live string) (string, error) {
	existing, err := parseSavedLayout(live)
	if err != nil || len(existing.floating) != 0 {
		return "", errLayout
	}
	savedJSON, liveJSON := isJSONLayout(w.window.Layout), isJSONLayout(live)
	if savedJSON == liveJSON && len(w.floating) == 0 && (!liveJSON || w.creationOrdered) {
		return w.window.Layout, nil
	}

	var encoded strings.Builder
	if liveJSON {
		encoded.WriteString(`{"V":2,"L":`)
		index := uint32(0)
		writeJSONRestoreLayout(&encoded, w.tiled, &index)
		encoded.WriteByte('}')
	} else {
		writeLegacyRestoreLayout(&encoded, w.tiled)
	}
	converted := encoded.String()
	if !liveJSON {
		converted = fmt.Sprintf("%04x,%s", savedLayoutChecksum(converted), converted)
	}
	if _, err := parseSavedLayout(converted); err != nil {
		return "", err
	}
	return converted, nil
}

func writeLegacyRestoreLayout(text *strings.Builder, cell layoutCell) {
	fmt.Fprintf(text, "%dx%d,%d,%d", cell.width, cell.height, cell.left, cell.top)
	if cell.kind == 'p' {
		fmt.Fprintf(text, ",%d", cell.pane)
		return
	}
	open, close := byte('{'), byte('}')
	if cell.kind == 'v' {
		open, close = '[', ']'
	}
	text.WriteByte(open)
	for i, child := range cell.children {
		if i != 0 {
			text.WriteByte(',')
		}
		writeLegacyRestoreLayout(text, child)
	}
	text.WriteByte(close)
}

func writeJSONRestoreLayout(text *strings.Builder, cell layoutCell, index *uint32) {
	fmt.Fprintf(text, `{"t":"%c","w":%d,"h":%d,"x":%d,"y":%d`, cell.kind, cell.width, cell.height, cell.left, cell.top)
	if cell.kind == 'p' {
		fmt.Fprintf(text, `,"i":%d,"I":"%%%d"}`, *index, cell.pane)
		*index++
		return
	}
	text.WriteString(`,"c":[`)
	for i, child := range cell.children {
		if i != 0 {
			text.WriteByte(',')
		}
		writeJSONRestoreLayout(text, child, index)
	}
	text.WriteString("]}")
}
