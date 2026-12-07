package channel

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A talk refused by pane evidence prints EvidenceError.Message (native
// runtime/channel.rs :120-133): the reason, then the driver's detail when
// there is one, else "See <path>.". Each detail below is native's own text;
// the Codex one must name the record file (TS codex-channel.e2e :1742).
func TestEvidenceDetailsAreNativeTexts(t *testing.T) {
	bin := flavor.Binary
	const record = "/private/world/channels/codex/b1.json"
	pane := paneRecord{ServerID: "server-1", SocketPath: "/private/world/s", PaneID: "%2", PanePID: 8}
	attribution := &codexAttribution{ServerID: "server-1", SocketPath: "/private/world/s", PaneID: "%2", PanePID: 8}
	recover := bin + " channel recover --binding b1 --generation g1"
	for _, tc := range []struct {
		name string
		got  *EvidenceError
		want string
	}{
		// codex/record.rs recovery :556-582, foreground unknown.
		{"codex unknown foreground",
			codexUnverified(record, codexRecord{BindingID: "b1", Generation: "g1", Attribution: attribution,
				Foreground: codexForeground{State: "unknown"}}),
			"The channel record's launch owner could not be verified. Enrollment record \"" + record + "\". Verify pane \"%2\" (pid 8) on server \"server-1\" at \"/private/world/s\" no longer runs the opted-in session, and that the original foreground (its incarnation was not published), the launch owner and the owned app-server are gone. Only after verification, recover it with: " + recover + ". It refuses while a recorded process runs or cannot be observed, and sends or pastes nothing."},
		// The same, with a published foreground and no attribution.
		{"codex known foreground",
			codexUnverified(record, codexRecord{BindingID: "b1", Generation: "g1",
				Foreground: codexForeground{State: "known", Process: &processRecord{PID: 99, Start: "original-start"}}}),
			"The channel record's launch owner could not be verified. Enrollment record \"" + record + "\". Verify the original pane (attribution is unavailable) no longer runs the opted-in session, and that the original foreground pid 99 start \"original-start\", the launch owner and the owned app-server are gone. Only after verification, recover it with: " + recover + ". It refuses while a recorded process runs or cannot be observed, and sends or pastes nothing."},
		// codex/pane.rs :67-68.
		{"codex own record",
			codexOwnRecordInvalid(record, pane),
			"The channel record is unreadable. Record \"" + record + "\" belongs to this binding. Verify pane \"%2\" on server \"server-1\" no longer runs the original foreground or owned app-server before removing only that named stale record. Recovery pastes nothing."},
		// claude/channel.rs :768-772 with recovery :703-713.
		{"claude own record",
			invalidRecord(home.Root{Dir: "/private/it's"}, "b1"),
			"The channel record is unreadable. The enrollment record of this pane's own binding is unreadable. After confirming that the session it belonged to is gone, remove it with: rm -- '/private/it'\\''s/channels/b1.json' '/private/it'\\''s/channels/b1.sock'."},
		// claude/channel.rs :799-806.
		{"claude unobserved",
			claudeUnobserved("/private/world/channels/b1.json", "b1", 41),
			"The channel record's launch owner could not be verified. Process 41 of this pane's enrollment could not be observed. Retry; `" + bin + " channel inspect --binding b1` shows what the enrollment recorded."},
		// claude/channel.rs :811-822.
		{"claude launch unproven",
			claudeLaunchUnproven("/private/world/channels/b1.json", "b1",
				claudeRecord{Generation: "g1", Pane: &pane, LaunchOwner: processRecord{PID: 7, Start: "owner-start"}}),
			"The channel record's launch owner could not be verified. A `" + bin + " run --channel` launch in pane %2 on the tmux server at /private/world/s ended before it recorded its agent process, so that agent cannot be proven gone. After confirming that no agent started by launch owner 7 (started owner-start) still runs in that pane, recover its enrollment with: " + recover + ". Nothing is pasted until then."},
	} {
		if got := tc.got.Message(); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
	// The regression this pins: the Codex refusal names its record file.
	if text := codexUnverified(record, codexRecord{BindingID: "b1", Generation: "g1"}).Message(); !strings.Contains(text, record) {
		t.Fatalf("Codex recovery refusal lost the record path: %s", text)
	}
	// No detail: the record at fault is still named (message() :128-130).
	if got := (&EvidenceError{Fault: ChannelUnverifiable, Path: "/private/world/channels"}).Message(); got !=
		"The channel record's launch owner could not be verified. See /private/world/channels." {
		t.Fatalf("path-only message = %s", got)
	}
}
