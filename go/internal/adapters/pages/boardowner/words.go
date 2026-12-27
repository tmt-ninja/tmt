package boardowner

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// An agent reads a board as things and words, and writes it so. `structure.ts`
// does the same in the browser, for the message that carries a board; the cases
// in board-words-v1.json hold the two together.

type item = map[string]any
type point [2]float64
type place [4]float64 // left, top, width, height

// drawing are the fields that only a drawing needs.
var drawing = []string{"order", "angle", "hand", "groups", "line", "fromAt", "toAt", "thick", "size", "wrap"}

// reach is how far from a thing a pen mark can end and still point at it.
const reach = 28

func text(i item, key string) string { s, _ := i[key].(string); return s }
func joins(i item) bool              { return i["kind"] == "arrow" || i["kind"] == "line" }

func numbers(v any) []float64 {
	list, _ := v.([]any)
	out := make([]float64, len(list))
	for i, v := range list {
		n, _ := v.(json.Number)
		out[i], _ = n.Float64()
	}
	return out
}

func placeOf(i item) (p place, ok bool) {
	at := numbers(i["at"])
	return p, copy(p[:], at) == 4 && len(at) == 4
}

func (p place) list() []any {
	out := make([]any, len(p))
	for i, v := range p {
		out[i] = json.Number(strconv.FormatInt(int64(round(v)), 10))
	}
	return out
}

func round(v float64) float64 { return math.Floor(v + 0.5) }

func (p place) has(at point, by float64) bool {
	return at[0] >= p[0]-by && at[0] <= p[0]+p[2]+by && at[1] >= p[1]-by && at[1] <= p[1]+p[3]+by
}

// inOrder lists the things from below to above, as they are drawn.
func inOrder(board colabschema.Board) []item {
	return slices.SortedFunc(maps.Values(board), func(a, b item) int {
		return cmp.Or(cmp.Compare(text(a, "order"), text(b, "order")), cmp.Compare(text(a, "id"), text(b, "id")))
	})
}

// Words is what an agent gets of a board: each thing without what only its
// drawing needs, and what the pen's marks are about.
func Words(board colabschema.Board) []map[string]any {
	items := inOrder(board)
	things, pictures := []item{}, []item{}
	for _, i := range items {
		if _, placed := placeOf(i); placed && slices.Contains([]string{"box", "note", "words", "picture"}, text(i, "kind")) {
			things = append(things, i)
			if i["kind"] == "picture" {
				pictures = append(pictures, i)
			}
		}
	}
	out := make([]map[string]any, 0, len(items))
	for _, i := range items {
		seen := maps.Clone(i)
		for _, key := range drawing {
			delete(seen, key)
		}
		if at, placed := placeOf(i); placed && i["kind"] == "mark" {
			maps.Copy(seen, readMark(points(i, at), things))
			if seen["around"] == nil {
				maps.Copy(seen, partOf(at, pictures))
			}
		}
		out = append(out, seen)
	}
	return out
}

// points reads a pen line: half pixels, each from the one before.
func points(i item, at place) []point {
	line := numbers(i["line"])
	x, y := at[0]*2, at[1]*2
	var out []point
	for n := 0; n+1 < len(line); n += 2 {
		x, y = x+line[n], y+line[n+1]
		out = append(out, point{x / 2, y / 2})
	}
	return out
}

func within(p point, ring []point) bool {
	odd := false
	last := ring[len(ring)-1]
	for _, one := range ring {
		if (one[1] > p[1]) != (last[1] > p[1]) && p[0] < (last[0]-one[0])*(p[1]-one[1])/(last[1]-one[1])+one[0] {
			odd = !odd
		}
		last = one
	}
	return odd
}

// readMark says what a pen line is about, and only where the drawing is clear:
// a ring says what it holds, a line drawn through a thing says so, and a line
// that ends at one thing names it.
func readMark(line []point, things []item) map[string]any {
	if len(line) < 2 {
		return nil
	}
	first, last := line[0], line[len(line)-1]
	length := 0.0
	for n := 1; n < len(line); n++ {
		length += math.Hypot(line[n][0]-line[n-1][0], line[n][1]-line[n-1][1])
	}
	named := func(test func(place) bool) (ids []any) {
		for _, i := range things {
			if at, _ := placeOf(i); test(at) {
				ids = append(ids, i["id"])
			}
		}
		return ids
	}
	if length > 120 && math.Hypot(last[0]-first[0], last[1]-first[1]) < length*0.18 {
		// Nine places of a thing; a ring that cuts it in half says nothing about it.
		if held := named(func(at place) bool {
			count := 0
			for _, across := range []float64{0.1, 0.5, 0.9} {
				for _, down := range []float64{0.1, 0.5, 0.9} {
					if within(point{at[0] + at[2]*across, at[1] + at[3]*down}, line) {
						count++
					}
				}
			}
			return count >= 7
		}); held != nil {
			return map[string]any{"around": held}
		}
		return nil
	}
	if over := named(func(at place) bool {
		low, high, count := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}, 0
		for _, p := range line {
			if at.has(p, 0) {
				count++
				for n := range p {
					low[n], high[n] = min(low[n], p[n]), max(high[n], p[n])
				}
			}
		}
		return count > 1 && (high[0]-low[0] > at[2]*0.6 || high[1]-low[1] > at[3]*0.8)
	}); over != nil {
		return map[string]any{"over": over}
	}
	if near := named(func(at place) bool { return at.has(first, reach) || at.has(last, reach) }); len(near) == 1 {
		return map[string]any{"near": near[0]}
	}
	return nil
}

// partOf is the part of a picture, in percent, that a mark stands on.
func partOf(at place, pictures []item) map[string]any {
	for _, i := range slices.Backward(pictures) { // a person sees the uppermost one there
		under, _ := placeOf(i)
		if !under.has(point{at[0] + at[2]/2, at[1] + at[3]/2}, 0) || under[2] == 0 || under[3] == 0 {
			continue
		}
		cut := func(v float64) float64 { return min(1, max(0, v)) }
		left, top := cut((at[0]-under[0])/under[2]), cut((at[1]-under[1])/under[3])
		right, end := cut((at[0]+at[2]-under[0])/under[2]), cut((at[1]+at[3]-under[1])/under[3])
		return map[string]any{"on": i["id"], "part": place{left * 100, top * 100, (right - left) * 100, (end - top) * 100}.list()}
	}
	return nil
}

// textSize is the room that a text needs. Wide letters count twice.
func textSize(s string) (width, height float64) {
	line := 0.0
	height = 20
	for _, r := range s {
		switch {
		case r == '\n':
			line, height = 0, height+20
			continue
		case r > 0x2e7f:
			line += 16
		default:
			line += 9
		}
		width = max(width, line)
	}
	return width, height
}

func roomFor(i item) (width, height float64) {
	if at := numbers(i["at"]); len(at) == 4 {
		return at[2], at[3]
	}
	width, height = textSize(text(i, "text"))
	switch i["kind"] {
	case "frame":
		return 480, 320
	case "words":
		return max(width, 16), max(height, 20)
	case "picture":
		return 240, 160
	}
	wide := 1.0
	if i["shape"] != nil {
		wide = 1.5
	}
	return round(max(150, (width+36)*wide)), round(max(58, (height+36)*wide))
}

// placed gives a place to each thing that has none: in columns along the
// arrows, beside what is there already, or below it once that is wide.
func placed(items []item) map[string]place {
	loose := slices.DeleteFunc(slices.Clone(items), func(i item) bool { return joins(i) || i["kind"] == "mark" || i["at"] != nil })
	column := map[string]int{}
	for _, i := range loose {
		column[text(i, "id")] = 0
	}
	arrows := slices.DeleteFunc(slices.Clone(items), func(i item) bool { return !joins(i) || i["from"] == nil || i["to"] == nil })
	held := map[string]bool{}
	for _, a := range arrows {
		held[text(a, "from")], held[text(a, "to")] = true, true
	}
	// As many rounds as there are things; a circle of arrows stops there.
	for range loose {
		moved := false
		for _, a := range arrows {
			from, to := text(a, "from"), text(a, "to")
			before, known := column[from]
			now, there := column[to]
			if from != to && known && there && before+1 < len(loose) && now < before+1 {
				column[to], moved = before+1, true
			}
		}
		if !moved {
			break
		}
	}
	x, top := 40.0, 40.0
	if area, ok := lastArea(items); ok {
		if x, top = area[0]+area[2]+80, area[1]; area[2] >= 1000 {
			x, top = area[0], area[1]+area[3]+80
		}
	}
	out := map[string]place{}
	most := 0
	for _, at := range column {
		most = max(most, at)
	}
	for at := 0; at <= most; at++ {
		stack := slices.DeleteFunc(slices.Clone(loose), func(i item) bool { return column[text(i, "id")] != at })
		// What an arrow holds stands in its row; the rest comes below.
		slices.SortStableFunc(stack, func(a, b item) int {
			x, y := held[text(a, "id")], held[text(b, "id")]
			switch {
			case x == y:
				return 0
			case x:
				return -1
			}
			return 1
		})
		y, widest := top, 0.0
		for _, i := range stack {
			width, height := roomFor(i)
			out[text(i, "id")] = place{x, y, width, height}
			y, widest = y+height+50, max(widest, width)
		}
		// The words of an arrow need their room between two columns.
		words := 0.0
		for _, a := range arrows {
			if from, known := column[text(a, "from")]; known && from == at {
				width, _ := textSize(text(a, "text"))
				words = max(words, width)
			}
		}
		if len(stack) > 0 {
			x += widest + max(90, words+70)
		}
	}
	return out
}

// lastArea is the rightmost area of a board: what stands together, apart from
// the rest by a wide empty strip.
func lastArea(items []item) (area place, ok bool) {
	var all []place
	for _, i := range items {
		if at, there := placeOf(i); there {
			all = append(all, at)
		}
	}
	slices.SortStableFunc(all, func(a, b place) int { return cmp.Compare(a[0], b[0]) })
	for _, at := range all {
		if !ok || at[0]-(area[0]+area[2]) > 200 {
			area, ok = at, true
			continue
		}
		right, end := max(area[0]+area[2], at[0]+at[2]), max(area[1]+area[3], at[1]+at[3])
		area[1] = min(area[1], at[1])
		area[2], area[3] = right-area[0], end-area[1]
	}
	return area, ok
}
