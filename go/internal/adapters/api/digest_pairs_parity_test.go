package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// digestPairWorld is the call recorder the digest pairs share: every answer
// with its exit status. Created ids are masked. A time the test chose is
// named by the names replacer before the clock mask runs, so it is compared
// exactly on both runtimes; only what is left, values read from the wall
// clock (observedAtMs, ages, remainingMs, a due item's "now"), is masked.
type digestPairWorld struct {
	w     *apiWorld
	names *strings.Replacer
	seen  []string
	got   []string
}

var (
	digestPairClock = regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	digestPairUUID  = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

func (d *digestPairWorld) mask(text string) string {
	text = digestPairUUID.ReplaceAllStringFunc(d.names.Replace(text), func(id string) string {
		index := slices.Index(d.seen, id)
		if index < 0 {
			d.seen, index = append(d.seen, id), len(d.seen)
		}
		return fmt.Sprintf("<id-%d>", index+1)
	})
	return digestPairClock.ReplaceAllString(text, `"$1":0`)
}

func (d *digestPairWorld) call(label, operation string, input map[string]any, identity ...string) apiResult {
	d.w.t.Helper()
	result := d.w.api(operation, input, identity...)
	d.got = append(d.got, fmt.Sprintf("%s -> %d %s", label, result.status, d.mask(string(result.stdout))))
	return result
}

func compareDigestPair(t *testing.T, what string, answers map[string][]string) {
	t.Helper()
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	if len(native) != len(answers["go"]) {
		t.Fatalf("%s: %d Go rows, %d native rows", what, len(answers["go"]), len(native))
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("%s differs\n    go: %s\nnative: %s", what, goAnswer, native[i])
		}
	}
}

// TestAPIDigestPolicyRefusalsMatchNativeBytes pairs the refusal half of the
// policy write, native core request/service/digest.rs:225-262 write_digest,
// and of the read (:264-275): an identity, owner or setter that is not
// active, an untilMs that is not in the future, maxHoldMs out of range or on
// a clear, a stale expectedRevision on set and on clear, a list naming an
// inactive identity, and a policy read after it expired. A refusal leaves
// the policy row as it was. Storage only.
func TestAPIDigestPolicyRefusalsMatchNativeBytes(t *testing.T) {
	answers := map[string][]string{}
	unknown := randomUUID(t)
	// One clock reading for both runtimes: the chosen times are the same
	// numbers on each and are compared exactly.
	now := time.Now().UnixMilli()
	until, expired, hold := now+3_600_000, int64(1234567), int64(61234)
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		ada, bob, gone := w.identity("Ada"), w.identity("Bob"), w.identity("Gone")
		w.requireOK(w.runCli(nil, "rm", "Gone", "--force", "--json"), "rm Gone")
		d := &digestPairWorld{w: w, names: strings.NewReplacer(ada, "<ada>", bob, "<bob>", gone, "<gone>", unknown, "<unknown>",
			fmt.Sprintf(`Ms":%d`, until), `Ms":"<until>"`, fmt.Sprintf(`Ms":%d`, expired), `Ms":"<expired>"`,
			fmt.Sprintf(`Ms":%d`, hold), `Ms":"<hold>"`)}
		write := func(identity, owner, setter string, revision int, more map[string]any) map[string]any {
			input := map[string]any{"identityId": identity, "ownerIdentityId": owner, "setterIdentityId": setter, "expectedRevision": revision}
			for key, value := range more {
				input[key] = value
			}
			return input
		}
		future := map[string]any{"untilMs": until, "maxHoldMs": hold}
		policy := func() string {
			return fmt.Sprint(w.everyTable()["focus_policies"])
		}
		refused := func(label, operation string, input map[string]any) {
			t.Helper()
			before := policy()
			if result := d.call(label, operation, input); result.status == 0 {
				t.Errorf("%s was accepted: %s", label, result.stdout)
			}
			if after := policy(); after != before {
				t.Errorf("%s changed the policy row: %s to %s", label, before, after)
			}
		}
		refused("retired identity", "digest.policy.set", write(gone, bob, bob, 0, future))
		refused("retired owner", "digest.policy.set", write(ada, gone, bob, 0, future))
		refused("retired setter", "digest.policy.set", write(ada, bob, gone, 0, future))
		refused("untilMs in the past", "digest.policy.set", write(ada, bob, bob, 0, map[string]any{"untilMs": now - 1}))
		refused("maxHoldMs zero", "digest.policy.set", write(ada, bob, bob, 0, map[string]any{"untilMs": until, "maxHoldMs": 0}))
		refused("maxHoldMs on clear", "digest.policy.clear", write(ada, bob, bob, 0, map[string]any{"maxHoldMs": 1}))
		if first := d.call("set", "digest.policy.set", write(ada, bob, bob, 0, future)); first.status != 0 ||
			!strings.Contains(d.got[len(d.got)-1], `"digestUntilMs":"<until>"`) || !strings.Contains(d.got[len(d.got)-1], `"maxHoldMs":"<hold>"`) {
			t.Fatalf("set = %s", d.got[len(d.got)-1])
		}
		refused("stale set", "digest.policy.set", write(ada, bob, bob, 0, future))
		refused("stale clear", "digest.policy.clear", write(ada, bob, bob, 0, nil))
		refused("show with a retired identity", "digest.policy.show", map[string]any{"identities": []string{ada, gone}})
		refused("show with an unknown identity", "digest.policy.show", map[string]any{"identities": []string{ada, unknown}})
		// The same stored policy, read after its untilMs passed.
		w.exec("UPDATE focus_policies SET until_ms=? WHERE identity_id=?", expired, ada)
		if shown := d.call("show after expiry", "digest.policy.show", map[string]any{"identities": []string{ada}}); shown.status != 0 ||
			!strings.Contains(d.got[len(d.got)-1], `"active":false`) {
			t.Fatalf("show after expiry = %s", d.got[len(d.got)-1])
		}
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "digest policy refusal", answers)
}

// TestAPIDigestStatsMomentsMatchNativeBytes pairs what digest.stats.show
// computes, native core request/service/digest.rs:304-350: one member's
// figures while a request is held under a policy, after it is marked due,
// while a checklist is claimed, and after that checklist is settled as
// delivered; and the refusal of a list naming an inactive identity. The
// branch that takes the next orchestration receiving change is not paired
// here: this world seeds no receiving schedule. Storage only.
func TestAPIDigestStatsMomentsMatchNativeBytes(t *testing.T) {
	answers := map[string][]string{}
	token := regexp.MustCompile(`"attemptToken":"[^"]*"`)
	// The policy end is one number for both runtimes, compared exactly:
	// while the policy holds it is the member's nextEligibleAtMs.
	until := time.Now().UnixMilli() + 3_600_000
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		worker, sender, lead, gone := w.identity("Worker"), w.identity("Sender"), w.identity("Lead"), w.identity("Gone")
		w.requireOK(w.runCli(nil, "rm", "Gone", "--force", "--json"), "rm Gone")
		d := &digestPairWorld{w: w, names: strings.NewReplacer(worker, "<worker>", sender, "<sender>", lead, "<lead>", gone, "<gone>",
			fmt.Sprintf(`Ms":%d`, until), `Ms":"<until>"`)}
		stats := func(label string) {
			t.Helper()
			if result := d.call(label, "digest.stats.show", map[string]any{"identities": []string{worker, lead}}); result.status != 0 {
				t.Fatalf("%s = %s", label, result.stdout)
			}
		}
		stats("nothing held")
		must := func(label, operation string, input map[string]any, identity ...string) apiResult {
			t.Helper()
			result := w.api(operation, input, identity...)
			if result.status != 0 {
				t.Fatalf("%s = %s", label, result.stdout)
			}
			return result
		}
		must("policy", "digest.policy.set", map[string]any{"identityId": worker, "ownerIdentityId": lead,
			"setterIdentityId": lead, "expectedRevision": 0, "untilMs": until})
		must("dispatch", "dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker}, "message": "held for the stats"}, sender)
		stats("held under the policy")
		if held := d.got[len(d.got)-1]; !strings.Contains(held, `"heldCount":1`) || !strings.Contains(held, `"nextEligibleAtMs":"<until>"`) {
			t.Fatalf("a held member is next eligible when its policy ends: %s", held)
		}
		must("due", "digest.checklist.dueNow", map[string]any{"identityId": worker})
		stats("due now")
		claim := must("claim", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "turn_boundary"})
		checklist, _ := claim.body["checklist"].(map[string]any)
		if claim.body["claimed"] != true || checklist == nil {
			t.Fatalf("claim = %s", claim.stdout)
		}
		stats("checklist claimed")
		must("settle", "digest.checklist.settle", map[string]any{"identityId": worker, "checklistId": checklist["checklistId"],
			"attemptToken": checklist["attemptToken"], "outcome": "delivered"})
		stats("checklist delivered")
		if result := d.call("retired identity", "digest.stats.show", map[string]any{"identities": []string{worker, gone}}); result.status == 0 {
			t.Errorf("a retired identity was accepted: %s", result.stdout)
		}
		for i := range d.got {
			d.got[i] = token.ReplaceAllString(d.got[i], `"attemptToken":"<token>"`)
		}
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "digest stats", answers)
}

// TestAPIWakeStepScanCursorMatchesNative pairs the scan of digest.wake.step
// over more candidates than its limit, native adapters digest/summary.rs:
// 41-86: three members each hold a due request and a released wake, and
// none has a pane, so no step can deliver. With limit 1 each call looks at one candidate and stores
// where the next call resumes; the cursor clears only when the scan reached
// the last candidate with room to spare. The stored cursor is read after
// every call, as the member's position in id order. Storage only.
func TestAPIWakeStepScanCursorMatchesNative(t *testing.T) {
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		sender, lead := w.identity("Sender"), w.identity("Lead")
		members := []string{w.identity("Worker A"), w.identity("Worker B"), w.identity("Worker C")}
		for i, member := range members {
			for label, result := range map[string]apiResult{
				"policy": w.api("digest.policy.set", map[string]any{"identityId": member, "ownerIdentityId": lead,
					"setterIdentityId": lead, "expectedRevision": 0, "untilMs": time.Now().UnixMilli() + 3_600_000}),
				"dispatch": w.api("dispatch.create", map[string]any{"operationId": fmt.Sprintf("7777777%d-7777-4777-8777-777777777777", i),
					"recipientIds": []string{member}, "message": "held for the scan"}, sender),
				"due": w.api("digest.checklist.dueNow", map[string]any{"identityId": member}),
			} {
				if result.status != 0 {
					t.Fatalf("%s %d = %s", label, i, result.stdout)
				}
			}
			// Fixture, the same on both runtimes: a plain policy hold writes no
			// pending wake, so one released wake per member is seeded with the
			// SQL the live wake pair uses (api_reply_parity_test.go, verbatim).
			w.exec(`INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?1,1,?2)
			ON CONFLICT(identity_id) DO UPDATE SET released_classes=1,released_at_ms=excluded.released_at_ms
			WHERE checklist_id IS NULL`, member, time.Now().UnixMilli())
		}
		// Ids are random per world; the scan order is id order, so a member
		// is named by its rank.
		ranked := slices.Sorted(slices.Values(members))
		cursor := func() string {
			rows := w.everyTable()["orchestration_wake_clock"]
			if len(rows) == 0 || rows[0]["scan_after_identity_id"] == nil {
				return "none"
			}
			return fmt.Sprintf("member %d", slices.Index(ranked, fmt.Sprint(rows[0]["scan_after_identity_id"]))+1)
		}
		d := &digestPairWorld{w: w, names: strings.NewReplacer()}
		step := func(label string, limit int) {
			t.Helper()
			// Fixture, the same on both runtimes: a step is admitted once per
			// spacing, so admission is reopened by SQL before each call. The
			// cursor the call resumes from is left as the last call stored it.
			w.exec("UPDATE orchestration_wake_clock SET next_admission_ms=0")
			d.call(label, "digest.wake.step", map[string]any{"budgetMs": 2000, "limit": limit})
			d.got[len(d.got)-1] += " | cursor: " + cursor()
		}
		for i := 1; i <= 4; i++ {
			step(fmt.Sprintf("limit 1, call %d", i), 1)
		}
		step("limit 3", 3)
		step("limit 8", 8)
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "wake step scan", answers)
}
