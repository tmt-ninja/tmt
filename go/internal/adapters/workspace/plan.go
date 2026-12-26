package workspace

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type previewIdentity struct {
	Headless bool            `json:"headless,omitempty"`
	ID       core.IdentityID `json:"id"`
	Name     core.Name       `json:"name"`
	Lifetime core.Lifetime   `json:"lifetime"`
	Channel  *bool           `json:"channel"`
}

type previewResume struct {
	Driver    core.DriverName        `json:"harness"`
	Session   string                 `json:"session"`
	Mode      core.ResumeRuntimeMode `json:"mode"`
	StaleAtMs *uint64                `json:"staleAtMs"`
	PendingMs *uint64                `json:"resumePendingAtMs"`
}

type previewSession struct {
	Session string `json:"session"`
	Action  string `json:"action"`
}

type previewPane struct {
	Pane     string           `json:"pane"`
	Action   string           `json:"action"`
	Identity *previewIdentity `json:"identity"`
	Resume   *previewResume   `json:"resume"`
}

// Preview is the v1 report built from one acquired snapshot and current evidence.
type Preview struct {
	Version              uint8            `json:"version"`
	Name                 *string          `json:"name"`
	Digest               string           `json:"digest"`
	Snapshot             jsontext.Value   `json:"snapshot"`
	Generation           *string          `json:"generation"`
	Protected            bool             `json:"protected"`
	RequiresConfirmation bool             `json:"requiresConfirmation"`
	Sessions             []previewSession `json:"sessions"`
	Panes                []previewPane    `json:"panes"`
}

// PreviewRecord is the current identity evidence printed by a preview.
type PreviewRecord struct {
	Headless   bool
	Identity   core.Identity
	Remembered *core.ResumeSession
	Channel    *bool
	Binding    *core.Binding
}

// ReadPreviewRecords reads the current identities named by the frozen document.
func ReadPreviewRecords(ctx context.Context, root home.Root, snapshot Snapshot) ([]PreviewRecord, error) {
	var ids []core.IdentityID
	for _, pane := range snapshot.Panes {
		if pane.Identity != nil {
			ids = append(ids, core.IdentityID(pane.Identity.ID))
		}
	}
	rows, err := storage.ReadWorkspacePreview(ctx, root, ids)
	if err != nil {
		return nil, err
	}
	records := make([]PreviewRecord, 0, len(rows))
	for _, row := range rows {
		records = append(records, PreviewRecord{Identity: row.Identity, Remembered: row.Remembered, Channel: row.Channel, Binding: row.Binding, Headless: row.Headless})
	}
	return records, nil
}

// BuildPreview uses current durable identity data keyed by the saved UUID.
// Nil currentSessions means the session inventory could not be observed. A pane
// whose command refuse does not allow opens as a shell.
func BuildPreview(document Document, name *string, records []PreviewRecord, currentSessions []string, refuse RefuseCommand) (Preview, error) {
	snapshot := document.Snapshot
	body, err := EncodeSnapshot(snapshot)
	if err != nil {
		return Preview{}, err
	}
	preview := Preview{
		Version: 1, Name: name, Digest: document.Digest, Snapshot: body,
		Protected: document.Protected, RequiresConfirmation: document.RequiresConfirmation,
		Sessions: make([]previewSession, 0, len(snapshot.Sessions)),
	}
	if document.Generation != nil {
		preview.Generation = &document.Generation.ID
	}
	for _, session := range snapshot.Sessions {
		action := "unknown"
		switch {
		case slices.Contains(currentSessions, session.Name):
			action = "name_in_use"
		case currentSessions != nil:
			action = "create"
		}
		preview.Sessions = append(preview.Sessions, previewSession{Session: session.ID, Action: action})
	}

	preview.Panes = planPreviewPanes(snapshot, records)
	for i := range preview.Panes {
		if pane := &preview.Panes[i]; pane.Action == "relaunch_command" && refuse.reason(snapshot.Panes[i]) != "" {
			pane.Action = "shell"
		}
	}
	return preview, nil
}

func planPreviewPanes(snapshot Snapshot, records []PreviewRecord) []previewPane {
	panes := make([]previewPane, 0, len(snapshot.Panes))
	byID := make(map[core.IdentityID]PreviewRecord, len(records))
	for _, record := range records {
		byID[record.Identity.ID] = record
	}
	floating := make(map[string]bool)
	for _, window := range snapshot.Windows {
		if layout, err := parseSavedLayout(window.Layout); err == nil {
			for _, id := range layout.floating {
				floating["%"+strconv.FormatUint(uint64(id), 10)] = true
			}
		}
	}
	for _, pane := range snapshot.Panes {
		row := previewPane{Pane: pane.ID}
		if pane.Identity != nil {
			if record, ok := byID[core.IdentityID(pane.Identity.ID)]; ok {
				id := record.Identity
				row.Identity = &previewIdentity{ID: id.ID, Name: id.Name, Lifetime: id.Lifetime, Channel: record.Channel, Headless: record.Headless}
				if remembered := record.Remembered; remembered != nil {
					row.Resume = &previewResume{
						Driver: remembered.Driver, Session: remembered.ProviderSession, Mode: remembered.Mode,
						StaleAtMs: remembered.StaleAtMs, PendingMs: remembered.PendingAtMs,
					}
				}
			}
		}
		switch {
		case floating[pane.ID]:
			row.Action = "floating"
		case pane.Command != nil:
			row.Action = "relaunch_command"
		case pane.Identity == nil:
			row.Action = "shell"
		case row.Identity == nil:
			row.Action = "identity_missing"
		case row.Resume == nil:
			row.Action = "no_remembered_session"
		case row.Resume.StaleAtMs != nil:
			row.Action = "stale_requires_retry"
		default:
			row.Action = "resumable"
		}
		panes = append(panes, row)
	}
	return panes
}
