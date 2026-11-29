package workspace

import (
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
