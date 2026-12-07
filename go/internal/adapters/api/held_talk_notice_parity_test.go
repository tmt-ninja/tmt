package api

import (
	"encoding/json"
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
