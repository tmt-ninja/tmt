package serve

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func installRelease(t *testing.T, dir, version, action string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "tmt-colab")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
test "$*" = "serve --upgrade-check --inherit-serve-lock --json --no-open"
%s
echo '{"state":"prepared","version":"%s","spaceId":"space","schema":1}'
`, action, version)
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	receipt := fmt.Sprintf(`{"version":%q,"file_sha256":{"tmt-colab":"%x"}}`, version, sha256.Sum256([]byte(script)))
	if err := os.WriteFile(filepath.Join(dir, "receipt.json"), []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
	return program
}

func TestReleaseSelection(t *testing.T) {
	for _, tc := range []struct {
		name, version   string
		replace, failed bool
	}{
		{"upgrade", "3", true, false},
		{"rollback", "1", true, false},
		{"repack", "2", false, false},
		{"outside", "3", false, false},
		{"changed", "3", false, true},
		{"symlink", "3", false, true},
		{"wrong-space", "3", false, true},
		{"reselected", "3", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			base := filepath.Join(root, "tmt-colab")
			old := filepath.Join(base, "releases", "running")
			var server Server
			var warnings bytes.Buffer
			server.TrackRelease(installRelease(t, old, "2", ""), "2", true, &warnings)
			dir := filepath.Join(base, "releases", "selected")
			if tc.name == "outside" {
				dir = filepath.Join(root, "outside")
			}
			current := filepath.Join(base, "current")
			if err := os.Symlink(dir, current); err != nil {
				t.Fatal(err)
			}
			action := ""
			if tc.name == "reselected" {
				action = `cd "$(dirname "$0")/../.."
unlink current
ln -s releases/running current`
			}
			program := installRelease(t, dir, tc.version, action)
			space := "space"
			switch tc.name {
			case "changed":
				if err := os.WriteFile(program, []byte("changed"), 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Rename(program, program+".real"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(program+".real", program); err != nil {
					t.Fatal(err)
				}
			case "wrong-space":
				space = "another-space"
			}
			r := &server.releaseInfo
			if got := r.check(t.Context(), space); got != tc.replace || (r.next != nil) != tc.replace {
				t.Fatalf("replace=%v next=%v status=%v", got, r.next, r.status())
			}
			if tc.replace && (r.next.program != program || r.next.version != tc.version) {
				t.Fatalf("selected %+v", r.next)
			}
			status := r.status()
			if status["running"] != "2" || (status["restartFailed"] == true) != tc.failed {
				t.Fatal(status)
			}
			if tc.failed || tc.replace {
				if status["installed"] != tc.version {
					t.Fatal(status)
				}
			} else if len(status) != 1 {
				t.Fatal(status)
			}
			if warned := strings.Contains(warnings.String(), "Colab 3 is installed, but 2 is still running"); warned != tc.failed {
				t.Fatalf("warned %q", &warnings)
			}
			if tc.name == "wrong-space" {
				// Not on every tick, then again, less often, and without a second warning.
				if r.check(t.Context(), "space") || r.next != nil {
					t.Fatal("retried without a pause")
				}
				r.retryAt = time.Now()
				if r.check(t.Context(), space) || r.pause != 2*releaseTick || strings.Count(warnings.String(), "\n") != 1 {
					t.Fatalf("pause %s, warned %q", r.pause, &warnings)
				}
				r.retryAt = time.Now()
				if !r.check(t.Context(), "space") || r.next.program != program || r.status()["restartFailed"] != nil {
					t.Fatalf("a check that passes does not replace: %v", r.status())
				}
			}
		})
	}
}
