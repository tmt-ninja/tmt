// Package flavor names every user-visible identifier that differs between the
// isolated tmt-go experiment and the native-compatible build that replaces
// native tmt after merge (#6938). It is a stdlib-free leaf; every package that
// prints a command name, chooses a data root or writes a tmux option reads it
// here, so switching flavors is one build tag, never a code search.
//
// The shipped tmt is `go build -tags nativecompat ./cmd/tmt`: native names,
// native root and native tmux options (Ben, 2026-12-11, #6938). The default
// build is the isolated tmt-go (tmt-go names and its own root), kept only for
// development and never shipped. Tests of the native suites run the
// nativecompat build inside private homes and tmux sockets only. Owner:
// tmt-go-lead.
package flavor
