// Package nativegolden keeps native's side of a paired row as committed
// bytes, so the row still compares Go with native after the Rust source is
// deleted (#6938, phase 2). A row asks for native's output of one call by a
// key; the bytes come from one of two places:
//
//   - TMT_GO_GOLDEN_RECORD=<dir>: the row runs native (the source-built tmt
//     or peer of the last Rust head) and writes its output under <dir>, to be
//     committed as the package's testdata/native-golden with PROVENANCE.
//   - otherwise: testdata/native-golden/<Test>/<key> of the package. A missing
//     file fails the row; it never skips.
//
// The row's private world directory is stored as the literal <world>, so a
// recording made in one temporary directory replays in another.
package nativegolden

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// EnvRecord names the directory a recording run writes to.
const EnvRecord = "TMT_GO_GOLDEN_RECORD"

const worldMark = "<world>"

var safeKey = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Recording reports a recording run, in which a row must run native.
func Recording() bool { return os.Getenv(EnvRecord) != "" }

// Bytes returns native's bytes for one call of the running row. native runs
// only while recording; world is the row's private directory, or "".
func Bytes(t testing.TB, key, world string, native func() []byte) []byte {
	t.Helper()
	name := filepath.Join(strings.Split(t.Name(), "/")[0], fileKey(key))
	if dir := os.Getenv(EnvRecord); dir != "" {
		package_, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		module, err := moduleRoot(package_)
		if err != nil {
			t.Fatal(err)
		}
		relative, err := filepath.Rel(module, package_)
		if err != nil {
			t.Fatal(err)
		}
		output := native()
		stored := output
		if world != "" {
			stored = bytes.ReplaceAll(output, []byte(world), []byte(worldMark))
		}
		path := filepath.Join(dir, relative, "testdata", "native-golden", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, stored, 0o644); err != nil {
			t.Fatal(err)
		}
		return output
	}
	stored, err := os.ReadFile(filepath.Join("testdata", "native-golden", name))
	if err != nil {
		t.Fatalf("no recorded native output for %s (%v); record it with %s", name, err, EnvRecord)
	}
	if world != "" {
		stored = bytes.ReplaceAll(stored, []byte(worldMark), []byte(world))
	}
	return stored
}

func fileKey(key string) string {
	key = strings.Trim(safeKey.ReplaceAllString(key, "_"), "_")
	if key == "" {
		return "_"
	}
	return key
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
