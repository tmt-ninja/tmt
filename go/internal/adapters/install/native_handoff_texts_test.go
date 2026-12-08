package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A well-formed candidate report that names another installation is refused
// with native's own texts (handoff.rs validate_report :748-776), a malformed
// one with the generic report text (parse_response :734-745). All of them
// remain an invalid report to errors.Is.
func TestCandidateReportRefusalsUseNativeTexts(t *testing.T) {
	current := NativeInstallation{receipt: nativeInstallReceipt{Prefix: "/fixture/prefix"}}
	current.root = current.activationRoot()
	current.executable = filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abc", flavor.Binary)
	next := release.NativeInstalledVersion{Version: "1.2.3-rc.1", Channel: "pr42"}
	active := filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abd", flavor.Binary)
	response := `{"protocol":4,"installation":{"executable":"` + current.Launcher() +
		`","active_executable":"` + active + `","version":"1.2.3-rc.1","changed":true},"error":null}`
	const mismatch = "Candidate installation report does not match the selected release."
	const generic = "Invalid candidate installer report; inspect the active installation before retrying."
	for _, row := range []struct{ name, body, want string }{
		{"another version", strings.Replace(response, `"version":"1.2.3-rc.1"`, `"version":"1.2.4"`, 1), mismatch},
		{"another launcher", strings.Replace(response, current.Launcher(), "/fixture/other/bin/"+flavor.Binary, 1), mismatch},
		{"another release directory", strings.Replace(response, active, "/fixture/unrelated/"+flavor.Binary, 1), mismatch},
		{"another file name", strings.Replace(response, active, filepath.Join(filepath.Dir(active), "other"), 1), mismatch},
		{"release directory is no UUID", strings.Replace(response, "12345678-1234-4234-8234-123456789abd", "current", 1), mismatch},
		{"no parent", strings.Replace(response, active, "/", 1), "Invalid candidate installation path."},
		{"empty path", strings.Replace(response, active, "", 1), "Invalid candidate installation path."},
		{"root spelled twice", strings.Replace(response, active, "//", 1), "Invalid candidate installation path."},
		{"root with a dot", strings.Replace(response, active, "/.", 1), "Invalid candidate installation path."},
		// Go-only: native reads a trailing slash as the same path and accepts it.
		{"trailing slash", strings.Replace(response, active, active+"/", 1), generic},
		{"omitted", `{"protocol":4,"installation":null,"error":null}`, "Candidate installer omitted its installation report."},
		{"missing member", strings.Replace(response, `,"changed":true`, "", 1), generic},
		{"unchanged but another release", strings.Replace(response, `"changed":true`, `"changed":false`, 1), generic},
	} {
		_, err := decodeNativePRParentActivation(ports.Bounded{Stdout: []byte(row.body)}, current, next)
		if err == nil || err.Error() != row.want || !errors.Is(err, errNativeHandoffReport) {
			t.Errorf("%s: %v, want %q as an invalid report", row.name, err, row.want)
		}
	}
}

// Native publication.rs ActivatedError: one text for every failure after the
// pointer moved, with the cause kept.
func TestActivatedFailureUsesNativeText(t *testing.T) {
	cause := errors.New("link refused")
	err := error(nativeActivatedError{cause})
	if err.Error() != "Release activated, but installation finalization failed; retry to repair command links: link refused" ||
		!errors.Is(err, cause) {
		t.Fatalf("activated failure = %q", err)
	}
}

// Native handoff.rs Unsupported: the advice, then "(probe: <reason>)". The
// rows marked native are held by handoff/tests.rs :223-234, :300-306,
// :340-345, :375-379 and :409-419.
func TestUnsupportedInstallerNamesTheProbeReason(t *testing.T) {
	advice := ErrNativeHandoffUnsupported.Error()
	noisy := append([]byte("warn\t\nline "), strings.Repeat("y", 400)...)
	for _, row := range []struct {
		name    string
		probe   ports.Bounded
		err     error
		strict  bool
		want    string
		prefix  bool
		version int
	}{
		{name: "native: field differs", probe: ports.Bounded{Stdout: []byte(`{"protocol":1}`)}, version: 3,
			want: ` (probe: JSON mismatch: field "protocol": expected 3, got 1)`},
		{name: "native: unexpected field", probe: ports.Bounded{Stdout: []byte(`{"protocol":3,"extra":true}`)}, version: 3,
			want: ` (probe: JSON mismatch: unexpected field "extra")`},
		{name: "native: invalid JSON", probe: ports.Bounded{Stdout: []byte("old installer")}, version: 3,
			want: " (probe: invalid JSON: ", prefix: true},
		{name: "native: timeout", err: context.DeadlineExceeded, version: 3, want: " (probe: timed out after 1500ms (limit 30000ms))"},
		{name: "native: exit with stderr", probe: ports.Bounded{ExitCode: 2, Stderr: []byte("bad\x1b[31m\n")}, version: 3,
			want: " (probe: exited with code 2, stderr: bad [31m)"},
		{name: "native: spawn", err: process.ErrChildNotStarted, version: 3, want: " (probe: command failed (Spawn))"},
		{name: "exit without stderr", probe: ports.Bounded{ExitCode: 1}, version: 3, want: " (probe: exited with code 1)"},
		{name: "signal", probe: ports.Bounded{ExitCode: -1, Signal: 9}, version: 3, want: " (probe: terminated by signal 9)"},
		{name: "output limit", probe: ports.Bounded{Truncated: true}, err: process.ErrOutputLimit, version: 3, want: " (probe: command failed (OutputLimit))"},
		{name: "another failure", err: errors.New("pipe"), version: 3, want: " (probe: command failed (Io))"},
		{name: "missing field", probe: ports.Bounded{Stdout: []byte(`{}`)}, version: 4, want: ` (probe: JSON mismatch: missing field "protocol" (expected 4))`},
		{name: "not an object", probe: ports.Bounded{Stdout: []byte(`[ 4 ]`)}, version: 4, want: " (probe: JSON mismatch: expected JSON object, got [4])"},
		{name: "text instead of number", probe: ports.Bounded{Stdout: []byte(`{"protocol":"4"}`)}, version: 4,
			want: ` (probe: JSON mismatch: field "protocol": expected 4, got "4")`},
		// Go-only: a PR probe with a repeated member keeps the advice alone.
		{name: "repeated member, PR", probe: ports.Bounded{Stdout: []byte(`{"protocol":4,"protocol":4}`)}, strict: true, version: 4},
	} {
		err := nativeProbeRefusal(row.probe, row.err, 1500*time.Millisecond, 30*time.Second, row.version, row.strict)
		if err == nil || !errors.Is(err, ErrNativeHandoffUnsupported) {
			t.Errorf("%s: %v is not the unsupported installer", row.name, err)
			continue
		}
		if got := err.Error(); row.prefix && !strings.HasPrefix(got, advice+row.want) || !row.prefix && got != advice+row.want {
			t.Errorf("%s: %q, want %q", row.name, got, advice+row.want)
		}
	}
	for _, version := range []int{3, 4} {
		body := []byte(`{"protocol":` + string(rune('0'+version)) + `}`)
		if err := nativeProbeRefusal(ports.Bounded{Stdout: body}, nil, time.Second, 30*time.Second, version, version == 4); err != nil {
			t.Errorf("protocol %d probe refused: %v", version, err)
		}
	}
	// Native :409-419: the excerpt holds no control character and at most 256 bytes.
	err := nativeProbeRefusal(ports.Bounded{Stdout: []byte(`{"protocol":3}`), Stderr: noisy}, nil, time.Second, 30*time.Second, 3, false)
	message := err.Error()
	excerpt := strings.TrimSuffix(strings.SplitN(message, "unexpected stderr: ", 2)[1], ")")
	if !strings.Contains(message, "(probe: unexpected stderr: warn") || strings.ContainsFunc(message, unicode.IsControl) || len(excerpt) > 256 {
		t.Errorf("unexpected stderr message = %q (excerpt %d bytes)", message, len(excerpt))
	}
	// Lossy UTF-8, a control character as a space, cut before the byte limit
	// (the two-byte letter would be bytes 8 and 9), then trimmed.
	if got := sanitizeNativeProbeExcerpt([]byte(" \x00a\xffb\u00e9 "), 8); got != "a\ufffdb" {
		t.Errorf("sanitized excerpt = %q", got)
	}
}

// Native handoff.rs :704-730 and :540-545.
func TestHandoffStagingTextsAndModes(t *testing.T) {
	cleanup := errors.New("directory not empty")
	if err := nativeStagingCleanup(nil, cleanup); err == nil ||
		err.Error() != "Native installation completed, but owned staging cleanup failed: directory not empty" || !errors.Is(err, cleanup) {
		t.Errorf("cleanup after success = %v", err)
	}
	refused := errors.New("refused")
	if err := nativeStagingCleanup(refused, cleanup); err == nil ||
		err.Error() != "refused; owned staging cleanup failed: directory not empty" || !errors.Is(err, refused) {
		t.Errorf("cleanup after failure = %v", err)
	}
	if err := nativeStagingCleanup(refused, nil); err != refused {
		t.Errorf("no cleanup failure changed the outcome: %v", err)
	}
	// A failed publish that cannot remove its own staging (publication.rs
	// :455-474); the outcome's class survives.
	if err := nativePublishCleanup(refused, cleanup); err == nil ||
		err.Error() != "refused; owned staging cleanup failed: directory not empty" || !errors.Is(err, refused) || !errors.Is(err, cleanup) {
		t.Errorf("publish cleanup after failure = %v", err)
	}
	if err := nativePublishCleanup(nil, cleanup); err == nil ||
		err.Error() != "Native installation failed; owned staging cleanup failed: directory not empty" {
		t.Errorf("publish cleanup without an outcome = %v", err)
	}
	if err := nativePublishCleanup(errNativeReleaseChanged, nil); err != errNativeReleaseChanged {
		t.Errorf("no cleanup failure changed the outcome: %v", err)
	}
	dir := t.TempDir()
	files := map[string][]byte{"tmt": []byte("a"), "tmt-driver-herdr": []byte("b"), "tool": []byte("c"), "LICENSE": []byte("d")}
	executable := map[string]bool{"tmt": true, "tool": true}
	request := nativeHandoffRequest{Archive: filepath.Join(dir, "a.tar.gz"), Manifest: filepath.Join(dir, "dist-manifest.json")}
	if err := stageNativeHandoff(dir, files, executable, []byte("archive"), []byte("manifest"), request); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{
		"candidate/tmt": 0700, "candidate/tool": 0700, "candidate/tmt-driver-herdr": 0600, "candidate/LICENSE": 0600,
		"a.tar.gz": 0600, "dist-manifest.json": 0600, "candidate": 0700,
	} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v (%v), want %o", name, info.Mode(), err, want)
		}
	}
}
