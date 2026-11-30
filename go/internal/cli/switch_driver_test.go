package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native switch_driver.rs
// switch_refusals_preserve_the_selected_driver_options_and_actionable_remedy:
// the retry repeats the driver, retry, model, effort and channel choice, and
// the channel refusal suggests the same launch without the channel. (The
// launch_failure "old agent was stopped" wording belongs to the launch
// effect, which the CLI-01 wiring ports.)
func TestSwitchRefusalsPreserveSelectedDriverOptionsLikeNative(t *testing.T) {
	model, effort := "model name", "high"
	request := switchRequest{name: "-Saved agent", retry: true, model: &model, effort: &effort, channel: channelRequired}
	codex := "codex"
	if got, want := switchRetry(request, codex),
		flavor.Binary+" resume --driver codex --retry --model 'model name' --effort high --channel -- '-Saved agent'"; got != want {
		t.Fatalf("retry = %q, want %q", got, want)
	}
	refusal := switchChannelRefusal(request, &codex)
	if refusal.Code != "CHANNEL_UNSUPPORTED" || refusal.Status != 1 ||
		refusal.Message != "This driver's message-channel launch cannot accept initial handoff input. No agent was stopped or launched." ||
		refusal.Suggestion != "Retry without the channel: "+flavor.Binary+" resume --driver codex --retry --model 'model name' --effort high --no-channel -- '-Saved agent'" {
		t.Fatalf("channel refusal = %+v", refusal)
	}
	for _, mode := range []channelMode{channelDefault, channelDisabled} {
		request := request
		request.channel = mode
		want := flavor.Binary + " resume --driver codex --retry --model 'model name' --effort high -- '-Saved agent'"
		if mode == channelDisabled {
			want = flavor.Binary + " resume --driver codex --retry --model 'model name' --effort high --no-channel -- '-Saved agent'"
		}
		if got := switchRetry(request, codex); got != want {
			t.Fatalf("retry with channel mode %d = %q, want %q", mode, got, want)
		}
	}
	// A fresh start (--new) keeps the same options.
	fresh := switchRequest{name: "worker", channel: channelDisabled}
	if got := switchChannelRetry(fresh, nil); got != "Retry without the channel: "+flavor.Binary+" resume --new --no-channel -- worker" {
		t.Fatalf("fresh channel retry = %q", got)
	}
}

// Native switch_driver.rs
// stale_selected_driver_suggests_retrying_that_record_without_forgetting_the_current_driver
// (the suggestion resume.rs select_command gives for a switch): retry the
// selected driver's record, never --forget.
func TestStaleSelectedDriverSuggestsRetryLikeNative(t *testing.T) {
	model := "model name"
	request := switchRequest{name: "-Saved agent", model: &model, channel: channelDisabled}
	got := switchStaleSuggestion(request, "codex")
	want := "To try the selected driver's session once more, run: " + flavor.Binary +
		" resume --driver codex --retry --model 'model name' --no-channel -- '-Saved agent'"
	if got != want {
		t.Fatalf("stale suggestion = %q, want %q", got, want)
	}
}

// Native lifecycle initial_message: Claude, Codex, Pi and Agy append the
// handoff text as one argument after "--"; any other driver refuses it.
func TestInitialHandoffMessageMatchesNative(t *testing.T) {
	args := []string{"resume", "session"}
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, "pi", "agy"} {
		got, ok := initialHandoffMessage(driver, args, "Continue -- here\nnext")
		if !ok || !slices.Equal(got, []string{"resume", "session", "--", "Continue -- here\nnext"}) {
			t.Fatalf("%s handoff = %q, %t", driver, got, ok)
		}
	}
	if !slices.Equal(args, []string{"resume", "session"}) {
		t.Fatalf("handoff changed the caller's argv: %q", args)
	}
	if got, ok := initialHandoffMessage("external-driver", args, "text"); ok || !slices.Equal(got, args) {
		t.Fatalf("external driver handoff = %q, %t", got, ok)
	}
}

// Native notes/tests.rs handoff_reads_only_a_bounded_regular_notebook_without_creating_state:
// a missing notebook is an error that creates nothing; NUL becomes U+FFFD;
// 20 KiB keeps the first 16 KiB with a truncation note and the file is
// unchanged; a symlinked notebook is refused without reading its target.
func TestHandoffPrefixReadsBoundedRegularNotebookLikeNative(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "state")}
	id := core.IdentityID("11111111-1111-4111-8111-111111111111")
	if _, err := handoffPrefix(root, id); err == nil {
		t.Fatal("missing notebook was read")
	}
	if _, err := os.Lstat(root.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("handoff created state: %v", err)
	}
	if err := os.MkdirAll(root.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := initializeNotes(root, id); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root.Dir, "notes", string(id), "notes.md")
	if err := os.WriteFile(file, []byte("first\x00note"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := handoffPrefix(root, id); err != nil || got != "first�note" {
		t.Fatalf("NUL notebook = %q, %v", got, err)
	}
	large := bytes.Repeat([]byte("x"), 20*1024)
	if err := os.WriteFile(file, large, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := handoffPrefix(root, id)
	if err != nil || got[:16*1024] != strings.Repeat("x", 16*1024) ||
		got[16*1024:] != "\n[Notes truncated at 16 KiB; read the identity notebook for the rest.]\n" {
		t.Fatalf("large notebook = %d bytes, %v", len(got), err)
	}
	if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, large) {
		t.Fatal("handoff changed the notebook")
	}
	// A character cut by the 16 KiB bound is one replacement, as Rust's lossy decode.
	cut := append(bytes.Repeat([]byte("x"), 16*1024-1), "é"...)
	if err := os.WriteFile(file, cut, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := handoffPrefix(root, id); err != nil || !strings.HasPrefix(got[16*1024-1:], "�\n[Notes truncated") {
		t.Fatalf("cut character = %q, %v", got[16*1024-1:], err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside-notes")
	if err := os.WriteFile(outside, []byte("must not follow"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if _, err := handoffPrefix(root, id); err == nil {
		t.Fatal("symlinked notebook was read")
	}
}

// Rust String::from_utf8_lossy replaces each maximal invalid subpart once.
func TestLossyUTF8MatchesRust(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"a\xffb", "a�b"},
		{"a\xe2\x82b", "a�b"},
		{"\xf0\x9f\x98", "�"},
		{"\xed\xa0\x80", "���"},
		{"\xc0\xaf", "��"},
		{"é😀", "é😀"},
	} {
		if got := lossyUTF8([]byte(tc.in)); got != tc.want {
			t.Fatalf("lossy %q = %q, want %q", tc.in, got, tc.want)
		}
	}
}
