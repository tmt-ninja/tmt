package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// TerminalLinks maps only painted conversation labels to validated OSC 8
// open sequences. Never pass an arbitrary Markdown destination to a terminal.
func (b *BoardSession) TerminalLinks() map[tui.Position]string {
	a := b.app
	if a.modalOpen() || a.searching || a.conversation.selection != nil {
		return nil
	}
	var links map[tui.Position]string
	for _, hit := range a.links.hits {
		if hit.target.kind != linkURL || hit.transcript == nil {
			continue
		}
		address, err := webLink(hit.target.value)
		if err != nil || len(address) > 2000 {
			continue
		}
		const hex = "0123456789ABCDEF"
		var uri strings.Builder
		for i := 0; i < len(address); i++ {
			ch := address[i]
			if ch < 128 {
				uri.WriteByte(ch)
			} else {
				uri.WriteByte('%')
				uri.WriteByte(hex[ch>>4])
				uri.WriteByte(hex[ch&15])
			}
		}
		if uri.Len() > 2000 {
			continue
		}
		open := "\x1b]8;id=" + strconv.Itoa(hit.occurrence) + ";" + uri.String() + "\x1b\\"
		if links == nil {
			links = make(map[tui.Position]string)
		}
		for x := hit.area.X; x < hit.area.Right(); x++ {
			links[tui.Position{X: x, Y: hit.area.Y}] = open
		}
	}
	return links
}
