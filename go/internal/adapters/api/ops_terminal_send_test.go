//go:build darwin || linux

package api

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// TestTerminalSendLineIsOneNonblankLineOfScriptText is native
// api/terminal_send.rs a_line_is_one_nonblank_line_of_script_text.
func TestTerminalSendLineIsOneNonblankLineOfScriptText(t *testing.T) {
	if line, ok := TerminalSendLine("cargo test -p tmt-ops"); !ok || line != "cargo test -p tmt-ops" {
		t.Fatalf("line = %q, %v", line, ok)
	}
	for _, refused := range []string{"", "   ", "a\nb", "a\r\nb", "a\rb", "a\tb", "a\x1b[2J", "a‮b", strings.Repeat("x", 4097)} {
		if _, ok := TerminalSendLine(refused); ok {
			t.Fatalf("%q was admitted", refused)
		}
	}
	if _, ok := TerminalSendLine(strings.Repeat("x", 4096)); !ok {
		t.Fatal("a 4096-byte line was refused")
	}
}

// TestTerminalSendsListAndAnswerWithNothingOpen follows native
// terminal_send.rs list and answer on a root with no sends, through the
// in-process executor, and the input rules of both decoders. A longer via
// is cut to 64 bytes like native display_name, not refused.
func TestTerminalSendsListAndAnswerWithNothingOpen(t *testing.T) {
	dir := t.TempDir()
	server := Server{Root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}}
	if body, fault := server.Execute(t.Context(), "terminalSends.list", map[string]any{}); fault != nil || string(body) != `{"sends":[]}` {
		t.Fatalf("list = %s, %+v", body, fault)
	}
	// A send is its request (native request_runtime.rs valid_request_id):
	// req_<uuid>; a bare UUID is not one.
	const unknown = "req_11111111-1111-4111-8111-111111111111"
	for _, row := range []struct {
		operation string
		input     map[string]any
		code      string
	}{
		{"terminalSends.list", map[string]any{"extra": 1}, "API_INPUT_INVALID"},
		{"terminalSends.answer", map[string]any{"sendId": unknown, "allow": true}, "TERMINAL_SEND_NOT_OPEN"},
		{"terminalSends.answer", map[string]any{"sendId": unknown, "allow": false, "via": "phone"}, "TERMINAL_SEND_NOT_OPEN"},
		{"terminalSends.answer", map[string]any{"sendId": unknown, "allow": true, "via": strings.Repeat("v", 65)}, "TERMINAL_SEND_NOT_OPEN"},
		{"terminalSends.answer", map[string]any{"sendId": "not-a-request", "allow": true}, "API_INPUT_INVALID"},
		{"terminalSends.answer", map[string]any{"sendId": "11111111-1111-4111-8111-111111111111", "allow": true}, "API_INPUT_INVALID"},
		{"terminalSends.answer", map[string]any{"sendId": unknown}, "API_INPUT_INVALID"},
	} {
		if _, fault := server.Execute(t.Context(), row.operation, row.input); fault == nil || fault.Code != row.code {
			t.Fatalf("%s %v = %+v; want %s", row.operation, row.input, fault, row.code)
		}
	}
}
