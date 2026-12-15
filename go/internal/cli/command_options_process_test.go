package cli

import (
	"strings"
	"testing"
)

// Ported: command option ownership (command-options.e2e): preserves root
// options and literal payloads through send, reply, and read.
func TestCommandOptionsProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, self, _ := w.agentWorld(nil)
		caller.jsonCommand("this", "GrammarPeer")
		caller.jsonCommand("preamble", "set", "GrammarPeer", "MUST NOT BE INJECTED")
		marker := w.paneMarker(self.server, self.pane)
		const message = "--json --timeout=0 literal payload"
		// --json leads: after "--" every word is payload.
		sent := caller.run("--json", "--timeout=10", "--delay=0", "--no-preamble", "send", "GrammarPeer", "--", message)
		doc := w.documentOf(sent, nil)
		id, _ := doc["requestId"].(string)
		if sent.ExitCode != 0 || doc["response"] != "mock-agent response: "+message || !requestIDShape.MatchString(id) {
			t.Fatalf("send %+v %v", sent, doc)
		}
		self.waitEvent("summary", id)
		if got := self.file(id + ".message"); got != message {
			t.Fatalf("delivered %q", got)
		}
		read := w.documentOf(caller.run("--json", "--lines=0", "read", "GrammarPeer"), nil)
		if read["lines"] != float64(0) || !strings.Contains(read["output"].(string), "mock-agent summary: "+message) {
			t.Fatalf("read %v", read)
		}
		if w.paneMarker(self.server, self.pane) != marker {
			t.Fatal("send changed the binding")
		}
	})
}
