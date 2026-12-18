package ops

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The window's message traffic (usage_report/model.rs Traffic) and the
// shared content-free exchange matrix (exchange_matrix.rs). Hosts keep
// focus, navigation and effects.

type trafficFlow struct {
	sender, recipient *string
	count             uint64
}

type exchangeTraffic struct {
	maximum, sinceMS, observedAtMS uint64
	latest                         map[flowRoute]uint64
	signals                        map[flowRoute]flowSignal
	flows                          []trafficFlow
}

// optionLess orders None before Some, as Option<&str> does.
func optionLess(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return strings.Compare(*a, *b)
}

func flowCompare(a, b trafficFlow) int {
	if c := optionLess(a.sender, b.sender); c != 0 {
		return c
	}
	return optionLess(a.recipient, b.recipient)
}

// newExchangeTraffic sums duplicate pairs once at acquisition.
func newExchangeTraffic(sinceMS, observedAtMS uint64, flows []trafficFlow) (*exchangeTraffic, error) {
	sort.SliceStable(flows, func(i, j int) bool { return flowCompare(flows[i], flows[j]) < 0 })
	var summed []trafficFlow
	for _, flow := range flows {
		if n := len(summed); n > 0 && flowCompare(summed[n-1], flow) == 0 {
			if summed[n-1].count+flow.count < flow.count {
				return nil, fmt.Errorf("Exchange message count overflow.")
			}
			summed[n-1].count += flow.count
			continue
		}
		summed = append(summed, flow)
	}
	traffic := &exchangeTraffic{sinceMS: sinceMS, observedAtMS: observedAtMS, flows: summed}
	for _, flow := range summed {
		traffic.maximum = max(traffic.maximum, flow.count)
	}
	return traffic, nil
}

func (t *exchangeTraffic) recipientsOf(sender *string) []trafficFlow {
	start := sort.Search(len(t.flows), func(i int) bool { return optionLess(t.flows[i].sender, sender) >= 0 })
	end := sort.Search(len(t.flows), func(i int) bool { return optionLess(t.flows[i].sender, sender) > 0 })
	return t.flows[start:end]
}

func (t *exchangeTraffic) count(sender, recipient string) (uint64, bool) {
	key := trafficFlow{sender: &sender, recipient: &recipient}
	index := sort.Search(len(t.flows), func(i int) bool { return flowCompare(t.flows[i], key) >= 0 })
	if index < len(t.flows) && flowCompare(t.flows[index], key) == 0 {
		return t.flows[index].count, true
	}
	return 0, false
}

type exchangeParticipant struct{ id, name string }

type exchangeCellHit struct {
	area              tui.Rect
	sender, recipient string
}

// exchangeLevel is a count's step on the six-step ramp.
func exchangeLevel(count, maximum uint64) (uint8, bool) {
	if count == 0 {
		return 0, false
	}
	steps := ceilDiv(count*6, max(maximum, count))
	return uint8(min(max(steps, 1), 6) - 1), true
}

// exchangeParticipants keeps the ranked head, swapping the selected member in.
func exchangeParticipants(ranked []exchangeParticipant, selected *string, maximum int) []exchangeParticipant {
	seen := map[string]bool{}
	var result []exchangeParticipant
	for _, row := range ranked {
		if len(result) == maximum {
			break
		}
		if !seen[row.id] {
			seen[row.id] = true
			result = append(result, row)
		}
	}
	if maximum > 0 && selected != nil {
		for _, row := range ranked {
			if row.id != *selected {
				continue
			}
			present := false
			for _, held := range result {
				present = present || held.id == row.id
			}
			if !present {
				result = append(result[:len(result)-1], row)
			}
			break
		}
	}
	return result
}

func exchangeSent(traffic *exchangeTraffic, sender string) uint64 {
	total := uint64(0)
	for _, flow := range traffic.recipientsOf(&sender) {
		if flow.recipient == nil || *flow.recipient != sender {
			if total+flow.count < total {
				total = ^uint64(0)
			} else {
				total += flow.count
			}
		}
	}
	return total
}

// byTraffic ranks participants by the exchanges they took part in.
func byTraffic(participants []exchangeParticipant, traffic *exchangeTraffic) []exchangeParticipant {
	if traffic == nil {
		return participants
	}
	totals := map[string]uint64{}
	for _, flow := range traffic.flows {
		if optionLess(flow.sender, flow.recipient) == 0 {
			continue
		}
		for _, id := range []*string{flow.sender, flow.recipient} {
			if id != nil {
				totals[*id] += flow.count
			}
		}
	}
	sort.SliceStable(participants, func(i, j int) bool {
		a, b := participants[i], participants[j]
		if totals[a.id] != totals[b.id] {
			return totals[a.id] > totals[b.id]
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
	return participants
}

// fitTail keeps a text's tail behind an ellipsis.
func fitTail(text string, width int) string {
	if clistyle.DisplayWidth(text) <= width {
		return text
	}
	if width == 0 {
		return ""
	}
	used, start := 1, len(text)
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:start])
		cells := clistyle.DisplayWidth(string(r))
		if used+cells > width {
			break
		}
		used += cells
		start -= size
	}
	return "…" + text[start:]
}

type exchangeOptions struct {
	limit int
	sum   bool
}

func paintExchangeMatrix(buffer *tui.Buffer, area tui.Rect, ranked []exchangeParticipant, selected *string, traffic *exchangeTraffic, look Look, options exchangeOptions) []exchangeCellHit {
	maximum := uint64(0)
	if traffic != nil {
		maximum = traffic.maximum
	}
	sumColumns := 0
	if options.sum {
		sumColumns = 1
	}
	minimum := uint16(max(len(strconv.FormatUint(maximum, 10)), 5) + 1)
	nameCells := min(uint16(12), area.Width/3)
	slots := min(max(int(satSub16(area.Width, nameCells)/minimum)-sumColumns, 0), options.limit, int(satSub16(area.Height, 1)))
	valueCells := minimum
	if slots > 0 {
		valueCells = max(satSub16(area.Width, nameCells)/uint16(slots+sumColumns), minimum)
	}
	rows := exchangeParticipants(ranked, selected, slots)
	if len(rows) == 0 || area.Height == 0 {
		return nil
	}
	fitName := func(text string, width uint16) string { return fit(singleLine(text), int(width)) }
	valueWidth := int(satSub16(valueCells, 1))
	column := func(text string) string {
		cut := fitTail(singleLine(text), valueWidth)
		return padLeftChars(cut, valueWidth) + " "
	}
	abbreviated := map[string]bool{}
	for _, row := range rows {
		abbreviated[fitTail(singleLine(row.name), valueWidth)] = true
	}
	numbered := len(abbreviated) != len(rows)
	label := func(index int, name string) string {
		if numbered {
			return strconv.Itoa(index+1) + " " + name
		}
		return name
	}
	muted := look.role(clistyle.RoleMuted)
	header := []tui.Span{tui.StyledSpan(fitName("from\\to", nameCells), muted)}
	for index, row := range rows {
		header = append(header, tui.StyledSpan(column(label(index, row.name)), muted))
	}
	if options.sum {
		header = append(header, tui.StyledSpan(column("sum"), muted))
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), tui.LineFromSpans(header...))
	right := func(text string, width uint16) string {
		cells := int(satSub16(width, 1))
		return padLeftChars(text, cells) + " "
	}
	var hits []exchangeCellHit
	for rowIndex, sender := range rows {
		y := area.Y + uint16(rowIndex) + 1
		tui.PaintLeft(buffer, tui.NewRect(area.X, y, nameCells, 1), tui.StyledLine(fitName(label(rowIndex, sender.name), nameCells), look.role(clistyle.RoleText)))
		for columnIndex, recipient := range rows {
			cell := tui.NewRect(area.X+nameCells+uint16(columnIndex)*valueCells, y, valueCells, 1).Intersect(area)
			same := sender.id == recipient.id
			text, style := "", look.role(clistyle.RoleDim)
			if !same {
				style = look.role(clistyle.RoleText)
				if traffic == nil {
					text = "—"
				} else {
					count, _ := traffic.count(sender.id, recipient.id)
					text = "·"
					if count > 0 {
						text = strconv.FormatUint(count, 10)
					}
					if level, ok := exchangeLevel(count, maximum); ok {
						style = tui.ScreenNeutralRamp(look.Theme, look.Depth, level)
					}
				}
			}
			tui.PaintLeft(buffer, cell, tui.StyledLine(right(text, cell.Width), style))
			if !same && cell.Width == valueCells {
				hits = append(hits, exchangeCellHit{cell, sender.id, recipient.id})
			}
		}
		if options.sum {
			cell := tui.NewRect(area.X+nameCells+uint16(len(rows))*valueCells, y, valueCells, 1).Intersect(area)
			text := "—"
			if traffic != nil {
				text = strconv.FormatUint(exchangeSent(traffic, sender.id), 10)
			}
			tui.PaintLeft(buffer, cell, tui.StyledLine(right(text, cell.Width), look.role(clistyle.RoleText)))
		}
	}
	return hits
}

// padLeftChars is format!("{:>width$}"): it pads by characters, not cells.
func padLeftChars(text string, width int) string {
	return strings.Repeat(" ", max(width-utf8.RuneCountInString(text), 0)) + text
}
