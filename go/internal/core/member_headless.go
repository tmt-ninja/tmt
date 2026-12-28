package core

// MemberHeadlessKey is the identity metadata key of a member whose agent runs
// without a screen on the built-in host. Its launcher writes it with every
// start, so each way to start the member again finds where it lived last.
const MemberHeadlessKey = "member.headless"

// MemberQuestionKey records a headless runner's question until it closes.
// Starting another runner changes a leftover waiting mark to lost.
const MemberQuestionKey = "member.headless-question"

// HeadlessHost is what a person types after --host for such a member, and
// BuiltinHost for one in a built-in terminal. As a binding's host both are
// BuiltinHost.
const (
	HeadlessHost = "headless"
	BuiltinHost  = "pty"
)

// BuiltinHostWord is what a member's next start on the built-in host says
// after --host.
func BuiltinHostWord(headless bool) string {
	if headless {
		return HeadlessHost
	}
	return BuiltinHost
}
