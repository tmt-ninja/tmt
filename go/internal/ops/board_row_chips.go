package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// The chips beside a member's name (row_chips.rs): the labels its sources
// supplied, else Core's digest policy. A row never shows both.

const (
	chipSeparator  = " · "
	chipChoiceMark = "▾"
)

type rowChip struct {
	text string
	role clistyle.Role
	head bool
}

func rowChips(supplied *suppliedLabels, row any, now uint64) []rowChip {
	var chips []rowChip
	id, ok := Str(Path(row, "id"))
	source := ""
	if ok {
		for _, entry := range supplied.of(id) {
			text := sanitize(entry.label.text)
			if entry.label.action != nil {
				text += " " + chipChoiceMark
			}
			if source == entry.source {
				chips = append(chips, rowChip{text: chipSeparator + text, role: entry.label.role})
				continue
			}
			separator := ""
			if len(chips) > 0 {
				separator = chipSeparator
			}
			source = entry.source
			chips = append(chips, rowChip{text: separator + sanitize(entry.source) + " ", role: clistyle.RoleMuted, head: true},
				rowChip{text: text, role: entry.label.role})
		}
	}
	if len(chips) == 0 {
		label, ok := digestLabel(row, now)
		if !ok {
			return nil
		}
		chips = []rowChip{{text: label[:len("digest")], role: clistyle.RoleText}}
		if rest := label[len("digest"):]; rest != "" {
			chips = append(chips, rowChip{text: rest, role: clistyle.RoleMuted})
		}
	}
	return chips
}

func chipsWidth(chips []rowChip) int {
	width := 0
	for _, chip := range chips {
		width += clistyle.DisplayWidth(chip.text)
	}
	return width
}

// chipsPrefix is how many chips fit the budget; a head keeps its first label.
func chipsPrefix(chips []rowChip, budget int) int {
	used, shown := 0, 0
	for shown < len(chips) {
		unit := 1
		if chips[shown].head {
			unit = 2
		}
		unit = min(unit, len(chips)-shown)
		used += chipsWidth(chips[shown : shown+unit])
		if used > budget {
			break
		}
		shown += unit
	}
	return shown
}

type columnLabel struct {
	text       string
	actionable bool
}

// memberDigestLabels are the member's labels from the digest source.
func memberDigestLabels(supplied *suppliedLabels, id string) []columnLabel {
	var labels []columnLabel
	for _, entry := range supplied.of(id) {
		if entry.source == "digest" {
			labels = append(labels, columnLabel{entry.label.text, entry.label.action != nil})
		}
	}
	return labels
}
