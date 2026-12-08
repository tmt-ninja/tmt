package cli

import (
	"bytes"
	"errors"
	"os"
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
	if want := "error: Could not write CLI output: reader went away\n"; status != 1 || stderr.String() != want {
		t.Fatalf("status %d, stderr %q; want 1 and %q", status, stderr.String(), want)
	}
}
