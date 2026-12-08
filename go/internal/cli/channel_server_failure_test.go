package cli

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native channel_server_command.rs: a hidden channel server that cannot
// serve publishes a failure and status 1: CHANNEL_UNSUPPORTED for a harness
// with no registered channel, CHANNEL_SERVER_FAILED when the registered
// channel's server stops with an error (Pi's has no stdio server; Claude's
// and Codex's refuse arguments that name no enrollment of this root). The
// cause is not part of the human text (command-output lib.rs write_human),
// and the human line drops the sentence's final full stop, as every native
// error line does (cli-style message.rs line).
func TestHiddenChannelServerFailureSaysNativeDocument(t *testing.T) {
	const binding, generation = "10000000-0000-4000-8000-000000000001", "20000000-0000-4000-8000-000000000002"
	root := home.Root{Dir: t.TempDir()}
	for _, row := range []struct{ harness, want string }{
		{"nope", "error: No message channel is registered for that agent driver\n"},
		{"NOT A HARNESS", "error: No message channel is registered for that agent driver\n"},
		{"pi", "error: The message channel server stopped\n"},
		{"claude", "error: The message channel server stopped\n"},
		{"codex", "error: The message channel server stopped\n"},
	} {
		var stdout, stderr bytes.Buffer
		inv := invocation{path: []string{"__channel-server"}, operands: []string{row.harness, binding, generation, "/nonexistent/channels"}}
		status := application{}.runChannelServerCommand(t.Context(), root, inv, &stdout, &stderr)
		if status != 1 || stderr.String() != row.want || stdout.Len() != 0 {
			t.Errorf("%s: status=%d stdout=%q stderr=%q, want status 1 and %q", row.harness, status, stdout.String(), stderr.String(), row.want)
		}
	}
}
