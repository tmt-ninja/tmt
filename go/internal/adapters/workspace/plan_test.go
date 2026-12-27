package workspace

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestWorkspacePreviewUsesExactCurrentIdentityAndRememberedSession(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/example/socket", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	command := snapshot.Panes[0].Command
	snapshot.Panes[0].Command, snapshot.Panes[1].Command = nil, nil
	snapshot.Panes[1].Identity = nil
	document := Document{Snapshot: snapshot, Digest: "digest", Protected: true, RequiresConfirmation: true}
	current := PreviewRecord{
		Identity: core.Identity{ID: "replacement-uuid", Name: "worker", Lifetime: core.Lifetime("saved")},
	}
	refuse := RefuseCommand(func([]string) string { return "" })
	build := func(sessions []string) Preview {
		t.Helper()
		preview, err := BuildPreview(document, nil, []PreviewRecord{current}, sessions, refuse)
		if err != nil {
			t.Fatal(err)
		}
		return preview
	}
	preview := build(nil)
	if preview.Panes[0].Action != "identity_missing" || preview.Panes[0].Identity != nil ||
		preview.Panes[1].Action != "shell" || preview.Sessions[0].Action != "unknown" {
		t.Fatalf("used stale annotations or guessed session evidence: %+v", preview)
	}
	channel := false
	current.Identity.ID, current.Identity.Name, current.Channel = "worker-1", "renamed", &channel
	preview = build([]string{})
	pane := preview.Panes[0]
	if pane.Action != "no_remembered_session" || pane.Identity == nil ||
		pane.Identity.Name != "renamed" || pane.Identity.Channel == nil || *pane.Identity.Channel ||
		pane.Resume != nil || preview.Sessions[0].Action != "create" {
		t.Fatalf("lost current unbound identity or its channel preference: %+v", pane)
	}
	pending := uint64(2)
	current.Remembered = &core.ResumeSession{
		Driver: "codex", ProviderSession: "new-session", Mode: "independent", PendingAtMs: &pending,
	}
	preview = build([]string{"workspace"})
	pane = preview.Panes[0]
	if pane.Action != "resumable" || pane.Resume == nil || pane.Resume.Session != "new-session" ||
		pane.Resume.PendingMs == nil || *pane.Resume.PendingMs != pending ||
		preview.Sessions[0].Action != "name_in_use" || preview.Sessions[1].Action != "create" {
		t.Fatalf("pending changed admission or old resume coordinates returned: %+v", preview)
	}
	stale := uint64(3)
	current.Remembered.StaleAtMs = &stale
	if action := build(nil).Panes[0].Action; action != "stale_requires_retry" {
		t.Fatalf("stale action = %s", action)
	}
	document.Snapshot.Panes[0].Command = command
	if action := build(nil).Panes[0].Action; action != "relaunch_command" {
		t.Fatalf("command action = %s", action)
	}
	refuse = nil
	if action := build(nil).Panes[0].Action; action != "shell" {
		t.Fatalf("refused command action = %s", action)
	}
	refuse = func([]string) string { return "" }
	document.Snapshot.Windows[0].Layout = tmux38singleplusfloat
	pane = build(nil).Panes[0]
	if pane.Action != "floating" || pane.Identity == nil || pane.Resume == nil {
		t.Fatalf("floating pane lost precedence or annotations: %+v", pane)
	}
	document.Snapshot.Windows[0].Layout += " invalid"
	if action := build(nil).Panes[0].Action; action != "relaunch_command" {
		t.Fatalf("guessed floating pane from invalid layout: %s", action)
	}
}

// Native workspace_restore_command::prepare uses current identity coordinates
// and the ordinary resume syntax, never the saved provider session directly.
func TestWorkspaceRevivalRequiresCurrentIdentityAndUsableDirectory(t *testing.T) {
	dir := t.TempDir()
	remembered := core.ResumeSession{Driver: core.DriverCodex, ProviderSession: "retained"}
	stale := remembered
	stale.StaleAtMs = new(uint64(5))
	identity := core.Identity{ID: "exact", Name: "Reviewed"}
	snapshot := Snapshot{Panes: []SnapshotPane{{ID: "%1", Cwd: dir, Identity: &SnapshotIdentity{ID: "exact", Name: "Reviewed"}}}}
	for _, tc := range []struct {
		name    string
		record  PreviewRecord
		cwd     string
		message string
	}{
		{"exact", PreviewRecord{Identity: identity, Remembered: &remembered}, dir, "resume started"},
		{"same name wrong UUID", PreviewRecord{Identity: core.Identity{ID: "replacement", Name: "Reviewed"}, Remembered: &remembered}, dir, "needs you (original identity is missing)"},
		{"renamed", PreviewRecord{Identity: core.Identity{ID: "exact", Name: "Renamed"}, Remembered: &remembered}, dir, "resume started"},
		{"no remembered conversation", PreviewRecord{Identity: identity}, dir, "needs you (no remembered conversation; cd " + core.CommandWord(dir) + " && tmt resume --new -- Reviewed)"},
		{"stale", PreviewRecord{Identity: identity, Remembered: &stale}, dir, "needs you (its last start failed; tmt resume -- Reviewed)"},
		{"missing cwd", PreviewRecord{Identity: identity, Remembered: &remembered}, filepath.Join(dir, "missing"), "needs you (directory " + core.CommandWord(filepath.Join(dir, "missing")) + " is missing; recreate it, then tmt resume -- Reviewed)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot.Panes[0].Cwd = tc.cwd
			row := prepareRevival(snapshot, []PreviewRecord{tc.record}, "/fixture/tmt", "tmux")[0]
			var argv []string
			if tc.message == "resume started" {
				argv = []string{"/fixture/tmt", "resume", "--", string(tc.record.Identity.Name)}
			}
			if row.Message != tc.message || !slices.Equal(row.argv, argv) {
				t.Fatalf("revival = %+v, want %q and %v", row, tc.message, argv)
			}
		})
	}
}

func TestWorkspaceTerminalOverride(t *testing.T) {
	dir := t.TempDir()
	for _, host := range []string{"tmux", "rex", "herdr"} {
		for _, saved := range []bool{false, true} {
			snapshot := Snapshot{Panes: []SnapshotPane{{Cwd: dir, Identity: &SnapshotIdentity{ID: "worker", Headless: saved}}}}
			record := PreviewRecord{Identity: core.Identity{ID: "worker", Name: "current"}, Headless: !saved,
				Remembered: &core.ResumeSession{Driver: core.DriverCodex, ProviderSession: "same"}}
			rows := prepareRevival(snapshot, []PreviewRecord{record}, "/fixture/tmt", host)
			if !slices.Equal(rows[0].argv, []string{"/fixture/tmt", "resume", "--host", host, "--", "current"}) {
				t.Fatalf("%s: %q", host, rows[0].argv)
			}
			holdMembers(rows, map[core.IdentityID]bool{"worker": true})
			if rows[0].RetryCommand() == nil || !strings.Contains(*rows[0].RetryCommand(), "resume --host "+host+" --accept-missing-options -- current") {
				t.Fatalf("retry: %+v", rows[0])
			}
		}
	}
}

func TestWorkspaceRevivalLeavesAHeldMemberOut(t *testing.T) {
	dir := t.TempDir()
	remembered := &core.ResumeSession{Driver: core.DriverCodex, ProviderSession: "retained"}
	var panes []SnapshotPane
	var records []PreviewRecord
	for i, name := range []string{"held", "other"} {
		panes = append(panes, SnapshotPane{ID: fmt.Sprintf("%%%d", i+1), Cwd: dir, Identity: &SnapshotIdentity{ID: name, Name: name}})
		records = append(records, PreviewRecord{Identity: core.Identity{ID: core.IdentityID(name), Name: core.Name(name)}, Remembered: remembered})
	}
	rows := prepareRevival(Snapshot{Panes: panes}, records, "/fixture/tmt", "tmux")
	holdMembers(rows, map[core.IdentityID]bool{"held": true})
	command := "cd " + core.CommandWord(dir) + " && tmt resume --accept-missing-options -- held"
	if held := rows[0]; held.Status != "needs_you" || held.argv != nil || held.RetryCommand() == nil || *held.RetryCommand() != command ||
		!strings.Contains(held.Message, command) {
		t.Fatalf("held = %+v", held)
	}
	if rows[1].Status != "started" || len(rows[1].argv) == 0 {
		t.Fatalf("other = %+v", rows[1])
	}
}

func TestWorkspaceRevivalStartsOnlyTheCommandsThatAreNotRefused(t *testing.T) {
	dir := t.TempDir()
	var panes []SnapshotPane
	for i, name := range []string{"board", "run"} {
		panes = append(panes, SnapshotPane{ID: fmt.Sprintf("%%%d", i+1), Cwd: dir, Command: &SnapshotCommand{Argv: []string{"tmt", name, "x"}}})
	}
	refuse := func(argv []string) string {
		if argv[1] == "run" {
			return "not this one"
		}
		return ""
	}
	rows := prepareRevival(Snapshot{Panes: panes}, nil, "/fixture/tmt", "tmux")
	holdCommands(rows, refuse)
	if row := rows[0]; row.Status != "relaunched" || !slices.Equal(row.argv, []string{"/fixture/tmt", "board", "x"}) {
		t.Fatalf("allowed = %+v", row)
	}
	if row := rows[1]; row.argv != nil || row.Message != "needs you (not this one)" {
		t.Fatalf("refused = %+v", row)
	}
	holdCommands(rows, nil)
	if row := rows[0]; row.argv != nil || row.Status != "needs_you" {
		t.Fatalf("a restore that checks nothing = %+v", row)
	}
}

// A pane is missing because of this restore only when every session with its
// window failed.
func TestWorkspaceRevivalNamesOnlyPanesThatNoSessionOpened(t *testing.T) {
	r := restoreApplication{
		snapshot: Snapshot{Sessions: []SnapshotSession{
			{ID: "$1", Name: "partial", Windows: []SnapshotLink{{Window: "@1"}, {Window: "@2"}}},
			{ID: "$2", Name: "complete", Windows: []SnapshotLink{{Window: "@2"}}},
		}},
		result: LayoutRestoreResult{Sessions: []RestoreSessionResult{
			{Recorded: "$1", Action: "partial"}, {Recorded: "$2", Action: "created"},
		}},
	}
	if !r.unopened("@1") || r.unopened("@2") {
		t.Fatalf("unopened = %t, %t", r.unopened("@1"), r.unopened("@2"))
	}
}
