package storage

import (
	"errors"
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type requestRows struct{ records }
type responseRows struct{ records }

const routeColumns = "route_kind, host, server_id, socket_path, server_pid, server_start_time, pane_id, pane_pid"
const attemptRemoteColumns = "remote_ref, remote_target_id, remote_target_name, remote_sender_name"

// Only remote finals need their attempt to supply route evidence. Native
// retention may leave an expired final after that attempt has been reclaimed.
const responseFrom = "request_responses r LEFT JOIN request_attempts a ON a.attempt_id=r.attempt_id AND r.route_kind='remote'"
const responseExists = "(r.route_kind<>'remote' OR a.attempt_id IS NOT NULL)"
const exactResponse = " FROM " + responseFrom + " WHERE r.request_id=?1 AND " + responseExists

type routeRow struct {
	kind                           core.RequestRouteKind
	host                           *string
	id                             *string
	sock                           *string
	pid                            *uint64
	time                           *string
	pane                           *string
	ppid                           *uint64
	remote, targetName, senderName *string
	targetID                       *core.IdentityID
}

func (r *routeRow) targets() []any {
	return []any{&r.kind, &r.host, &r.id, &r.sock, &r.pid, &r.time, &r.pane, &r.ppid,
		&r.remote, &r.targetID, &r.targetName, &r.senderName}
}

func (r routeRow) route(recipient *core.IdentityID) (core.RequestRoute, error) {
	switch r.kind {
	case core.RequestRouteInbox:
		if recipient == nil || *recipient == "" {
			return core.RequestRoute{}, errors.New("stored inbox route has no recipient")
		}
		return core.RequestRoute{Kind: r.kind, Recipient: recipient}, nil
	case core.RequestRoutePane:
		if r.id == nil || r.sock == nil || r.time == nil || r.pane == nil || r.pid == nil || r.ppid == nil ||
			!safeTime(*r.pid) || !safeTime(*r.ppid) {
			return core.RequestRoute{}, errors.New("invalid stored pane route")
		}
		host := "tmux" // Historical rows predate the host column.
		if r.host != nil {
			host = *r.host
		}
		return core.RequestRoute{Kind: r.kind, Pane: &core.RequestEndpoint{
			Server: core.ServerEvidence{Host: host, ID: *r.id, Socket: *r.sock, PID: *r.pid, StartTime: *r.time},
			PaneID: *r.pane, PanePID: *r.ppid,
		}}, nil
	case core.RequestRouteRemote:
		if recipient != nil || r.remote == nil || r.targetName == nil || r.senderName == nil {
			return core.RequestRoute{}, errors.New("invalid stored remote route")
		}
		return core.RequestRoute{Kind: r.kind, Remote: &core.RemoteRequestRoute{
			Remote: *r.remote, TargetID: r.targetID, TargetName: *r.targetName, SenderName: *r.senderName,
		}}, nil
	default:
		return core.RequestRoute{}, fmt.Errorf("unsupported stored request route %q", r.kind)
	}
}

func routeValues(route core.RequestRoute) ([]any, error) {
	switch route.Kind {
	case core.RequestRouteInbox:
		if route.Pane != nil || route.Remote != nil || route.Recipient == nil || *route.Recipient == "" {
			return nil, errors.New("invalid inbox route")
		}
		return []any{route.Kind, nil, nil, nil, nil, nil, nil, nil}, nil
	case core.RequestRoutePane:
		if route.Pane == nil || route.Remote != nil || route.Recipient != nil {
			return nil, errors.New("invalid pane route")
		}
		p := route.Pane
		return []any{route.Kind, p.Server.Host, p.Server.ID, p.Server.Socket, p.Server.PID,
			p.Server.StartTime, p.PaneID, p.PanePID}, nil
	case core.RequestRouteRemote:
		if route.Remote == nil || route.Pane != nil || route.Recipient != nil {
			return nil, errors.New("invalid remote route")
		}
		return []any{route.Kind, nil, nil, nil, nil, nil, nil, nil}, nil
	default:
		return nil, fmt.Errorf("unsupported request route %q", route.Kind)
	}
}

const attemptColumns = `attempt_id, request_id, request_kind, COALESCE(origin, 'unknown'),
	originator_kind, originator_identity_id, recipient_identity_id, room_id, wait_active, status, cadence_reserved,
	prepared_at_ms, sending_at_ms, settled_at_ms, wait_released_at_ms, response_submitted_at_ms,
	expires_at_ms, retention_days, retention_expires_at_ms, withdrawn_at_ms, withdrawal_reason, thread_root_request_id, ` + routeColumns + ", " + attemptRemoteColumns

func readAttempt(row scanner, extra ...any) (*core.RequestAttempt, error) {
	var a core.RequestAttempt
	var route routeRow
	var withdrawnAt *uint64
	var reason *string
	targets := []any{&a.AttemptID, &a.RequestID, &a.Kind, &a.Origin,
		&a.Originator.Kind, &a.Originator.IdentityID, &a.Recipient, &a.RoomID, &a.WaitActive, &a.Status, &a.CadenceReserved,
		&a.PreparedAtMs, &a.SendingAtMs, &a.SettledAtMs, &a.WaitReleasedAtMs, &a.ResponseSubmittedAtMs,
		&a.ExpiresAtMs, &a.RetentionDays, &a.RetentionExpiresAtMs, &withdrawnAt, &reason, &a.ThreadRootRequestID}
	targets = append(targets, route.targets()...)
	if err := row.Scan(append(targets, extra...)...); err != nil {
		return nil, err
	}
	for _, ms := range []uint64{a.PreparedAtMs, a.ExpiresAtMs, a.RetentionDays, a.RetentionExpiresAtMs} {
		if !core.ValidJSSafeInteger(ms) {
			return nil, errors.New("invalid stored attempt timestamp or retention")
		}
	}
	for _, ms := range []*uint64{a.SendingAtMs, a.SettledAtMs, a.WaitReleasedAtMs, a.ResponseSubmittedAtMs, withdrawnAt} {
		if ms != nil && !core.ValidJSSafeInteger(*ms) {
			return nil, errors.New("invalid stored attempt timestamp")
		}
	}
	if withdrawnAt != nil && reason != nil {
		a.Withdrawal = &core.Withdrawal{WithdrawnAtMs: *withdrawnAt, Reason: *reason}
	}
	decoded, err := route.route(a.Recipient)
	if err != nil {
		return nil, err
	}
	a.Route = decoded
	return &a, nil
}

func (r requestRows) FindByID(id core.RequestID) (*core.RequestAttempt, error) {
	return optional(readAttempt(r.one("SELECT "+attemptColumns+" FROM request_attempts WHERE request_id = ?", id)))
}

// The child retains its root ID independently of the root row and prompt lifetimes.
func readRequestThreadRoot(r records, id core.RequestID, now uint64) (*core.RequestThreadRoot, error) {
	var root core.RequestThreadRoot
	err := r.one(`SELECT child.thread_root_request_id, parent.message_text
		FROM request_attempts child
		LEFT JOIN request_attempts parent ON parent.request_id=child.thread_root_request_id
			AND parent.retention_expires_at_ms>?2 AND parent.message_expires_at_ms>?2
			AND parent.message_bytes IS NOT NULL
		WHERE child.request_id=?1 AND child.thread_root_request_id IS NOT NULL`, id, now).
		Scan(&root.RequestID, &root.Text)
	return optional(&root, err)
}

func (r requestRows) FindByAttemptID(id core.AttemptID) (*core.RequestAttempt, error) {
	return optional(readAttempt(r.one("SELECT "+attemptColumns+" FROM request_attempts WHERE attempt_id = ?", id)))
}

func (r requestRows) Insert(a core.RequestAttempt, prompt string) error {
	return r.insert(a, prompt, 0, false, 0)
}

func (r requestRows) insert(a core.RequestAttempt, prompt string, every uint64, injectPreamble bool, originatorRevision uint64) error {
	values, err := routeValues(a.Route)
	if err != nil {
		return err
	}
	if a.Route.Kind == core.RequestRouteInbox && (a.Recipient == nil || *a.Recipient != *a.Route.Recipient) {
		return errors.New("attempt recipient does not match inbox route")
	}
	promptExpires, ok := core.RetentionDeadline(a.PreparedAtMs, a.RetentionDays)
	if !ok {
		return errors.New("invalid original prompt deadline")
	}
	var origin any
	if a.Origin != core.RequestOriginUnknown && a.Origin != "" {
		origin = a.Origin
	}
	var cadenceOwner *core.IdentityID
	var cadenceEvery *uint64
	if every > 0 {
		cadenceOwner, cadenceEvery = a.Recipient, &every
	}
	metadata := []any{a.AttemptID, a.RequestID, a.Kind, origin, a.Originator.Kind, a.Originator.IdentityID, a.Recipient, a.RoomID,
		a.WaitActive, a.Status, a.CadenceReserved, a.PreparedAtMs, a.ExpiresAtMs, a.RetentionDays,
		a.RetentionExpiresAtMs, prompt, len(prompt), promptExpires, cadenceOwner, cadenceEvery, injectPreamble, originatorRevision}
	remote := []any{nil, nil, nil, nil}
	if peer := a.Route.Remote; peer != nil {
		remote = []any{peer.Remote, peer.TargetID, peer.TargetName, peer.SenderName}
	}
	_, err = r.exec(`INSERT INTO request_attempts (
		attempt_id, request_id, request_kind, origin, originator_kind, originator_identity_id, recipient_identity_id, room_id,
		wait_active, status, cadence_reserved, prepared_at_ms, expires_at_ms, retention_days,
		retention_expires_at_ms, message_text, message_bytes, message_expires_at_ms, identity_id,
		preamble_every, inject_preamble, attention_revision, `+routeColumns+`, `+attemptRemoteColumns+`
	) VALUES (?,?,?,?,?,?,?,?, ?,?,?,?,?,?, ?,?,?,?,?,?,?,?, ?,?,?,?,?,?,?,?, ?,?,?,?)`, slices.Concat(metadata, values, remote)...)
	return err
}

func (r requestRows) UpdateState(plan core.AttemptTransition) (bool, error) {
	var refund *core.IdentityID
	if plan.To == core.AttemptDefinitelyFailed {
		err := r.one(`SELECT identity_id FROM request_attempts
			WHERE attempt_id = ? AND status = ? AND cadence_reserved = 1`, plan.AttemptID, plan.From).Scan(&refund)
		if err != nil && !isNoRows(err) {
			return false, err
		}
	}
	result, err := r.exec(`UPDATE request_attempts SET status = ?1, cadence_reserved = ?2,
		sending_at_ms = CASE WHEN ?1 = 'sending' THEN ?3 ELSE sending_at_ms END,
		settled_at_ms = CASE WHEN ?1 IN ('sent', 'queued', 'uncertain', 'definitely_failed') THEN ?3 ELSE settled_at_ms END,
		retention_expires_at_ms = MAX(retention_expires_at_ms, COALESCE(?4, retention_expires_at_ms)),
		wait_released_at_ms = CASE WHEN ?5 AND wait_active = 1 THEN ?3 ELSE wait_released_at_ms END,
		wait_active = CASE WHEN ?5 THEN 0 ELSE wait_active END
		WHERE attempt_id = ?6 AND status = ?7`, plan.To, plan.CadenceReserved, plan.AtMs, plan.RetentionExpiresAtMs,
		plan.ReleaseWait, plan.AttemptID, plan.From)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return false, err
	}
	if err := r.refundPreamble(refund, plan.AtMs); err != nil {
		return false, err
	}
	return true, nil
}

// reservePreamble runs in the same write transaction as the attempt insert.
func (r requestRows) reservePreamble(id core.IdentityID, every, now uint64) (bool, error) {
	var count uint64
	err := r.one(`SELECT reserved_count FROM preamble_counters WHERE identity_id = ?`, id).Scan(&count)
	if err != nil && !isNoRows(err) {
		return false, err
	}
	if count >= core.MaxJSSafeInteger {
		return false, requestFailure("REQUEST_STATE_ERROR", "Preamble cadence counter is exhausted.", 1)
	}
	_, err = r.exec(`INSERT INTO preamble_counters (identity_id, reserved_count, updated_at_ms)
		VALUES (?, ?, ?) ON CONFLICT(identity_id) DO UPDATE SET
			reserved_count = excluded.reserved_count, updated_at_ms = excluded.updated_at_ms`, id, count+1, now)
	return count%every == 0, err
}

func (r requestRows) refundPreamble(id *core.IdentityID, now uint64) error {
	if id == nil {
		return nil
	}
	_, err := r.exec(`INSERT INTO preamble_counters (identity_id, reserved_count, updated_at_ms)
		VALUES (?, 0, ?) ON CONFLICT(identity_id) DO UPDATE SET
			reserved_count = MAX(reserved_count - 1, 0), updated_at_ms = excluded.updated_at_ms`, *id, now)
	return err
}

func (r requestRows) ReleaseWait(id core.AttemptID, nowMs uint64) error {
	_, err := r.exec(`UPDATE request_attempts SET wait_active = 0, wait_released_at_ms = ?
		WHERE attempt_id = ? AND wait_active = 1`, nowMs, id)
	return err
}

func (r responseRows) FindByRequest(id core.RequestID) (*core.FinalResponse, error) {
	row := r.one(`SELECT r.request_id,r.attempt_id,r.body,r.body_bytes,r.submitted_at_ms,r.response_expires_at_ms,
		r.route_recipient_identity_id,r.route_kind,r.host,r.server_id,r.socket_path,r.server_pid,
		r.server_start_time,r.pane_id,r.pane_pid,a.remote_ref,a.remote_target_id,a.remote_target_name,a.remote_sender_name`+exactResponse, id)
	return optional(readFinal(row))
}

func readFinal(row scanner) (*core.FinalResponse, error) {
	var f core.FinalResponse
	var recipient *core.IdentityID
	var route routeRow
	targets := []any{&f.RequestID, &f.AttemptID, &f.Body, &f.BodyBytes, &f.SubmittedAtMs, &f.ResponseExpiresAtMs, &recipient}
	if err := row.Scan(append(targets, route.targets()...)...); err != nil {
		return nil, err
	}
	if !core.ValidJSSafeInteger(f.BodyBytes) || !safeTime(f.SubmittedAtMs) || !core.ValidJSSafeInteger(f.ResponseExpiresAtMs) {
		return nil, errors.New("invalid stored final response metadata")
	}
	decoded, err := route.route(recipient)
	if err != nil {
		return nil, err
	}
	f.Route = decoded
	return &f, nil
}

func (r responseRows) Insert(final core.FinalResponse) error {
	values, err := routeValues(final.Route)
	if err != nil {
		return err
	}
	metadata := []any{final.RequestID, final.AttemptID, final.Body, final.BodyBytes, final.SubmittedAtMs,
		final.ResponseExpiresAtMs, final.Route.Recipient}
	_, err = r.exec(`INSERT INTO request_responses (
		request_id, attempt_id, body, body_bytes, submitted_at_ms, response_expires_at_ms,
		route_recipient_identity_id, `+routeColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		append(metadata, values...)...)
	return err
}
