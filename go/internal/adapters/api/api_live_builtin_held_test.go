package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative is the CLI-14
// row for an unmanaged built-in member: `tmt run --host pty -- Worker sh`
// starts Worker's shell on the built-in host with no provider. Held
// Digest work for Worker (a non-owner dispatch, marked due) stays held on
// `check --capture-only`; a plain `check` runs native digest.rs flush,
// whose ordinary fallback (a recipient that cannot report idle) needs only
// delivery readiness. The rows record each check, the checklist history and
// whether the held message reached the member's screen, on both runtimes.
func TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	const message = "tmt-held-builtin-item"
	answers := map[string][]string{}
	// The parent logs each arm's change cursor per step: a passing
	// subtest's own logs are not printed.
	cursors := map[string][]string{}
	defer func() {
		for name, steps := range cursors {
			t.Logf("%s change cursor: %s", name, strings.Join(steps, " "))
		}
	}()
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals, ids []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			for _, id := range liveUUID.FindAllString(text, -1) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			for i, id := range ids {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<id-%d>", i+1))
			}
			// The member's built-in pane, its process ids and start tokens
			// differ per launch.
			text = builtInPane.ReplaceAllString(text, "<pty-pane>")
			text = livePID.ReplaceAllString(text, `"$1":0`)
			text = liveStart.ReplaceAllString(text, `"$1":"<start>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		// cursor logs the state's change cursor after each step (not a
		// compared row): run 47668033796 had Go's history 3 sequences ahead.
		cursor := func(step string) {
			db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(w.root, w.rt.database)))
			if err != nil {
				return
			}
			defer db.Close()
			var value int64
			_ = db.QueryRowContext(w.ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&value)
			cursors[w.rt.name] = append(cursors[w.rt.name], fmt.Sprintf("%s=%d", step, value))
		}
		cursor("world")
		record := func(label string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s -> %d %s", label, status, normalize(answer)))
			cursor(label)
		}
		as := func(identity, operation string, input any) (int, string) {
			t.Helper()
			envelope := map[string]any{"version": 1, "operation": operation, "input": input}
			if identity != "" {
				envelope["identity"] = identity
			}
			data, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			res := w.run(w.outside, data, "api")
			return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
		}
		call := func(label, identity, operation string, input any) {
			t.Helper()
			status, answer := as(identity, operation, input)
			record(label, status, answer)
		}
		cli := func(args ...string) (int, string) {
			res := w.run(w.outside, nil, args...)
			return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + strings.TrimSpace(string(res.Stderr))
		}

		// Worker starts on the built-in host the native way, a plain shell
		// from run --host pty, which binds Worker with no provider. An
		// auxiliary terminal's shell is not a caller pane on either runtime
		// (run 47657265044: name refused PANE_NOT_FOUND on both).
		worker := struct{ ID string }{w.startBuiltInMember("Worker", "sh")}
		cursor("run --host pty")
		read := func() string {
			_, out := cli("check", "Worker", "--lines", "20", "--capture-only", "--json")
			return out
		}
		status, listed := cli("ls", "Worker", "--json")
		record("ls Worker", status, listed)
		lead := w.run(w.outside, nil, "identity", "create", "Lead", "--json")
		var owner struct{ Identity struct{ ID string } }
		if lead.ExitCode != 0 || json.Unmarshal(lead.Stdout, &owner) != nil || owner.Identity.ID == "" {
			t.Fatalf("%s identity create Lead = %d %s", w.rt.name, lead.ExitCode, lead.Stdout)
		}
		until := time.Now().Add(time.Minute).UnixMilli()
		call("policy", "", "digest.policy.set", map[string]any{"identityId": worker.ID, "ownerIdentityId": owner.Identity.ID,
			"setterIdentityId": owner.Identity.ID, "expectedRevision": 0, "untilMs": until})
		call("dispatch", w.memberID, "dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker.ID}, "message": message})
		call("due", "", "digest.checklist.dueNow", map[string]any{"identityId": worker.ID})
		history := func(label string) {
			call(label+" history", "", "digest.checklist.history", map[string]any{"identityId": worker.ID})
		}
		status, out := cli("check", "Worker", "--lines", "1", "--capture-only", "--json")
		record("check capture-only", status, out)
		history("capture-only")
		status, out = cli("check", "Worker", "--lines", "1", "--json")
		record("check", status, out)
		history("check")
		// Delivery types into the member's shell; the screen shows it or not.
		shown := false
		until2 := time.Now().Add(3 * time.Second)
		for !shown && time.Now().Before(until2) {
			shown = strings.Contains(read(), message)
			time.Sleep(50 * time.Millisecond)
		}
		got = append(got, fmt.Sprintf("screen shows the held message: %t", shown))
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		if len(native) != len(answers["go"]) {
			t.Fatalf("row counts differ: go %d, native %d\nnative: %q", len(answers["go"]), len(native), native)
		}
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("unmanaged built-in held check differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// startBuiltInMember runs `run --host pty -- name program...` outside any
// host and returns the bound identity. Keep the original terminal evidence:
// the caller can unbind or rename the member before cleanup.
func (w *liveAPIWorld) startBuiltInMember(name string, program ...string) string {
	w.t.Helper()
	t := w.t
	query := func(statement string, dest ...any) bool {
		db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(w.root, w.rt.database)))
		if err != nil {
			return false
		}
		defer db.Close()
		return db.QueryRowContext(w.ctx, statement, strings.ToLower(name)).Scan(dest...) == nil
	}
	const bound = `SELECT b.server_pid, b.server_start_time, b.socket_path, b.transport, b.pane_id,
		b.launch_owner_pid, b.runtime_pid, i.id FROM bindings b JOIN identities i ON i.id = b.identity_id WHERE i.canonical_name = ?`
	var member core.Binding
	var launcher, child int
	var id string
	tracked := map[int]sys.ProcessStart{}
	t.Cleanup(func() {
		trackDescendants(t, w.outside, tracked)
		// SIGTERM to the supervisor bypasses its hangup and reap. Ask
		// that same supervisor to close while it still owns the terminal.
		deadline := time.Now().Add(5 * time.Second)
		ctx, cancel := context.WithDeadline(context.WithoutCancel(w.ctx), deadline)
		defer cancel()
		if err := pty.CloseRemovedMember(ctx, home.Root{Dir: w.root}, member); err != nil {
			t.Errorf("close built-in supervisor %d: %v", member.Server.PID, err)
		}
		endOwnedProcessesUntil(t, w.rt.name+" built-in member", tracked, deadline)
	})
	started := w.run(w.outside, nil, append([]string{"run", "--host", "pty", "--", name}, program...)...)
	server := &member.Server
	if !query(bound, &server.PID, &server.StartTime, &server.Socket, &server.Host, &member.PaneID,
		&launcher, &child, &id) || server.PID == 0 || id == "" {
		t.Fatalf("%s run --host pty -- %s %v = %d %s %s", w.rt.name, name, program, started.ExitCode, started.Stdout, started.Stderr)
	}
	supervisor := int(server.PID)
	t.Logf("built-in member supervisor=%d launcher=%d child=%d", supervisor, launcher, child)
	pids := []int{supervisor, launcher, child}
	starts, ok := sys.ReadProcessStarts(w.ctx, pids)
	if !ok || len(starts) != len(pids) || starts[1].Parent != supervisor || starts[2].Parent != launcher {
		t.Fatalf("cannot verify built-in process tree %v: %+v", pids, starts)
	}
	for i, pid := range pids {
		tracked[pid] = starts[i]
	}
	trackDescendants(t, w.outside, tracked)
	if started.ExitCode != 0 {
		t.Fatalf("%s run --host pty -- %s %v = %d %s %s", w.rt.name, name, program, started.ExitCode, started.Stdout, started.Stderr)
	}
	return id
}

var (
	builtInPane = regexp.MustCompile(`pty_[0-9a-f]{32}`)
	livePID     = regexp.MustCompile(`"([a-zA-Z]*[pP]id)":\d+`)
	liveStart   = regexp.MustCompile(`"([a-zA-Z]*[sS]tart)":"[^"]*"`)
)
