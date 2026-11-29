package storage

import (
	"context"
	"errors"
	"math"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const callerContextWaitMs = 100
const callerContextRoleLimit = 500

// ReadCallerContext mirrors native context_by_pane and projects only fields
// rendered by the command. It does not establish live host authority.
func ReadCallerContext(ctx context.Context, root home.Root, endpoint core.EndpointKey, nowMs uint64) (*core.CallerContextSnapshot, error) {
	var snapshot *core.CallerContextSnapshot
	err := withCurrentReadOnlyDatabase(ctx, root, "caller context", callerContextWaitMs, func(r records) error {
		bindings, err := scanRows(r, "SELECT "+bindingColumns+activeBindings+
			" AND b.transport=? AND b.server_id=? AND b.pane_id=? LIMIT 2", readBinding,
			endpoint.Host, endpoint.ServerID, endpoint.PaneID)
		if err != nil || len(bindings) != 1 {
			return err
		}
		binding := bindings[0]
		identity, err := r.Identities().FindByID(binding.IdentityID)
		if err != nil || identity == nil {
			return err
		}
		next := &core.CallerContextSnapshot{Identity: *identity, Binding: *binding}
		next.Role, next.RoleTruncated, err = callerContextRole(r, identity.ID)
		if err != nil {
			return err
		}
		if err := callerContextCounts(r, identity.ID, nowMs, next); err != nil {
			return err
		}
		snapshot = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func callerContextRole(r records, identity core.IdentityID) (*string, bool, error) {
	var role string
	err := r.one("SELECT content FROM role_profiles WHERE identity_id=?", identity).Scan(&role)
	if isNoRows(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !utf8.ValidString(role) {
		return nil, false, errors.New("invalid context role text")
	}
	var scalars int
	for offset := range role {
		if scalars == callerContextRoleLimit {
			return new(role[:offset]), true, nil
		}
		scalars++
	}
	return &role, false, nil
}

func callerContextCounts(r records, id core.IdentityID, nowMs uint64, out *core.CallerContextSnapshot) error {
	if nowMs > math.MaxInt64 {
		return errors.New("context retention cutoff out of range")
	}
	// Match native context.rs::requests. Only counts cross the snapshot,
	// and a missing bulk acknowledgment row has a watermark of zero.
	return r.one(`SELECT
		(SELECT COUNT(*) FROM request_attempts a WHERE a.retention_expires_at_ms>?2
			AND a.originator_identity_id=?1
			AND a.attention_acknowledged_revision<a.attention_revision
			AND COALESCE((SELECT acknowledged_through FROM request_attention_identities
				WHERE identity_id=?1),0)<a.attention_revision),
		(SELECT COUNT(*) FROM request_attempts a WHERE a.retention_expires_at_ms>?2
			AND a.recipient_identity_id=?1 AND a.route_kind='inbox' AND a.status='queued'
			AND a.recipient_attention_acknowledged_revision<a.recipient_attention_revision
			AND COALESCE((SELECT acknowledged_through FROM request_recipient_attention_identities
				WHERE identity_id=?1),0)<a.recipient_attention_revision)`,
		id, int64(nowMs)).Scan(&out.Originated, &out.Incoming)
}
