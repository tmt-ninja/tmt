package api

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestBoardReadsRejectInvalidInputBeforeStorage(t *testing.T) {
	for _, op := range []string{boardFlow, boardMembers, boardConfig, boardRooms, boardInbox} {
		if !SupportsOperation(op) {
			t.Errorf("missing %s", op)
		}
		inputs := []string{`{"extra":true}`, `[]`, `null`}
		if op == boardFlow {
			inputs = append(inputs, `{"cursor":null}`, `{"cursor":1}`, `{"cursor":" "}`, `{"cursor":"a","cursor":"b"}`)
		} else {
			inputs = append(inputs, `{"cursor":"a"}`)
		}
		for _, input := range inputs {
			var s requestSession
			_, fault := s.respondBoard(t.Context(), Request{Operation: op, Input: jsontext.Value(input)}, 1)
			if fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
				t.Fatalf("%s %s: %v", op, input, fault)
			}
		}
	}
}

func TestBoardInboxRequiresExactRecipientAndBoundedLimitBeforeOpeningStorage(t *testing.T) {
	const id = `"identityId":"11111111-1111-4111-8111-111111111111"`
	for _, input := range []string{`{}`, `{"identityId":"Ada"}`, `{"identityId":null}`, `{"identityId":"00000000-0000-0000-0000-000000000000"}`,
		`{` + id + `,` + id + `}`, `{` + id + `,"from":"other"}`,
		`{` + id + `,"originatorId":"Ada"}`, `{` + id + `,"originatorId":null}`, `{` + id + `,"limit":null}`, `{` + id + `,"limit":0}`,
		`{` + id + `,"limit":201}`, `{` + id + `,"limit":1.5}`, `{` + id + `,"limit":"1"}`} {
		var s requestSession
		if _, fault := s.readBoardInbox(t.Context(), jsontext.Value(input)); fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
			t.Fatalf("input %s: %v", input, fault)
		}
	}
}

func TestBoardFlowWindowChoicesAndCursorIsolation(t *testing.T) {
	s := requestSession{root: storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	const now = 40 * core.RetentionDayMs
	for _, input := range []string{`{"window":null}`, `{"window":""}`, `{"window":60}`, `{"window":"1H"}`, `{"window":"31d"}`, `{"window":"1m"}`} {
		if _, fault := s.readBoardFlow(t.Context(), jsontext.Value(input), now); fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
			t.Fatalf("invalid %s: %v", input, fault)
		}
	}
	var cursor string
	for _, tc := range []struct {
		name            string
		seconds, bucket uint64
	}{
		{"", 3600, 1800}, {"1h", 3600, 60}, {"60s", 60, 1}, {"5m", 300, 5}, {"10m", 600, 10}, {"30m", 1800, 30},
		{"3h", 10800, 1800}, {"6h", 21600, 1800}, {"1d", 86400, 1800}, {"7d", 604800, 1800}, {"30d", 2592000, 1800},
	} {
		kinds := []core.ExchangeFlowKind{"talk", "reply"}
		if tc.bucket == 1800 {
			kinds = append(kinds, "result", "ack")
		}
		for _, unchanged := range []bool{false, true} {
			input := map[string]string{}
			if tc.name != "" {
				input["window"] = tc.name
			}
			if cursor != "" {
				input["cursor"] = cursor
			}
			payload, _ := json.Marshal(input)
			got, fault := s.readBoardFlow(t.Context(), payload, now)
			if fault != nil {
				t.Fatal(fault)
			}
			doc := got.(boardFlowDocument)
			if !slices.Equal(doc.Kinds, kinds) || doc.Unchanged != unchanged || doc.BucketMs != tc.bucket*1000 || doc.SinceMs != now-tc.seconds*1000 || (doc.Cursor == cursor) != unchanged {
				t.Fatalf("%s: %+v", payload, doc)
			}
			cursor = doc.Cursor
		}
	}
}

func TestBoardFlowCursorIsSessionAndWindowScoped(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	open := func() *requestSession {
		s := &requestSession{root: root}
		t.Cleanup(func() {
			if err := s.close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	const bucket = core.ExchangeFlowBucketMs
	read := func(s *requestSession, now uint64, cursor string, unchanged bool) string {
		t.Helper()
		input := map[string]string{}
		if cursor != "" {
			input["cursor"] = cursor
		}
		raw, _ := json.Marshal(input)
		result, fault := s.respondBoard(t.Context(), Request{Operation: boardFlow, Input: raw}, now)
		if fault != nil {
			t.Fatal(fault)
		}
		doc := result.(boardFlowDocument)
		wire, err := json.Marshal(doc)
		var fields map[string]jsontext.Value
		if err != nil || json.Unmarshal(wire, &fields) != nil {
			t.Fatalf("wire %q: %v", wire, err)
		}
		if unchanged && fields["rows"] != nil || !unchanged && string(fields["rows"]) != "[]" {
			t.Fatalf("unchanged=%v wire %s", unchanged, wire)
		}
		if doc.Cursor == "" || doc.Unchanged != unchanged || (doc.Cursor == cursor) != unchanged || doc.ObservedAtMs != now || doc.SinceMs != core.ExchangeFlowBucket(now-2*bucket) || doc.BucketMs != bucket || (doc.Rows == nil) != unchanged {
			t.Fatalf("unexpected flow: %+v", doc)
		}
		return doc.Cursor
	}
	s := open()
	cursor := read(s, 4*bucket, "", false)
	read(s, 4*bucket+1, cursor, true)
	read(open(), 4*bucket+1, cursor, false)
	next := read(s, 5*bucket, cursor, false)
	read(s, 5*bucket+1, next, true)
	read(s, 5*bucket+2, cursor, false)
}
