package api

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// requests.list results and answers views, and requests.show, for capture-only replies (#7128,
// schema 102): the board's read of a message to an agy seat whose turn final is the request's
// reply. Three requests from the person:
//   - recorded: the capture answered and its final is the request's reply.
//   - refused: the final could not be kept (reply_refusal), which leaves the request open.
//   - pending: the capture has not bound a turn yet.
//
// The answers are compared as bytes. The masked fields are the created ids, the *Ms clock
// values and the changePosition tokens.
func TestAPICaptureOnlyRepliesMatchNativeBytes(t *testing.T) {
	const (
		recorded = "req_b162a0a1-b7c4-4f16-a2a2-aa3dd1410001"
		refused  = "req_b162a0a1-b7c4-4f16-a2a2-aa3dd1410002"
		pending  = "req_b162a0a1-b7c4-4f16-a2a2-aa3dd1410003"
	)
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	position := regexp.MustCompile(`"changePosition":"[^"]*"`)
	at := time.Now().UnixMilli() - 20_000
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		seat := w.identity("Agy Seat")
		person, _ := w.api("user.identity", map[string]any{}).body["identityId"].(string)
		if person == "" {
			t.Fatal("no configured user identity")
		}
		for i, id := range []string{recorded, refused, pending} {
			w.exec(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
				originator_kind,originator_identity_id,wait_active,status,inject_preamble,cadence_reserved,
				prepared_at_ms,expires_at_ms,retention_expires_at_ms,retention_days,message_text,message_bytes,message_expires_at_ms)
				VALUES (?,?,'inbox',?,'explicit',?,0,'sent',0,0,?,?,?,1,?,10,?)`,
				"attempt"+id[len(id)-1:], id, seat, person, at-500+int64(i), at+400_000, at+500_000, "question "+id[len(id)-1:], at+500_000)
		}
		w.exec(`INSERT INTO recent_responses(sequence,identity_id,text,ended_ms,provider,truncated,session_id,
			expires_ms,original_bytes,ordinary_dropped) VALUES (5,?,'agy final',?,'agy',0,'agy-session',?,9,0)`,
			seat, at, at+600_000)
		for _, seed := range []struct {
			id      string
			refusal any
		}{{recorded, nil}, {refused, "too_large"}} {
			w.exec(`INSERT INTO request_passthrough(request_id,delivered_at_ms,state,bound_session,bound_at_ms,
				answer_text,answer_truncated,answer_provider,answer_ended_ms,settled_at_ms,answer_response,
				prompt_text,records_reply,reply_refusal)
				VALUES (?,?,'answered','agy-session',?,'agy final',0,'agy',?,?,5,'typed prompt',1,?)`,
				seed.id, at-400, at-300, at, at, seed.refusal)
		}
		w.exec(`INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply)
			VALUES (?,?,'pending','typed prompt',1)`, pending, at-400)
		w.exec(`UPDATE request_attempts SET response_submitted_at_ms=? WHERE request_id=?`, at, recorded)
		w.exec(`INSERT INTO request_responses(request_id,attempt_id,route_kind,route_recipient_identity_id,
			body,body_bytes,submitted_at_ms,response_expires_at_ms) VALUES (?,'attempt1','inbox',?,'agy final',9,?,?)`,
			recorded, seat, at, at+500_000)
		mask := func(data []byte) string {
			text := strings.ReplaceAll(strings.ReplaceAll(string(data), seat, "<seat>"), person, "<person>")
			return position.ReplaceAllString(clock.ReplaceAllString(text, `"$1":0`), `"changePosition":"<p>"`)
		}
		var out []string
		read := func(operation string, input map[string]any) {
			t.Helper()
			res := w.api(operation, input)
			if res.status != 0 {
				t.Fatalf("%s %v = %d %s", operation, input, res.status, res.stdout)
			}
			out = append(out, operation+" "+mask(res.stdout))
		}
		read("requests.list", map[string]any{"view": "results", "originatorId": person, "recipientId": seat, "limit": 10})
		read("requests.list", map[string]any{"view": "answers", "originatorId": person, "limit": 10})
		for _, id := range []string{recorded, refused, pending} {
			read("requests.show", map[string]any{"requestId": id})
		}
		answers[w.rt.name] = strings.Join(out, "\n")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("capture-only reply reads differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}
