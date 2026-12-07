package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestHeldTalkKeepsAWaiterlessNoticeAndHoldsItsResultLikeNative pairs what a
// Digest-held talk records for its sender, native core request/service.rs:
// 380-393: the notification row is stored inside the prepare transaction
// with no waiter, whatever --timeout asked for. With that row the reply to
// the held request is held for a sender who is itself under a policy
// (request/digest.rs:351-395) and reaches the sender's checklist with its
// whole body. The rows follow digest-delivery.test.ts "queues ordinary talk
// without input or waiter" and "pastes a held result with its complete reply
// body". Storage only: the recipient has no pane.
func TestHeldTalkKeepsAWaiterlessNoticeAndHoldsItsResultLikeNative(t *testing.T) {
	answers := map[string][]string{}
	until := time.Now().UnixMilli() + 600_000
	receiptText := regexp.MustCompile(`--receipt (\S+)`)
	body := "Verdict line\n" + strings.Repeat("detail ", 600) + "\nlast line"
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		target, owner, sender := w.identity("Worker"), w.identity("Owner"), w.identity("Sender")
		d := &digestPairWorld{w: w, names: strings.NewReplacer(target, "<worker>", owner, "<owner>", sender, "<sender>",
			fmt.Sprintf(`Ms":%d`, until), `Ms":"<until>"`)}
		for _, held := range []string{target, sender} {
			if set := w.api("digest.policy.set", map[string]any{"identityId": held, "ownerIdentityId": owner,
				"setterIdentityId": owner, "expectedRevision": 0, "untilMs": until}); set.status != 0 {
				t.Fatalf("policy = %s", set.stdout)
			}
		}
		talk := w.runCli(nil, "talk", "Worker", "Please review", "--identity", "Sender", "--kind", "review", "--timeout", "1", "--json")
		var queued struct{ RequestID, Status, Notification, WaitingFor string }
		if talk.ExitCode != 0 || len(talk.Stderr) != 0 || json.Unmarshal(talk.Stdout, &queued) != nil ||
			queued.Status != "queued" || queued.Notification != "held" || queued.WaitingFor != "digest_checklist" {
			t.Fatalf("held talk = %d %q %q", talk.ExitCode, talk.Stdout, talk.Stderr)
		}
		mask := strings.NewReplacer(queued.RequestID, "<request>")
		record := func(label, text string) {
			d.got = append(d.got, label+" -> "+receiptText.ReplaceAllString(mask.Replace(d.mask(text)), "--receipt <receipt>"))
		}
		notice := func(label string) {
			t.Helper()
			var rows []string
			for _, row := range w.everyTable()["request_notifications"] {
				if row["request_id"] == queued.RequestID {
					rows = append(rows, fmt.Sprintf("waiter_pid=%v waiter_start=%v timeout_ms=%v deadline=%t reply=%v timeout=%v",
						row["waiter_pid"], row["waiter_start"], row["timeout_ms"], row["deadline_ms"] != nil,
						row["reply_state"], row["timeout_state"]))
				}
			}
			record(label, strings.Join(rows, "; "))
		}
		notice("notice after the held talk")
		if !strings.Contains(d.got[len(d.got)-1], "waiter_pid=<nil> waiter_start=<nil> timeout_ms=1000") {
			t.Fatalf("a held talk keeps one waiterless notification row: %s", d.got[len(d.got)-1])
		}
		pending := w.api("digest.checklist.read", map[string]any{"identityId": target})
		record("recipient checklist", string(pending.stdout))
		match := receiptText.FindSubmatch(pending.stdout)
		if match == nil {
			t.Fatalf("held item has no reply command: %s", pending.stdout)
		}
		reply := w.runCli(nil, "reply", queued.RequestID, "--receipt", string(match[1]), "--message", body, "--json")
		if reply.ExitCode != 0 {
			t.Fatalf("reply = %d %q %q", reply.ExitCode, reply.Stdout, reply.Stderr)
		}
		record("reply", string(reply.Stdout))
		notice("notice after the reply")
		results := w.api("digest.checklist.read", map[string]any{"identityId": sender})
		record("sender checklist", string(results.stdout))
		if results.body["total"] != float64(1) {
			t.Fatalf("the reply to a held sender is one held result: %s", results.stdout)
		}
		// digest-delivery.test.ts claim(): a turn boundary takes the held result.
		claim := w.api("digest.checklist.claim", map[string]any{"identityId": sender, "opportunity": "turn_boundary"})
		text, _ := claim.body["text"].(string)
		if claim.status != 0 || claim.body["claimed"] != true {
			t.Fatalf("claim = %s", claim.stdout)
		}
		record("claimed text", text)
		for _, line := range strings.Split(body, "\n") {
			if !strings.Contains(text, "│ "+strings.TrimRight(line, " ")) {
				t.Fatalf("the pasted result lacks the reply line %.40q: %.300q", line, text)
			}
		}
		if strings.Contains(text, "truncated") || strings.Contains(text, "result "+queued.RequestID) {
			t.Fatalf("a whole body names no result command: %.300q", text)
		}
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "held talk notice", answers)
}

// TestTalkWarnsAboutTheRecipientsChecklistAndStillQueuesLikeNative pairs the
// idle flush talk gives its recipient's backlog before storing its own
// request, native cli talk_command/preparation.rs:236-259: the flush's
// failure is a warning on stderr and never refuses the sender's request. The
// fixture is digest-delivery.test.ts "diagnoses a target checklist error
// without rejecting a new talk from its sender": a claimed checklist row the
// decoder refuses (created_at_ms -1, verbatim SQL). Storage only.
func TestTalkWarnsAboutTheRecipientsChecklistAndStillQueuesLikeNative(t *testing.T) {
	answers := map[string][]string{}
	const checklist, token = "55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666"
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		// The sender is named so that talk needs no caller pane: this world
		// refuses every tmux call.
		target, sender := w.identity("Worker"), w.identity("Sender")
		d := &digestPairWorld{w: w, names: strings.NewReplacer(target, "<worker>", sender, "<sender>", w.root, "<root>")}
		// Fault injection is isolated to the target's old checklist decoder;
		// the pragma and the insert share one connection.
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.Conn(w.ctx)
		if err == nil {
			_, err = conn.ExecContext(w.ctx, "PRAGMA ignore_check_constraints = ON")
		}
		if err == nil {
			_, err = conn.ExecContext(w.ctx, `INSERT INTO focus_checklists
           (id,identity_id,attempt_token,through_sequence,state,created_at_ms)
           VALUES(?,?,?,1,'claimed',-1)`, checklist, target, token)
		}
		if conn != nil {
			err = errors.Join(err, conn.Close())
		}
		if err = errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
		before := fmt.Sprint(w.everyTable()["focus_checklists"])
		talk := w.runCli(nil, "talk", "Worker", "Independent new request", "--identity", "Sender", "--detach", "--json")
		var queued struct{ RequestID, Status, Notification string }
		if talk.ExitCode != 0 || json.Unmarshal(talk.Stdout, &queued) != nil || queued.Status != "queued" || queued.Notification != "not_attempted" {
			t.Fatalf("talk = %d %q %q", talk.ExitCode, talk.Stdout, talk.Stderr)
		}
		if !strings.Contains(string(talk.Stderr), "Could not flush Digest checklist for "+target) {
			t.Fatalf("talk did not diagnose the recipient's checklist: %q", talk.Stderr)
		}
		mask := strings.NewReplacer(queued.RequestID, "<request>")
		// The warning names the checklist's owner; what follows the second
		// colon is each runtime's own storage error text and is logged, not
		// compared.
		warning, detail, _ := strings.Cut(d.mask(string(talk.Stderr)), ">: ")
		t.Logf("%s flush detail: %s", w.rt.name, strings.TrimSpace(detail))
		d.got = append(d.got, "stdout -> "+mask.Replace(d.mask(string(talk.Stdout))), "stderr -> "+warning+">: <detail>",
			fmt.Sprintf("stderr lines -> %d", strings.Count(string(talk.Stderr), "\n")))
		var stored []string
		for _, row := range w.everyTable()["request_attempts"] {
			if row["request_id"] == queued.RequestID {
				stored = append(stored, fmt.Sprintf("%v %v", row["message_text"], row["status"]))
			}
		}
		d.got = append(d.got, "request -> "+strings.Join(stored, "; "))
		if len(stored) != 1 || stored[0] != "Independent new request queued" {
			t.Fatalf("the new request was not queued: %v", stored)
		}
		if after := fmt.Sprint(w.everyTable()["focus_checklists"]); after != before {
			t.Fatalf("talk changed the recipient's checklist: %s to %s", before, after)
		}
		// A passthrough its gate refuses never reaches the flush (native
		// preparation.rs:210-212 comes before :236-259): Sender is not a
		// person, so there is a refusal and no checklist warning.
		refused := w.runCli(nil, "talk", "Worker", "typed by a person", "--passthrough", "--identity", "Sender", "--json")
		if refused.ExitCode != 1 || !strings.Contains(string(refused.Stdout), `"code":"PASSTHROUGH_NOT_ALLOWED"`) ||
			strings.Contains(string(refused.Stderr), "Could not flush Digest checklist") {
			t.Fatalf("refused passthrough = %d %q %q", refused.ExitCode, refused.Stdout, refused.Stderr)
		}
		uuidless := digestPairUUID.ReplaceAllString(d.names.Replace(string(refused.Stdout)), "<id>")
		d.got = append(d.got, fmt.Sprintf("refused passthrough -> %d %s|%s", refused.ExitCode, uuidless, refused.Stderr))
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "talk checklist warning", answers)
}
