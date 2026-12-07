package storage

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// errNoCallerSessionStore is native's failed read-only open of a missing
// database: optional discovery refuses at its storage layer.
var errNoCallerSessionStore = errors.New("caller session store is unavailable")

// withCallerSessionPrecheck is native storage/context.rs's read-only,
// zero-wait, current-schema open for optional caller discovery.
func withCallerSessionPrecheck(ctx context.Context, root home.Root, read func(records) error) error {
	opened := false
	err := withCurrentReadOnlyDatabase(ctx, root, "caller session", 0, func(r records) error {
		opened = true
		return read(r)
	})
	if err == nil && !opened {
		return errNoCallerSessionStore
	}
	return err
}

// ObservesProviderSession is native Storage::observes_provider_session: a
// no-effect shortcut, true only when a live identity's remembered session for
// harness is session and its running, proved binding observes the same one.
func ObservesProviderSession(ctx context.Context, root home.Root, harness, session string) (bool, error) {
	var observed bool
	err := withCallerSessionPrecheck(ctx, root, func(r records) error {
		return r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM identity_session_preferences p
			JOIN identities i ON i.id = p.identity_id
			JOIN bindings b ON b.identity_id = p.identity_id
			WHERE i.retired_at_ms IS NULL AND p.remembered_harness = ?
			AND p.provider_session_id = ? AND b.runtime_state = 'running'
			AND b.runtime_pid IS NOT NULL AND b.runtime_start_identity IS NOT NULL
			AND b.observed_provider_session_id = p.provider_session_id)`, harness, session).Scan(&observed)
	})
	return observed, err
}

// PaneLocator is one caller pane coordinate: a host, its pane ID and, for
// tmux, the selected server socket.
type PaneLocator struct {
	Host   string
	Pane   string
	Socket *string
}

// CallerSessionBinding is native Storage::caller_session_binding: the one
// live identity's binding every locator agrees on, else none.
func CallerSessionBinding(ctx context.Context, root home.Root, locators []PaneLocator) (*core.Binding, error) {
	if len(locators) == 0 {
		return nil, nil
	}
	var binding *core.Binding
	err := withCallerSessionPrecheck(ctx, root, func(r records) error {
		var selected *core.IdentityID
		for _, locator := range locators {
			ids, err := scanRows(r, `SELECT b.identity_id FROM bindings b JOIN identities i ON i.id = b.identity_id
				WHERE i.retired_at_ms IS NULL AND b.transport = ? AND b.pane_id = ?
				AND (? IS NULL OR b.socket_path = ?) LIMIT 2`,
				func(row scanner) (core.IdentityID, error) {
					var id core.IdentityID
					return id, row.Scan(&id)
				}, locator.Host, locator.Pane, locator.Socket, locator.Socket)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if selected != nil && *selected != id {
					return nil
				}
				selected = &id
			}
		}
		if selected == nil {
			return nil
		}
		var err error
		binding, err = r.Bindings().FindByIdentity(*selected)
		return err
	})
	return binding, err
}

// CallerSessionHostBindings is native Storage::caller_session_host_bindings:
// the sorted IDs of host's stored bindings whose identity is not retired.
func CallerSessionHostBindings(ctx context.Context, root home.Root, host string) ([]string, error) {
	var ids []string
	err := withCallerSessionPrecheck(ctx, root, func(r records) error {
		var err error
		ids, err = scanRows(r, `SELECT b.id FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.retired_at_ms IS NULL AND b.transport = ? ORDER BY b.id`,
			func(row scanner) (string, error) {
				var id string
				return id, row.Scan(&id)
			}, host)
		return err
	})
	return ids, err
}
