package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestMissingExtensionOfferAdmission(t *testing.T) {
	enabled := flavor.NativeCompatible && !flavor.Trial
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
			if tc.readsCaller && enabled {
				wantScans = 1
			}
			if got := caller.mayOfferMissingExtension(t.Context(), interaction, 101, tc.help); got != (tc.want && enabled) || scans != wantScans {
				t.Fatalf("eligible=%t, ancestry calls=%d, want %t and %d", got, scans, tc.want && enabled, wantScans)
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

func TestMissingExtensionOfferContext(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		json, help bool
	}{
		{[]string{"--json", "ops", "-h"}, true, true},
		{[]string{"ops", "--unknown", "-xh"}, false, true},
		{[]string{"ops", "--config", "--json", "--help"}, false, true},
		{[]string{"ops", "--config", "--help", "--json"}, true, false},
		{[]string{"ops", "--config=--help", "--json=true"}, false, false},
		{[]string{"ops", "--", "-h", "--json"}, false, false},
		{[]string{"ops", "run", "--help"}, false, true},
		{[]string{"help", "ops", "--json"}, true, false},
	} {
		if json, help := missingOfficialExtensionContext(tc.args); json != tc.json || help != tc.help {
			t.Errorf("context %q = JSON %t, help %t, want %t, %t", tc.args, json, help, tc.json, tc.help)
		}
	}
}

func TestMissingExtensionOfferSuccessNotices(t *testing.T) {
	var stdout bytes.Buffer
	ui := missingExtensionOfferUI{stdout: &stdout}
	report := install.LocalExtensionInstallation{Version: "1.2.3", RestartHint: "Restart notice"}
	offer := missingExtensionOffer{command: flavor.Binary + " remote"}
	publication := &extensionSkillPublication{
		removed: []string{"/retired-skill"},
		published: []install.OwnedPublication{
			{Agent: new("codex")}, {Agent: new("claude")}, {Agent: new("codex")}, {},
		},
	}
	if err := ui.writeInstalled("remote", offer, report, publication); err != nil {
		t.Fatal(err)
	}
	want := "Removed retired agent skill /retired-skill\nRestart notice\n" +
		"✓ remote 1.2.3 installed   verified · skills for claude, codex\n\n  Run it again: " + offer.command + "\n"
	if stdout.String() != want {
		t.Fatalf("offer stdout=%q, want %q", &stdout, want)
	}
}

func TestMissingExtensionOfferRefusesBeforePrefixOutsideMerged(t *testing.T) {
	if flavor.NativeCompatible && !flavor.Trial {
		t.Skip("merged nativecompat can offer an install")
	}
	for _, args := range [][]string{{"ops", "board"}, {"--force", "ops", "board"}} {
		input := strings.NewReader("yes\n")
		var stdout, stderr bytes.Buffer
		app := application{
			upgradeTerminal: &upgradeTerminal{
				interaction: clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true},
				input:       input,
			},
			caller: callerSelector{
				lookup: func(string) (string, bool) {
					t.Fatal("refused flavor inspected caller environment")
					return "", false
				},
				ancestry: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
					t.Fatal("refused flavor inspected caller ancestry")
					return ports.Bounded{}, nil
				}),
			},
			extensionPreview: func(context.Context, string, string) (release.NativeExtensionPreview, error) {
				t.Fatal("refused flavor requested preview metadata")
				return release.NativeExtensionPreview{}, nil
			},
		}
		status := app.runMissingOfficialExtension(t.Context(), "ops", args, false, &stdout, &stderr, func() (string, error) {
			t.Fatal("refused flavor resolved the native install prefix")
			return "", nil
		})
		failure := missingOfficialExtension("ops")
		want := "error: " + strings.TrimSuffix(failure.Message, ".") + "\nhint: " + failure.Suggestion + "\n"
		if status != 3 || stdout.Len() != 0 || stderr.String() != want || input.Len() != 4 {
			t.Fatalf("refusal %q: status=%d stdout=%q stderr=%q unread=%d", args, status, &stdout, &stderr, input.Len())
		}
	}
}

func TestMissingExtensionOfferPrivateRoute(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the consented path is available only in merged nativecompat")
	}
	for _, tc := range []struct {
		name   string
		args   []string
		answer string
		status int
	}{
		{"help", []string{"ops", "-xh"}, "yes\n", 3},
		{"JSON", []string{"--json", "ops"}, "yes\n", 3},
		{"no", []string{"ops", "board"}, "no\n", 0},
		{"EOF", []string{"--force", "ops"}, "", 0},
		{"installed", []string{"--force", "ops", "owner's board"}, "\n", 0},
		{"warning", []string{"ops"}, "yes\n", 0},
		{"acquisition failure", []string{"ops"}, "yes\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			prefix := filepath.Join(env["HOME"], ".local")
			root := filepath.Join(env["HOME"], "core")
			setPairedInstallFixtureRoot(env, root, false)
			for key, value := range env {
				t.Setenv(key, value)
			}
			t.Setenv("CODEX_HOME", filepath.Join(env["HOME"], ".codex"))
			if err := os.Mkdir(filepath.Join(env["HOME"], ".codex"), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.name == "warning" {
				// A store outside HOME refuses only the bundled skill links.
				setPairedInstallFixtureRoot(env, filepath.Join(world, "outside-home"), false)
				t.Setenv("TMT_HOME", env["TMT_HOME"])
				t.Setenv("TMT_GO_HOME", env["TMT_GO_HOME"])
			}

			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unsupported release fixture target")
			}
			const version = "1.2.3-alpha.4"
			archiveName := "tmt-ops-" + target + ".tar.gz"
			marker := filepath.Join(world, "unexpected-exec")
			manifest, archive := privateExtensionArchive(t, "ops", archiveName, target, version, "", map[string]string{
				"skills/missing-offer/SKILL.md": "private bundled skill\n",
				"tmt-ops":                       "#!/bin/sh\n: > " + core.CommandWord(marker) + "\nexit 98\n",
			})
			evidence := release.NativeReleaseEvidence{Version: version, Channel: release.NativeAlpha, Target: target, ArchiveName: archiveName,
				ReleaseID: 11, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
			var stdout, stderr bytes.Buffer
			previewCalls, acquisitions := 0, 0
			app := application{
				upgradeTerminal: &upgradeTerminal{
					interaction: clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true},
					input:       strings.NewReader(tc.answer),
				},
				caller: callerSelector{
					lookup: func(string) (string, bool) { return "", false },
					ancestry: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
						return ports.Bounded{Stdout: fmt.Appendf(nil, "%d 1 /fixture/tmt\n", os.Getpid())}, nil
					}),
				},
				extensionPreview: func(_ context.Context, product, triple string) (release.NativeExtensionPreview, error) {
					previewCalls++
					if product != "ops" || triple != target || stdout.Len() != 0 || stderr.Len() != 0 {
						t.Fatal("preview selected the wrong target or ran after presenting the question")
					}
					return release.NativeExtensionPreview{Version: "preview-only", ArchiveBytes: 2500}, nil
				},
				extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, triple string,
					observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					acquisitions++
					if product != "ops" || channel != release.NativeAlpha || exact != "" || triple != target || observe == nil ||
						stderr.String() != "  Install it now? [Y/n] " {
						t.Fatalf("acquisition %q %q %q %q after question %q", product, channel, exact, triple, &stderr)
					}
					if tc.name == "acquisition failure" {
						return release.NativeReleaseEvidence{}, errors.New("private fake acquisition failure")
					}
					observe(release.NativeProgress{Kind: "selected", Version: version, ArchiveBytes: uint64(len(archive))})
					return evidence, checks.Verify(evidence, manifest, archive)
				},
			}
			before := snapshotInstallFixture(t, world)
			if status, handled := app.runAdapterCommand(t.Context(), tc.args, &stdout, &stderr); status != tc.status || !handled {
				t.Fatalf("status=%d handled=%t stdout=%q stderr=%q", status, handled, &stdout, &stderr)
			}

			if tc.status == 3 {
				if previewCalls != 0 || acquisitions != 0 || strings.Contains(stderr.String(), "Install it now") ||
					!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatalf("refusal reached offer or effects: %d, %d, %s", previewCalls, acquisitions, &stderr)
				}
				return
			}
			if previewCalls != 1 || !strings.Contains(stdout.String(), "ops preview-only") {
				t.Fatalf("preview calls=%d, stdout=%q", previewCalls, &stdout)
			}
			if tc.name == "no" || tc.name == "EOF" {
				if acquisitions != 0 || stderr.String() != "  Install it now? [Y/n]   No changes made.\n" ||
					!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatalf("decline reached effects: %d, %s", acquisitions, &stderr)
				}
				return
			}
			if acquisitions != 1 {
				t.Fatalf("acquisitions=%d", acquisitions)
			}
			if tc.status != 0 {
				if !strings.Contains(stderr.String(), "private fake acquisition failure") || strings.Contains(stdout.String(), "Run it again:") ||
					!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatalf("failure lost its error or changed the fixture: stdout=%q stderr=%q", &stdout, &stderr)
				}
				return
			}
			row := install.ReadExtensionInstallation(prefix, "ops", Version)
			if row.Version == nil || *row.Version != version || row.Channel == nil || *row.Channel != "alpha" || row.Pinned != nil {
				t.Fatalf("active release = %+v", row)
			}
			if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("installed extension executed or marker unreadable: %v", err)
			}
			if tc.name == "warning" {
				if !strings.Contains(stdout.String(), "Warning:") || !strings.HasSuffix(stdout.String(),
					"✓ ops "+version+" installed   verified · skills need attention\n\n  Run it again: "+flavor.Binary+" ops\n") {
					t.Fatalf("warning report = %q", &stdout)
				}
				return
			}
			skill := filepath.Join(env["HOME"], ".agents", "skills", "missing-offer", "SKILL.md")
			if body, err := os.ReadFile(skill); err != nil || string(body) != "private bundled skill\n" {
				t.Fatalf("published skill = %q (%v)", body, err)
			}
			owners, err := skills.ReadOwners(root)
			record := owners["missing-offer"]
			if err != nil || record.Owner != "ops" || !reflect.DeepEqual(record.Targets, []string{filepath.Dir(skill)}) {
				t.Fatalf("owned skill record = %+v (%v)", record, err)
			}
			if !strings.HasSuffix(stdout.String(), "✓ ops "+version+" installed   verified · skills for codex\n\n  Run it again: "+
				flavor.Binary+" --force ops 'owner'\\''s board'\n") || strings.Contains(stdout.String(), "Published agent skill") {
				t.Fatalf("install report = %q", &stdout)
			}
		})
	}
}
