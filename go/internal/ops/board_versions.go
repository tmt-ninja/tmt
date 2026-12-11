package ops

import "strings"

// boardVersions are the running versions the header and Help name: the
// installed tmt CLI and this Ops build (board/versions.rs). Reading the
// CLI version joins with the run loop; the board paints the mark alone
// until they arrive.
type boardVersions struct{ cli, ops string }

// named is the CLI version, and the Ops build's own when they differ.
func (v boardVersions) named() (string, *string) {
	if v.ops != v.cli {
		ops := v.ops
		return v.cli, &ops
	}
	return v.cli, nil
}

// compact is the CLI version's prerelease tail, or the plain version.
func (v boardVersions) compact() string {
	version, _, _ := strings.Cut(v.cli, "+")
	if _, tail, ok := strings.Cut(version, "-"); ok {
		return tail
	}
	return version
}
