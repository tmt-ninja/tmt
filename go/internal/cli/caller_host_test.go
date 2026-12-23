package cli

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native caller_context.rs allow_host_for: an unrecognized or independent
// caller falls back to its pane; a conflict or failed observation refuses
// without a refusal; a shared host carries its driver's refusal (none for
// cursor-agent).
func TestRequireIndependentHostMatchesNativeAllowHost(t *testing.T) {
	const ambiguous = "The runtime host does not establish which agent invoked this command."
	single := func(driver core.DriverName, host core.HostAttribution) runtime.RecognizedCaller {
		return runtime.RecognizedCaller{Driver: driver, Host: host}
	}
	for _, tc := range []struct {
		name       string
		caller     runtime.RecognizedCaller
		recognized bool
		err        error
		operand    string
		refused    bool
		message    string
		document   string
		human      string
	}{
		{name: "unrecognized"},
		{name: "independent", caller: single(core.DriverCodex, core.HostIndependent), recognized: true},
		{name: "failed", err: runtime.ErrCallerAncestryUnavailable, refused: true,
			message: ambiguous + " The process ancestry was incomplete or invalid."},
		{name: "conflict", caller: runtime.RecognizedCaller{Conflict: true}, recognized: true, refused: true, message: ambiguous},
		{name: "cursor shared", caller: single("cursor-agent", core.HostAmbiguous), recognized: true, refused: true, message: ambiguous},
		{name: "codex shared", caller: single(core.DriverCodex, core.HostAmbiguous), recognized: true, refused: true,
			document: `{"error":{"code":"CALLER_IDENTITY_AMBIGUOUS","message":"This Codex runs commands through Codex's shared background server, so TMT cannot tell which pane they come from.\nThis agent can still receive messages, but it cannot name itself, send as itself, or reply; anyone waiting on it will time out.","reason":"codex-shared-server","fix":"` + flavor.Binary + ` run <name> codex"}}`,
			human:    "fix: Exit this Codex, then start it with:  " + flavor.Binary + " run <name> codex\n"},
		{name: "pi shared named", caller: single("pi", core.HostAmbiguous), recognized: true, operand: "My Agent", refused: true,
			document: `{"error":{"code":"CALLER_IDENTITY_AMBIGUOUS","message":"This Pi process runs without a dedicated terminal pane (` + "`pi-rpc` / `--mode rpc`" + `), so TMT cannot tell which pane commands come from.\nThis agent can still receive messages, but it cannot name itself, send as itself, or reply; anyone waiting on it will time out.","reason":"pi-shared-rpc","fix":"` + flavor.Binary + ` run 'My Agent' pi"}}`,
			human:    "fix: Exit this Pi, then start it with:  " + flavor.Binary + " run 'My Agent' pi\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := independentHostFailure(tc.caller, tc.recognized, tc.err, tc.operand)
			if (failure != nil) != tc.refused {
				t.Fatalf("refused = %+v, want %v", failure, tc.refused)
			}
			if !tc.refused {
				return
			}
			if failure.Code != "CALLER_IDENTITY_AMBIGUOUS" || failure.Status != 1 {
				t.Fatalf("failure = %+v", failure)
			}
			if tc.message != "" {
				if failure.Message != tc.message || failure.Refusal != nil || !strings.HasPrefix(failure.Suggestion, "Use --identity <name>") {
					t.Fatalf("plain refusal = %+v", failure)
				}
				return
			}
			var stdout, stderr strings.Builder
			if status := output.Publish(&stdout, &stderr, failure, true); status != 1 || stderr.Len() != 0 {
				t.Fatalf("publish status %d, stderr %q", status, stderr.String())
			}
			if got := strings.TrimSuffix(stdout.String(), "\n"); got != tc.document {
				t.Fatalf("JSON = %s\nwant  %s", got, tc.document)
			}
			// Both human renderers: the plain one and the CLI's styled one.
			var human, styledOut, styled strings.Builder
			if err := failure.Human(&human); err != nil {
				t.Fatal(err)
			}
			if status := publish(&styledOut, &styled, failure, false); status != 1 || styledOut.Len() != 0 {
				t.Fatalf("styled publish status %d, stdout %q", status, styledOut.String())
			}
			for _, rendered := range []string{human.String(), styled.String()} {
				if !strings.HasSuffix(rendered, "\n"+tc.human) || strings.Contains(rendered, "hint:") {
					t.Fatalf("human = %q", rendered)
				}
			}
		})
	}
}

func TestStorageNotWritableCarriesTheCodexSandboxRefusal(t *testing.T) {
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	root := home.Root{Dir: t.TempDir()}
	for _, command := range []string{"reply", "x ack", "talk"} {
		failure := commandStorageNotWritable(root, command, "retry", func() bool {
			if command == "talk" {
				t.Fatal("unrelated write probed session")
			}
			return true
		})
		label := flavor.Binary + " " + command
		why := "This Codex sandbox does not let commands write TMT data, so " + label + " cannot save."
		fix := "You do not need it: TMT records your final message in this turn as your reply."
		if command == "talk" {
			why = "This Codex sandbox blocks writes to TMT data at " + root.Dir + ", so " + label + " did not run."
			fix = "Approve running it outside the sandbox when Codex asks; if your policy does not allow that, this command is not available in this Codex."
		}
		var buf strings.Builder
		if err := failure.Human(&buf); err != nil || failure.Code != "STORAGE_NOT_WRITABLE" || failure.Refusal == nil || failure.Refusal.Reason != "codex-sandbox" || failure.Refusal.Fix != fix || failure.Message != why || buf.String() != "error: "+strings.TrimSuffix(why, ".")+"\nfix: "+strings.TrimSuffix(fix, ".")+"\n" {
			t.Fatalf("%s refusal: %+v %q %v", command, failure, buf.String(), err)
		}
	}
}

func TestCodexReplyAncestry(t *testing.T) {
	session := core.BindingSessionState{Runtime: &core.ProcessIncarnation{PID: 602, StartIdentity: "child"}, LaunchOwner: &core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
	chain := []runtime.Incarnation{{PID: 603, Start: "nested"}, {PID: 602, Start: "child"}, {PID: 601, Start: "owner"}}
	if !codexReplyAncestry(session, 602, chain) {
		t.Fatal("managed launch refused")
	}
	if codexReplyAncestry(session, 603, chain) || codexReplyAncestry(session, 602, chain[:2]) {
		t.Fatal("nested caller or missing owner accepted")
	}
	chain[2].Start = "new"
	if codexReplyAncestry(session, 602, chain) {
		t.Fatal("reused owner PID accepted")
	}
	chain[2].Start = "owner"
	chain[1].Start = "new"
	if codexReplyAncestry(session, 602, chain) {
		t.Fatal("reused runtime PID accepted")
	}
}

func TestCodexReplyUnreadableEvidence(t *testing.T) {
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	t.Setenv("CODEX_THREAD_ID", "dbe69285-6405-4f2b-a643-755b742f5a8e")
	root := home.Root{Dir: t.TempDir(), Database: t.TempDir()}
	for _, command := range []string{"reply", "x ack"} {
		failure := commandStorageNotWritable(root, command, "retry", application{}.codexReplyProof(t.Context(), root))
		if failure.Refusal == nil || failure.Refusal.Fix != "Exit Codex and restart it with "+flavor.Binary+" run <name> codex." {
			t.Fatalf("%s: %+v", command, failure)
		}
	}
}
