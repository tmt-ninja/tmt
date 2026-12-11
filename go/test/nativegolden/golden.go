// Package nativegolden keeps native's side of a paired row as committed
// bytes, for a peer that links Rust internals no published binary exposes, so
// the row still compares Go with native after the Rust source is deleted
// (#6938, phase 2). A row asks for native's output of one call by a key; the
// bytes come from one of two places:
//
//   - TMT_GO_GOLDEN_RECORD=<dir>: the row runs its peer (built from the last
//     Rust head) and writes the output under <dir>, to be committed as the
//     package's testdata/native-golden beside a PROVENANCE file.
//   - otherwise: testdata/native-golden/<test path>/<key> of the package. A
//     missing file fails the row; it never skips.
//
// Values that differ between runs (private directories, pane IDs) are stored
// as marks and restored on replay.
package nativegolden

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// EnvRecord names the directory a recording run writes to.
const EnvRecord = "TMT_GO_GOLDEN_RECORD"

var safeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// packageDir is the test package's directory: go test starts there, before
// any row changes directory.
var packageDir, packageDirErr = os.Getwd()

// Recording reports a recording run, in which a row must run its peer.
func Recording() bool { return os.Getenv(EnvRecord) != "" }

// Peer is the peer named by variable in a recording run, and "" otherwise. A
// recording run without the peer fails.
func Peer(t testing.TB, variable string) string {
	t.Helper()
	if !Recording() {
		return ""
	}
	peer := os.Getenv(variable)
	if peer == "" {
		t.Fatalf("recording native output needs %s", variable)
	}
	return peer
}

// Bytes returns native's output for one call of the running row. native runs
// only while recording. marks lists pairs of a run's value and the mark it is
// stored as; an earlier pair wins where two match at one position.
func Bytes(t testing.TB, key string, marks []string, native func() []byte) []byte {
	t.Helper()
	if len(marks)%2 != 0 {
		t.Fatal("nativegolden marks come in pairs")
	}
	var parts []string
	for _, part := range strings.Split(t.Name(), "/") {
		parts = append(parts, fileName(part))
	}
	relative := filepath.Join(append(parts, fileName(key))...)
	if packageDirErr != nil {
		t.Fatal(packageDirErr)
	}
	if dir := os.Getenv(EnvRecord); dir != "" {
		module, err := moduleRoot(packageDir)
		if err != nil {
			t.Fatal(err)
		}
		within, err := filepath.Rel(module, packageDir)
		if err != nil {
			t.Fatal(err)
		}
		output := native()
		path := filepath.Join(dir, within, "testdata", "native-golden", relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		stored := strings.NewReplacer(marks...).Replace(string(output))
		if err := os.WriteFile(path, []byte(stored), 0o644); err != nil {
			t.Fatal(err)
		}
		return output
	}
	stored, err := os.ReadFile(filepath.Join(packageDir, "testdata", "native-golden", relative))
	if err != nil {
		t.Fatalf("no recorded native output for %s (%v); record it with %s", relative, err, EnvRecord)
	}
	restore := make([]string, len(marks))
	for i := 0; i < len(marks); i += 2 {
		restore[i], restore[i+1] = marks[i+1], marks[i]
	}
	return []byte(strings.NewReplacer(restore...).Replace(string(stored)))
}

func fileName(name string) string {
	name = strings.Trim(safeName.ReplaceAllString(name, "_"), "_")
	if name == "" {
		return "_"
	}
	return name
}

func moduleRoot(dir string) (string, error) {
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found")
		}
		dir = parent
	}
}
