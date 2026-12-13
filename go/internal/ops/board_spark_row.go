package ops

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// SparkRow (board/spark_row.rs): provider trends, numeric fences and an
// optional quota track, laid out from the same markup as the native board.

type sparkRow struct {
	name         string
	values       []*uint64
	total, share string
	muted, quota bool
	// driver is a quota row's board name.
	driver string
}

type sparkData struct {
	rows         []sparkRow
	nameWidth    uint16
	shareCaption string
	showAxis     bool
	axis         [3]string
	buckets      int
	noData       bool
}

const (
	numericTrackWidth = 11
	minShareWidth     = 8
	quotaGapWidth     = 3
	wideQuotaWidth    = 49
	quotaTrackWidth   = 37
	compactQuotaWidth = 15
	sparkFile         = "ops.board.spark-row.xml"
	sparkMarkup       = `<tmt-view version="1" class="w-full">
<tmt-repeat each="$.rows" as="row"><tmt-row id-bind="row.id" class="w-full h-1">
<tmt-repeat each="row.pieces" as="piece"><tmt-text id-bind="piece.id" bind="piece.text" class="shrink-0"/></tmt-repeat>
</tmt-row></tmt-repeat></tmt-view>`
)

type boundValues struct{}

func (boundValues) Compile(string, string, map[string]*tui.Schema) (struct{}, error) {
	return struct{}{}, errors.New("chart uses bound values only")
}

func (boundValues) Resolve(struct{}, map[string]any) (*string, error) {
	return nil, errors.New("chart uses bound values only")
}

var sparkTemplate = sync.OnceValue(func() *tui.Template[struct{}] {
	piece := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "text": tui.ScalarSchema()})
	row := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "pieces": tui.CollectionSchema(piece)})
	schema := tui.ObjectSchema(map[string]tui.Schema{"rows": tui.CollectionSchema(row)})
	element, err := tui.Parse(sparkFile, sparkMarkup)
	if err != nil {
		panic(err)
	}
	template, err := tui.CompileTemplate[struct{}](sparkFile, element, &schema, boundValues{})
	if err != nil {
		panic(err)
	}
	return template
})

func sparkGlyph(tokens *uint64, scale uint64) string {
	if tokens == nil {
		return "·"
	}
	if *tokens == 0 {
		return " "
	}
	scale = max(scale, 1)
	// ceil(tokens*8/scale) without overflowing u64.
	level := *tokens / scale * 8
	if rem := *tokens % scale; rem != 0 {
		level += (rem*8 + scale - 1) / scale
	}
	level = min(max(level, 1), 8)
	return []string{" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}[level]
}

func sparkScale(rows []sparkRow) uint64 {
	var scale uint64
	for _, row := range rows {
		for _, value := range row.values {
			if value != nil {
				scale = max(scale, *value)
			}
		}
	}
	return scale
}

func timeTicks(axis [3]string, width int) string {
	cells := make([]rune, width)
	for index := range cells {
		cells[index] = ' '
	}
	put := func(at int, label string) {
		for index, r := range []rune(label) {
			if at+index < width {
				cells[at+index] = r
			}
		}
	}
	firstLen := len([]rune(axis[0]))
	put(0, axis[0])
	last := max(width-len([]rune(axis[2])), 0)
	if last > firstLen {
		put(last, axis[2])
	}
	middleLen := len([]rune(axis[1]))
	center := max(width-middleLen, 0) / 2
	if center > firstLen && center+middleLen < last {
		put(center, axis[1])
	}
	return string(cells)
}

func barWidths(track, buckets int) []int {
	widths := make([]int, buckets)
	for index := range widths {
		widths[index] = track*(index+1)/buckets - track*index/buckets
	}
	return widths
}

func sparkMinimumWidth(data sparkData) int {
	return int(data.nameWidth) + 1 + numericTrackWidth + max(clistyle.DisplayWidth(data.shareCaption), minShareWidth) + 1
}

func sparkQuotaWidth(width uint16, data sparkData) uint16 {
	needed := sparkMinimumWidth(data)
	switch {
	case width >= 126 && int(width) >= needed+wideQuotaWidth+quotaGapWidth:
		return wideQuotaWidth
	case int(width) >= needed+quotaTrackWidth+quotaGapWidth:
		return quotaTrackWidth
	case int(width) >= needed+compactQuotaWidth+quotaGapWidth:
		return compactQuotaWidth
	}
	return 0
}

// sparkPlotLayout is the spark track width and the quota track's.
func sparkPlotLayout(width uint16, data sparkData, quota bool) (int, uint16) {
	var quotaWidth uint16
	if quota {
		quotaWidth = sparkQuotaWidth(width, data)
	}
	fixed := sparkMinimumWidth(data) - 1
	if quotaWidth > 0 {
		fixed += int(quotaWidth) + quotaGapWidth
	}
	return max(int(width)-fixed, 0), quotaWidth
}

type sparkScene struct {
	providers              []sparkRow
	node                   *tui.SceneNode
	rows                   uint16
	quotaWidth, sparkWidth uint16
	noData, pending        bool
	nameWidth              uint16
}

func sparkRowsFor(data sparkData) uint16 {
	rows := 1 + max(len(data.rows), 1)
	if !data.noData && data.showAxis {
		rows++
	}
	return uint16(min(rows, 65535))
}

func rightAlign(text string, width int) string {
	return strings.Repeat(" ", max(width-clistyle.DisplayWidth(text), 0)) + text
}

func newSparkScene(data sparkData, width, quotaWidth uint16, scale uint64, pending bool) (*sparkScene, error) {
	if data.buckets == 0 {
		return nil, errors.New("Spark rows must share one nonempty bucket grid")
	}
	for _, row := range data.rows {
		if len(row.values) != data.buckets {
			return nil, errors.New("Spark rows must share one nonempty bucket grid")
		}
	}
	nameWidth := int(data.nameWidth)
	shareWidth := max(clistyle.DisplayWidth(data.shareCaption), minShareWidth)
	tail := 0
	if quotaWidth > 0 {
		tail = int(quotaWidth) + quotaGapWidth
	}
	sparkWidth := int(width) - (nameWidth + 1 + numericTrackWidth + shareWidth + tail)
	if sparkWidth < 0 {
		return nil, errors.New("Spark rows need room for names and numeric tracks")
	}
	if sparkWidth < data.buckets {
		return nil, errors.New("Spark rows need one cell per exact bucket")
	}
	widths := barWidths(sparkWidth, data.buckets)
	piece := func(id, text string) any { return map[string]any{"id": id, "text": text} }
	heading := []any{
		piece("heading-padding", strings.Repeat(" ", nameWidth+1+sparkWidth+2)),
		piece("heading-total", rightAlign("TOK", 7)),
		piece("heading-share", "  "+rightAlign(data.shareCaption, shareWidth)),
	}
	if quotaWidth > 0 {
		heading = append(heading, piece("heading-quota", strings.Repeat(" ", int(quotaWidth)+quotaGapWidth)))
	}
	rows := []any{map[string]any{"id": "headings", "pieces": heading}}
	visible := data.rows
	if len(visible) == 0 {
		visible = []sparkRow{{values: make([]*uint64, data.buckets), total: "—", share: "—", muted: true}}
	}
	for provider, row := range visible {
		prefix := ""
		if row.muted {
			prefix = "muted-"
		}
		pieces := []any{piece(fmt.Sprintf("%sname-%d", prefix, provider), fit(row.name, nameWidth)+" ")}
		allUnknown := true
		for _, value := range row.values {
			allUnknown = allUnknown && value == nil
		}
		for index, reading := range row.values {
			glyph := " "
			switch {
			case pending:
				glyph = "░"
			case data.noData || row.total == "—" && allUnknown:
			default:
				glyph = sparkGlyph(reading, scale)
			}
			pieces = append(pieces, piece(fmt.Sprintf("spark-%d-bar-%d", provider, index), strings.Repeat(glyph, widths[index])))
		}
		total := tui.FitLine(row.total, 7, tui.TruncateFlow(), clistyle.AlignRight)
		pieces = append(pieces, piece(fmt.Sprintf("%stotal-%d", prefix, provider), "  "+total+"  "),
			piece(fmt.Sprintf("share-%d", provider), rightAlign(row.share, shareWidth)))
		if quotaWidth > 0 {
			quota := "no-"
			if row.quota {
				quota = ""
			}
			pieces = append(pieces, piece("quota-gap", "   "), piece(fmt.Sprintf("%squota-%d", quota, provider), strings.Repeat(" ", int(quotaWidth))))
		}
		rows = append(rows, map[string]any{"id": fmt.Sprintf("provider-%d", provider), "pieces": pieces})
	}
	if (pending || !data.noData) && data.showAxis {
		rows = append(rows, map[string]any{"id": "time", "pieces": []any{
			piece("axis-padding", strings.Repeat(" ", nameWidth+1)), piece("time-ticks", timeTicks(data.axis, sparkWidth))}})
	}
	node, err := sparkTemplate().Materialize(sparkFile, map[string]any{"rows": rows}, boundValues{})
	if err != nil {
		return nil, err
	}
	return &sparkScene{node: node, providers: visible, rows: uint16(len(rows)), quotaWidth: quotaWidth, sparkWidth: uint16(sparkWidth),
		noData: data.noData, pending: pending, nameWidth: data.nameWidth}, nil
}

// paint lays the scene into buffer's area; quota lines and an inspection
// note paint over their tracks.
func (s *sparkScene) paint(buffer *tui.Buffer, look Look, quotas []*tui.Line, inspection *string) ([]tui.PaintHit, error) {
	area := buffer.Area
	cells, err := tui.Layout(s.node, [2]uint16{area.Width, area.Height}, tui.MeasureText)
	if err != nil {
		return nil, err
	}
	for index := range cells {
		for _, rect := range []*tui.LayoutRect{&cells[index].Rect, &cells[index].Content, &cells[index].Clip} {
			rect.X += int32(area.X)
			rect.Y += int32(area.Y)
		}
	}
	hits := tui.PaintWith(cells, buffer, func(index int, _ clistyle.Role, _ bool) (tui.Style, clistyle.Align) {
		id := ""
		if ids := cells[index].Node.ID; len(ids) > 0 {
			id = ids[len(ids)-1]
		}
		role := clistyle.RoleText
		if !s.pending {
			field, rest, _ := strings.Cut(id, "-")
			if field == "name" || field == "spark" || field == "total" {
				value, _, _ := strings.Cut(rest, "-")
				if i, err := strconv.Atoi(value); err == nil && i >= 0 && i < len(s.providers) {
					driver, _, _ := strings.Cut(s.providers[i].driver, ".")
					if driver != "" {
						if style := providerStyle(look, driver); style != tui.NewStyle() {
							return style, clistyle.AlignLeft
						}
					}
				}
			}
		}
		switch {
		case s.pending:
			role = clistyle.RoleDim
		case strings.HasPrefix(id, "spark-"), strings.HasPrefix(id, "share-"), strings.HasPrefix(id, "muted-"),
			strings.HasPrefix(id, "heading-"), id == "time-ticks":
			role = clistyle.RoleMuted
		}
		return look.role(role), clistyle.AlignLeft
	})
	for _, hit := range hits {
		if len(hit.ID) == 0 || !strings.HasPrefix(hit.ID[len(hit.ID)-1], "quota-") {
			continue
		}
		var index int
		if _, err := fmt.Sscanf(strings.TrimPrefix(hit.ID[len(hit.ID)-1], "quota-"), "%d", &index); err != nil || index >= len(quotas) || quotas[index] == nil {
			continue
		}
		rect := tui.NewRect(uint16(hit.Rect.X), uint16(hit.Rect.Y), uint16(hit.Rect.Width), uint16(hit.Rect.Height)).Intersect(area)
		tui.PaintLeft(buffer, rect, *quotas[index])
	}
	if inspection != nil {
		for _, hit := range hits {
			if len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == "time-ticks" {
				tui.PaintLeft(buffer, tui.NewRect(area.X, uint16(hit.Rect.Y), area.Width, 1).Intersect(area),
					tui.StyledLine(fit(*inspection, int(area.Width)), look.role(clistyle.RoleMuted)))
				break
			}
		}
	}
	if s.noData && !s.pending {
		paintEmptyState(buffer, tui.NewRect(area.X+s.nameWidth+1, area.Y+1, s.sparkWidth, 1).Intersect(area), "No token observations yet", nil, look)
	}
	return hits, nil
}

// paintEmptyState is a shared status line (board/empty_state.rs).
func paintEmptyState(buffer *tui.Buffer, area tui.Rect, message string, action *[2]string, look Look) {
	spans := []tui.Span{tui.StyledSpan(message, look.role(clistyle.RoleMuted))}
	if action != nil {
		spans = append(spans, tui.StyledSpan(" · "+action[0], look.role(clistyle.RoleText)), tui.StyledSpan(" "+action[1], look.role(clistyle.RoleDim)))
	}
	area.Height = min(area.Height, 1)
	tui.PaintLeft(buffer, area, tui.LineFromSpans(spans...))
}

// capitalize is project::label: the driver ID with its first letter upper.
func capitalize(driver string) string {
	runes := []rune(driver)
	if len(runes) == 0 {
		return ""
	}
	return string(unicode.ToUpper(runes[0])) + string(runes[1:])
}
