package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native caller_context.rs require_independent_host_for over codex
// identify_caller: only a recognized shared host refuses (with the codex
// runtime refusal), an ancestry error refuses only with CODEX_THREAD_ID, and
// an independent or unrecognized caller falls back to its pane.
func TestRequireIndependentHostMatchesNativeCodexClassification(t *testing.T) {
	observed := func(kind runtime.CodexDigestHostKind, pid int, err error) func(context.Context) (runtime.CodexDigestHostEvidence, error) {
		return func(context.Context) (runtime.CodexDigestHostEvidence, error) {
			return runtime.CodexDigestHostEvidence{Kind: kind, PID: pid}, err
		}
	}
	unreadable := errors.New("ancestry unavailable")
	for _, tc := range []struct {
		name      string
		observe   func(context.Context) (runtime.CodexDigestHostEvidence, error)
		thread    bool
		refused   bool
		refusal   bool
		operand   string
		wantFix   string
		wantHuman string
	}{
		{name: "no codex", observe: observed(runtime.CodexDigestHostUnsupported, 0, nil)},
		{name: "independent", observe: observed(runtime.CodexDigestHostIndependent, 40, nil)},
		{name: "error without thread", observe: observed(0, 0, unreadable)},
		{name: "error with thread", observe: observed(0, 0, unreadable), thread: true, refused: true},
		{name: "shared", observe: observed(runtime.CodexDigestHostShared, 40, nil), refused: true, refusal: true,
			wantFix: flavor.Binary + " run <name> codex"},
		{name: "shared named", observe: observed(runtime.CodexDigestHostShared, 40, nil), refused: true, refusal: true,
			operand: "My Agent", wantFix: flavor.Binary + " run 'My Agent' codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := requireIndependentHostWith(t.Context(), tc.operand, tc.observe, tc.thread)
			if (failure != nil) != tc.refused {
				t.Fatalf("refused = %+v, want %v", failure, tc.refused)
			}
			if !tc.refused {
				return
			}
			if failure.Code != "CALLER_IDENTITY_AMBIGUOUS" || failure.Status != 1 || (failure.Refusal != nil) != tc.refusal {
				t.Fatalf("failure = %+v", failure)
			}
			if !tc.refusal {
				if !strings.HasSuffix(failure.Message, " ancestry unavailable") || failure.Suggestion == "" {
					t.Fatalf("failed observation = %+v", failure)
				}
				return
			}
			var stdout, stderr strings.Builder
			if status := output.Publish(&stdout, &stderr, failure, true); status != 1 || stderr.Len() != 0 {
				t.Fatalf("publish status %d, stderr %q", status, stderr.String())
			}
			document := strings.TrimSuffix(stdout.String(), "\n")
			want := `{"error":{"code":"CALLER_IDENTITY_AMBIGUOUS","message":"This Codex runs commands through Codex's shared background server, so TMT cannot tell which pane they come from.\nThis agent can still receive messages, but it cannot name itself, send as itself, or reply; anyone waiting on it will time out.","reason":"codex-shared-server","fix":"` + tc.wantFix + `"}}`
			if document != want {
				t.Fatalf("JSON = %s\nwant  %s", document, want)
			}
			var human strings.Builder
			if err := failure.Human(&human); err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(human.String(), "\nfix: Exit this Codex, then start it with:  "+tc.wantFix+"\n") ||
				strings.Contains(human.String(), "hint:") {
				t.Fatalf("human = %q", human.String())
			}
		})
	}
}
