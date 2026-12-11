package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestActivityHooksShareTheSameTurn(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "channel.log")
	inputs := filepath.Join(dir, "hook-inputs.jsonl")
	peer := filepath.Join(dir, "peer.sh")
	flush := filepath.Join(dir, "flush.sh")
	for path, content := range map[string]string{
		log + ".finish-turn": "",
		peer:                 "cat >> \"$MOCK_HOOK_INPUTS\"\nprintf '\\n' >> \"$MOCK_HOOK_INPUTS\"\n",
		flush:                "exit 0\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MOCK_CHANNEL_LOG", log)
	t.Setenv("MOCK_HOOK_INPUTS", inputs)
	setJSON := func(key string, input any) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, string(raw))
	}
	setJSON("MOCK_PEER", commandDescriptor{Executable: "/bin/sh", Args: []string{peer}})
	setJSON("MOCK_HOOK_FLUSH_WAIT", object{"node": "/bin/sh", "script": flush, "directory": dir})

	const session = "55555555-5555-4555-8555-555555555555"
	if err := activity(session); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(inputs)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("hook input count = %d, want 2", len(lines))
	}
	var turn string
	for i, want := range []string{"UserPromptSubmit", "Stop"} {
		var row object
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil ||
			row["hook_event_name"] != want || row["session_id"] != session {
			t.Fatalf("hook %d = %+v, %v", i, row, err)
		}
		got, _ := row["turn_id"].(string)
		if !core.ValidUUID(got) || (i > 0 && got != turn) {
			t.Fatalf("hook %s turn_id = %q, first turn = %q", want, got, turn)
		}
		turn = got
	}
}
