package workspace

import (
	"path/filepath"
	"slices"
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
	build := func(sessions []string) Preview {
		t.Helper()
		preview, err := BuildPreview(document, nil, []PreviewRecord{current}, sessions)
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
		{"renamed", PreviewRecord{Identity: core.Identity{ID: "exact", Name: "Renamed"}, Remembered: &remembered}, dir, "needs you (identity name changed; resume it explicitly)"},
		{"no remembered conversation", PreviewRecord{Identity: identity}, dir, "needs you (no remembered conversation)"},
		{"stale", PreviewRecord{Identity: identity, Remembered: &stale}, dir, "needs you (stale conversation; tmt resume --retry -- Reviewed)"},
		{"missing cwd", PreviewRecord{Identity: identity, Remembered: &remembered}, filepath.Join(dir, "missing"), "needs you (directory " + core.CommandWord(filepath.Join(dir, "missing")) + " is missing; recreate it, then tmt resume -- Reviewed)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot.Panes[0].Cwd = tc.cwd
			row := prepareRevival(snapshot, []PreviewRecord{tc.record}, "/fixture/tmt")[0]
			var argv []string
			if tc.name == "exact" {
				argv = []string{"/fixture/tmt", "resume", "--", "Reviewed"}
			}
			if row.Message != tc.message || !slices.Equal(row.argv, argv) {
				t.Fatalf("revival = %+v, want %q and %v", row, tc.message, argv)
			}
		})
	}
}

// Native incomplete_session lets one whole linked session grant revival even
// when another link was partially restored.
func TestWorkspaceRevivalUsesAnyWholeLinkedSession(t *testing.T) {
	r := restoreApplication{
		snapshot: Snapshot{Sessions: []SnapshotSession{
			{ID: "$1", Name: "partial", Windows: []SnapshotLink{{Window: "@1"}, {Window: "@2"}}},
			{ID: "$2", Name: "complete", Windows: []SnapshotLink{{Window: "@2"}}},
		}},
		result: LayoutRestoreResult{Sessions: []RestoreSessionResult{
			{Recorded: "$1", Action: "partial"}, {Recorded: "$2", Action: "created"},
		}},
	}
	if got := r.incompleteSession("@1"); got != "partial" {
		t.Fatalf("lost blocked session: %q", got)
	}
	if got := r.incompleteSession("@2"); got != "" {
		t.Fatalf("partial session hid the whole link: %q", got)
	}
}
