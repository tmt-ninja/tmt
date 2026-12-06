package api

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

// keptReplies.add (#7071) answers in native storage/requests/kept.rs add_kept_reply bytes on one
// seeded world: an already kept request final, another person's request, missing and noncanonical
// keys, a removed final kept again and a direct terminal final pinned for the person. Only the
// created ids are masked; the clock is one fixed value for both runtimes.
func TestAPIKeptReplyAddMatchesNativeBytes(t *testing.T) {
	const (
		direct  = "req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410001"
		other   = "req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410003"
		unknown = "req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410009"
	)
	at := time.Now().UnixMilli() - 20_000
	answer := strings.Repeat("answer 🐈", 90)
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		member, stranger := w.identity("Kept Member"), w.identity("Kept Stranger")
		person, _ := w.api("user.identity", map[string]any{}).body["identityId"].(string)
		if person == "" {
			t.Fatal("no configured user identity")
		}
		for _, seed := range []struct{ id, attempt, owner string }{{direct, "direct", person}, {other, "other", stranger}} {
			w.exec(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
				originator_kind,originator_identity_id,wait_active,status,inject_preamble,cadence_reserved,
				prepared_at_ms,expires_at_ms,retention_expires_at_ms,response_submitted_at_ms,retention_days,keep_reply)
				VALUES (?,?,'inbox',?,'explicit',?,0,'sent',0,0,?,?,?,?,1,1)`,
				seed.attempt, seed.id, member, seed.owner, at-500, at-1, at+500_000, at)
			w.exec(`INSERT INTO request_responses(request_id,attempt_id,route_kind,route_recipient_identity_id,
				body,body_bytes,submitted_at_ms,response_expires_at_ms) VALUES (?,?,'inbox',?,?,?,?,?)`,
				seed.id, seed.attempt, member, answer, len(answer), at, at+500_000)
		}
		w.exec(`INSERT INTO recent_responses(sequence,identity_id,text,ended_ms,provider,truncated,session_id,
			expires_ms,original_bytes,ordinary_dropped) VALUES (7,?,'terminal final',?,'pi',0,'fixture-session',?,14,0)`,
			member, at, at+600_000)
		mask := func(data []byte) string {
			text := strings.ReplaceAll(string(data), member, "<member>")
			return strings.ReplaceAll(strings.ReplaceAll(text, stranger, "<stranger>"), person, "<person>")
		}
		var out []string
		add := func(input any, status int) map[string]any {
			t.Helper()
			res := w.api("keptReplies.add", input)
			if res.status != status {
				t.Fatalf("keptReplies.add %v = %d %s", input, res.status, res.stdout)
			}
			out = append(out, mask(res.stdout))
			return res.body
		}
		add(map[string]any{"key": direct}, 0)
		add(map[string]any{"key": other}, 1)
		add(map[string]any{"key": unknown}, 1)
		add(map[string]any{"key": "rsp_9"}, 1)
		add(map[string]any{"key": "rsp_01"}, 1)
		if removed := w.api("keptReplies.remove", map[string]any{"key": direct}); removed.status != 0 {
			t.Fatalf("remove = %s", removed.stdout)
		}
		add(map[string]any{"key": direct}, 0)
		if source := add(map[string]any{"key": "rsp_7"}, 0)["source"]; source != "terminal" {
			t.Fatalf("rsp_7 source = %v", source)
		}
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		pins := w.query(db, "SELECT kept_owner_identity_id AS owner FROM recent_responses WHERE sequence=7")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if len(pins) != 1 || pins[0]["owner"] != person {
			t.Fatalf("terminal pin = %v", pins)
		}
		answers[w.rt.name] = strings.Join(out, "")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("keptReplies.add bytes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}
