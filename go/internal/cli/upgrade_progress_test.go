package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The same bounds as native's own test of these seven events,
// presentation_tests::observed_install_and_upgrade_share_bounded_plain_frames
// (rust tmt-cli native_progress.rs :927-986): no escape byte, four lines a
// frame, every line within the width at 20, 40 and 80, and at 80 the text
// holds "4 B of 4 B" and "bundled skills ready". Neither test compares a
// frame with the other side: no native arm runs here, and native's test holds
// no literal frame.
func TestUpgradeProgressPlainFramesKeepNativeTestBounds(t *testing.T) {
	for _, width := range []int{20, 40, 80} {
		var output bytes.Buffer
		p := newUpgradeProgress(&output, false)
		p.terminal = clistyle.Terminal{Width: &width}
		now := time.Unix(0, 0)
		p.now = func() time.Time { return now }
		for _, event := range []release.NativeProgress{
			{Kind: "selected", Version: "1.2.3", ArchiveBytes: 4},
			{Kind: "download", ReceivedBytes: 4},
			{Kind: "downloaded"},
			{Kind: "verifying"},
			{Kind: "verified"},
			{Kind: "activating"},
			{Kind: "activated"},
		} {
			p.observe(event)
		}
		p.settle(false, false)
		text := output.String()
		if strings.Contains(text, "\x1b") {
			t.Fatalf("width %d rendered terminal escapes: %q", width, text)
		}
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if len(lines) != 7*4 {
			t.Fatalf("width %d rendered %d lines: %s", width, len(lines), text)
		}
		for _, line := range lines {
			if utf8.RuneCountInString(line) > width {
				t.Fatalf("width %d exceeded: %q", width, line)
			}
		}
		last := strings.Join(lines[len(lines)-4:], "\n")
		if width == 80 && (!strings.Contains(last, "Upgrading "+flavor.Binary+" 1.2.3") ||
			!strings.Contains(last, "4 B of 4 B") || !strings.Contains(last, "release and bundled skills ready")) {
			t.Fatalf("final native progress frame = %q", last)
		}
	}
}

func TestUpgradeProgressSuppressesJSONAndReportsFailureOnItsStep(t *testing.T) {
	var output bytes.Buffer
	p := newUpgradeProgress(&output, true)
	p.observe(release.NativeProgress{Kind: "selected", Version: "1.2.3", ArchiveBytes: 4})
	p.settle(true, false)
	p.close()
	if output.Len() != 0 {
		t.Fatalf("JSON received progress bytes: %q", output.String())
	}

	p = newUpgradeProgress(&output, false)
	p.observe(release.NativeProgress{Kind: "verifying"})
	p.settle(true, false)
	lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	if !strings.Contains(lines[len(lines)-2], "stopped; inspect the reported installation outcome") ||
		!strings.Contains(lines[len(lines)-2], "Verify") ||
		strings.Contains(lines[len(lines)-1], "stopped") {
		t.Fatalf("failure attributed to the wrong step: %q", output.String())
	}
}

func TestUpgradeProgressJoinsLiveRendererAndRestoresCursor(t *testing.T) {
	for _, failed := range []bool{false, true} {
		var out bytes.Buffer
		progress := newUpgradeProgress(&out, false)
		// A live region redraws only on a terminal of known height that fits
		// it; a buffer has no height, so the test gives it one.
		progress.region.Live = true
		progress.rows = func() int { return 40 }
		progress.animate = true
		progress.observe(release.NativeProgress{Kind: "selected", Version: "1.2.3", ArchiveBytes: 4})
		progress.settle(failed, false)
		progress.close()
		select {
		case <-progress.stopped:
		default:
			t.Fatal("live renderer still running after settlement")
		}
		text := out.String()
		if strings.Count(text, "\x1b[?25l") != 1 || strings.Count(text, "\x1b[?25h") != 1 ||
			!strings.HasSuffix(text, "\x1b[?25h") {
			t.Fatalf("cursor was not restored exactly once: %q", text)
		}
	}
}

func TestExtensionUpgradeProgressClosesSharedLiveRegion(t *testing.T) {
	var out bytes.Buffer
	p := newExtensionUpgradeProgress(&out, false)
	p.region.Live, p.animate = true, true
	// A live region redraws only on a terminal of known height that fits it
	// (native Live::layout); a buffer has no height, so without this the
	// region would append plain rows and the repaint below would not happen.
	p.rows = func() int { return 40 }
	for _, product := range []string{"ops", "digest"} {
		p.observeExtension(extensionProgressRecord{Product: product, Event: extensionProgressEvent{Kind: "verifying"}})
	}
	p.observeExtension(extensionProgressRecord{Product: "ops", Event: extensionProgressEvent{Kind: "failed"}})
	// End with one product still running, as on an interrupted worker.
	p.close()
	p.observeExtension(extensionProgressRecord{Product: "digest", Event: extensionProgressEvent{Kind: "verified"}})
	text := out.String()
	if !strings.Contains(text, "\x1b[8A") || !strings.HasSuffix(text, "\x1b[?25h") ||
		strings.Count(text, "\x1b[?25l") != 1 || strings.Count(text, "\x1b[?25h") != 1 ||
		strings.Count(text, "\x1b[?7l") != strings.Count(text, "\x1b[?7h") ||
		strings.Contains(text, "checksum matches") {
		t.Fatalf("shared region did not repaint or close cleanly: %q", text)
	}
	select {
	case <-p.stopped:
	default:
		t.Fatal("spinner still running after worker completion")
	}
}

// Native places a product's block at its place in the plan whatever order
// the products start in (native_upgrade_command complete.rs :146-175 and
// extensions.rs :124-130, :297-300, Screen::ranked), and reads the terminal's
// rows before every frame (native_progress.rs :78-80).
func TestExtensionUpgradeProgressKeepsThePlanOrderAndReadsTheRows(t *testing.T) {
	var out bytes.Buffer
	p := newExtensionUpgradeProgress(&out, false).planned([]string{"ops", "digest"})
	p.region.Live = true
	rows := 40
	p.rows = func() int { return rows }
	verifying := func(product string) {
		p.observeExtension(extensionProgressRecord{Product: product, Event: extensionProgressEvent{Kind: "verifying"}})
	}
	verifying("digest")
	out.Reset()
	verifying("ops")
	frame := out.String()
	ops, digest := strings.Index(frame, "Upgrading ops"), strings.Index(frame, "Upgrading digest")
	if ops < 0 || digest < ops || !strings.Contains(frame, "\x1b[4A") {
		t.Fatalf("the later product of an earlier rank is not drawn first: %q", frame)
	}
	// An unplanned product goes below the planned ones.
	out.Reset()
	verifying("colab")
	if frame := out.String(); strings.Index(frame, "Upgrading colab") < strings.Index(frame, "Upgrading digest") {
		t.Fatalf("an unplanned product moved above a planned one: %q", frame)
	}
	// The terminal shrinks below what is drawn: no more cursor movement.
	rows = 6
	out.Reset()
	p.observeExtension(extensionProgressRecord{Product: "ops", Event: extensionProgressEvent{Kind: "verified"}})
	if frame := out.String(); strings.Contains(frame, "\x1b[") || strings.Count(frame, "\n") != 1 || !strings.Contains(frame, "Upgrading ops") {
		t.Fatalf("a shrunken terminal still redraws: %q", frame)
	}
	p.close()
}

// The Core block is drawn through the same region as every other block, as
// native's InstallProgress::new makes a Screen of its own (native_progress.rs
// :239-242), so it gets the same layouts (tmt-cli-style progress.rs layout
// :419-431): four lines redrawn in place when they fit in rows-1, one row
// redrawn in place when only that fits, and plain appended rows with no
// cursor movement when not even that fits or the height is unknown.
func TestCoreUpgradeProgressFitsAShortTerminal(t *testing.T) {
	run := func(rows int) string {
		var out bytes.Buffer
		p := newUpgradeProgress(&out, false)
		p.region.Live = true
		p.rows = func() int { return rows }
		for _, event := range []release.NativeProgress{
			{Kind: "selected", Version: "1.2.3", ArchiveBytes: 4},
			{Kind: "downloaded"},
			{Kind: "verifying"},
			{Kind: "verified"},
			{Kind: "activating"},
		} {
			p.observe(event)
		}
		p.settle(false, false)
		return out.String()
	}
	title := "Upgrading " + flavor.Binary + " 1.2.3"
	for _, rows := range []int{1, 0} {
		text := run(rows)
		if strings.Contains(text, "\x1b[") || strings.Count(text, title) != strings.Count(text, "\n") ||
			!strings.Contains(text, "release and bundled skills ready") {
			t.Errorf("%d rows: the Core block does not append plain rows: %q", rows, text)
		}
	}
	// Four rows leave three for the region: one row, redrawn in place.
	if text := run(4); strings.Contains(text, "\x1b[4A") || !strings.Contains(text, "\x1b[1A") ||
		strings.Count(text, title) != strings.Count(text, "\n") {
		t.Errorf("4 rows: the Core block is not one row redrawn in place: %q", text)
	}
	// A terminal that fits the block redraws its four lines in place.
	if text := run(24); !strings.Contains(text, "\x1b[4A") || strings.Contains(text, "\x1b[1A") {
		t.Errorf("24 rows: the Core block is not redrawn in place: %q", text)
	}
}
