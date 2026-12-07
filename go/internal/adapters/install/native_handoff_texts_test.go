package install

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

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
