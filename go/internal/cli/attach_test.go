package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestAttachLaunchDiagnostics(t *testing.T) {
	root := seedTalkInterruptStore(t, t.Context(), t.TempDir())
	_, recipient, _ := requestIdentitiesFixture()
	started := pty.StartedMember{IdentityID: recipient.ID, BindingID: "old"}
	_, failure := (application{}).attachTarget(t.Context(), root, string(recipient.ID), &started)
	if failure == nil || failure.Code != "IDENTITY_CHANGED" || failure.Status != 5 {
		t.Fatalf("changed binding: %+v", failure)
	}
	lost := errors.New("lost")
	if attachFailure("member", lost).Code != "ATTACH_FAILED" || attachFailure("member", errors.Join(lost, pty.ErrTerminalRestore)).Code != "TERMINAL_RESTORE_FAILED" {
		t.Fatal("terminal restoration should take precedence over connection loss")
	}
}

func TestAttachRefusesPipesAndJSONBeforeOpeningStorage(t *testing.T) {
	world := t.TempDir()
	state := filepath.Join(world, "state")
	t.Setenv("HOME", filepath.Join(world, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, state)
	app := application{}
	for _, tc := range []struct {
		args           []string
		stdout, stderr string
	}{
		{[]string{"attach", "alpha"},
			"", "error: Attachment needs interactive terminal input and output. Run " + flavor.Binary +
				" attach <name> in a terminal. No pane input occurred\n"},
		{[]string{"attach", "alpha", "--json"},
			"{\"error\":{\"code\":\"JSON_UNSUPPORTED\",\"message\":\"This command does not support --json.\"}}\n", ""},
	} {
		var out, diagnostics bytes.Buffer
		if status := app.run(t.Context(), tc.args, &out, &diagnostics); status != 1 ||
			out.String() != tc.stdout || diagnostics.String() != tc.stderr {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q", tc.args, status, &out, &diagnostics)
		}
	}
	if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refused attachment created or accessed storage: %v", err)
	}
}

func TestAttachEndMessagesAndStatuses(t *testing.T) {
	for _, tc := range []struct {
		end     pty.AttachEnd
		status  int
		message string
	}{
		{pty.AttachEnd{Kind: pty.AttachDetached}, 0, "Detached from alpha; the member keeps running"},
		{pty.AttachEnd{Kind: pty.AttachExited, Exit: ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 7}}, 7,
			"alpha ended (exit code 7); resume with: " + flavor.Binary + " resume -- alpha"},
		{pty.AttachEnd{Kind: pty.AttachEvicted, Eviction: ptyprotocol.EvictionTakenOver}, 0,
			"Another viewer took sole use; this attachment ended and the member keeps running"},
		{pty.AttachEnd{Kind: pty.AttachEvicted, Eviction: ptyprotocol.EvictionTooSlow}, 1,
			"This attachment stopped reading output and was disconnected; the member was not stopped"},
		{pty.AttachEnd{Kind: pty.AttachSignal, Signal: 15}, 143,
			"Attachment interrupted by signal 15; the member was not stopped"},
	} {
		if got := attachEndMessage("alpha", tc.end); got != tc.message || tc.end.ExitStatus() != tc.status {
			t.Errorf("%+v: got %q and %d, want %q and %d", tc.end, got, tc.end.ExitStatus(), tc.message, tc.status)
		}
	}
}

func TestAttachResizeNoticeUsesNativeLineEndings(t *testing.T) {
	const text = "warning: Attachment uses 1000 columns and 24 rows (terminal size clamped)\n"
	for _, tc := range []struct {
		raw  bool
		want string
	}{
		{false, text},
		{true, "\r\n" + text + "\r"},
	} {
		var out bytes.Buffer
		notice := pty.AttachResizeNotice{Size: ptyprotocol.Size{Cols: 1000, Rows: 24}, Raw: tc.raw}
		if err := writeAttachResizeNotice(&out, clistyle.Terminal{}, notice); err != nil || out.String() != tc.want {
			t.Errorf("raw=%t: got %q, %v; want %q", tc.raw, &out, err, tc.want)
		}
	}
}
