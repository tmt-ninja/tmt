package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Ported: TMT-39 durable response integrity (response-integrity.e2e):
// returns the exact full body when the pane renders only a virtualized tail.
func TestResponseIntegrityProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, self, base := w.agentWorld(nil)
		peer := w.mockAgent(base, self.server, map[string]string{"MOCK_MODE": "virtualized"})
		caller.jsonCommand("add", peer.pane, "Virtualized")
		const token = "tmt39-virtualized-response-🙂-日本語"
		lines := []string{"VIRTUALIZED-BEGIN:" + token}
		for index := 1; index <= 200; index++ {
			lines = append(lines, fmt.Sprintf("VIRTUALIZED-LINE-%03d:%s", index, token))
		}
		want := strings.Join(append(lines, "VIRTUALIZED-END:"+token), "\n")
		talk := caller.jsonCommand("talk", "Virtualized", token, "--no-preamble", "--timeout", "8")
		id, _ := talk["requestId"].(string)
		if talk["status"] != "completed" || talk["pane"] != peer.pane || !requestIDShape.MatchString(id) ||
			talk["response"] != want || talk["bodyBytes"] != float64(len(want)) {
			t.Fatalf("talk %v", talk)
		}
		for _, key := range []string{"nonce", "endMarker", "truncated"} {
			if _, has := talk[key]; has {
				t.Fatalf("talk has %s: %v", key, talk)
			}
		}
		peer.waitEvent("summary", id)
		if peer.file(id+".message") != token || peer.file(id+".body") != want {
			t.Fatalf("delivered %q", peer.file(id+".message"))
		}
		reply := peer.replyDocument(id + ".reply")
		if reply["bodyBytes"] != talk["bodyBytes"] || reply["submittedAtMs"] != talk["submittedAtMs"] {
			t.Fatalf("reply %v, talk %v", reply, talk)
		}
		var order []string
		for _, line := range peer.events() {
			if name, rest, _ := strings.Cut(line, " "); rest == id {
				order = append(order, name)
			}
		}
		if !slices.Equal(order, []string{"request", "submitted", "summary"}) {
			t.Fatalf("event order %q", order)
		}
		requireSubset(t, caller.jsonCommand("result", id), map[string]any{"status": "completed", "requestId": id,
			"response": want, "bodyBytes": float64(len(want)), "submittedAtMs": talk["submittedAtMs"]})
		for _, lines := range []string{"100", "2000"} {
			output := caller.jsonCommand("check", "Virtualized", lines)["output"].(string)
			if !strings.Contains(output, "VIRTUALIZED-END:"+token) || strings.Contains(output, "VIRTUALIZED-LINE-100:"+token) {
				t.Fatalf("check %s lines: %q", lines, output)
			}
		}
	})
}
