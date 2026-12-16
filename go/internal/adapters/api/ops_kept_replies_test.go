package api

import (
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestOpsKeptReplyDecoderMatchesNativeBounds(t *testing.T) {
	for _, tc := range []struct {
		operation string
		input     string
		ok        bool
	}{
		{opsKeptAdd, `{"key":"msg_req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410001"}`, true},
		{opsKeptAdd, `{"key":"msg_rsp_7"}`, false},
		{opsKeptRemove, `{"key":"msg_req_invalid"}`, false},
		{opsKeptList, `{}`, true},
		{opsKeptList, `{"limit":64,"memberId":null,"before":{"atMs":9007199254740991,"key":"rsp_7"}}`, true},
		{opsKeptList, `{"limit":0}`, false},
		{opsKeptList, `{"limit":65}`, false},
		{opsKeptList, `{"memberId":"00000000-0000-0000-0000-000000000000"}`, false},
		{opsKeptList, `{"before":{"atMs":0,"key":"rsp_7"}}`, false},
		{opsKeptList, `{"before":{"atMs":9007199254740992,"key":"rsp_7"}}`, false},
		{opsKeptList, `{"before":{"atMs":1,"key":"rsp_7","extra":0}}`, false},
		{opsKeptShow, `{"key":"req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410001"}`, true},
		{opsKeptShow, `{"key":"rsp_9007199254740991"}`, true},
		{opsKeptShow, `{"key":"rsp_9007199254740992"}`, false},
		{opsKeptShow, `{"key":"rsp_01"}`, false},
		{opsKeptShow, `{"key":"rsp_0"}`, false},
		{opsKeptRemove, `{"key":"rsp_7"}`, true},
		{opsKeptRemove, `{"key":"rsp_7","key":"rsp_8"}`, false},
		{opsKeptRemove, `{"key":"rsp_7","identityId":"other"}`, false},
	} {
		t.Run(tc.operation+"/"+tc.input, func(t *testing.T) {
			_, ok := decodeOpsKept(tc.operation, jsontext.Value(tc.input))
			if ok != tc.ok {
				t.Fatalf("input accepted = %t, want %t", ok, tc.ok)
			}
		})
	}
}

func TestOpsKeptChecksInputAndConfigBeforeOpeningStorage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "uncreated")
	calls := 0
	s := requestSession{root: home.Root{Dir: root}, resolveUserName: func() (string, error) {
		calls++
		return "", errors.New("invalid fixture settings")
	}}
	for _, tc := range []struct {
		input, code string
		calls       int
	}{
		{`{"key":"rsp_0"}`, "API_INPUT_INVALID", 0},
		{`{"key":"rsp_1"}`, "CONFIG_ERROR", 1},
	} {
		_, fault := s.respondOpsKept(t.Context(), Request{Operation: opsKeptShow, Input: jsontext.Value(tc.input)})
		if fault == nil || fault.Code != tc.code || calls != tc.calls {
			t.Fatalf("response = %+v, config calls = %d", fault, calls)
		}
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kept replies opened storage first: %v", err)
	}
}

// Every operation starts a fresh CLI. The sent side can be kept before an
// answer exists, without changing either participant's attention state.
func TestKeptSentMessageThroughAPI(t *testing.T) {
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		if w.rt.name != "go" {
			t.Skip("sent pins are a Go extension")
		}
		member := w.identity("Kept Member")
		person := w.api("user.identity", map[string]any{}).body["identityId"]
		const id = "req_0484a45e-1111-4111-8111-111111111111"
		const text = "Can we ship this?"
		now := time.Now().UnixMilli()
		w.exec(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,originator_kind,originator_identity_id,
 wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,retention_days,
 message_text,message_bytes,message_expires_at_ms,attention_revision,recipient_attention_revision)
 VALUES('prompt',?,'inbox',?,'explicit',?,0,'sent',0,0,?,?,?,1,?,?,?,3,2)`, id, member, person, now, now+10000, now+600000, text, len(text), now+600000)
		key := map[string]any{"key": "msg_" + id}
		before := w.cursor()
		added := w.api(opsKeptAdd, key)
		if added.status != 0 || added.body["source"] != "sent" || added.body["memberId"] != member || added.body["excerpt"] != text || added.body["key"] != key["key"] {
			t.Fatalf("add %s", added.stdout)
		}
		after := w.cursor()
		if before == after {
			t.Fatal("pin did not advance cursor")
		}
		listed := w.api(opsKeptList, map[string]any{"memberId": member, "limit": 64})
		if !reflect.DeepEqual(listed.body["items"], []any{added.body}) {
			t.Fatalf("list %s", listed.stdout)
		}
		detail := w.api(opsKeptShow, key)
		if detail.body["text"] != text || detail.body["source"] != "sent" || detail.body["truncated"] != false || w.cursor() != after {
			t.Fatalf("show %s", detail.stdout)
		}
		removed := w.api(opsKeptRemove, key)
		if removed.body["removed"] != true || w.cursor() == after {
			t.Fatalf("remove %s", removed.stdout)
		}
		if shown := w.api(opsKeptShow, key); shown.status == 0 {
			t.Fatalf("removed pin still visible %s", shown.stdout)
		}
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var intact bool
		if err = db.QueryRow(`SELECT attention_revision=3 AND recipient_attention_revision=2 AND attention_acknowledged_revision=0 AND recipient_attention_acknowledged_revision=0 AND keep_reply=0 FROM request_attempts WHERE request_id=?`, id).Scan(&intact); err != nil || !intact {
			t.Fatalf("request state changed: %v", err)
		}
	})
}
