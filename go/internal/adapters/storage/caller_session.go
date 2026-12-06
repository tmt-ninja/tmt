package storage

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// CallerLocator is one pane locator from the caller's environment (native
// host.rs CallerEnvironment::pane_locators): a host, its pane ID and, for
// tmux, the selected server socket when one is known.
type CallerLocator struct {
	Host   string
	Pane   string
	Socket *string
}

// errCallerSessionStore is a missing or unreadable store: optional
// discovery proves nothing from it (native opens read-only and fails).
var errCallerSessionStore = errors.New("caller session store is unavailable")

// withCallerSessionRead is native's read-only, zero-wait, current-schema
// open for optional caller discovery. A missing database is an error, as a
// read-only open of a missing file is in native.
func withCallerSessionRead(ctx context.Context, root home.Root, use string, read func(records) error) error {
	called := false
	err := withCurrentReadOnlyDatabase(ctx, root, use, 0, func(r records) error {
		called = true
		return read(r)
	})
	if err == nil && !called {
		return errCallerSessionStore
	}
	return err
}

// ObservesProviderSession is native storage/context.rs
// observes_provider_session: a no-effect shortcut, never binding or delivery
// authority. Only a running binding whose observed session agrees with the
// remembered one for harness skips rediscovery.
func ObservesProviderSession(ctx context.Context, root home.Root, harness core.DriverName, session string) (bool, error) {
	var observed bool
	err := withCallerSessionRead(ctx, root, "remembered session", func(r records) error {
		return r.one(`SELECT EXISTS(SELECT 1 FROM identity_session_preferences p
			JOIN identities i ON i.id = p.identity_id
			JOIN bindings b ON b.identity_id = p.identity_id
			WHERE i.retired_at_ms IS NULL AND p.remembered_harness = ?1
			AND p.provider_session_id = ?2 AND b.runtime_state = 'running'
			AND b.runtime_pid IS NOT NULL AND b.runtime_start_identity IS NOT NULL
			AND b.observed_provider_session_id = p.provider_session_id)`, harness, session).Scan(&observed)
	})
	return observed, err
}

// CallerSessionBinding is native caller_session_binding: suppression-only
// selection of the one non-retired identity bound at the caller's pane
// locators. Environment locators and stored rows grant no admission; no
// locator, no row or two identities select nothing.
func CallerSessionBinding(ctx context.Context, root home.Root, locators []CallerLocator) (*core.Binding, error) {
	if len(locators) == 0 {
		return nil, nil
	}
	var selected *core.Binding
	err := withCallerSessionRead(ctx, root, "caller binding precheck", func(r records) error {
		var id core.IdentityID
		for _, locator := range locators {
			rows, err := r.query(`SELECT b.identity_id FROM bindings b JOIN identities i ON i.id = b.identity_id
				WHERE i.retired_at_ms IS NULL AND b.transport = ?1 AND b.pane_id = ?2
				AND (?3 IS NULL OR b.socket_path = ?3) LIMIT 2`, locator.Host, locator.Pane, locator.Socket)
			if err != nil {
				return err
			}
			for rows.Next() {
				var row core.IdentityID
				if err := rows.Scan(&row); err != nil {
					_ = rows.Close()
					return err
				}
				if id != "" && id != row {
					_ = rows.Close()
					return nil
				}
				id = row
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if id == "" {
			return nil
		}
		binding, err := r.Bindings().FindByIdentity(id)
		if err == nil {
			selected = binding
		}
		return err
	})
	return selected, err
}

// CallerSessionHostBindings is native caller_session_host_bindings:
// scheduling only, for an external caller with no pane locator. It lists
// the sorted IDs of host's stored bindings whose identity is not retired.
func CallerSessionHostBindings(ctx context.Context, root home.Root, host string) ([]core.BindingID, error) {
	var ids []core.BindingID
	err := withCallerSessionRead(ctx, root, "caller host precheck", func(r records) error {
		rows, err := r.query(`SELECT b.id FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.retired_at_ms IS NULL AND b.transport = ?1 ORDER BY b.id`, host)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id core.BindingID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}
