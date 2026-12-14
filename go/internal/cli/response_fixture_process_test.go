package cli

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"time"
)

// The retained-response fixture of typescript/test/native/response-fixture.ts:
// one request attempt seeded through SQL for a fixed endpoint, with receipts
// derived independently of the production codecs.

const maxResponseBytes = 1_048_576

type responseEndpoint struct {
	ServerID        string `json:"serverId"`
	SocketPath      string `json:"socketPath"`
	ServerPid       int64  `json:"serverPid"`
	ServerStartTime string `json:"serverStartTime"`
	PaneID          string `json:"paneId"`
	PanePid         int64  `json:"panePid"`
}

var responseServer = responseEndpoint{
	ServerID: "native-response-server", SocketPath: "/tmp/native-response.sock", ServerPid: 1234,
	ServerStartTime: "native-response-start", PaneID: "%1", PanePid: 5678,
}

const dayMs = int64(86_400_000)

type seededResponse struct {
	requestID, attemptID string
	preparedAtMs         int64
	v1Receipt, compact   string
}

type seedOptions struct {
	nowMs    int64
	prepared bool // status 'prepared' rather than 'sent'
	expired  bool
}

// compactReceipt is the v2 receipt: the first 16 bytes of SHA-256 over the
// tag and length-prefixed fields, base64url without padding.
func compactReceipt(requestID, attemptID string, endpoint responseEndpoint) string {
	data := []byte("tmt/reply-receipt/v2\x00")
	appendString := func(value string) {
		data = binary.BigEndian.AppendUint64(data, uint64(len(value)))
		data = append(data, value...)
	}
	appendString(requestID)
	appendString(attemptID)
	appendString(endpoint.ServerID)
	appendString(endpoint.SocketPath)
	data = binary.BigEndian.AppendUint64(data, uint64(endpoint.ServerPid))
	appendString(endpoint.ServerStartTime)
	appendString(endpoint.PaneID)
	data = binary.BigEndian.AppendUint64(data, uint64(endpoint.PanePid))
	sum := sha256.Sum256(data)
	return "v2_" + base64.RawURLEncoding.EncodeToString(sum[:16])
}

// v1Receipt is the installed TypeScript receipt envelope.
func v1Receipt(requestID, attemptID string, endpoint responseEndpoint) string {
	data, _ := json.Marshal(struct {
		Version   int              `json:"version"`
		RequestID string           `json:"requestId"`
		AttemptID string           `json:"attemptId"`
		Endpoint  responseEndpoint `json:"endpoint"`
	}{1, requestID, attemptID, endpoint})
	return base64.RawURLEncoding.EncodeToString(data)
}

func sqlText(value string) string {
	return "'" + value + "'"
}

func sqlInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

func (w *cliProcessWorld) seedResponse(requestID string, options seedOptions) seededResponse {
	w.t.Helper()
	now := options.nowMs
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	// The service rejects an expired attempt only after the frozen seven-day
	// acceptance window, so an expired row moves its timestamps further back.
	prepared := now
	if options.expired {
		prepared = now - 8*dayMs
	}
	expires := prepared + 60*60*1000
	if options.expired {
		expires = prepared - 1
	}
	retention := now + 7*dayMs
	status, wait, sending, settled := "sent", int64(0), sqlInt(prepared+1), sqlInt(prepared+2)
	if options.prepared {
		status, wait, sending, settled = "prepared", 1, "NULL", "NULL"
	}
	attemptID := "attempt-" + requestID
	message := "prompt for " + requestID
	s := responseServer
	w.mutate(`INSERT INTO request_attempts (
		attempt_id, request_id, nonce, identity_id, server_id, socket_path,
		server_pid, server_start_time, pane_id, pane_pid, wait_active, status,
		preamble_every, inject_preamble, cadence_reserved, prepared_at_ms,
		sending_at_ms, settled_at_ms, wait_released_at_ms, response_submitted_at_ms,
		expires_at_ms, retention_days, retention_expires_at_ms, originator_kind,
		originator_identity_id, recipient_identity_id, message_text, message_bytes,
		message_expires_at_ms, attention_revision, attention_acknowledged_revision
	) VALUES (` + sqlText(attemptID) + `, ` + sqlText(requestID) + `, ` + sqlText("nonce-"+requestID) + `, NULL, ` +
		sqlText(s.ServerID) + `, ` + sqlText(s.SocketPath) + `, ` + sqlInt(s.ServerPid) + `, ` + sqlText(s.ServerStartTime) + `, ` +
		sqlText(s.PaneID) + `, ` + sqlInt(s.PanePid) + `, ` + sqlInt(wait) + `, ` + sqlText(status) + `, NULL, 0, 0, ` +
		sqlInt(prepared) + `, ` + sending + `, ` + settled + `, NULL, NULL, ` + sqlInt(expires) + `, 7, ` + sqlInt(retention) +
		`, 'unknown', NULL, NULL, ` + sqlText(message) + `, ` + sqlInt(int64(len(message))) + `, ` + sqlInt(retention) + `, 0, 0)`)
	return seededResponse{requestID: requestID, attemptID: attemptID, preparedAtMs: prepared,
		v1Receipt: v1Receipt(requestID, attemptID, responseServer), compact: compactReceipt(requestID, attemptID, responseServer)}
}

type responseRows struct {
	attempt, response []map[string]any
}

func (w *cliProcessWorld) responseSnapshot(requestID string) responseRows {
	w.t.Helper()
	return responseRows{
		attempt: w.rows(`SELECT request_id, attempt_id, status, wait_active, preamble_every,
			inject_preamble, cadence_reserved, prepared_at_ms, sending_at_ms,
			settled_at_ms, wait_released_at_ms, response_submitted_at_ms,
			expires_at_ms, retention_days, retention_expires_at_ms,
			attention_revision, attention_acknowledged_revision,
			message_text, message_bytes, message_expires_at_ms
			FROM request_attempts WHERE request_id = ` + sqlText(requestID)),
		response: w.rows(`SELECT request_id, attempt_id, body, body_bytes, submitted_at_ms,
			response_expires_at_ms FROM request_responses WHERE request_id = ` + sqlText(requestID)),
	}
}

// attentionFixture seeds a response whose attention belongs to owner.
func (w *cliProcessWorld) attentionFixture(owner, requestID string) seededResponse {
	w.t.Helper()
	seeded := w.seedResponse(requestID, seedOptions{})
	w.mutate("INSERT INTO request_attention_identities (identity_id, latest_revision, acknowledged_through) VALUES ("+sqlText(owner)+", 1, 0)",
		"UPDATE request_attempts SET originator_kind = 'explicit', originator_identity_id = "+sqlText(owner)+", attention_revision = 1 WHERE request_id = "+sqlText(requestID))
	return seeded
}
