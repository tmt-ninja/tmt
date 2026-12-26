package workspace

import (
	"context"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// CaptureBuiltinEvent takes a private recovery snapshot after the caller has
// confirmed the launch marker and closed its binding writer.
func CaptureBuiltinEvent(ctx context.Context, root home.Root) (bool, error) {
	return publishBuiltinEvent(ctx, root, func(ctx context.Context) (BuiltinSnapshot, error) {
		records, err := storage.ReadWorkspaceBuiltin(ctx, root)
		if err != nil {
			return BuiltinSnapshot{}, err
		}
		return observeBuiltinCapture(ctx, root, records)
	})
}

// observeBuiltinCapture admits only verified running members. An exhausted
// shared deadline makes the entire capture unusable even after partial reads.
func observeBuiltinCapture(ctx context.Context, root home.Root, records []storage.WorkspaceIdentity) (BuiltinSnapshot, error) {
	var snapshot BuiltinSnapshot
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return BuiltinSnapshot{}, err
		}
		binding := record.Binding
		if binding == nil || binding.Server.Host != builtinStoreKey {
			continue
		}
		current, err := pty.ObserveMemberState(ctx, root, record.Identity, *binding)
		if err != nil {
			return BuiltinSnapshot{}, err
		}
		if current.State == pty.MemberRunning {
			identity := snapshotRecordedIdentity(record)
			identity.Headless = record.Headless
			snapshot.Members = append(snapshot.Members, BuiltinMember{
				Cwd: current.Cwd, Identity: identity,
			})
		}
	}
	slices.SortFunc(snapshot.Members, compareBuiltinMembers)
	snapshot.CapturedAtMs = uint64(max(0, time.Now().UnixMilli()))
	if err := ctx.Err(); err != nil {
		return BuiltinSnapshot{}, err
	}
	return snapshot, nil
}
