//go:build darwin || linux

package pty

import "slices"

// HeadlessHost is what a person types after --host for a member without a
// terminal program. Inside it is the built-in host: the supervisor keeps the
// member as ever, and TMT's runner has the place of the agent's own screen.
const HeadlessHost = "headless"

const headlessInputRefused = "this agent is headless: it takes messages, not keys or pasted text"

// HeadlessProgram reports whether a member's launch arguments start it
// headless. The supervisor asks this of the program that it starts itself, so
// no client can say otherwise. Words after "--" belong to the member.
func HeadlessProgram(args []string) bool {
	if end := slices.Index(args, "--"); end >= 0 {
		args = args[:end]
	}
	at := slices.Index(args, "--host")
	return at >= 0 && at+1 < len(args) && args[at+1] == HeadlessHost
}
