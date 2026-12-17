package colabschema

import (
	"strings"
	"unicode/utf8"
)

// ContentHunk turns bytes Start..Start+Remove of the old source into Insert.
type ContentHunk struct {
	Start, Remove int
	Insert        string
}

// ContentHunks uses the native page edit scale (edit_scale.rs content_hunks).
// Diff lines, then trim common characters within each changed run. A large
// rewrite falls back to one span. Hunks are in order and apart from each
// other; offsets are bytes of the old source on character boundaries.
func ContentHunks(old, next string) []ContentHunk {
	if old == next {
		return nil
	}
	lines := func(s string) []string {
		a := strings.SplitAfter(s, "\n")
		if a[len(a)-1] == "" {
			a = a[:len(a)-1]
		}
		return a
	}
	a, b := lines(old), lines(next)
	offset := 0
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		offset += len(a[0])
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	ops := boundedDiff(a, b, 400, 8_000_000)
	if ops == nil {
		return []ContentHunk{trimHunk(old, next, 0)}
	}
	var hunks []ContentHunk
	x, y := offset, offset
	for len(ops) > 0 {
		if ops[0] == '=' {
			x += len(a[0])
			y += len(b[0])
			a, b, ops = a[1:], b[1:], ops[1:]
			continue
		}
		start, from := x, y
		for len(ops) > 0 && ops[0] != '=' {
			if ops[0] == '-' {
				x += len(a[0])
				a = a[1:]
			} else {
				y += len(b[0])
				b = b[1:]
			}
			ops = ops[1:]
		}
		hunks = append(hunks, trimHunk(old[start:x], next[from:y], start))
	}
	return hunks
}

// ChangedRanges is where ContentHunks edits the old source.
func ChangedRanges(old, next string) [][2]int {
	var ranges [][2]int
	for _, hunk := range ContentHunks(old, next) {
		ranges = append(ranges, [2]int{hunk.Start, hunk.Start + hunk.Remove})
	}
	return ranges
}

func trimHunk(a, b string, at int) ContentHunk {
	for len(a) > 0 && len(b) > 0 {
		r, n := utf8.DecodeRuneInString(a)
		s, _ := utf8.DecodeRuneInString(b)
		if r != s {
			break
		}
		a, b, at = a[n:], b[n:], at+n
	}
	for len(a) > 0 && len(b) > 0 {
		r, n := utf8.DecodeLastRuneInString(a)
		s, _ := utf8.DecodeLastRuneInString(b)
		if r != s {
			break
		}
		a, b = a[:len(a)-n], b[:len(b)-n]
	}
	return ContentHunk{Start: at, Remove: len(a), Insert: b}
}
