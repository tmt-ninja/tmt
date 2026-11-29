package api

import (
	"encoding/json"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestOpsRecentResponsesProjectsNativeResource(t *testing.T) {
	input := core.RecentResponsePage{
		Items: []core.RecentResponseItem{
			{Sequence: 3, Text: "first\r\n雪", EndedMs: 999, Provider: "codex", OriginalBytes: 10},
			{Sequence: 2, Text: "same final", EndedMs: 1_000, Provider: "claude", OriginalBytes: 16_500,
				Truncated: true, SessionID: new("fixture-session"), InputBatchID: new("fixture-batch"),
				RequestID: new(core.RequestID("req_11111111-1111-4111-8111-111111111111"))},
		},
		DroppedThroughMs: new(uint64(998)), NextBefore: new(uint64(2)),
	}
	doc := projectOpsRecentResponses("fixture", input)
	got, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"identityId":"fixture","items":[{"responseId":"rsp_3","text":"first\r\n雪","endedMs":999,"provider":"codex","truncated":false,"originalBytes":10},{"responseId":"rsp_2","text":"same final","endedMs":1000,"provider":"claude","truncated":true,"originalBytes":16500,"sessionId":"fixture-session","requestId":"req_11111111-1111-4111-8111-111111111111","inputBatchId":"fixture-batch"}],"coverage":{"olderDropped":true,"droppedThroughMs":998},"nextBefore":2}`
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil || !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("page = %s, %v", got, err)
	}
	empty, err := json.Marshal(projectOpsRecentResponses("fixture", core.RecentResponsePage{}))
	if err != nil || string(empty) != `{"identityId":"fixture","items":[],"coverage":{"olderDropped":false}}` {
		t.Fatalf("unknown identity resource = %s, %v", empty, err)
	}
}

// Native api/responses.rs::capture_is_reported_only_for_a_driver_with_hooks_and_follows_the_turn_end_hook.
func TestOpsRecentResponsesShowsExactCaptureAvailability(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	if opsCaptureStatus(nil) != nil {
		t.Fatal("unremembered provider reported capture")
	}
	for _, driver := range []core.DriverName{"gemini", "unknown", "opencode"} {
		if opsCaptureStatus(&driver) != nil {
			t.Fatalf("%s reported capture", driver)
		}
	}
	if state := opsCaptureStatus(new(core.DriverName("pi"))); state == nil || !state.Enabled {
		t.Fatal("per-launch Pi must report capture")
	}
	for _, driver := range []core.DriverName{"claude", "codex", "agy"} {
		if state := opsCaptureStatus(&driver); state == nil || state.Enabled {
			t.Fatalf("missing %s Stop = %+v", driver, state)
		}
	}
	cfg := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg, "hooks.json")
	const hook = `{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":3}]}}`
	if err := os.WriteFile(path, []byte(hook), 0600); err != nil {
		t.Fatal(err)
	}
	if state := opsCaptureStatus(new(core.DriverName("agy"))); state == nil || !state.Enabled {
		t.Fatal("exact Stop must report capture without needing a usage record")
	}
	target := filepath.Join(home, "owned-hooks.json")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../owned-hooks.json", path); err != nil {
		t.Fatal(err)
	}
	if state := opsCaptureStatus(new(core.DriverName("agy"))); state == nil || !state.Enabled {
		t.Fatal("native named hooks allow a link to an owned regular file")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if state := opsCaptureStatus(new(core.DriverName("agy"))); state == nil || state.Enabled {
		t.Fatal("dangling settings link must report capture disabled")
	}
}

// Native api.rs::recent_responses_default_and_explicit_limit_are_admitted_without_an_originator.
func TestOpsRecentResponsesDecoderMatchesNativeBounds(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	for _, fixture := range []struct {
		extra  string
		limit  uint64
		before *uint64
	}{
		{"", 10, nil},
		{`,"limit":1`, 1, nil},
		{`,"limit":10`, 10, nil},
		{`,"limit":50,"before":7`, 50, new(uint64(7))},
		{`,"before":0`, 10, new(uint64(0))},
	} {
		raw := jsontext.Value(`{"identityId":"` + id + `"` + fixture.extra + `}`)
		input, ok := decodeOpsRecentResponses(raw)
		if !ok || input.identityID != core.IdentityID(id) || input.limit != fixture.limit ||
			(input.before == nil) != (fixture.before == nil) ||
			input.before != nil && *input.before != *fixture.before {
			t.Fatalf("decode %s: %+v, %t", raw, input, ok)
		}
	}
	for _, extra := range []string{
		`,"limit":0`, `,"limit":51`, `,"before":-1`, `,"before":null`, `,"limit":null`,
		`,"before":9007199254740992`, `,"extra":true`, `,"limit":10.0`, `,"before":"1"`,
	} {
		raw := jsontext.Value(`{"identityId":"` + id + `"` + extra + `}`)
		if _, ok := decodeOpsRecentResponses(raw); ok {
			t.Fatalf("decoder admitted %s", raw)
		}
	}
	if _, ok := decodeOpsRecentResponses([]byte(`{"identityId":"Ada"}`)); ok {
		t.Fatal("identity names cannot select a response page")
	}
	if _, fault := Decode([]byte(`{"version":1,"operation":"responses.recent","identity":"Ada","input":{"identityId":"` + id + `"}}`)); fault == nil || fault.Code != "API_INPUT_INVALID" {
		t.Fatalf("originator attribution: %v", fault)
	}
}
