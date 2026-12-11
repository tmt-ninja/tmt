//go:build darwin || linux

package api

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsCommandTargetRefusesUnavailableDirectoryAndInvalidInput(t *testing.T) {
	absent := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
	for _, input := range []string{`{}`, `{"identityId":"Fixture"}`, `{"identityId":"11111111-1111-4111-8111-111111111111","cwd":"/tmp"}`} {
		_, fault := absent.respondOpsCommandTarget(t.Context(), Request{Operation: opsTerminalCommandTarget, Input: []byte(input)})
		if fault == nil || fault.Code != "API_INPUT_INVALID" || absent.store != nil {
			t.Fatalf("invalid input %s = %v", input, fault)
		}
	}
	session := requestSession{root: storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	result, fault := session.respondOpsCommandTarget(t.Context(), Request{Operation: opsTerminalCommandTarget,
		Input: []byte(`{"identityId":"11111111-1111-4111-8111-111111111111"}`)})
	if fault == nil || fault.Code != "SHELL_RUN_UNAVAILABLE" || result != (opsCommandTarget{}) {
		t.Fatalf("missing member target = %+v, %v", result, fault)
	}
}

func TestOpsShellRunRejectsCallerCwdAndInvalidCommandBeforeStorage(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	session := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
	for _, input := range []string{
		`{"identityId":"Worker","command":"true"}`,
		`{"identityId":"` + id + `","command":"true","cwd":"/tmp"}`,
		// A script keeps LF and TAB (native #7254) but never a lone CR or
		// only whitespace: api.rs test
		// shell_run_admits_only_a_bounded_script_and_exact_identity.
		`{"identityId":"` + id + `","command":"a\rb"}`,
		`{"identityId":"` + id + `","command":" \n\t"}`,
		`{"identityId":"` + id + `","command":" "}`,
	} {
		result, fault := session.respondOpsShellRun(t.Context(), Request{Operation: opsShellRun, Input: []byte(input)})
		if result != nil || fault == nil || fault.Code != "API_INPUT_INVALID" || session.store != nil {
			t.Fatalf("shell.run %s = %+v, %v; store opened: %t", input, result, fault, session.store != nil)
		}
	}
}
