//go:build darwin || linux

package api

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Native api/terminal.rs::a_relaunch_names_one_kind_and_an_exact_uuid.
func TestOpsTerminalRelaunchRequiresExactIdentityAndKnownKind(t *testing.T) {
	const id core.IdentityID = "11111111-1111-4111-8111-111111111111"
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	session := requestSession{root: root}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	call := func(input string) *Fault {
		t.Helper()
		value, fault := session.respondOpsTerminalRelaunch(t.Context(),
			Request{Operation: opsTerminalRelaunch, Input: []byte(input)})
		if value != nil || fault == nil {
			t.Fatalf("relaunch %s = %+v, %v", input, value, fault)
		}
		return fault
	}
	for _, input := range []string{
		fmt.Sprintf(`{"identityId":%q}`, id), fmt.Sprintf(`{"identityId":%q,"kind":"Resume"}`, id),
		fmt.Sprintf(`{"identityId":%q,"kind":"bash"}`, id), `{"identityId":"Worker","kind":"shell"}`,
		fmt.Sprintf(`{"identityId":%q,"kind":"shell","program":["sh"]}`, id),
	} {
		if fault := call(input); fault.Code != "API_INPUT_INVALID" || session.store != nil {
			t.Fatalf("invalid relaunch opened storage: %v", fault)
		}
	}
	input := func(kind string) string { return fmt.Sprintf(`{"identityId":%q,"kind":%q}`, id, kind) }
	if fault := call(input("resume")); fault.Code != "NAME_NOT_FOUND" {
		t.Fatalf("unknown identity = %v", fault)
	}
	if err := session.store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeSaved}, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if fault := call(input("shell")); fault.Code != "TERMINAL_RELAUNCH_UNSUPPORTED" || !strings.Contains(fault.Message, "kept terminal") {
		t.Fatalf("unbound shell = %v", fault)
	}
	for _, kind := range []string{"resume", "new"} {
		if fault := call(input(kind)); fault.Code != "TERMINAL_RELAUNCH_REFUSED" || !strings.Contains(fault.Message, "no folder is recorded") {
			t.Fatalf("unbound %s = %v", kind, fault)
		}
	}
}

func TestOpsTerminalRelaunchBuildsNativeArguments(t *testing.T) {
	const id core.IdentityID = "11111111-1111-4111-8111-111111111111"
	t.Setenv("TMT_EXECUTABLE", "/untrusted/tmt")
	for _, tc := range []struct {
		kind     ptyprotocol.RelaunchKind
		headless bool
		want     []string
	}{
		{ptyprotocol.RelaunchResume, false, []string{"resume", "--host", "pty", "--", string(id)}},
		{ptyprotocol.RelaunchResume, true, []string{"resume", "--host", "headless", "--", string(id)}},
		{ptyprotocol.RelaunchNew, false, []string{"resume", "--host", "pty", "--new", "--", string(id)}},
	} {
		got, fault := opsRelaunchProgram(id, tc.kind, tc.headless)
		if fault != nil || len(got) == 0 || !filepath.IsAbs(got[0]) || got[0] == "/untrusted/tmt" || !slices.Equal(got[1:], tc.want) {
			t.Fatalf("program %v: %q, %v", tc.kind, got, fault)
		}
	}
	// Only a shell that can run is taken from the caller; else the account's.
	for _, shell := range []string{"/bin/sh", "relative", "/private/fixture/shell"} {
		t.Setenv("SHELL", shell)
		got, fault := opsRelaunchProgram(id, ptyprotocol.RelaunchShell, false)
		if fault != nil || len(got) != 2 || !filepath.IsAbs(got[0]) || got[1] != "-l" || got[0] == "/private/fixture/shell" {
			t.Fatalf("login shell of %q: %q, %v", shell, got, fault)
		}
		if shell == "/bin/sh" && got[0] != shell {
			t.Fatalf("the caller's shell was not taken: %q", got)
		}
	}
}

// Native api/terminal.rs::a_failed_relaunch_reports_the_launchers_last_lines.
func TestOpsTerminalRelaunchRetainsBoundedFailureTail(t *testing.T) {
	const output = "one\r\n\r\ntwo\nthree\nfour\nfive\nsix\nseven\n"
	if got := opsRelaunchTail(output); got != "\ntwo\nthree\nfour\nfive\nsix\nseven" || opsRelaunchTail("") != "" {
		t.Fatalf("tail %q", got)
	}
	got := opsRelaunchTail("x" + strings.Repeat("夜", 800))
	if len(got) > 2049 || !utf8.ValidString(got) {
		t.Fatalf("invalid tail bound %d", len(got))
	}
	failure := opsRelaunchExited(ptyprotocol.Exit{Kind: ptyprotocol.ExitSignal, Value: 15}, "detail", "the terminal is kept")
	if failure.Code != "TERMINAL_RELAUNCH_FAILED" || failure.Message != "The relaunched command ended before it started (signal 15); the terminal is kept.\ndetail" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestOpsTerminalRelaunchRejectsInvalidBeforeOpening(t *testing.T) {
	// Do not open or initialize a root for an attributed version of this
	// unscoped local operation.
	s := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
	response, err := s.respond([]byte(`{"version":1,"operation":"terminal.relaunch","originator":"anonymous","input":{"identityId":"11111111-1111-4111-8111-111111111111","kind":"shell"}}`))
	if err != nil || response.Status != 1 || s.store != nil || !strings.Contains(string(response.Body), "API_INPUT_INVALID") {
		t.Fatalf("attributed relaunch = %s, %v", response.Body, err)
	}
}
