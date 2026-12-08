package channel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native writes the names in these details with Rust's Debug ({:?},
// codex/record.rs recovery :556-582, codex/pane.rs :67-68), which is not
// Go's %q: a control character other than tab, return, newline and NUL is
// \u{hex}, and a printable non-ASCII letter stays as it is.
func TestEvidenceDetailsQuoteNamesAsRustDebug(t *testing.T) {
	bell, escape := string(rune(7)), string(rune(0x1b))
	record := "/private/w" + escape + "/b1.json"
	unverified := codexUnverified(record, codexRecord{BindingID: "b1", Generation: "g1",
		Attribution: &codexAttribution{ServerID: "s" + bell, SocketPath: "/private/é", PaneID: "%2", PanePID: 8},
		Foreground:  codexForeground{State: "known", Process: &processRecord{PID: 99, Start: "st" + bell}}}).Message()
	for _, want := range []string{
		`Enrollment record "/private/w\u{1b}/b1.json".`,
		`pane "%2" (pid 8) on server "s\u{7}" at "/private/é"`,
		`the original foreground pid 99 start "st\u{7}"`,
	} {
		if !strings.Contains(unverified, want) {
			t.Errorf("unverified detail lacks %s:\n%s", want, unverified)
		}
	}
	own := codexOwnRecordInvalid(record, paneRecord{ServerID: "s" + bell, PaneID: "%2" + escape}).Message()
	if want := `Record "/private/w\u{1b}/b1.json" belongs to this binding. Verify pane "%2\u{1b}" on server "s\u{7}" no longer`; !strings.Contains(own, want) {
		t.Errorf("own-record detail lacks %s:\n%s", want, own)
	}
}

// Native's removal guidance has a second form for a path that is not UTF-8
// (claude/channel.rs recovery :703-713): no command, whose lossy text would
// name some other file.
func TestOwnRecordGuidanceForANonUTF8PathNamesNoCommand(t *testing.T) {
	got := invalidRecord(home.Root{Dir: "/private/w\xff"}, "b1").Message()
	const want = "remove it with: a tool that preserves the non-UTF-8 bytes of its record and socket paths (no runnable command can name them)."
	if !strings.HasSuffix(got, want) || strings.Contains(got, "rm -- ") {
		t.Errorf("guidance = %s\nwant suffix %s and no rm command", got, want)
	}
}

// The unreadable-record refusal of inspect, recover and the enrolled driver
// names the same removal (native claude/channel.rs recovery :703-713), each
// path quoted for a shell.
func TestUnreadableEnrollmentGuidanceNamesTheRemoval(t *testing.T) {
	root := home.Root{Dir: filepath.Join(t.TempDir(), "it's")}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	// A channels entry that is not a directory cannot be opened.
	if err := os.WriteFile(filepath.Join(root.Dir, channelDirectory), nil, 0600); err != nil {
		t.Fatal(err)
	}
	place := claudePlace(root)
	_, _, err := readEnrollment(root, place, "b1")
	var evidence *EvidenceError
	if !errors.As(err, &evidence) || evidence.Fault != ChannelInvalidRecord {
		t.Fatalf("read = %v, want the unreadable-record refusal", err)
	}
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }
	want := "remove it with: rm -- " + quote(place.record("b1")) + " " + quote(place.socket("b1")) + "."
	if !strings.HasSuffix(evidence.Detail, want) {
		t.Errorf("detail = %s\nwant suffix %s", evidence.Detail, want)
	}
}
