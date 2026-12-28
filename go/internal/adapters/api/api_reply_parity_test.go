//go:build darwin || linux

package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// TestAPIRepliedRequestAnswersMatchNativeBytes pairs the request answers
// that need a real reply: a talk delivered into the live member's pane,
// the member's `tmt reply` with the exact receipt it was given (read from
// the delivered text, never retyped), then requests.list, requests.show
// and responses.recent from outside. Only ids, times and the state root
// are normalized.
func TestAPIRepliedRequestAnswersMatchNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	receiptLine := regexp.MustCompile(`reply (\S+) --receipt (\S+)`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		var ids []string
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			for _, id := range uuid.FindAllString(text, -1) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			for i, id := range ids {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<id-%d>", i+1))
			}
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(label string, res string) { got = append(got, label+" -> "+normalize(res)) }
		// The member's pane keeps every delivered byte in a file instead of
		// running it as shell input.
		delivered := filepath.Join(w.sandbox, "delivered")
		w.server.Run("send-keys", "-t", w.pane, "-l", "exec cat > "+delivered)
		w.server.Run("send-keys", "-t", w.pane, "Enter")
		waitFor := func(label string, ready func() bool) {
			t.Helper()
			deadline := time.Now().Add(20 * time.Second)
			for !ready() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: timed out waiting for %s", w.rt.name, label)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		waitFor("the pane's cat", func() bool {
			return strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_current_command}")) == "cat"
		})
		asker := w.run(w.outside, nil, "identity", "create", "Asker", "--json")
		askerID := uuid.FindString(string(asker.Stdout))
		if asker.ExitCode != 0 || askerID == "" {
			t.Fatalf("identity create = %d %s %s", asker.ExitCode, asker.Stdout, asker.Stderr)
		}
		talk := w.run(w.outside, nil, "talk", "Peer", "Which branch is green?", "--detach", "--identity", "Asker")
		got = append(got, fmt.Sprintf("talk -> %d %s|%s", talk.ExitCode, normalize(string(talk.Stdout)), normalize(string(talk.Stderr))))
		var match []string
		waitFor("the delivered reply line", func() bool {
			body, _ := os.ReadFile(delivered)
			match = receiptLine.FindStringSubmatch(string(body))
			return match != nil
		})
		reply := w.run(w.inPane, nil, "reply", match[1], "--receipt", match[2], "--message", "main is green")
		got = append(got, fmt.Sprintf("reply -> %d %s|%s", reply.ExitCode, normalize(string(reply.Stdout)), normalize(string(reply.Stderr))))
		for _, view := range []struct{ label, input string }{
			{"requests.list recipient", `{"recipientId":"` + w.memberID + `"}`},
			{"requests.list results", `{"originatorId":"` + askerID + `","view":"results"}`},
			{"requests.list answers", `{"originatorId":"` + askerID + `","view":"answers"}`},
			{"requests.list conversation", `{"memberId":"` + w.memberID + `","view":"conversation"}`},
		} {
			_, answer := w.api("requests.list", view.input)
			record(view.label, answer)
		}
		_, show := w.api("requests.show", `{"requestId":"`+match[1]+`"}`)
		record("requests.show", show)
		_, recent := w.api("responses.recent", `{"identityId":"`+w.memberID+`"}`)
		record("responses.recent", recent)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("replied request answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// catMemberPane makes the live member Peer's pane keep every delivered byte
// in a file (exec cat), so nothing typed is run, and waits, bounded, until
// cat runs. It returns the file.
func catMemberPane(t *testing.T, w *liveAPIWorld) string {
	t.Helper()
	return startMemberPaneReceiver(t, w, "exec cat")
}

func startMemberPaneReceiver(t *testing.T, w *liveAPIWorld, command string) string {
	t.Helper()
	delivered := filepath.Join(w.sandbox, "delivered")
	w.server.Run("send-keys", "-t", w.pane, "-l", command+" > "+core.CommandWord(delivered))
	w.server.Run("send-keys", "-t", w.pane, "Enter")
	for deadline := time.Now().Add(20 * time.Second); strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane,
		"#{pane_current_command}")) != "cat"; time.Sleep(25 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: the pane never ran cat", w.rt.name)
		}
	}
	return delivered
}

// digestLiveWorld holds the request while Peer is unbound, then returns the
// same saved identity to its private pane. Both runtimes bypass incoming
// holds for a bound unmanaged pane, even when a policy has been set.
func digestLiveWorld(t *testing.T, w *liveAPIWorld, message string) (string, func(label, operation, input, identity string) (int, string)) {
	t.Helper()
	call := dueLiveWorld(t, w, message)
	return catMemberPane(t, w), call
}

func dueLiveWorld(t *testing.T, w *liveAPIWorld, message string) func(label, operation, input, identity string) (int, string) {
	t.Helper()
	bindPeer := func() {
		t.Helper()
		res := w.run(w.inPane, nil, "name", "Peer", "--save", "--json")
		var bound struct{ ID string }
		if err := json.Unmarshal(res.Stdout, &bound); res.ExitCode != 0 || err != nil || bound.ID != w.memberID {
			t.Fatalf("bind saved Peer without replacing its identity: %d %s %s (%v)", res.ExitCode, res.Stdout, res.Stderr, err)
		}
	}
	bindPeer()
	if res := w.run(w.inPane, nil, "unbind", "--json"); res.ExitCode != 0 {
		t.Fatalf("unbind saved Peer: %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
	}
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	ids := map[string]string{}
	for _, name := range []string{"Sender", "Lead"} {
		created := w.run(w.outside, nil, "identity", "create", name, "--json")
		if ids[name] = uuid.FindString(string(created.Stdout)); created.ExitCode != 0 || ids[name] == "" {
			t.Fatalf("identity create %s = %d %s %s", name, created.ExitCode, created.Stdout, created.Stderr)
		}
	}
	call := func(label, operation, input, identity string) (int, string) {
		envelope := `{"version":1,"operation":"` + operation + `","input":` + input
		if identity != "" {
			envelope += `,"identity":"` + identity + `"`
		}
		res := w.run(w.outside, []byte(envelope+"}"), "api")
		return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
	}
	for _, step := range []struct{ operation, input, identity string }{
		{"digest.policy.set", fmt.Sprintf(`{"identityId":%q,"ownerIdentityId":%q,"setterIdentityId":%q,"expectedRevision":0,"untilMs":%d}`,
			w.memberID, ids["Lead"], ids["Lead"], time.Now().UnixMilli()+3_600_000), ""},
		{"dispatch.create", fmt.Sprintf(`{"operationId":"77777777-7777-4777-8777-777777777777","recipientIds":[%q],"message":%q}`,
			w.memberID, message), "Sender"},
	} {
		if status, answer := call("", step.operation, step.input, step.identity); status != 0 {
			t.Fatalf("%s %s = %d %s", w.rt.name, step.operation, status, answer)
		}
	}
	status, dueAnswer := call("", "digest.checklist.dueNow", fmt.Sprintf(`{"identityId":%q}`, w.memberID), "")
	body, stderr, _ := strings.Cut(dueAnswer, "|")
	var due struct{ HeldCount, ThroughSequence uint64 }
	if err := json.Unmarshal([]byte(body), &due); status != 0 || err != nil || stderr != "" || due.HeldCount != 1 || due.ThroughSequence == 0 {
		t.Fatalf("%s expected one held request made due: %d %s (%v)", w.rt.name, status, dueAnswer, err)
	}
	bindPeer()
	return call
}

// deliveredText waits, bounded, for the pane's file to hold text when the
// answer reports a delivery, and returns what Peer received: whether the
// message arrived and whether a reply command with a receipt came with it.
// Known limit, the same for both runtimes: after an answer that reports no
// delivery the file is read once without waiting, so a runtime that typed
// despite answering not_idle could still show received=false.
func deliveredText(t *testing.T, path, message string, delivering bool) string {
	t.Helper()
	if !delivering {
		body, _ := os.ReadFile(path)
		return fmt.Sprintf("received=%t", len(body) != 0)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		body, _ := os.ReadFile(path)
		if strings.Contains(string(body), message) || time.Now().After(deadline) {
			text := string(body)
			return fmt.Sprintf("received=%t message=%t receipt=%t", len(body) != 0, strings.Contains(text, message),
				regexp.MustCompile(`--receipt \S+`).MatchString(text))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// TestAPIChecklistFlushLiveMatchesNativeBytes pairs ordinary fallback for
// keyless tmux bindings and the installed-hook control. Only the private
// root, identity IDs and times are normalized.
func TestAPIChecklistFlushLiveMatchesNativeBytes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		preferred core.DriverName
		wantHeld  bool
	}{
		{name: "unmanaged"},
		{name: "basic Gemini", preferred: core.DriverGemini},
		{name: "ownerless Pi", preferred: "pi"},
		{name: "installed Claude", preferred: core.DriverClaude, wantHeld: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers := map[string][]string{}
			forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
				answers[w.rt.name] = verifyKeylessLiveFlush(t, w, tc.preferred, tc.wantHeld)
			})
			if native, ok := answers["native"]; ok && !slices.Equal(answers["go"], native) {
				t.Errorf("live flush differs\nGo:   %v\nRust: %v", answers["go"], native)
			}
		})
	}
}

func verifyKeylessLiveFlush(t *testing.T, w *liveAPIWorld, preferred core.DriverName, wantHeld bool) []string {
	t.Helper()
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	const message = "Held for the live flush"
	delivered, call := digestLiveWorld(t, w, message)
	db, err := sql.Open("sqlite", filepath.Join(w.root, w.rt.database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if preferred != "" {
		if _, err := db.ExecContext(w.ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness)
			VALUES (?,?)`, w.memberID, preferred); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, busy := range []bool{false, true} {
		status, answer := call("", "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":%t}`, w.memberID, busy), "")
		want := "delivered"
		if wantHeld {
			want = "not_idle"
		} else if busy {
			want = "nothing_due"
		}
		if status != 0 || !strings.Contains(answer, `"state":"`+want+`"`) {
			t.Fatalf("%s flush whenBusy=%t: %d %s, want %s", w.rt.name, busy, status, answer, want)
		}
		text := strings.NewReplacer(w.root, "<root>", w.memberID, "<member>").Replace(answer)
		text = clock.ReplaceAllString(uuid.ReplaceAllString(text, "<id>"), `$1:0`)
		if want == "delivered" {
			if pane := deliveredText(t, delivered, message, true); pane != "received=true message=true receipt=true" {
				t.Fatalf("%s did not deliver one replyable checklist: %s", w.rt.name, pane)
			}
		}
		got = append(got, fmt.Sprintf("flush whenBusy=%t -> %d %s", busy, status, text))
	}
	var claims, held int
	if err := db.QueryRowContext(w.ctx, `SELECT
		(SELECT count(*) FROM focus_checklists WHERE identity_id=?1),
		(SELECT count(*) FROM focus_items WHERE identity_id=?1 AND checklist_id IS NULL)`, w.memberID).
		Scan(&claims, &held); err != nil {
		t.Fatal(err)
	}
	// Wait for a private sentinel after both calls so the receiver has
	// consumed any earlier input before testing for an empty delivery.
	const sentinel = "private receiver barrier"
	w.server.Run("send-keys", "-t", w.pane, "-l", sentinel)
	w.server.Run("send-keys", "-t", w.pane, "Enter")
	if received := deliveredText(t, delivered, sentinel, true); !strings.Contains(received, "message=true") {
		t.Fatalf("%s did not consume the receiver barrier: %s", w.rt.name, received)
	}
	body, err := os.ReadFile(delivered)
	if err != nil {
		t.Fatal(err)
	}
	if wantHeld {
		if claims != 0 || held != 1 || strings.TrimSpace(string(body)) != sentinel {
			t.Fatalf("%s changed the held checklist: claims=%d held=%d input=%q", w.rt.name, claims, held, body)
		}
	} else if claims != 1 || held != 0 || strings.Count(string(body), message) != 1 {
		t.Fatalf("%s did not claim and deliver exactly once: claims=%d held=%d input=%q", w.rt.name, claims, held, body)
	}
	return got
}

// TestAPIWakeStepLiveMatchesNativeBytes distinguishes pane presence from
// recorded idle readiness on the same private, held and released request.
func TestAPIWakeStepLiveMatchesNativeBytes(t *testing.T) {
	const message = "Held for the live wake"
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		delivered, call := digestLiveWorld(t, w, message)
		if status, answer := call("", "digest.receiving.sync",
			`{"expectedRevision":0,"enabled":true,"defaultReceiving":{"mode":"direct"},"members":[]}`, ""); status != 0 {
			t.Fatalf("configure released receiving: %d %s", status, answer)
		}
		db, err := sql.Open("sqlite", filepath.Join(w.root, w.rt.database))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		exec := func(query string, args ...any) {
			t.Helper()
			result, err := db.ExecContext(w.ctx, query, args...)
			if err != nil {
				t.Fatal(err)
			}
			if changed, err := result.RowsAffected(); err != nil || changed != 1 {
				t.Fatalf("fixture changed %d rows: %v", changed, err)
			}
		}
		now := time.Now().UnixMilli()
		exec(`INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?1,1,?2)
			ON CONFLICT(identity_id) DO UPDATE SET released_classes=1,released_at_ms=excluded.released_at_ms
			WHERE checklist_id IS NULL`, w.memberID, now)

		var got []string
		step := func(label, want string) int64 {
			t.Helper()
			status, answer := call("", "digest.wake.step", `{"budgetMs":2000,"limit":8}`, "")
			body, stderr, _ := strings.Cut(answer, "|")
			var result struct {
				SchemaVersion              int
				State, Projection          string
				IdentityID                 *string
				NextAtMs                   *int64
				IncomingCount, UrgentCount *int
			}
			if err := json.Unmarshal([]byte(body), &result); status != 0 || stderr != "" || err != nil ||
				result.SchemaVersion != 1 || result.State != want || result.Projection != "incoming_summary" {
				t.Fatalf("%s %s: %d %s, want %s (%v)", w.rt.name, label, status, answer, want, err)
			}
			var nextAt int64
			if want == "delivered" {
				if result.IdentityID == nil || *result.IdentityID != w.memberID || result.NextAtMs == nil ||
					result.IncomingCount == nil || *result.IncomingCount != 1 || result.UrgentCount == nil || *result.UrgentCount != 0 {
					t.Fatalf("%s wrong identity or summary counts: %s", w.rt.name, body)
				}
				nextAt = *result.NextAtMs
				body = strings.ReplaceAll(body, w.memberID, "<member>")
				body = regexp.MustCompile(`("nextAtMs"):\d+`).ReplaceAllString(body, `$1:0`)
			} else if result.IdentityID != nil || result.NextAtMs != nil || result.IncomingCount != nil || result.UrgentCount != nil {
				t.Fatalf("%s %s spent an unexpected wake: %s", w.rt.name, label, body)
			}
			got = append(got, body)
			return nextAt
		}
		// An ordered terminal marker fences input from each completed API
		// call, so the no-input controls do not rely on a single racy read.
		transcript := func(marker string) string { return paneTranscript(t, w, delivered, marker) }
		step("unmanaged", "unavailable")
		const first = "unmanaged-fence"
		if got := transcript(first); got != first+"\n" {
			t.Fatalf("%s unmanaged wake typed input: %q", w.rt.name, got)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_pid}")))
		if err != nil {
			t.Fatal(err)
		}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(w.ctx, pid)
		if err != nil || observed.State != runtime.Alive || observed.Incarnation.PID != pid || !observed.Incarnation.Valid() {
			t.Fatalf("%s: missing live private cat incarnation: %+v (%v)", w.rt.name, observed, err)
		}
		start := observed.Incarnation.Start
		const session = "d0b03032-8626-4cc7-895e-296db6ae2696"
		exec(`UPDATE bindings SET runtime_state='running',runtime_pid=?2,runtime_start_identity=?3,
			observed_provider_session_id=?4 WHERE identity_id=?1`, w.memberID, pid, start, session)
		exec(`INSERT INTO identity_session_preferences
			(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
			VALUES (?1,'agy','agy','default',?4,3,json_object('activity',json_object(
			'session',?4,'pid',?2,'start',?3,'state','idle','turn',NULL,'sinceMs',?5,'lastActivityMs',?5)))`,
			w.memberID, pid, start, session, now)
		nextAt := step("verified idle", "delivered")
		var storedNext int64
		if err := db.QueryRowContext(w.ctx, `SELECT next_admission_ms FROM orchestration_wake_clock WHERE id=1`).Scan(&storedNext); err != nil ||
			storedNext != nextAt {
			t.Fatalf("%s wake clock = %d (%v), response = %d", w.rt.name, storedNext, err, nextAt)
		}
		// Advance past the one-second spacing in the private fixture without
		// sleeping, so the replay verifies no claim even with admission open.
		exec(`UPDATE orchestration_wake_clock SET next_admission_ms=0 WHERE id=1 AND next_admission_ms=?`, nextAt)
		step("after spacing", "nothing_due")
		const last = "replay-fence"
		pane := strings.ReplaceAll(transcript(last), filepath.Base(w.rt.executable)+" inbox", "tmt inbox")
		if want := first + "\nyou have 1 messages, 0 urgent: tmt inbox\n\n" + last + "\n"; pane != want {
			t.Fatalf("%s expected exactly one count-only paste: got %q, want %q", w.rt.name, pane, want)
		}
		answers[w.rt.name] = append(got, pane)
	})
	if native, ok := answers["native"]; ok && !slices.Equal(answers["go"], native) {
		t.Fatalf("live wake step differs\n    go: %q\nnative: %q", answers["go"], native)
	}
}

// The checklist and queued dispatch renderers share a reply frame but place
// their closing guidance at different boundaries. Compare the actual text.
func TestDigestClosingAndQueuedWakeBoundaryMatchesNative(t *testing.T) {
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	receipt := regexp.MustCompile(`--receipt (v2_[A-Za-z0-9_-]+)`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		invoke := func(operation string, input map[string]any, sender string, out any) {
			t.Helper()
			envelope := map[string]any{"version": 1, "operation": operation, "input": input}
			if sender != "" {
				envelope["identity"] = sender
			}
			body, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			res := w.run(w.outside, body, "api")
			if err := json.Unmarshal(res.Stdout, out); res.ExitCode != 0 || err != nil {
				t.Fatalf("%s: %d %s %s (%v)", operation, res.ExitCode, res.Stdout, res.Stderr, err)
			}
		}
		ids := map[string]string{}
		for _, name := range []string{"Held", "Sender", "Lead"} {
			res := w.run(w.outside, nil, "identity", "create", name, "--json")
			if ids[name] = uuid.FindString(string(res.Stdout)); res.ExitCode != 0 || ids[name] == "" {
				t.Fatalf("create %s: %d %s %s", name, res.ExitCode, res.Stdout, res.Stderr)
			}
		}
		held, sender, lead := ids["Held"], ids["Sender"], ids["Lead"]
		var ignored map[string]any
		invoke("digest.policy.set", map[string]any{"identityId": held, "ownerIdentityId": lead, "setterIdentityId": lead,
			"expectedRevision": 0, "untilMs": time.Now().UnixMilli() + 3_600_000}, "", &ignored)
		dispatch := func(number int, recipient, message string) string {
			t.Helper()
			var result struct{ Items []struct{ RequestID string } }
			invoke("dispatch.create", map[string]any{"operationId": fmt.Sprintf("77777777-7777-4777-8777-%012d", number),
				"recipientIds": []string{recipient}, "message": message}, "Sender", &result)
			if len(result.Items) != 1 || !strings.HasPrefix(result.Items[0].RequestID, "req_") {
				t.Fatalf("dispatch %d: %+v", number, result)
			}
			return result.Items[0].RequestID
		}
		claim := func(recipient string, count int) string {
			t.Helper()
			var due struct{ HeldCount int }
			invoke("digest.checklist.dueNow", map[string]any{"identityId": recipient}, "", &due)
			if due.HeldCount != count {
				t.Fatalf("due checklist has %d held items, want %d", due.HeldCount, count)
			}
			var result struct {
				Claimed bool
				Text    string
			}
			invoke("digest.checklist.claim", map[string]any{"identityId": recipient, "opportunity": "turn_boundary"}, "", &result)
			if !result.Claimed {
				t.Fatal("expected a turn-boundary checklist")
			}
			return result.Text
		}
		firstID := dispatch(1, held, "First held item")
		secondID := dispatch(2, held, "Second held item")
		multiple := claim(held, 2)
		if !strings.Contains(multiple, " reply "+firstID+" ") || !strings.Contains(multiple, " reply "+secondID+" ") ||
			strings.Count(multiple, output.SharedClosingGuidance) != 1 || strings.Contains(multiple, output.ClosingGuidance) ||
			strings.Count(multiple, "--receipt ") != 2 || !strings.HasSuffix(multiple, "</tmt-reply>\n\n"+output.SharedClosingGuidance) {
			t.Fatalf("expected one closing line after both reply frames: %q", multiple)
		}

		// A long pasted line can fill macOS's canonical input queue before
		// cat is allowed to read it. Stream the bytes while keeping Enter
		// translated to LF for the ordered input fences.
		delivered := startMemberPaneReceiver(t, w, "/bin/stty -icanon -echo icrnl min 1 time 0 && exec cat")
		readThrough := func(marker string) string {
			t.Helper()
			w.server.Run("send-keys", "-t", w.pane, "-l", marker)
			w.server.Run("send-keys", "-t", w.pane, "Enter")
			for deadline := time.Now().Add(10 * time.Second); ; {
				body, err := os.ReadFile(delivered)
				if err == nil && strings.HasSuffix(string(body), marker+"\n") {
					return string(body)
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing %s in pane input: %q (%v)", marker, body, err)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		short := strings.Repeat("界", 682) + "ok" // 2048 UTF-8 bytes.
		shortID := dispatch(3, w.memberID, short)
		inline := readThrough("inline-fence")
		match := receipt.FindStringSubmatch(inline)
		if len(match) != 2 || !strings.Contains(inline, short) || !strings.Contains(inline, " reply "+shortID+" ") ||
			strings.Count(inline, output.ClosingGuidance) != 1 || strings.Contains(inline, " x show ") {
			t.Fatalf("2048-byte request did not arrive as one replyable frame: %q", inline)
		}
		longID := dispatch(4, w.memberID, short+"x")
		all := readThrough("pointer-fence")
		pointer, ok := strings.CutPrefix(all, inline)
		if !ok || !strings.Contains(pointer, " x show "+longID+" --incoming --identity "+w.memberID+" --json") ||
			strings.Contains(pointer, "--receipt ") || strings.Contains(pointer, short) {
			t.Fatalf("2049-byte request did not use an inspection pointer: %q", pointer)
		}
		// dispatch.create does not create a reply-notification row on either
		// runtime. Use a detached talk for the result-only checklist.
		invoke("digest.policy.set", map[string]any{"identityId": sender, "ownerIdentityId": lead, "setterIdentityId": lead,
			"expectedRevision": 0, "untilMs": time.Now().UnixMilli() + 3_600_000}, "", &ignored)
		reply := func(request, answer, fence string, flags ...string) string {
			t.Helper()
			talk := w.run(w.outside, nil, "talk", "Peer", request, "--detach", "--identity", "Sender", "--json")
			var queued struct{ RequestID string }
			if err := json.Unmarshal(talk.Stdout, &queued); err != nil || talk.ExitCode != 0 || !strings.HasPrefix(queued.RequestID, "req_") {
				t.Fatalf("notified talk: %d %s %s (%v)", talk.ExitCode, talk.Stdout, talk.Stderr, err)
			}
			transcript := readThrough(fence)
			deliveredTalk, ok := strings.CutPrefix(transcript, all)
			all = transcript
			talkReceipt := receipt.FindStringSubmatch(deliveredTalk)
			if !ok || len(talkReceipt) != 2 || !strings.Contains(deliveredTalk, request) ||
				!strings.Contains(deliveredTalk, " reply "+queued.RequestID+" ") {
				t.Fatalf("notified talk did not deliver its reply command: %q", deliveredTalk)
			}
			args := append([]string{"reply", queued.RequestID, "--receipt", talkReceipt[1], "--message", answer}, flags...)
			if res := w.run(w.inPane, nil, args...); res.ExitCode != 0 {
				t.Fatalf("reply: %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
			}
			return queued.RequestID
		}
		quiet := reply("Confirm receipt", "Confirmed", "quiet-fence", "--quiet")
		ordinary := reply("Request with a result", "Ordinary result", "talk-fence")
		invoke("digest.policy.clear", map[string]any{"identityId": sender, "ownerIdentityId": lead, "setterIdentityId": lead, "expectedRevision": 1}, "", &ignored)
		// Go does not count the quiet reply as waiting. Both still hand it over.
		waiting := 1
		if w.rt.name == "native" {
			waiting = 2
		}
		resultOnly := claim(sender, waiting)
		if strings.Count(resultOnly, quiet) != 1 || strings.Count(resultOnly, ordinary) != 1 || !strings.Contains(resultOnly, "Confirmed") ||
			!strings.Contains(resultOnly, "Ordinary result") || strings.Contains(resultOnly, "--receipt ") ||
			strings.Contains(resultOnly, output.SharedClosingGuidance) || strings.Contains(resultOnly, output.ClosingGuidance) {
			t.Fatalf("result-only checklist has reply guidance or lost its result: %q", resultOnly)
		}
		for _, text := range []string{multiple, resultOnly, strings.TrimSuffix(inline, "inline-fence\n"), strings.TrimSuffix(pointer, "pointer-fence\n")} {
			text = strings.ReplaceAll(text, filepath.Base(w.rt.executable)+" ", "tmt ")
			text = uuid.ReplaceAllString(text, "<id>")
			answers[w.rt.name] = append(answers[w.rt.name], receipt.ReplaceAllString(text, "--receipt <receipt>"))
		}
	})
	if got, native := answers["go"], answers["native"]; len(got) == 4 && len(native) == 4 {
		for i, label := range []string{"multiple replyable items", "result only", "2048-byte wake", "2049-byte pointer"} {
			if got[i] != native[i] {
				t.Errorf("%s differs\nGo: %q\nNative: %q", label, got[i], native[i])
			}
		}
	}
}

// TestOrchJobSendLiveMatchesNativeBytes is the live row of 'orch job send':
// a job owned by the live member Peer, whose pane runs cat, is added through
// the CLI and sent with a fixed operation id, then sent again (the replay).
// Each arm must deliver one replyable request and replay its exact receipt
// without typing again. The normalized CLI answers are also compared.
// Masked: ids, *Ms clock values, the preview digest, the member and the
// root.
func TestOrchJobSendLiveMatchesNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	// The preview digest covers the owner's random id, as in the offline orch
	// pairs (orchWriteDigest).
	digest := regexp.MustCompile(`"previewDigest":"[0-9a-f]*"`)
	replyReceipt := regexp.MustCompile(`--receipt v2_[A-Za-z0-9_-]{22}\b`)
	const message = "Report the live build"
	const operation = "55555555-5555-4555-8555-555555555555"
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		delivered := catMemberPane(t, w)
		job := filepath.Join(w.sandbox, "job.json")
		body := fmt.Sprintf(`{"ownerIdentityId":%q,"message":%q,"schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}`,
			w.memberID, message)
		if err := os.WriteFile(job, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		var got []string
		step := func(label string, args ...string) []byte {
			t.Helper()
			res := w.run(w.outside, nil, args...)
			if res.ExitCode != 0 || res.Truncated || len(res.Stderr) != 0 {
				t.Fatalf("%s %s failed: %d %s %s", w.rt.name, label, res.ExitCode, res.Stdout, res.Stderr)
			}
			text := strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(
				strings.TrimSpace(string(res.Stdout)) + "|" + strings.TrimSpace(string(res.Stderr)))
			text = clock.ReplaceAllString(uuid.ReplaceAllString(text, "<id>"), `$1:0`)
			text = digest.ReplaceAllString(text, `"previewDigest":"<digest>"`)
			got = append(got, fmt.Sprintf("%s -> %d %s", label, res.ExitCode, text))
			return res.Stdout
		}
		readThrough := func(marker string) string {
			t.Helper()
			// The peer consumes the marker after all input queued by the
			// completed command, including any erroneous replay wake.
			w.server.Run("send-keys", "-t", w.pane, "-l", marker)
			w.server.Run("send-keys", "-t", w.pane, "Enter")
			for deadline := time.Now().Add(10 * time.Second); ; {
				body, err := os.ReadFile(delivered)
				if err == nil && strings.HasSuffix(string(body), marker+"\n") {
					return string(body)
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: peer did not consume %s: %q (%v)", w.rt.name, marker, body, err)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		// The sender is the recorded user, who may send the peer's job.
		if res := w.run(w.outside, nil, "identity", "create", "Operator"); res.ExitCode != 0 {
			t.Fatalf("%s create Operator: %d %s %s", w.rt.name, res.ExitCode, res.Stdout, res.Stderr)
		}
		storagetest.RecordUser(t, w.root, "Operator")
		step("add", "orch", "job", "add", "--file", job, "--identity", "Operator", "--yes", "--json")
		args := []string{"orch", "job", "send", "j1", "--identity", "Operator", "--yes", "--operation-id", operation, "--json"}
		run := func(label string, created bool) orchestration.JobRunView {
			t.Helper()
			body := step(label, args...)
			var result orchestration.JobRunView
			if err := json.Unmarshal(body, &result); err != nil || result.Outcome != core.OrchJobRunAccepted ||
				result.Created == nil || *result.Created != created || result.RunID == nil || *result.RunID == 0 ||
				result.Dispatch == nil || !result.Dispatch.DispatchReceipt.Valid() ||
				result.Dispatch.OperationID != operation || len(result.Dispatch.Items) != 1 {
				t.Fatalf("%s %s: expected accepted job (created=%t), got %s (%v)", w.rt.name, label, created, body, err)
			}
			return result
		}
		first := run("send", true)
		item := first.Dispatch.Items[0]
		if item.RecipientID != core.IdentityID(w.memberID) || item.Acceptance != core.DispatchQueued ||
			first.Dispatch.Wake == nil || first.Dispatch.Wake.Status != "sent" {
			t.Fatalf("%s: expected a sent wake to Peer, got %+v", w.rt.name, first.Dispatch)
		}
		beforeReplay := readThrough("job-send-fence")
		if strings.Count(beforeReplay, message) != 1 ||
			strings.Count(beforeReplay, " reply "+string(item.RequestID)+" ") != 1 ||
			len(replyReceipt.FindAllString(beforeReplay, -1)) != 1 {
			t.Fatalf("%s: expected one replyable request at Peer, got %q", w.rt.name, beforeReplay)
		}
		replay := run("replay", false)
		if *replay.RunID != *first.RunID || replay.Dispatch.CreatedAtMs != first.Dispatch.CreatedAtMs ||
			!slices.Equal(replay.Dispatch.Items, first.Dispatch.Items) || replay.Dispatch.Wake != nil {
			t.Fatalf("%s: replay did not recover the exact receipt without wake: %+v", w.rt.name, replay.Dispatch)
		}
		const replayMarker = "job-replay-fence"
		if afterReplay := readThrough(replayMarker); afterReplay != beforeReplay+replayMarker+"\n" {
			t.Fatalf("%s: replay typed extra input: before=%q after=%q", w.rt.name, beforeReplay, afterReplay)
		}
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("live job send differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

func paneTranscript(t *testing.T, w *liveAPIWorld, delivered, marker string) string {
	t.Helper()
	w.server.Run("send-keys", "-t", w.pane, "-l", marker)
	w.server.Run("send-keys", "-t", w.pane, "Enter")
	for deadline := time.Now().Add(10 * time.Second); ; {
		data, err := os.ReadFile(delivered)
		if err == nil && strings.HasSuffix(string(data), marker+"\n") {
			return string(data)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: terminal did not consume %s: %q (%v)", w.rt.name, marker, data, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// A held request must reach a verified resumed member at the auto cap even
// when its saved idle sample belongs to the predecessor. The receiver is a
// private provider-script-fixture running cat.
func TestDigestCapDeliversOnceToAdmittedResume(t *testing.T) {
	for _, driver := range []string{"codex", "agy"} {
		t.Run(driver, func(t *testing.T) {
			forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
				if w.rt.name != "go" {
					t.Skip("Go regression for #7614")
				}
				message := "Held for the resumed " + driver
				call := dueLiveWorld(t, w, message)
				binary := filepath.Join(w.sandbox, driver)
				if output, err := clitest.FixtureBuild(w.ctx, "-o", binary, "../../../test/fixtures/provider-script-fixture").CombinedOutput(); err != nil {
					t.Fatalf("build receiver: %v %s", err, output)
				}
				owner, err := strconv.Atoi(strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_pid}")))
				if err != nil {
					t.Fatal(err)
				}
				// Keep the pane shell alive as the launch owner. The child records its
				// PID before exec. Wait for the named child, not just the PID file.
				command := "cd " + core.CommandWord(w.sandbox) + " && TMT_TEST_PROVIDER_INTERPRETER=/bin/cat /bin/sh -c 'echo $$ > child; exec ./" + driver + "' > delivered; exit"
				w.server.Run("send-keys", "-t", w.pane, "-l", command)
				w.server.Run("send-keys", "-t", w.pane, "Enter")
				observer := runtime.Observer{Process: process.Runner{}}
				var child runtime.Incarnation
				for deadline := time.Now().Add(10 * time.Second); !child.Valid(); {
					if time.Now().After(deadline) {
						t.Fatal("private receiver never became ready")
					}
					data, _ := os.ReadFile(filepath.Join(w.sandbox, "child"))
					if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
						child, err = observer.MainInPane(w.ctx, pid, owner, driver)
						if err != nil {
							t.Fatal(err)
						}
					}
					if !child.Valid() {
						time.Sleep(25 * time.Millisecond)
					}
				}
				parent, err := observer.Observe(w.ctx, owner)
				if err != nil || parent.State != runtime.Alive {
					t.Fatal(parent, err)
				}
				db, err := sql.Open("sqlite", filepath.Join(w.root, w.rt.database))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				edit := func(query string, args ...any) {
					t.Helper()
					result, err := db.ExecContext(w.ctx, query, args...)
					if err != nil {
						t.Fatal(err)
					}
					if n, err := result.RowsAffected(); err != nil || n != 1 {
						t.Fatalf("changed %d rows: %v", n, err)
					}
				}
				now := time.Now().UnixMilli()
				edit(`UPDATE bindings SET runtime_state='running',last_transition='resumed',runtime_pid=?2,runtime_start_identity=?3,
		launch_owner_pid=?4,launch_owner_start_identity=?5,observed_provider_session_id='thread' WHERE identity_id=?1`, w.memberID, child.PID, child.Start, owner, parent.Incarnation.Start)
				edit(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,
		provider_session_id,driver_state_version,driver_state,resume_pending_at_ms)
		VALUES(?1,?4,?4,CASE WHEN ?4='codex' THEN 'embedded' ELSE 'default' END,'thread',3,json_object('activity',json_object(
		'session','thread','pid',?2,'start','previous','state','idle','turn',NULL,'sinceMs',?3,'lastActivityMs',?3)),?3)`, w.memberID, child.PID, now, driver)
				edit(`INSERT INTO launch_observations(binding_id,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,preferences_fingerprint,status)
		SELECT id,launch_owner_pid,launch_owner_start_identity,?4,?2,?2+60000,?3,'intent' FROM bindings WHERE identity_id=?1`, w.memberID, now, strings.Repeat("a", 64), driver)
				flush := func(busy bool, want string) {
					t.Helper()
					status, answer := call("", "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":%t}`, w.memberID, busy), "")
					if status != 0 || !strings.Contains(answer, `"state":"`+want+`"`) {
						t.Fatalf("busy=%v: %d %s, want %s", busy, status, answer, want)
					}
				}
				flush(true, "not_idle")
				edit("UPDATE launch_observations SET status='admitted' WHERE driver=?", driver)
				if driver == "codex" {
					// This run has shown its input line. At the cap the screen is busy
					// and the stored activity still belongs to the previous run.
					store, err := storage.Open(w.ctx, home.Root{Dir: w.root, Database: filepath.Join(w.root, w.rt.database), Config: filepath.Join(w.root, "config.json")})
					if err != nil {
						t.Fatal(err)
					}
					ctx := delivery.ForMember(w.ctx, store, core.IdentityID(w.memberID))
					err = channel.CheckMember(ctx, func() (string, error) { return "›", nil })
					store.Close()
					if err != nil {
						t.Fatal(err)
					}
				}
				flush(false, "not_idle")
				edit("UPDATE identity_session_preferences SET stale_at_ms=? WHERE identity_id=?", now, w.memberID)
				flush(true, "not_idle")
				edit("UPDATE identity_session_preferences SET stale_at_ms=NULL WHERE identity_id=?", w.memberID)
				delivered := filepath.Join(w.sandbox, "delivered")
				if got := paneTranscript(t, w, delivered, "before-cap"); got != "before-cap\n" {
					t.Fatalf("premature input %q", got)
				}
				flush(true, "delivered")
				flush(true, "nothing_due")
				got := paneTranscript(t, w, delivered, "after-cap")
				wake := driver == "codex"
				if wake && (strings.Count(got, "▚ TMT · 1 item waiting · ") != 1 || strings.Contains(got, message)) ||
					!wake && (strings.Count(got, message) != 1 || strings.Count(got, "--receipt ") != 1) {
					t.Fatalf("expected one delivery: %q", got)
				}
			})
		})
	}
}
