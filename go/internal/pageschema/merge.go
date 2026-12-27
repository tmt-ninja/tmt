package colabschema

import (
	"cmp"
	"slices"
	"strings"
	"sync"
)

// Hunk offsets count Unicode scalar values, never bytes or UTF-16 units.
type Hunk struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Text string `json:"text"`
}

// myers uses the same deletion-first tie break in both directions.
// Above the edit-distance budget the whole middle is a single replacement.
func myers(a, b []rune) []byte { return boundedDiff(a, b, 1024, 0) }
func boundedDiff[T comparable](a, b []T, distance, budget int) []byte {
	return countedDiff(a, b, distance, budget, new(int))
}

// diffSpace keeps what a comparison writes on for the next one.
var diffSpace = sync.Pool{New: func() any { return new([2][]int32) }}

// countedDiff is boundedDiff, and adds the steps that it took to work.
func countedDiff[T comparable](a, b []T, distance, budget int, work *int) []byte {
	steps := 0
	defer func() { *work += 4 * steps }()
	n, m := len(a), len(b)
	limit := min(n+m, distance)
	if n-m > limit || m-n > limit {
		return nil
	}
	off := limit + 1
	space := diffSpace.Get().(*[2][]int32)
	defer diffSpace.Put(space)
	v, trace := slices.Grow(space[0][:0], 2*limit+3)[:2*limit+3], space[1][:0]
	defer func() { space[0], space[1] = v, trace }()
	for i := range v {
		v[i] = -1
	}
	v[off+1] = 0
	// Where a path of one step more goes on: from the diagonal above, or from the
	// one on the left.
	pick := func(down, right int32, k int) (int, bool) {
		if down < 0 || int(down)-k > m {
			down = -1
		}
		if right >= 0 && int(right) < n && right+1 >= down {
			return int(right) + 1, false
		}
		return int(down), true
	}
	// Row d of trace has 2d+3 places and begins at d*(d+2).
	for d := 0; d <= limit; d++ {
		trace = append(trace, v[off-d-1:off+d+2]...)
		for k := -d; k <= d; k += 2 {
			x, _ := pick(v[off+k+1], v[off+k-1], k)
			steps++
			if x < 0 {
				v[off+k] = -1
				continue
			}
			from := x
			for x < n && x-k < m && a[x] == b[x-k] {
				x++
			}
			steps += x - from
			y := x - k
			if budget > 0 && steps > budget {
				return nil
			}
			v[off+k] = int32(x)
			if x != n || y != m {
				continue
			}
			ops := []byte{}
			for ; d > 0; d-- {
				row := trace[d*(d+2):]
				at := x - y + d + 1
				start, down := pick(row[at+1], row[at-1], x-y)
				for x > start {
					x--
					y--
					ops = append(ops, '=')
				}
				if down {
					y--
					ops = append(ops, '+')
				} else {
					x--
					ops = append(ops, '-')
				}
			}
			for x > 0 {
				x--
				ops = append(ops, '=')
			}
			slices.Reverse(ops)
			return ops
		}
	}
	return nil
}
func TextHunks(base, local string) []Hunk { return diffHunks(base, local, new(int)) }

func diffHunks(base, local string, work *int) []Hunk {
	*work += len(base) + len(local)
	a, b := []rune(base), []rune(local)
	start := 0
	for start < min(len(a), len(b)) && a[start] == b[start] {
		start++
	}
	for len(a) > start && len(b) > start && a[len(a)-1] == b[len(b)-1] {
		a = a[:len(a)-1]
		b = b[:len(b)-1]
	}
	if len(a) == start && len(b) == start {
		return []Hunk{}
	}
	ops := countedDiff(a[start:], b[start:], 1024, 0, work)
	if ops == nil {
		return []Hunk{{start, len(a), string(b[start:])}}
	}
	out := []Hunk{}
	i, j := start, start
	for len(ops) > 0 {
		if ops[0] == '=' {
			i++
			j++
			ops = ops[1:]
			continue
		}
		from, added := i, j
		for len(ops) > 0 && ops[0] != '=' {
			if ops[0] == '-' {
				i++
			} else {
				j++
			}
			ops = ops[1:]
		}
		out = append(out, Hunk{from, i, string(b[added:j])})
	}
	return out
}
func MergeText(base, remote, local string, both bool) (string, []Hunk) {
	return mergeText(base, remote, local, both, new(int))
}

func mergeText(base, remote, local string, both bool, work *int) (string, []Hunk) {
	if base == remote {
		return local, []Hunk{} // nobody else wrote
	}
	original := diffHunks(base, remote, work)
	accepted := slices.Clone(original)
	dropped := []Hunk{}
	for _, local := range diffHunks(base, local, work) {
		if slices.Contains(original, local) {
			continue
		}
		at := -1
		for _, other := range original {
			if other.From < local.To && local.From < other.To {
				at = max(at, other.To)
			}
		}
		if at < 0 {
			accepted = append(accepted, local)
			continue
		}
		if both && local.Text != "" {
			accepted = append(accepted, Hunk{at, at, local.Text})
			if local.From == local.To {
				continue
			}
			local.Text = ""
		}
		dropped = append(dropped, local)
	}
	slices.SortStableFunc(accepted, func(a, b Hunk) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
	var result strings.Builder
	source := []rune(base)
	cursor := 0
	for _, h := range accepted {
		result.WriteString(string(source[cursor:h.From]))
		result.WriteString(h.Text)
		cursor = h.To
	}
	result.WriteString(string(source[cursor:]))
	return result.String(), dropped
}
