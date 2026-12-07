package codex

import "testing"

// A Stop that names no turn is native decode_turn's turn end without an
// activity event: the session and the transcript path, nothing else.
func TestTurnlessStopCarriesTheSessionAndTranscriptOnly(t *testing.T) {
	const session = "55555555-5555-4555-8555-555555555555"
	for _, row := range []struct {
		name, payload string
		ok            bool
		transcript    string
	}{
		{"path", `{"hook_event_name":"Stop","session_id":"` + session + `","transcript_path":"/s/r.jsonl"}`, true, "/s/r.jsonl"},
		{"null path", `{"hook_event_name":"Stop","session_id":"` + session + `","transcript_path":null}`, true, ""},
		{"null turn", `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":null}`, true, ""},
		{"a turn", `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"t1"}`, false, ""},
		{"interrupt", `{"hook_event_name":"Interrupt","session_id":"` + session + `"}`, false, ""},
		{"no session", `{"hook_event_name":"Stop","session_id":""}`, false, ""},
	} {
		got, transcript, ok := DecodeTurnlessStop([]byte(row.payload))
		path := ""
		if transcript != nil {
			path = *transcript
		}
		if ok != row.ok || ok && got != session || path != row.transcript {
			t.Errorf("%s = %q, %q, %t; want ok %t, transcript %q", row.name, got, path, ok, row.ok, row.transcript)
		}
	}
}
