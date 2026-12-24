package colabcmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

// A busy machine takes longer than a second to say which agent asks (#8836).
// That is no agent without an identity, and one that cannot be checked is
// told so instead of being sent to --as.
func TestABlockCommandWaitsForItsAgentsName(t *testing.T) {
	c, run := testLocalCommand(t)
	t.Setenv("TMT_AGENT", "")
	id := run("page", "create", "--title", "Busy", "--no-open")["pageId"].(string)
	block := run("block", "insert", id, "--type", "paragraph", "--text", "Text")["blockIds"].([]any)[0].(string)
	c.core = filepath.Join(t.TempDir(), "core")
	answer := func(show string) {
		t.Helper()
		script := "#!/bin/sh\ncase \"$*\" in\n\"identity show --json\") " + show + ";;\n*) exit 1;;\nesac\n"
		if err := os.WriteFile(c.core, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMT_AGENT", "1")
	refused := func(want error) {
		t.Helper()
		if err := c.local(t.Context(), []string{"block", "lock", id, block}); !errors.Is(err, want) {
			t.Fatalf("%v, want %v", err, want)
		}
	}
	answer(`echo '{"error":{"code":"IDENTITY_REQUIRED"}}'; exit 1`)
	refused(errNoHolder)
	answer(`echo '{"error":{"code":"IDENTITY_ERROR"}}'; exit 1`)
	refused(serve.ErrIdentityUnverified)

	answer(`sleep 1.3; echo '{"identity":{"id":"` + newID() + `","name":"Writer"}}'`)
	if lock := run("block", "lock", id, block); lock["holder"] != "Writer" {
		t.Fatal(lock)
	}
}
