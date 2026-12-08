package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

type refusingWriter struct{ err error }

func (w refusingWriter) Write([]byte) (int, error) { return 0, w.err }

// Native main.rs:98-112: an I/O failure of the api command is one line on
// stderr, 'error: Could not write CLI output: {error}', and status 1
// (api_command.rs execute :134-136 returns the write's error to main).
func TestAPIOutputFailureSaysNativeLine(t *testing.T) {
	private := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "TMT_HOME", home.EnvHome} {
		t.Setenv(key, private)
	}
	input, request, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if _, err := request.WriteString(`{"version":1,"operation":"capabilities","input":{}}`); err != nil {
		t.Fatal(err)
	}
	if err := request.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	status := application{stdin: input}.runAPI(nil, refusingWriter{errors.New("reader went away")}, &stderr)
	// The line and its prefix are native's. What follows the colon is Go's
	// own error text (native's is the io::Error's Display, "Broken pipe (os
	// error 32)"): this row does not pin it.
	const prefix = "error: Could not write CLI output: "
	got := stderr.String()
	if status != 1 || !strings.HasPrefix(got, prefix) || !strings.HasSuffix(got, "\n") ||
		strings.Count(got, "\n") != 1 || len(got) == len(prefix)+1 {
		t.Fatalf("status %d, stderr %q; want 1 and one line %q with a cause", status, got, prefix)
	}
}
