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
			server.TrackRelease(installRelease(t, old, "2", ""), "2", true, nil)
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
			if tc.name == "wrong-space" {
				if r.check(t.Context(), "space") || r.next != nil {
					t.Fatal("retried failed release")
				}
			}
		})
	}
}

// A check can fail for reasons that pass, so one failure must not strand the
// serve on its release.
func TestReleaseCheckedAgainAfterItFails(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	base := filepath.Join(root, "tmt-colab")
	var server Server
	var warned bytes.Buffer
	server.TrackRelease(installRelease(t, filepath.Join(base, "releases", "running"), "2", ""), "2", true, &warned)
	dir := filepath.Join(base, "releases", "selected")
	installRelease(t, dir, "3", `cd "$(dirname "$0")"
echo checked >>checks
test ! -e unready`)
	must(t, os.Symlink(dir, filepath.Join(base, "current")))
	unready := filepath.Join(dir, "unready")
	must(t, os.WriteFile(unready, nil, 0600))
	r := &server.releaseInfo
	checks := func() int {
		raw, err := os.ReadFile(filepath.Join(dir, "checks"))
		must(t, err)
		return strings.Count(string(raw), "checked")
	}
	for i, wait := range []time.Duration{5, 10, 20, 40, 80, 160, 300, 300} {
		// The next tick comes before the release is due again and runs nothing.
		for range 2 {
			if r.check(t.Context(), "space") {
				t.Fatal("a release that failed its check took over")
			}
		}
		if status := r.status(); checks() != i+1 || r.wait != wait*time.Second || status["installed"] != "3" || status["restartFailed"] != true {
			t.Fatal(checks(), r.wait, status)
		}
		r.retryAt = time.Now()
	}
	must(t, os.Remove(unready))
	if !r.check(t.Context(), "space") || r.next == nil || r.next.version != "3" {
		t.Fatal("the release was not taken", r.status())
	}
	if status := r.status(); status["restartFailed"] == true {
		t.Fatal(status)
	}
	want := "Colab 2 is still running: installed release 3 did not pass its check. Run tmt colab stop, then tmt colab serve --background.\n"
	if warned.String() != want {
		t.Fatalf("warned %q", warned.String())
	}
}
