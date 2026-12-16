package colabschema

import (
	"cmp"
	"slices"
	"strings"
)

// Hunk offsets count Unicode scalar values, never bytes or UTF-16 units.
type Hunk struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Text string `json:"text"`
}

// myers uses the same deletion-first tie break in both directions.
// Above the edit-distance budget the whole middle is a single replacement.
func myers(a, b []rune) []byte {
	return boundedDiff(a, b, 1024, 0)
}
func boundedDiff[T comparable](a, b []T, distance, budget int) []byte {
	steps := 0
	n, m := len(a), len(b)
	limit := min(n+m, distance)
	if n-m > limit || m-n > limit {
		return nil
	}
	off := limit + 1
	v := make([]int, 2*limit+3)
	for i := range v {
		v[i] = -1
	}
	v[off+1] = 0
	pick := func(row []int, index, k int) (int, bool) {
		down, right := row[index+1], row[index-1]
		if down < 0 || down-k > m {
			down = -1
		}
		if right >= 0 && right < n && right+1 >= down {
			return right + 1, false
		}
		return down, true
	}
	var trace [][]int
	for d := 0; d <= limit; d++ {
		trace = append(trace, slices.Clone(v[off-d-1:off+d+2]))
		for k := -d; k <= d; k += 2 {
			x, _ := pick(v, off+k, k)
			steps++
			if x < 0 {
				v[off+k] = -1
				continue
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				steps++
				y++
			}
			if budget > 0 && steps > budget {
				return nil
			}
			v[off+k] = x
			if x != n || y != m {
				continue
			}
			ops := []byte{}
			for ; d > 0; d-- {
				start, down := pick(trace[d], x-y+d+1, x-y)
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
func TextHunks(base, local string) []Hunk {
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
	ops := myers(a[start:], b[start:])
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
	original := TextHunks(base, remote)
	accepted := slices.Clone(original)
	dropped := []Hunk{}
	for _, local := range TextHunks(base, local) {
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
