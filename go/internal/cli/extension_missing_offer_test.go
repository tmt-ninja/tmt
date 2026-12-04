package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestMissingExtensionOfferAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		marked                  string
		ancestry                string
		change                  func(*clistyle.Interaction)
		help, want, readsCaller bool
	}{
		{name: "human", ancestry: "101 71 /opt/tmt\n71 1 /bin/sh\n", want: true, readsCaller: true},
		{name: "help", help: true},
		{name: "JSON", change: func(i *clistyle.Interaction) { i.JSON = true }},
		{name: "redirected stdin", change: func(i *clistyle.Interaction) { i.Stdin = false }},
		{name: "redirected stdout", change: func(i *clistyle.Interaction) { i.Stdout = false }},
		{name: "redirected stderr", change: func(i *clistyle.Interaction) { i.Stderr = false }},
		{name: "agent marker", marked: "TMT_AGENT"},
		{name: "runtime marker", marked: "CODEX_THREAD_ID"},
		{name: "runtime ancestor", ancestry: "101 71 /opt/tmt\n71 1 /bin/codex\n", readsCaller: true},
		{name: "unproved", readsCaller: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			interaction := clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true}
			if tc.change != nil {
				tc.change(&interaction)
			}
			scans := 0
			caller := callerSelector{
				lookup: func(key string) (string, bool) { return "", tc.marked == key },
				ancestry: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
					scans++
					return ports.Bounded{Stdout: []byte(tc.ancestry)}, nil
				}),
			}
			wantScans := 0
			if tc.readsCaller && !flavor.Trial {
				wantScans = 1
			}
			if got := caller.mayOfferMissingExtension(t.Context(), interaction, 101, tc.help); got != (tc.want && !flavor.Trial) || scans != wantScans {
				t.Fatalf("eligible=%t, ancestry calls=%d, want %t and %d", got, scans, tc.want && !flavor.Trial, wantScans)
			}
		})
	}
}

func TestMissingExtensionOfferPreviewAndConsent(t *testing.T) {
	for _, tc := range []struct {
		name, input, unread string
		accept, degraded    bool
		unsupported         bool
	}{
		{name: "Enter", input: "\nnext", unread: "next", accept: true},
		{name: "Yes without LF", input: " YES ", accept: true},
		{name: "No and unavailable metadata", input: "n\nnext", unread: "next", degraded: true},
		{name: "Unsupported platform", input: "yes\n", accept: true, unsupported: true},
		{name: "EOF"},
		{name: "Overlong", input: "yes" + strings.Repeat(" ", 300) + "\nnext", unread: "next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const target = "aarch64-apple-darwin"
			selectedTarget := target
			if tc.unsupported {
				selectedTarget = ""
			}
			var stdout, stderr bytes.Buffer
			input := strings.NewReader(tc.input)
			ui := missingExtensionOfferUI{input: input, stdout: &stdout, stderr: &stderr, userHome: "/fixture"}
			var previewed bool
			offer, failure := ui.prepareMissingExtensionOffer(t.Context(), "ops",
				[]string{"ops", "--room=Foo", "owner's", "a/b", "", "two words"}, selectedTarget,
				func(_ context.Context, product, triple string) (release.NativeExtensionPreview, error) {
					if product != "ops" || triple != target || previewed {
						t.Fatalf("unexpected preview %q %q (already previewed: %t)", product, triple, previewed)
					}
					previewed = true
					if tc.degraded {
						return release.NativeExtensionPreview{}, errors.New("no metadata")
					}
					return release.NativeExtensionPreview{Version: "1.2.3-alpha.1", ArchiveBytes: 1234000}, nil
				}, func() (string, error) {
					if previewed == tc.unsupported || stdout.Len() != 0 || stderr.Len() != 0 {
						t.Fatal("prefix resolved outside the native presentation order")
					}
					return "/fixture/.local", nil
				})
			want := missingExtensionOffer{
				prefix: "/fixture/.local", command: flavor.Binary + " ops '--room=Foo' 'owner'\\''s' 'a/b' '' 'two words'", accepted: tc.accept,
			}
			if failure != nil || offer != want {
				t.Fatalf("offer=%+v failure=%v, want %+v", offer, failure, want)
			}
			version, size := "1.2.3-alpha.1", "1.2 MB"
			if tc.degraded || tc.unsupported {
				version, size = "version unknown", "size unknown"
			}
			wantStdout := "\n  ◆ " + flavor.Binary + " ops comes from the official ops extension, which is not installed.\n\n" +
				"    ops " + version + "\n    verified release · ~/.local · " + size + " · bundled agent skills included\n\n"
			wantStderr := "  Install it now? [Y/n] "
			if !tc.accept {
				wantStderr += "  No changes made.\n"
			}
			if stdout.String() != wantStdout || stderr.String() != wantStderr {
				t.Fatalf("stdout=%q stderr=%q, want %q and %q", stdout.String(), stderr.String(), wantStdout, wantStderr)
			}
			unread, err := io.ReadAll(input)
			if err != nil || string(unread) != tc.unread {
				t.Fatalf("remaining input=%q, err=%v, want %q", unread, err, tc.unread)
			}
		})
	}
}

func TestMissingExtensionOfferRefusesBeforePrompt(t *testing.T) {
	for _, tc := range []struct {
		name, word, code, message string
		status                    int
	}{
		{"control", "a\u0085b", "EXTENSION_NOT_INSTALLED", missingOfficialExtension("ops").Message, 3},
		{"invalid UTF-8", "\xff", "EXTENSION_NOT_INSTALLED", missingOfficialExtension("ops").Message, 3},
		{"prefix", "valid", "EXTENSION_INSTALL_FAILED", "no install prefix", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			input := strings.NewReader("yes\n")
			ui := missingExtensionOfferUI{input: input, stdout: &stdout, stderr: &stderr}
			offer, failure := ui.prepareMissingExtensionOffer(t.Context(), "ops", []string{"ops", tc.word}, "fixture",
				func(context.Context, string, string) (release.NativeExtensionPreview, error) {
					if tc.name != "prefix" {
						t.Fatal("invalid command read metadata")
					}
					return release.NativeExtensionPreview{}, errors.New("no metadata")
				}, func() (string, error) {
					if tc.name != "prefix" {
						t.Fatal("invalid command resolved the prefix")
					}
					return "", errors.New("no install prefix")
				})
			if offer != (missingExtensionOffer{}) || failure == nil || failure.Code != tc.code || failure.Message != tc.message ||
				failure.Status != tc.status || stdout.Len() != 0 || stderr.Len() != 0 || input.Len() != 4 {
				t.Fatalf("offer=%+v failure=%+v stdout=%q stderr=%q unread=%d", offer, failure, &stdout, &stderr, input.Len())
			}
		})
	}
}
