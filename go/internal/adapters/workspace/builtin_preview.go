package workspace

import (
	"context"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type BuiltinPreview struct {
	Version      uint8                  `json:"version"`
	Host         string                 `json:"host"`
	Name         *string                `json:"name"`
	Digest       string                 `json:"digest"`
	CapturedAtMs uint64                 `json:"capturedAtMs"`
	Generation   *string                `json:"generation"`
	Protected    bool                   `json:"protected"`
	Members      []BuiltinMemberPreview `json:"members"`
}

type BuiltinMemberPreview struct {
	Headless   bool            `json:"headless,omitempty"`
	IdentityID core.IdentityID `json:"identityId"`
	Name       string          `json:"name"`
	Cwd        *string         `json:"cwd"`
	Harness    *string         `json:"harness"`
	Action     string          `json:"action"`
	// again says that its last start failed and is over.
	again bool
}

// Preview observes current identities and their built-in terminals without
// attaching or making any durable or provider-side changes.
func (d BuiltinDocument) Preview(ctx context.Context, root home.Root) (BuiltinPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ids := make([]core.IdentityID, 0, len(d.snapshot.Members))
	for _, member := range d.snapshot.Members {
		ids = append(ids, core.IdentityID(member.Identity.ID))
	}
	records, err := storage.ReadWorkspacePreview(ctx, root, ids)
	if err != nil {
		return BuiltinPreview{}, err
	}
	byID := make(map[core.IdentityID]storage.WorkspaceIdentity, len(records))
	live := make(map[core.IdentityID]pty.MemberState, len(records))
	for _, record := range records {
		id := record.Identity.ID
		byID[id] = record
		if record.Binding == nil || record.Binding.Server.Host != builtinStoreKey {
			continue
		}
		state, err := pty.ObserveMemberState(ctx, root, record.Identity, *record.Binding)
		if err != nil {
			return BuiltinPreview{}, err
		}
		live[id] = state.State
	}
	preview := BuiltinPreview{Version: 1, Host: builtinStoreKey, Name: d.entry.Name, Digest: d.entry.Digest,
		CapturedAtMs: d.entry.CapturedAtMs, Generation: d.entry.Generation, Protected: d.entry.Protected,
		Members: make([]BuiltinMemberPreview, 0, len(d.snapshot.Members))}
	for _, member := range d.snapshot.Members {
		id := core.IdentityID(member.Identity.ID)
		record, active := byID[id]
		row := BuiltinMemberPreview{IdentityID: id, Name: member.Identity.Name, Cwd: member.Cwd, Harness: member.Identity.Harness, Headless: member.Identity.Headless}
		if active {
			row.Name = string(record.Identity.Name)
		}
		row.again = failedStartEnded(ctx, record.Remembered, record.Binding)
		row.Action = builtinMemberAction(member, record.Remembered, live[id], active, row.again)
		preview.Members = append(preview.Members, row)
	}
	return preview, ctx.Err()
}

// A failed start is one that failedStartEnded proved.
func builtinMemberAction(member BuiltinMember, remembered *core.ResumeSession, live pty.MemberState, active, failed bool) string {
	switch {
	case !active:
		return "identity_missing"
	case live == pty.MemberRunning:
		return "live"
	case live == pty.MemberEnded && !failed || live == pty.MemberShell:
		return "ended"
	case member.Cwd != nil && !builtinFolderExists(*member.Cwd):
		return "folder_missing"
	case remembered == nil:
		return "no_remembered_session"
	case remembered.StaleAtMs != nil:
		return "stale_requires_retry"
	default:
		return "resumable"
	}
}

func builtinFolderExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
