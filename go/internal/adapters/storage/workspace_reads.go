package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// WorkspaceReader uses the same existing-file inspection as ReadWorkspacePreview
// for the member listing and start-option reads. It never opens a writer.
func WorkspaceReader(root home.Root) *Storage { return &Storage{inspection: &root} }

const workspaceIdentityLimit = 1024

var errWorkspaceIdentityLimit = errors.New("workspace identity limit exceeded")

// WorkspaceIdentity is the narrow recorded evidence used by preview and capture.
// Channel preserves the independent preference even without a remembered session.
type WorkspaceIdentity struct {
	Headless        bool
	Identity        core.Identity
	Binding         *core.Binding
	PreferredDriver *core.DriverName
	Remembered      *core.ResumeSession
	Channel         *bool
}

// ReadWorkspacePreview observes exact active IDs, including unbound identities.
func ReadWorkspacePreview(ctx context.Context, root home.Root, ids []core.IdentityID) ([]WorkspaceIdentity, error) {
	if len(ids) > workspaceIdentityLimit {
		return nil, errWorkspaceIdentityLimit
	}
	if len(ids) == 0 {
		return []WorkspaceIdentity{}, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return readWorkspaceIdentities(ctx, root, "i.id IN ("+workspacePlaceholders(len(args))+")", args)
}

// ReadWorkspaceMember finds a new member whose ID was not allocated until
// the launch in its own pane.
func ReadWorkspaceMember(ctx context.Context, root home.Root, name string) ([]WorkspaceIdentity, error) {
	return readWorkspaceIdentities(ctx, root, "i.canonical_name=?", []any{core.NormalizeName(name)})
}

// ReadWorkspaceSocket observes active bindings on one exact recorded socket.
func ReadWorkspaceSocket(ctx context.Context, root home.Root, exactSocket string) ([]WorkspaceIdentity, error) {
	return readWorkspaceIdentities(ctx, root, "b.socket_path=?", []any{exactSocket})
}

// ReadWorkspaceBuiltin observes exact active bindings on the built-in host.
func ReadWorkspaceBuiltin(ctx context.Context, root home.Root) ([]WorkspaceIdentity, error) {
	return readWorkspaceIdentities(ctx, root, "b.transport=?", []any{"pty"})
}

// ReadWorkspaceBound observes every bound identity, on whatever host.
func ReadWorkspaceBound(ctx context.Context, root home.Root) ([]WorkspaceIdentity, error) {
	return readWorkspaceIdentities(ctx, root, "b.id IS NOT NULL", nil)
}

type workspaceIdentityRow struct {
	WorkspaceIdentity
	bindingID *core.BindingID
}

// LaunchBegun is the newest launch in a member's present pane.
type LaunchBegun struct {
	Owner     core.ProcessIncarnation
	BegunAtMs uint64
	// Pending says that its agent is not recorded.
	Pending bool
}

// ReadLaunchesBegun answers the newest launch of each bound member that has one.
func ReadLaunchesBegun(ctx context.Context, root home.Root, ids []core.IdentityID) (map[core.IdentityID]LaunchBegun, error) {
	if len(ids) > workspaceIdentityLimit {
		return nil, errWorkspaceIdentityLimit
	}
	launches := make(map[core.IdentityID]LaunchBegun, len(ids))
	err := withCurrentReadOnlyDatabase(ctx, root, "workspace", 0, func(r records) error {
		for _, id := range ids {
			var launch LaunchBegun
			var status string
			err := r.one(`SELECT l.owner_pid,l.owner_start,l.created_at_ms,l.status
				FROM launch_observations l JOIN bindings b ON b.id=l.binding_id WHERE b.identity_id=?
				ORDER BY l.created_at_ms DESC,l.owner_pid DESC,l.owner_start DESC LIMIT 1`, id).
				Scan(&launch.Owner.PID, &launch.Owner.StartIdentity, &launch.BegunAtMs, &status)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			launch.Pending = status == "intent" || status == "pending"
			launches[id] = launch
		}
		return nil
	})
	return launches, err
}

func scanWorkspaceIdentity(row scanner) (workspaceIdentityRow, error) {
	var result workspaceIdentityRow
	var driver *core.DriverName
	var mode *core.ResumeRuntimeMode
	var session *string
	var stale, pending *uint64
	i := &result.Identity
	err := row.Scan(&i.ID, &i.Name, &i.CanonicalName, &i.Lifetime, &i.CreatedAt, &i.UpdatedAt, &i.AutoNamed,
		&result.bindingID, &result.PreferredDriver, &driver, &mode, &session, &stale, &pending, &result.Channel, &result.Headless)
	if err != nil {
		return result, err
	}
	if result.PreferredDriver != nil && !validResumeToken(string(*result.PreferredDriver)) {
		return result, errInvalidResumeRow
	}
	if driver != nil || mode != nil || session != nil {
		if driver == nil || mode == nil || session == nil || !validResumeToken(string(*driver)) ||
			!validResumeToken(string(*mode)) || !validStart(*session) {
			return result, errInvalidResumeRow
		}
		result.Remembered = &core.ResumeSession{
			Driver: *driver, Mode: *mode, ProviderSession: *session, StaleAtMs: stale, PendingAtMs: pending,
		}
	}
	return result, nil
}

func readWorkspaceIdentities(ctx context.Context, root home.Root, predicate string, args []any) ([]WorkspaceIdentity, error) {
	identities := []WorkspaceIdentity{}
	err := withCurrentReadOnlyDatabase(ctx, root, "workspace", 0, func(r records) error {
		query := "SELECT i." + strings.ReplaceAll(identityColumns, ", ", ", i.") + `,b.id,p.preferred_harness,
			p.remembered_harness,p.runtime_mode,p.provider_session_id,p.stale_at_ms,p.resume_pending_at_ms,p.channel,
			EXISTS(SELECT 1 FROM identity_metadata m WHERE m.identity_id=i.id AND m.key=?)
			FROM identities i LEFT JOIN bindings b ON b.identity_id=i.id
			LEFT JOIN identity_session_preferences p ON p.identity_id=i.id
			WHERE i.retired_at_ms IS NULL AND ` + predicate + " LIMIT ?"
		params := append([]any{core.MemberHeadlessKey}, args...)
		rows, err := scanRows(r, query, scanWorkspaceIdentity, append(params, workspaceIdentityLimit+1)...)
		if err != nil {
			return err
		}
		if len(rows) > workspaceIdentityLimit {
			return errWorkspaceIdentityLimit
		}
		bindings, err := workspaceSelectedBindings(r, rows)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.bindingID != nil {
				row.Binding = bindings[*row.bindingID]
			}
			identities = append(identities, row.WorkspaceIdentity)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return identities, nil
}

func workspaceSelectedBindings(r records, identities []workspaceIdentityRow) (map[core.BindingID]*core.Binding, error) {
	args := make([]any, 0, len(identities))
	for _, row := range identities {
		if row.bindingID != nil {
			args = append(args, *row.bindingID)
		}
	}
	if len(args) == 0 {
		return nil, nil
	}
	// The selection and binding evidence share the same read snapshot.
	query := "SELECT " + bindingColumns + activeBindings + " AND b.id IN (" + workspacePlaceholders(len(args)) + ")"
	rows, err := scanRows(r, query, readBinding, args...)
	if err != nil {
		return nil, err
	}
	bindings := make(map[core.BindingID]*core.Binding, len(rows))
	for _, binding := range rows {
		bindings[binding.ID] = binding
	}
	return bindings, nil
}

func workspacePlaceholders(count int) string { return strings.Repeat("?,", count-1) + "?" }
