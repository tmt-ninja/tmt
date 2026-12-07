package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The account of a completed upgrade cannot be paired: native's release source
// has no test seam (release_http.rs), so a native arm never activates a
// release under test. These rows give the Go account the product rows of
// native's own summary tests and expect the text those tests expect, copied
// from rust/crates/tmt-cli/src/native_upgrade_command/summary/tests.rs at the
// line beside each case. The nothing-to-do shapes are paired for real in
// TestUpgradeHumanRefusalsMatchNative and TestPinnedUpgradeRetiredSquadHintMatchesNative.

func accountRowsOf(t *testing.T, rows ...string) []map[string]any {
	t.Helper()
	result := make([]map[string]any, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row), &result[i]); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func accountSkills(changed bool) *upgradeSkillsReport {
	return &upgradeSkillsReport{GuidanceRefresh: install.GuidanceRefresh{
		Refreshed: []install.RefreshedGuidance{{Target: "/a/tmt", Changed: changed}}, Skipped: []string{}, Conflicts: []string{}}}
}

func accountText(t *testing.T, report upgradeReport, rows []map[string]any) string {
	t.Helper()
	// summary/tests.rs versions() (:51-58).
	report.launcher = "/prefix/bin/tmt"
	report.before = map[string]string{"cli": "5.0.0-alpha.40", "remote": "0.1.0-alpha.8", "ops": "0.1.0-alpha.88", "digest": "0.1.0-alpha.3"}
	var out bytes.Buffer
	if err := report.writeAccount(&out, outputTerminal(&out), rows, nil); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestUpgradeAccountMatchesNativeSummaryText(t *testing.T) {
	if flavor.Binary != "tmt" {
		t.Skip("the copied text names the merged build's command")
	}
	const (
		cliChanged = `{"product":"cli","status":"changed","version":"5.0.0-alpha.41"}`
		cliCurrent = `{"product":"cli","status":"unchanged","version":"5.0.0-alpha.41"}`
		remoteNew  = `{"product":"remote","status":"changed","version":"0.1.0-alpha.9"}`
		reload     = "Reload or restart your agent to use updated guidance; existing conversations can read tmt learn --skill"
	)
	for _, tc := range []struct {
		name   string
		report upgradeReport
		rows   []string
		want   string
	}{
		// :110-119.
		{name: "all current", report: upgradeReport{skills: accountSkills(false)},
			rows: []string{cliCurrent, `{"product":"remote","status":"unchanged","version":"0.1.0-alpha.9"}`},
			want: "Up to date: tmt 5.0.0-alpha.41, remote 0.1.0-alpha.9\n✓ Up to date · skills current\n"},
		// :120-130, with the reload line native_upgrade_command.rs:671-673
		// adds in production (the summary test passes no reload hint).
		{name: "CLI updated", report: upgradeReport{skills: accountSkills(true)},
			rows: []string{cliChanged, `{"product":"remote","status":"unchanged","version":"0.1.0-alpha.9"}`},
			want: "  tmt  5.0.0-alpha.40 → 5.0.0-alpha.41  ✓ updated\n" +
				"Up to date: remote 0.1.0-alpha.9\n" +
				"✓ Updated 1 · skills refreshed\n" +
				"Next:\n  " + reload + "\n"},
		// :61-90. The follow-ups are the production ones: the conflict line
		// of that test is a stand-in text native never prints.
		{name: "CLI and extensions updated", report: upgradeReport{skills: accountSkills(true),
			paneRenameHints: []string{"Pane option cutover unavailable: boom"}, formerPrefixHint: "The previous installation at /x is kept."},
			rows: []string{cliChanged, remoteNew, `{"product":"ops","status":"changed","version":"0.1.0-alpha.89"}`,
				`{"product":"digest","status":"unchanged","version":"0.1.0-alpha.3"}`},
			want: "  tmt     5.0.0-alpha.40 → 5.0.0-alpha.41  ✓ updated\n" +
				"  remote  0.1.0-alpha.8 → 0.1.0-alpha.9    ✓ updated\n" +
				"  ops     0.1.0-alpha.88 → 0.1.0-alpha.89  ✓ updated\n" +
				"Up to date: digest 0.1.0-alpha.3\n" +
				"✓ Updated 3 · skills refreshed\n" +
				"Next:\n" +
				"  Pane option cutover unavailable: boom\n" +
				"  The previous installation at /x is kept.\n" +
				"  " + reload + "\n"},
		// :133-152: the repeated invocation replaces the row's generic retry.
		{name: "one extension failed", report: upgradeReport{skills: accountSkills(true), repeat: "tmt upgrade --channel alpha --yes"},
			rows: []string{cliChanged,
				`{"product":"ops","status":"failed","error":{"code":"EXTENSION_UPGRADE_FAILED","message":"refused","suggestion":"tmt upgrade"}}`, remoteNew},
			want: "  tmt     5.0.0-alpha.40 → 5.0.0-alpha.41  ✓ updated\n" +
				"  ops     0.1.0-alpha.88                   ✕ failed\n" +
				"  remote  0.1.0-alpha.8 → 0.1.0-alpha.9    ✓ updated\n" +
				"error: ops: EXTENSION_UPGRADE_FAILED: refused\n" +
				"✕ 1 failed · updated 2 · skills refreshed\n" +
				"Next:\n" +
				"  tmt upgrade --channel alpha --yes\n" +
				"  " + reload + "\n"},
		// :157-171.
		{name: "waiting for approval", report: upgradeReport{skills: accountSkills(false)},
			rows: []string{cliCurrent,
				`{"product":"ops","status":"consentRequired","version":"0.1.0-alpha.88","availableVersion":"0.1.0-alpha.89","hint":"tmt upgrade --yes"}`},
			want: "  ops  0.1.0-alpha.88 → 0.1.0-alpha.89  ! needs approval\n" +
				"Up to date: tmt 5.0.0-alpha.41\n" +
				"! Nothing changed · 1 waiting for approval · skills current\n" +
				"Next:\n" +
				"  tmt upgrade --yes\n"},
		// :174-190.
		{name: "pinned", report: upgradeReport{skippedPinned: true},
			rows: []string{`{"product":"cli","status":"skippedPinned","version":"5.0.0-alpha.40"}`,
				`{"product":"ops","status":"skippedPinned","version":"0.1.0-alpha.88","hint":"tmt extension upgrade ops --unpin","message":"ops 0.1.0-alpha.88 is pinned; nothing changed. Clear the pin with: tmt extension upgrade ops --unpin"}`},
			want: "  tmt  5.0.0-alpha.40  ! pinned\n" +
				"  ops  0.1.0-alpha.88  ! pinned\n" +
				"! Nothing changed · 2 pinned\n" +
				"Next:\n" +
				"  ops 0.1.0-alpha.88 is pinned; nothing changed. Clear the pin with: tmt extension upgrade ops --unpin\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := accountText(t, tc.report, accountRowsOf(t, tc.rows...)); got != tc.want {
				t.Fatalf("account:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}

	t.Run("a row's own retry stands in without a known invocation", func(t *testing.T) { // :153-154
		got := accountText(t, upgradeReport{}, accountRowsOf(t, cliChanged,
			`{"product":"ops","status":"failed","error":{"code":"EXTENSION_UPGRADE_FAILED","message":"refused","suggestion":"tmt upgrade"}}`))
		if !strings.HasSuffix(got, "Next:\n  tmt upgrade\n") {
			t.Fatalf("account:\n%s", got)
		}
	})
	t.Run("one restart notice and every warning", func(t *testing.T) { // :193-208
		got := accountText(t, upgradeReport{}, accountRowsOf(t, cliChanged,
			`{"product":"remote","status":"changed","version":"0.1.0-alpha.9","details":{"restartHint":"one restart notice","skills":{"warning":{"message":"permission denied at /agent/tmt-remote"}}}}`,
			`{"product":"ops","status":"changed","version":"0.1.0-alpha.89","details":{"restartHint":"one restart notice"}}`))
		if strings.Count(got, "one restart notice") != 1 || !strings.Contains(got, "warning: permission denied at /agent/tmt-remote\n") ||
			!strings.HasSuffix(got, "Next:\n  one restart notice\n") {
			t.Fatalf("account:\n%s", got)
		}
	})
	t.Run("only a missing bundled skill is counted", func(t *testing.T) { // :210-236
		skills := accountSkills(false)
		skills.Skipped = []string{"/a/tmt-office", "/a/tmt-avatar-create", "/b/tmt-prop-create"}
		if got := accountText(t, upgradeReport{skills: skills}, accountRowsOf(t, cliCurrent)); got != "Up to date: tmt 5.0.0-alpha.41\n✓ Up to date · skills current\n" {
			t.Fatalf("account:\n%s", got)
		}
		skills.Skipped = append(skills.Skipped, "/c/tmt")
		skills.Conflicts = []string{"/d/tmt-inbox"}
		// The conflict's recovery line follows in production (native_upgrade_command.rs:618-631).
		want := "Up to date: tmt 5.0.0-alpha.41\n✓ Up to date · skills current · 1 skill missing · 1 skill conflict preserved\nNext:\n  " +
			refreshConflictHint("/d/tmt-inbox") + "\n"
		if got := accountText(t, upgradeReport{skills: skills}, accountRowsOf(t, cliCurrent)); got != want {
			t.Fatalf("account:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("guidance joins Next once", func(t *testing.T) { // :300-326
		report := upgradeReport{skills: accountSkills(true), paneRenameHints: []string{"tmt upgrade", "tmt upgrade"},
			guidance: &upgradeGuidance{Actions: []extensionAction{
				{ID: "upgrade", Kind: "use", Args: []string{"tmt", "upgrade"}, Description: "Review updates"},
				{ID: "help-ops", Kind: "use", Args: []string{"tmt", "ops", "--help"}, Description: "Explore Ops"}}}}
		got := accountText(t, report, accountRowsOf(t, cliCurrent))
		if strings.Count(got, "Next:") != 1 || strings.Count(got, "tmt upgrade") != 1 ||
			strings.Index(got, "Reload or restart") > strings.Index(got, "tmt ops --help  — Explore Ops") {
			t.Fatalf("account:\n%s", got)
		}
	})
	t.Run("a missing extension keeps its exact prefix command", func(t *testing.T) { // :328-352
		report := upgradeReport{skills: accountSkills(false), guidance: &upgradeGuidance{Actions: []extensionAction{
			{ID: "install-ops", Kind: "install", Args: []string{"tmt", "extension", "install", "ops", "--yes"}, Description: "Install optional Ops"}}}}
		got := accountText(t, report, accountRowsOf(t, cliCurrent,
			`{"product":"ops","status":"consentRequired","hint":"tmt extension install ops --yes --prefix /tmp/custom"}`))
		if strings.Count(got, "tmt extension install ops") != 1 || !strings.Contains(got, "--prefix /tmp/custom") {
			t.Fatalf("account:\n%s", got)
		}
	})
}

// A failure with no report is the whole account (summary/tests.rs:238-245);
// with one, the account is still written and the failure names its retry.
func TestUpgradeFailureDocumentFollowsNativeFailureDocument(t *testing.T) {
	failed := failedUpgrade(errors.New("Release metadata is unavailable."))
	var human bytes.Buffer
	if err := failed.Human(&human); err != nil || strings.Contains(human.String(), "Up to date") || failed.guidance != nil {
		t.Fatalf("failure without a report = %q (%v)", human.String(), err)
	}
	body, _ := json.Marshal(failed.JSON())
	if !strings.Contains(string(body), `"cause":`) || strings.Contains(string(body), `"suggestion"`) {
		t.Fatalf("NATIVE_UPGRADE_FAILED keeps its cause and names no retry without a report: %s", body)
	}

	// native_upgrade_command.rs:550-561 and :694-705.
	report := upgradeReport{launcher: "/prefix/bin/tmt", exitStatus: 130,
		state:   release.NativeInstalledVersion{Version: "1.2.3", Channel: release.NativeAlpha, PinnedVersion: "1.2.3"},
		failure: &upgradeFailure{Code: "NATIVE_UPGRADE_INTERRUPTED", Message: "Native binary installation completed; managed skill refresh was interrupted."}}
	doc := report.JSON().(upgradeReportDocument)
	if doc.Error.Message != "Native binary installation completed; managed skill refresh was interrupted. The pin to 1.2.3 is kept." ||
		doc.Error.Suggestion != flavor.Binary+" upgrade --to 1.2.3" || doc.Error.Cause != "" {
		t.Fatalf("reported failure = %+v", doc.Error)
	}
	var stdout, stderr bytes.Buffer
	if status := report.publish(&stdout, &stderr, false); status != 130 ||
		!strings.Contains(stdout.String(), "✕ 1 failed") || !strings.Contains(stderr.String(), "error: Native binary installation completed; managed skill refresh was interrupted. The pin to 1.2.3 is kept\n") ||
		!strings.HasSuffix(stderr.String(), "hint: "+flavor.Binary+" upgrade --to 1.2.3\n") {
		t.Fatalf("status %d\nstdout:\n%s\nstderr:\n%s", status, &stdout, &stderr)
	}
}

// native_upgrade_command.rs product_rows (:746-780).
func TestUpgradeReleaseURLFollowsNativeProductRows(t *testing.T) {
	for _, tc := range []struct {
		product, version string
		channel          release.NativeChannel
		want             string
	}{
		{"cli", "5.0.0-alpha.41", release.NativeAlpha, "https://github.com/tmt-ninja/tmt/releases/tag/v5.0.0-alpha.41"},
		{"cli", "5.0.0-alpha.41", "pr42", "https://github.com/tmt-ninja/tmt/pull/42"},
		{"cli", "5.0.0-alpha.41+build.7", release.NativeAlpha, "https://github.com/tmt-ninja/tmt/releases"},
		{"ops", "0.1.0-alpha.89", "", "https://github.com/tmt-ninja/tmt/releases/tag/tmt-ops-v0.1.0-alpha.89"},
		{"ops", "0.1.0 alpha", "", ""},
		{"ops", "", "", ""},
	} {
		if got := upgradeReleaseURL(tc.product, tc.version, tc.channel); got != tc.want {
			t.Fatalf("%s %q on %q = %q, want %q", tc.product, tc.version, tc.channel, got, tc.want)
		}
	}
	// Only a changed row of an official product gains the key, after its own keys.
	changed := json.RawMessage(`{"product":"ops","status":"changed","version":"0.1.0-alpha.89","details":{}}`)
	if got := string(upgradeRowWithReleaseURL(changed)); got !=
		`{"product":"ops","status":"changed","version":"0.1.0-alpha.89","details":{},"releaseUrl":"https://github.com/tmt-ninja/tmt/releases/tag/tmt-ops-v0.1.0-alpha.89"}` {
		t.Fatalf("changed row = %s", got)
	}
	// A key the row already carries keeps its place and takes the link (:779).
	if got := string(upgradeRowWithReleaseURL(json.RawMessage(`{"product":"ops","releaseUrl":null,"status":"changed","version":"0.1.0"}`))); got !=
		`{"product":"ops","releaseUrl":"https://github.com/tmt-ninja/tmt/releases/tag/tmt-ops-v0.1.0","status":"changed","version":"0.1.0"}` {
		t.Fatalf("row with its own releaseUrl = %s", got)
	}
	// The CLI row in native's key order (:739-744, :583, :779), byte for byte.
	report := upgradeReport{launcher: "/prefix/bin/tmt", changed: true, skills: accountSkills(true),
		state: release.NativeInstalledVersion{Version: "5.0.0-alpha.41", Channel: release.NativeAlpha}}
	row, err := json.Marshal(report.JSON().(upgradeReportDocument).Products[0])
	if want := `{"product":"cli","status":"changed","version":"5.0.0-alpha.41","error":null,` +
		`"skills":{"refreshed":[{"target":"/a/tmt","changed":true}],"skipped":[],"conflicts":[],"status":""},` +
		`"releaseUrl":"https://github.com/tmt-ninja/tmt/releases/tag/v5.0.0-alpha.41"}`; err != nil || string(row) != want {
		t.Fatalf("CLI row = %s (%v)\nwant %s", row, err, want)
	}
	if row, err := json.Marshal(failedUpgrade(errors.New("boom")).JSON().(upgradeReportDocument).Products[0]); err != nil ||
		string(row) != `{"product":"cli","status":"failed","version":null,"error":{"code":"NATIVE_UPGRADE_FAILED","message":"boom","cause":"boom"},"skills":null}` {
		t.Fatalf("failed CLI row = %s (%v)", row, err)
	}
	for _, row := range []string{
		`{"product":"ops","status":"unchanged","version":"0.1.0-alpha.89"}`,
		`{"product":"extensions","status":"changed","version":"0.1.0"}`,
		`{"product":"ops","status":"changed"}`,
	} {
		if got := string(upgradeRowWithReleaseURL(json.RawMessage(row))); got != row {
			t.Fatalf("row gained a link: %s", got)
		}
	}
}

// integrations.rs write_setup (:66-94): one table of every provider row, then
// each row's message as a warning (the message writer drops a final period).
func TestUpgradeProviderSetupTableFollowsNativeWriteSetup(t *testing.T) {
	rows := accountRowsOf(t,
		`{"provider":"claude","status":"changed"}`,
		`{"provider":"codex","status":"failed","message":"Hooks changed after approval."}`,
		`{"provider":"gemini","status":"skipped","message":"No settings."}`,
		`{"provider":"pi","status":"consentRequired","hint":"tmt setup pi"}`,
		`{"status":"needsApproval"}`)
	var out bytes.Buffer
	if err := writeUpgradeProviderSetup(&out, outputTerminal(&out), rows); err != nil {
		t.Fatal(err)
	}
	want := "  claude integration    configured\n" +
		"  codex integration     failed\n" +
		"  gemini integration    skipped\n" +
		"  pi integration        needs approval\n" +
		"  provider integration  needs approval\n" +
		"warning: Hooks changed after approval\n" +
		"warning: No settings\n"
	if out.String() != want {
		t.Fatalf("provider setup:\n%s\nwant:\n%s", &out, want)
	}
}

// list_upgrade.rs listing_with_guidance projects with non_default(prefix): a
// prefix other than the default is named in every suggested install. The
// pinned pair compares this on both arms; this row keeps it for the Go arm.
func TestUpgradeGuidanceNamesANonDefaultPrefix(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("the standalone flavor reports no guidance")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		prefix string
		named  bool
	}{{filepath.Join(home, "custom prefix"), true}, {filepath.Join(home, ".local"), false}} {
		report := upgradeReport{launcher: filepath.Join(tc.prefix, "bin", "tmt")}
		report.readGuidance(t.Context(), tc.prefix)
		var install []string
		for _, action := range report.guidance.Actions {
			if action.ID == "install-ops" {
				install = action.Args
			}
		}
		want := []string{flavor.Binary, "extension", "install", "ops", "--yes"}
		if tc.named {
			want = append(want, "--prefix", tc.prefix)
		}
		if !slices.Equal(install, want) {
			t.Fatalf("install action for %s = %q, want %q", tc.prefix, install, want)
		}
	}
}

// install_guidance.rs command (:89-94) writes every word through core's
// command_word (tmt-core names.rs:132-142; literals output.rs:46-48): only
// ASCII letters, digits and "-._" stay bare, so a path is always quoted,
// and a single quote is closed, escaped and reopened. The pinned pair found
// Go printing the prefix bare (run 47798654307).
func TestExtensionCommandQuotesWordsAsNativeCommandWord(t *testing.T) {
	for _, tc := range []struct{ word, want string }{
		{"request-id", "request-id"},
		{"identity with space", "'identity with space'"},
		{"owner's", `'owner'\''s'`},
		{"/home/me/.local", "'/home/me/.local'"},
		{"/home/me/my tools", "'/home/me/my tools'"},
		{"/home/o'brien/.local", `'/home/o'\''brien/.local'`},
		{"", "''"},
	} {
		got := extensionCommand([]string{"tmt", "extension", "install", "ops", "--yes", "--prefix", tc.word})
		if want := "tmt extension install ops --yes --prefix " + tc.want; got != want {
			t.Errorf("command for %q = %s, want %s", tc.word, got, want)
		}
	}
}
