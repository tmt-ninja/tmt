package core

import (
	"cmp"
	"slices"
	"strings"
)

// ComparePaths orders two Unix paths as Rust's std::path::Path does (its Ord
// compares the paths' components, not their bytes), which is the order
// native gets from sorting a PathBuf: "/h/.claude/x" comes before
// "/h/.claude-work/x", where the byte order has it after, because "-" sorts
// below "/". Paths that differ only in repeated or trailing separators, or
// in "." parts after the first, are equal.
func ComparePaths(a, b string) int {
	return slices.CompareFunc(pathComponents(a), pathComponents(b), func(x, y pathComponent) int {
		return cmp.Or(cmp.Compare(x.kind, y.kind), strings.Compare(x.name, y.name))
	})
}

// pathComponent is std::path::Component on Unix, in its declared order:
// the root, a leading ".", "..", then a normal name.
type pathComponent struct {
	kind int
	name string
}

func pathComponents(path string) []pathComponent {
	var parts []pathComponent
	if strings.HasPrefix(path, "/") {
		parts = append(parts, pathComponent{kind: 1})
	}
	for index, part := range strings.Split(path, "/") {
		switch {
		case part == "":
		case part == ".":
			if index == 0 {
				parts = append(parts, pathComponent{kind: 2})
			}
		case part == "..":
			parts = append(parts, pathComponent{kind: 3})
		default:
			parts = append(parts, pathComponent{kind: 4, name: part})
		}
	}
	return parts
}
