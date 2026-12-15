package cli

import (
	"database/sql"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// requestAttemptRows is request-state-oracle requestAttempts: the committed
// request attempts, oldest first.
func (w *cliProcessWorld) requestAttemptRows() []map[string]any {
	w.t.Helper()
	return w.rows("SELECT request_id, status, route_kind, wake_state, wait_active FROM request_attempts ORDER BY prepared_at_ms, attempt_id")
}

// windowCaller is the caller moved to a new window of its server running
// cat, so its pane can close while the session stays.
func (w *cliProcessWorld) windowCaller(server *tmuxtest.Server) *cliProcessWorld {
	w.t.Helper()
	caller := *w
	caller.env = maps.Clone(w.env)
	caller.env["TMUX_PANE"] = strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	return &caller
}

// Ported: single JSON command error boundary (cli-errors.e2e).
func TestCLIErrorsProcess(t *testing.T) {
	t.Parallel()
	// Ported: preserves missing target and binding conflict exits without
	// extra output.
	t.Run("missing target and binding conflict", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _ := w.paneCaller()
			caller.preflightError(3, "NAME_NOT_FOUND", "check", "missing")
			caller.outside().preflightError(3, "PANE_NOT_FOUND", "whoami")
			caller.jsonCommand("name", "Receiver")
			caller.preflightError(5, "PANE_ALREADY_BOUND", "name", "Other")
			if got := caller.jsonCommand("whoami"); got["name"] != "Receiver" {
				t.Fatalf("whoami %v", got)
			}
			if rows := w.requestAttemptRows(); len(rows) != 0 {
				t.Fatalf("requests %v", rows)
			}
		})
	})

	// Ported: reports busy storage once and recovers without changing the role.
	t.Run("busy storage", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _ := w.paneCaller()
			caller.jsonCommand("name", "Receiver")
			caller.jsonCommand("role", "set", "Keep this role", "--identity", "Receiver")
			writer, err := sql.Open("sqlite", w.database)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			conn, err := writer.Conn(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(w.ctx, "BEGIN IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			failed := caller.run("role", "set", "Must not replace", "--identity", "Receiver", "--json")
			if _, err := conn.ExecContext(w.ctx, "ROLLBACK"); err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
			w.requireErrorDocument(failed, 1, "ROLE_ERROR")
			if got := w.rows("SELECT content FROM role_profiles"); len(got) != 1 || got[0]["content"] != "Keep this role" {
				t.Fatalf("role rows %v", got)
			}
			if got := caller.jsonCommand("role", "show", "--identity", "Receiver"); field(got, "role.content") != "Keep this role" {
				t.Fatalf("role show %v", got)
			}
		})
	})

	// Ported: does not complete from pane closure and accepts a late public
	// reply.
	t.Run("pane closure and late reply", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.paneCaller()
			caller := base.windowCaller(server)
			pane := caller.env["TMUX_PANE"]
			caller.jsonCommand("name", "Receiver")
			type outcome struct {
				result ports.Bounded
				err    error
			}
			sending := make(chan outcome, 1)
			go func() {
				result, err := caller.start(w.sandbox, nil, nil, "--json", "talk", "Receiver", "pane closure request", "--timeout", "20")
				sending <- outcome{result, err}
			}()
			var attempt map[string]any
			waitForPrivateFake(t, w.ctx, func() (bool, error) {
				rows := w.requestAttemptRows()
				if len(rows) == 1 {
					attempt = rows[0]
				}
				return len(rows) == 1 && attempt["wake_state"] == "sent", nil
			})
			requestID := attempt["request_id"].(string)
			server.Run("kill-pane", "-t", pane)
			requireJSONEqual(t, "attempt after pane closure", w.requestAttemptRows(), []map[string]any{{
				"request_id": requestID, "status": "queued", "route_kind": "inbox", "wake_state": "sent", "wait_active": int64(1)}})
			outside := caller.outside()
			detail := outside.jsonCommand("x", "show", requestID, "--incoming", "--identity", "Receiver")
			body := filepath.Join(w.sandbox, "late-response.txt")
			writeFixture(t, body, "late response after pane closure")
			outside.jsonCommand("reply", requestID, "--receipt", field(detail, "exchange.reply.receipt").(string), "--file", body)
			sent := <-sending
			if sent.err != nil || sent.result.ExitCode != 0 || len(sent.result.Stderr) != 0 {
				t.Fatalf("talk %+v stdout %q stderr %q (%v)", sent.result, sent.result.Stdout, sent.result.Stderr, sent.err)
			}
			requireSubset(t, w.documentOf(sent.result, nil), map[string]any{"status": "completed", "requestId": requestID,
				"response": "late response after pane closure"})
			requireJSONEqual(t, "attempt after reply", w.requestAttemptRows(), []map[string]any{{
				"request_id": requestID, "status": "queued", "route_kind": "inbox", "wake_state": "sent", "wait_active": int64(0)}})
		})
	})
}

// requireErrorDocument is cli-errors.e2e expectError: exit status, empty
// stderr and exactly one JSON error document with a message.
func (w *cliProcessWorld) requireErrorDocument(result ports.Bounded, status int, code string) {
	w.t.Helper()
	doc := w.documentOf(result, nil)
	if result.ExitCode != status || len(result.Stderr) != 0 || field(doc, "error.code") != code || field(doc, "error.message") == "" {
		w.t.Fatalf("want exit %d %s, got %+v stdout %q stderr %q", status, code, result, result.Stdout, result.Stderr)
	}
}
