package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestUpgradeReportIncludesRetainedFormerPrefixHint(t *testing.T) {
	hint := "The previous installation at /private/example could not be removed. Remove it by hand when you no longer need to roll back."
	pane := "Pane option cutover: 1 converted, 0 left unchanged"
	picker := "Picker advice."
	squad := "Retired Squad advice."
	report := upgradeReport{launcher: "/prefix/bin/tmt", state: release.NativeInstalledVersion{Version: "1.2.3"}, formerPrefixHint: hint,
		paneRenameHints: []string{pane}, pickerHint: picker, retiredSquadHint: squad,
		databaseRename: &upgradeRenameReport{Status: "in-use"}, databaseCompaction: &upgradeCompactionReport{Status: "in-use"}}
	body, err := json.Marshal(report.JSON())
	if err != nil {
		t.Fatal(err)
	}
	wire := string(body)
	paneIndex := strings.Index(wire, `"paneRenameHints":`)
	pickerIndex := strings.Index(wire, `"pickerHint":`)
	formerIndex := strings.Index(wire, `"formerPrefixHint":`)
	squadIndex := strings.Index(wire, `"retiredSquadHint":`)
	compactionIndex := strings.Index(wire, `"databaseCompaction":`)
	if paneIndex < 0 || pickerIndex <= paneIndex || formerIndex <= pickerIndex || squadIndex <= formerIndex || compactionIndex <= squadIndex {
		t.Fatalf("upgrade notice order = %s", wire)
	}
	var human bytes.Buffer
	wantNext := "\nNext:\n  " + strings.Join([]string{pane, report.databaseRename.hint(), picker, hint, squad, report.databaseCompaction.hint()}, "\n  ") + "\n"
	if err := report.Human(&human); err != nil || !strings.Contains(human.String(), wantNext) {
		t.Fatalf("upgrade human former prefix hint = %q (%v)", &human, err)
	}
	report.formerPrefixHint = ""
	body, err = json.Marshal(report.JSON())
	if err != nil || bytes.Contains(body, []byte(`"formerPrefixHint":`)) {
		t.Fatal("upgrade JSON emitted an absent former prefix hint")
	}
}

func TestPinnedUpgradeRetiredSquadHintMatchesNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("requires the merged-compatible installation layout")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("main Rust executable not configured")
	}
	oracle, err := os.ReadFile(native)
	if err != nil {
		t.Fatal(err)
	}
	// The whole pinned account is compared too: a pinned upgrade asks no
	// server, so it is the one completed upgrade both arms can run (CLI-38).
	var nativeHint, nativeHuman, nativeAccount, nativeRaw string
	var nativeDocument any
	shared, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, binary := range []struct {
		name  string
		bytes []byte
	}{{"Rust", oracle}, {"Go", buildExtensionPlanCore(t)}} {
		t.Run(binary.name, func(t *testing.T) {
			// Both arms run, one after the other, in the same path: the
			// document carries absolute paths and a digest of settings that
			// name the launcher, so only equal paths make it comparable whole.
			// The path is new for each arm: Mkdir refuses an existing one, so
			// an arm can never read what the arm before it left, and the
			// cleanup below removes it before the next arm starts.
			world := filepath.Join(shared, "world")
			if err := os.Mkdir(world, 0700); err != nil {
				t.Fatalf("the arm's world is not fresh: %v", err)
			}
			if entries, err := os.ReadDir(world); err != nil || len(entries) != 0 {
				t.Fatalf("the arm's world is not empty: %v (%v)", entries, err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(world); err != nil {
					t.Errorf("remove the arm's world: %v", err)
				}
			})
			prefix := filepath.Join(world, "prefix")
			launcher := writeExtensionPlanRelease(t, prefix, "cli", "tmt", "1.2.3-alpha.4", binary.bytes)
			privateBin, probeLog := filepath.Dir(launcher), filepath.Join(world, "picker-calls")
			writePrivatePickerClaude(t, privateBin)
			env := []string{
				"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
				"TMT_HOME=" + filepath.Join(world, "native"), "TMT_GO_HOME=" + filepath.Join(world, "go"),
				"PATH=" + privateBin, "NO_COLOR=1", "LC_ALL=C",
				"TMT_FIXTURE_PICKER_LOG=" + probeLog, "TMT_FIXTURE_PICKER_BODY=[]",
				"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
			}
			run := func(args ...string) string {
				t.Helper()
				requirePrivatePickerClaude(t, privateBin, filepath.Join(prefix, "bin"))
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: launcher, Args: args, Dir: world, Env: env, Timeout: 15 * time.Second, MaxOut: 128 << 10,
				})
				if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
					t.Fatalf("pinned upgrade = %d (%v), stdout %q, stderr %q", result.ExitCode, err, result.Stdout, result.Stderr)
				}
				if _, err := os.Lstat(probeLog); !os.IsNotExist(err) || bytes.Contains(result.Stdout, []byte("tmt-picker")) {
					t.Fatalf("pinned upgrade attempted the picker probe or reported it: %q (%v)", result.Stdout, err)
				}
				return string(result.Stdout)
			}
			var raw string
			readHint := func() string {
				t.Helper()
				raw = run("upgrade", "--json")
				var doc struct {
					SkippedPinned    bool
					RetiredSquadHint string
				}
				if err := json.Unmarshal([]byte(raw), &doc); err != nil || !doc.SkippedPinned {
					t.Fatalf("expected a pinned upgrade, got %s: %v", raw, err)
				}
				return doc.RetiredSquadHint
			}
			if hint := readHint(); hint != "" {
				t.Fatalf("unexpected absent-Squad hint: %q", hint)
			}
			leftover := filepath.Join(prefix, "lib", "tmt-squad")
			link := filepath.Join(prefix, "bin", "tmt-sq")
			if err := os.Symlink("missing-retired-tree", leftover); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../lib/tmt-squad/current/tmt-squad", link); err != nil {
				t.Fatal(err)
			}
			before := snapshotInstallFixture(t, prefix)
			hint := readHint()
			if !strings.Contains(hint, "Squad at "+leftover+" is left as it is:") ||
				!strings.Contains(hint, "Remove "+link+", "+leftover+" by hand when you no longer need them.") {
				t.Fatalf("retired Squad hint = %q", hint)
			}
			human := run("upgrade")
			_, next, found := strings.Cut(human, "\nNext:\n")
			line := "  " + hint + "\n"
			if !found || !strings.Contains(next, line) {
				t.Fatalf("retired Squad hint missing in Next: %q", human)
			}
			if !reflect.DeepEqual(before, snapshotInstallFixture(t, prefix)) {
				t.Fatal("pinned upgrade changed its private prefix")
			}
			hint = strings.ReplaceAll(hint, prefix, "<prefix>")
			line = strings.ReplaceAll(line, prefix, "<prefix>")
			account := strings.ReplaceAll(human, prefix, "<prefix>")
			var document any
			if err := json.Unmarshal([]byte(strings.ReplaceAll(raw, prefix, "<prefix>")), &document); err != nil {
				t.Fatal(err)
			}
			if binary.name == "Rust" {
				nativeHint, nativeHuman, nativeAccount, nativeDocument, nativeRaw = hint, line, account, document, strings.ReplaceAll(raw, prefix, "<prefix>")
			} else if hint != nativeHint || line != nativeHuman {
				t.Fatalf("Go hint %q / %q differs from native %q / %q", hint, line, nativeHint, nativeHuman)
			} else if account != nativeAccount {
				t.Fatalf("pinned account differs\nGo:\n%s\nnative:\n%s", account, nativeAccount)
			} else if !reflect.DeepEqual(document, nativeDocument) {
				t.Fatalf("pinned document differs\nGo:\n%s\nnative:\n%s", raw, nativeRaw)
			} else if masked := strings.ReplaceAll(raw, prefix, "<prefix>"); masked != nativeRaw {
				// Equal when parsed; as text the member order is compared too,
				// the products rows of the completed upgrade included.
				t.Fatalf("pinned document differs as text\nGo:\n%s\nnative:\n%s", masked, nativeRaw)
			} else {
				t.Logf("PINNED_UPGRADE_DOCUMENT_TEXT both arms %q", masked)
			}
		})
	}
}

func TestCompletedUpgradeChecksPrivateClaudePicker(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("the trial refuses upgrade before the report")
	}
	executable := buildExtensionPlanCore(t)
	for _, fail := range []bool{false, true} {
		name := "unchanged"
		if fail {
			name = "failed"
		}
		t.Run(name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(world)
			env := installProviderFixture(t, world)
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			env["TMT_FIXTURE_PICKER_LOG"] = filepath.Join(world, "picker-calls")
			env["TMT_FIXTURE_PICKER_BODY"] = "[]"
			env["TMT_FIXTURE_PICKER_EXIT"] = "0"
			for key, value := range env {
				t.Setenv(key, value)
			}
			writePrivatePickerClaude(t, env["PATH"])
			requirePrivatePickerClaude(t, os.Getenv("PATH"), filepath.Join(world, "fake-bin"))
			launcher := writeExtensionPlanRelease(t, env["PREFIX"], "cli", flavor.Binary, "", executable)
			app := application{
				hookFlusherExecutable: launcher,
				extensionLatest: func(context.Context, string, release.NativeChannel) (string, error) {
					return "", errors.New("private release unavailable")
				},
				upgradeSource: fixtureCoreUpgradeSource{
					metadata: func() (release.NativeUpgradeMetadata, error) {
						if fail {
							return release.NativeUpgradeMetadata{}, errors.New("private metadata failure")
						}
						return release.NativeUpgradeMetadata{Version: "1.2.3-alpha.3", Channel: release.NativeAlpha}, nil
					},
					acquire: func() (release.NativeCandidate, error) {
						t.Fatal("an unchanged upgrade should never acquire a release")
						return release.NativeCandidate{}, nil
					},
				},
				upgradeRunner: extensionTestRunner(clitest.RunSpec),
			}
			var stdout, stderr bytes.Buffer
			status := app.run(t.Context(), []string{"upgrade", "--json"}, &stdout, &stderr)
			var report struct{ PickerHint string }
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || stderr.Len() != 0 {
				t.Fatalf("upgrade report %q, stderr %q (%v)", &stdout, &stderr, err)
			}
			calls, err := os.ReadFile(env["TMT_FIXTURE_PICKER_LOG"])
			if fail {
				if status != 1 || !os.IsNotExist(err) || report.PickerHint != "" {
					t.Fatalf("failed upgrade probed Claude: exit %d, calls %q (%v), output %s", status, calls, err, &stdout)
				}
				return
			}
			const hint = "Claude Code is installed without the tmt-picker plugin. Add it: claude plugin marketplace add tmt-ninja/tmt && claude plugin install tmt-picker@tmt"
			if status != 0 || err != nil || string(calls) != "plugin list --json\n" || report.PickerHint != hint {
				t.Fatalf("completed upgrade: exit %d, calls %q (%v), output %s", status, calls, err, &stdout)
			}
		})
	}
}

func TestUpgradeHumanTerminalEligibility(t *testing.T) {
	terminal := clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true}
	const human = "101 71 /opt/tmt\n71 1 /bin/zsh\n"
	assertEligibility := func(t *testing.T, streams clistyle.Interaction, env map[string]string, result ports.Bounded, processErr error, want bool, wantScans int) {
		t.Helper()
		scans := 0
		caller := callerSelector{
			lookup: func(key string) (string, bool) {
				value, found := env[key]
				return value, found
			},
			ancestry: extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				scans++
				if spec.Path != "/bin/ps" || !slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) ||
					spec.Timeout <= 0 || spec.Timeout > 3*time.Second || spec.MaxOut != 4<<20 {
					t.Fatalf("process spec = %+v", spec)
				}
				if _, bounded := ctx.Deadline(); !bounded {
					t.Fatal("process query has no deadline")
				}
				return result, processErr
			}),
		}
		if got := caller.mayPromptUpgrade(context.Background(), streams, 101); got != want || scans != wantScans {
			t.Fatalf("may prompt = %t with %d process scans, want %t with %d", got, scans, want, wantScans)
		}
	}

	t.Run("human", func(t *testing.T) {
		// A configuration override is not session evidence. PID 1 is outside the chain.
		assertEligibility(t, terminal, map[string]string{"CODEX_HOME": "/fixture"},
			ports.Bounded{Stdout: []byte(human + "1 0 /opt/codex\n")}, nil, true, 1)
	})
	for _, name := range []string{"claude", "codex", "gemini", "agy", "pi", "opencode", "muse", "cursor-agent", "Codex", "codex-helper"} {
		t.Run("ancestor/"+name, func(t *testing.T) {
			want := name == "Codex" || name == "codex-helper"
			table := "101 71 /opt/tmt\n71 31 /bin/sh\n31 1 /opt/" + name + "\n"
			assertEligibility(t, terminal, nil, ports.Bounded{Stdout: []byte(table)}, nil, want, 1)
		})
	}
	for _, key := range []string{"TMT_AGENT", "CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CODEX_THREAD_ID", "CODEX_SANDBOX",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "PI_CODING_AGENT", "PI_SESSION_ID"} {
		t.Run("environment/"+key, func(t *testing.T) {
			assertEligibility(t, terminal, map[string]string{key: ""}, ports.Bounded{}, nil, false, 0)
		})
	}
	for name, streams := range map[string]clistyle.Interaction{
		"json":   {JSON: true, Stdin: true, Stdout: true, Stderr: true},
		"stdin":  {Stdout: true, Stderr: true},
		"stdout": {Stdin: true, Stderr: true},
		"stderr": {Stdin: true, Stdout: true},
	} {
		t.Run("streams/"+name, func(t *testing.T) {
			assertEligibility(t, streams, nil, ports.Bounded{}, nil, false, 0)
		})
	}
	for name, table := range map[string]string{
		"missing":   "101 71 /opt/tmt\n",
		"malformed": "101 71 /opt/tmt\n71 invalid /bin/sh\n",
		"duplicate": human + "71 1 /other/sh\n",
		"cycle":     "101 71 /opt/tmt\n71 101 /bin/sh\n",
	} {
		t.Run("process/"+name, func(t *testing.T) {
			assertEligibility(t, terminal, nil, ports.Bounded{Stdout: []byte(table)}, nil, false, 1)
		})
	}
	t.Run("process/truncated", func(t *testing.T) {
		assertEligibility(t, terminal, nil, ports.Bounded{Stdout: []byte(human), Truncated: true}, nil, false, 1)
	})
	t.Run("process/nonzero", func(t *testing.T) {
		assertEligibility(t, terminal, nil, ports.Bounded{Stdout: []byte(human), ExitCode: 1}, nil, false, 1)
	})
	t.Run("process/unavailable", func(t *testing.T) {
		assertEligibility(t, terminal, nil, ports.Bounded{}, errors.New("process table unavailable"), false, 1)
	})
}

func TestUpgradePreviewTextMatchesNative(t *testing.T) {
	// Extracted row and write_rows from native_upgrade_command/preview.rs
	// and ran them with tmt_cli_style::Terminal::PLAIN on the native preview
	// test's plan. It includes the restart hint from native rows().
	plan := &extensionUpgradePlan{
		Products: []extensionUpgradePlanRow{
			{Product: "ops", Status: "unchanged", Version: "0.1.0-alpha.1"},
			{Product: "remote", Status: "skippedPinned", Version: "0.1.0-alpha.2"},
		},
		Pending: []extensionUpgradePlanPending{
			{Product: "colab", Version: "0.1.0-alpha.1", Selected: "0.1.0-alpha.2"},
		},
	}
	var buf bytes.Buffer
	preview := upgradePreview{current: "5.0.0-alpha.1", selected: "5.0.0-alpha.2", migration: "migration needed (data kept)"}
	if err := writeUpgradePreview(&buf, clistyle.Terminal{}, preview, plan); err != nil {
		t.Fatal(err)
	}
	const want = `
  Upgrade

  tmt     5.0.0-alpha.1 → 5.0.0-alpha.2  migration needed (data kept)
  colab   0.1.0-alpha.1 → 0.1.0-alpha.2  migration unknown; If Colab serve is running, restart it to use colab 0.1.0-alpha.2.
  ops     0.1.0-alpha.1                  up to date
  remote  0.1.0-alpha.2                  pinned

  Application data is kept.
  Bundled agent skills are included.

`
	if buf.String() != want {
		t.Fatalf("Go preview differs from Rust:\ngot  %q\nwant %q", buf.String(), want)
	}
}

func TestUpgradeChooserReviewsExactScopeBeforeOneConfirmation(t *testing.T) {
	plan := &completeExtensionUpgradePlan{
		installed: &extensionUpgradePlan{},
		missing: []map[string]any{
			{"product": "remote", "action": "install", "version": "1.2.3-alpha.5", "status": "pending", "selected": true},
			{"product": "colab", "action": "install", "version": "1.2.3-alpha.5", "status": "pending", "selected": true},
		},
		providers: []map[string]any{
			{"provider": "codex", "status": "pending", "hint": "tmt setup codex", "selected": true,
				"skills": []any{map[string]any{"path": "/fixture/codex/tmt"}},
				"hooks":  []any{map[string]any{"path": "/fixture/codex/hooks.json", "events": "Stop", "usage": true}}},
		},
	}
	input := strings.NewReader(" \x1bOB \r\nleftover")
	var stdout, stderr bytes.Buffer
	entered, restored := 0, 0
	screen := upgradeTerminal{input: input, enterRaw: func() (func() error, error) {
		entered++
		return func() error { restored++; return nil }, nil
	}}
	preview := upgradePreview{current: "1.2.3-alpha.4", selected: "1.2.3-alpha.5", migration: "migration unknown", human: true}
	proceed, consent, err := approveUpgradePlan(t.Context(), screen, preview, plan, &stdout, &stderr)
	if !proceed || !consent || err != nil || entered != 1 || restored != 1 || input.Len() != len("leftover") ||
		stderr.String() != "  Upgrade? [Y/n] " {
		t.Fatalf("approval = %v %v (%v), terminal = %d/%d, remaining = %d, stderr = %q", proceed, consent, err, entered, restored, input.Len(), stderr.String())
	}
	for _, row := range slices.Concat(plan.missing, plan.providers) {
		if row["selected"] != true {
			t.Fatalf("lost reviewed selection: %v", row)
		}
	}
	for _, line := range []string{"Colab was unchecked because it needs Remote.", "Remote was checked because Colab needs it.",
		setupUsageNote, "  skill: /fixture/codex/tmt", "  /fixture/codex/hooks.json: Stop"} {
		if !strings.Contains(stdout.String(), line) {
			t.Fatalf("missing %q in %q", line, stdout.String())
		}
	}
}

func TestUpgradeAliasAndSelectionMatchNativeParser(t *testing.T) {
	for _, alias := range []string{"upgrade", "update"} {
		t.Run(alias, func(t *testing.T) {
			inv, failure := parse([]string{alias, "--channel", "alpha", "--to", "5.0.0-alpha.3", "--json", "--yes"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure := upgradeIntent(inv)
			if failure != nil || !reflect.DeepEqual(inv.path, []string{"upgrade"}) || !inv.json ||
				!inv.has("yes") || channel != release.NativeAlpha || exact != "5.0.0-alpha.3" || unpin {
				t.Fatalf("parsed upgrade = %+v, %q %q %t (%v)", inv, channel, exact, unpin, failure)
			}
			inv, failure = parse([]string{alias, "--unpin"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure = upgradeIntent(inv)
			if failure != nil || channel != "" || exact != "" || !unpin {
				t.Fatalf("parsed unpin = %q %q %t (%v)", channel, exact, unpin, failure)
			}
		})
	}
	for _, args := range [][]string{{"run", "--channel", "codex"}, {"resume", "--channel", "Saved"}} {
		inv, failure := parse(args)
		if failure != nil || !inv.has("channel") || !reflect.DeepEqual(inv.operands, args[2:]) {
			t.Fatalf("existing run channel flag changed: %+v (%v)", inv, failure)
		}
	}
}

func TestUpgradeUnmanagedAndInvalidArgumentsMatchMainWithoutReleaseRequests(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial refuses upgrade before installation discovery")
	}
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" {
		t.Skip("main Rust executable not configured")
	}
	for _, argv := range [][]string{
		{"upgrade", "--json"},
		{"update", "--channel", "beta", "--json"},
		{"upgrade", "--to", "5.0.0", "--unpin", "--json"},
		{"upgrade", "--channel", "pr01", "--json"},
		{"upgrade", "--channel", "pr2147483648", "--json"},
		{"upgrade", "--channel", "PR2", "--json"},
		// An unmanaged executable is refused as such whatever was selected,
		// after the schema-ahead warning on stderr.
		{"upgrade", "--channel", "pr5", "--json"},
		{"upgrade", "--allow-schema-ahead", "--json"},
		{"upgrade", "--channel", "pr5", "--allow-schema-ahead", "--json"},
		{"upgrade", "--channel", "stable", "--json"},
		{"upgrade", "--channel", "alpha", "--json"},
		{"upgrade", "--to", "5.0.0", "--json"},
		{"upgrade", "--to", "not-a-version", "--json"},
		{"upgrade", "--unpin", "--json"},
		{"upgrade", "--yes", "--json"},
		{"update", "--unpin", "--json"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			root := t.TempDir()
			// Unmanaged and syntactically invalid invocations stop before release
			// discovery. A loopback-only proxy also fences any regression.
			env := []string{
				"HOME=" + root, "PATH=" + root + ":/usr/bin:/bin", "TMUX_TMPDIR=" + root,
				"TMT_HOME=" + filepath.Join(root, "native"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
				"XDG_DATA_HOME=" + filepath.Join(root, "data"), "XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
				"XDG_STATE_HOME=" + filepath.Join(root, "state"),
				"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1",
			}
			expected, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: oracle, Args: argv, Dir: root, Env: env, Timeout: 8 * time.Second, MaxOut: 128 << 10,
			})
			if err != nil || expected.ExitCode != 1 {
				t.Fatalf("native upgrade response = %+v (%v)", expected, err)
			}
			var out, diagnostics bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(root, "unmanaged")}
			status := app.run(t.Context(), argv, &out, &diagnostics)
			if status != 1 || diagnostics.String() != string(expected.Stderr) {
				t.Fatalf("Go exit %d, stderr %q (native %q), stdout %q", status, diagnostics.String(), expected.Stderr, out.String())
			}
			var got, want map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(expected.Stdout, &want); err != nil {
				t.Fatal(err)
			}
			if native, ok := want["error"].(map[string]any); ok {
				if message, ok := native["message"].(string); ok {
					native["message"] = strings.Replace(message, "\nUsage: tmt upgrade ", "\nUsage: "+flavor.Binary+" upgrade ", 1)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Go JSON: %s\nmain JSON: %s", out.String(), expected.Stdout)
			}
		})
	}
}

type upgradeCompactionWorker func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (worker upgradeCompactionWorker) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return worker(ctx, spec)
}

func TestUpgradeCompactionUsesExactActivatedExecutableAndAdvisoryReport(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "data")}
	active := filepath.Join(dir, "active", flavor.Binary)
	running := filepath.Join(dir, "previous", flavor.Binary)
	for _, tc := range []struct {
		name, output, status, reason string
		stderr                       string
		exit                         int
		err                          error
	}{
		{name: "absent", output: `{"status":"absent"}`, status: "absent"},
		{name: "current", output: `{"status":"current"}`, status: "current"},
		{name: "compacted", output: `{"status":"compacted","bytesBefore":40,"bytesAfter":8}`, status: "compacted"},
		{name: "in use", output: `{"status":"in-use"}`, status: "in-use"},
		{name: "refused", output: `{"status":"refused","reason":"low space"}`, status: "refused", reason: "low space"},
		{name: "worker error", output: `{"error":{"message":"worker detail"}}`, exit: 1, status: "failed", reason: "worker detail"},
		{name: "unrecognized result", output: `{"status":"current","reason":"extra"}`, status: "failed", reason: "the new executable returned an invalid report"},
		{name: "null count", output: `{"status":"compacted","bytesBefore":null,"bytesAfter":8}`, status: "failed", reason: "the new executable returned an invalid report"},
		{name: "diagnostics on stderr", output: `{"status":"absent"}`, stderr: "unexpected", status: "failed", reason: "the new executable returned an invalid report"},
		{name: "time budget", err: context.DeadlineExceeded, status: "failed", reason: "the new executable did not complete"},
		{name: "unexpected exit", exit: 2, status: "failed", reason: "the new executable did not complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path != active || !slices.Equal(spec.Args, []string{"__native-compact-database", "--json"}) ||
					spec.Timeout != 60*time.Second || spec.MaxOut != 16<<10 ||
					!slices.Contains(spec.Env, home.EnvHome+"="+root.Dir) {
					t.Fatalf("unexpected worker invocation: %s %q with bounds %v/%d", spec.Path, spec.Args, spec.Timeout, spec.MaxOut)
				}
				return ports.Bounded{ExitCode: tc.exit, Stdout: []byte(tc.output), Stderr: []byte(tc.stderr)}, tc.err
			})
			result := runUpgradeCompaction(t.Context(), worker, root, running, active, home.CompanionEnv(os.Environ(), root))
			reason := ""
			if result.Reason != nil {
				reason = *result.Reason
			}
			if result.Status != tc.status || reason != tc.reason {
				t.Fatalf("worker response = %+v with reason %q", result, reason)
			}
			if tc.status == "compacted" && (result.BytesBefore == nil || result.BytesAfter == nil || *result.BytesBefore != 40 || *result.BytesAfter != 8) {
				t.Fatalf("worker counts = %+v", result)
			}
			report := upgradeReport{launcher: "/prefix/bin/tmt", databaseCompaction: result}
			doc := report.JSON().(upgradeReportDocument)
			if report.ExitStatus() != 0 || doc.DatabaseCompaction != result || doc.Error != nil {
				t.Fatalf("worker outcome was not advisory: %v", doc)
			}
			var human bytes.Buffer
			if err := report.Human(&human); err != nil || strings.Contains(human.String(), "one-time") !=
				(tc.status == "failed" || tc.status == "in-use" || tc.status == "refused") {
				t.Fatalf("human output = %q, %v", human.String(), err)
			}
		})
	}
}

func TestUpgradeCompactionDoesNotUseChangedExecutableUnderTrial(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "data"), TrialNative: true}
	running := filepath.Join(dir, "trial", flavor.Binary)
	active := filepath.Join(dir, "new", flavor.Binary)
	worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path != running {
			t.Fatalf("trial delegated compaction to %q", spec.Path)
		}
		return ports.Bounded{Stdout: []byte(`{"status":"current"}`)}, nil
	})
	if result := runUpgradeCompaction(t.Context(), worker, root, running, active, home.CompanionEnv(os.Environ(), root)); result.Status != "failed" {
		t.Fatalf("changed trial result = %+v", result)
	}
	if result := runUpgradeCompaction(t.Context(), worker, root, running, running, home.CompanionEnv(os.Environ(), root)); result.Status != "current" {
		t.Fatalf("same trial result = %+v", result)
	}
}

func TestUpgradeCompactionRunsGuardedWorkerOnPrivateDatabase(t *testing.T) {
	dir := t.TempDir()
	env := installProviderFixture(t, dir)
	worker := filepath.Join(env["PATH"], flavor.Binary)
	buildPrivateFixture(t, t.Context(), worker, "../../cmd/tmt")
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	root := storagetest.Seed(t, filepath.Join(dir, "worker-data"))
	runner := upgradeCompactionWorker(clitest.RunSpec)
	result := runUpgradeCompaction(t.Context(), runner, root, worker, worker, home.CompanionEnv(os.Environ(), root))
	if result.Status != "compacted" || result.BytesBefore == nil || result.BytesAfter == nil {
		t.Fatalf("worker on private data returned %+v", result)
	}
	result = runUpgradeCompaction(t.Context(), runner, root, worker, worker, home.CompanionEnv(os.Environ(), root))
	if result.Status != "current" {
		t.Fatalf("replayed private compaction returned %+v", result)
	}
	if _, err := os.Stat(env["TMT_HOME"]); !os.IsNotExist(err) {
		t.Fatalf("worker touched the caller's other fixture root: %v", err)
	}
}

func TestUpgradeRunsRenameCompactionAndIntegrationsInOrder(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("replacement flavor only")
	}
	root := home.Root{Dir: t.TempDir()}
	active := filepath.Join(root.Dir, "active")
	calls := 0
	worker := upgradeCompactionWorker(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if spec.Path != active || !slices.Contains(spec.Env, "TMT_HOME="+root.Dir) || len(spec.Args) != 2 || spec.Args[1] != "--json" {
			t.Fatalf("post-upgrade worker spec = %+v", spec)
		}
		if ctx.Err() != nil {
			t.Fatalf("post-upgrade worker %q ran under a cancelled context", spec.Args[0])
		}
		switch {
		case calls == 1 && spec.Args[0] == "__native-rename-database" && spec.Timeout == 60*time.Second && spec.MaxOut == 16<<10:
			return ports.Bounded{Stdout: []byte(`{"status":"refused","reason":"two databases"}`)}, nil
		case calls == 2 && spec.Args[0] == "__native-compact-database" && spec.Timeout == 60*time.Second && spec.MaxOut == 16<<10:
			return ports.Bounded{Stdout: []byte(`{"status":"current"}`)}, nil
		case calls == 3 && spec.Args[0] == "__native-refresh-integrations" && spec.Timeout == 30*time.Second && spec.MaxOut == 4<<20:
			return ports.Bounded{Stdout: []byte(`{"integrations":[],"error":null}`)}, nil
		default:
			t.Fatalf("unexpected post-upgrade invocation %d: %q", calls, spec.Args)
			return ports.Bounded{}, nil
		}
	})
	// Native runs all three whenever the upgrade has not failed: an interrupt
	// that arrives during them neither cuts one short nor skips the integrations.
	interrupted, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{t.Context(), interrupted} {
		calls = 0
		report := upgradeReport{}
		report.observePostUpgradeWorkers(ctx, worker, root, "running", active, home.CompanionEnv(os.Environ(), root))
		doc := report.JSON().(upgradeReportDocument)
		rename := report.databaseRename
		if calls != 3 || rename == nil || rename.Status != "refused" || rename.Reason == nil || *rename.Reason != "two databases" ||
			report.databaseCompaction.Status != "current" || doc.DatabaseRename != rename ||
			report.integrations == nil || report.integrations.Integrations == nil || report.ExitStatus() != 0 {
			t.Fatalf("upgrade report = %+v, %v", report, doc)
		}
	}
}

// Native show_progress: the selected version differs or the selection was
// explicit. Moving a same-version installation to the current layout is not one.
func TestUpgradeProgressFollowsNativeShowProgress(t *testing.T) {
	for _, row := range []struct {
		current, selected string
		explicit, want    bool
	}{
		{"1.2.3", "1.2.4", false, true},
		{"1.2.3", "1.2.3", true, true},
		{"1.2.3", "1.2.3", false, false},
	} {
		if got := showUpgradeProgress(row.current, row.selected, row.explicit); got != row.want {
			t.Fatalf("showUpgradeProgress(%q, %q, %t) = %t", row.current, row.selected, row.explicit, got)
		}
	}
}

func TestTrialWorkerDeclinesFormerNameAndAcceptsNativeLink(t *testing.T) {
	if !flavor.Trial {
		t.Skip("trial flavor only")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	dir := env[home.EnvHome]
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	former, current := filepath.Join(dir, "tmux-team.db"), filepath.Join(dir, "tmt.db")
	image := []byte("private trial fixture")
	writeRenameFixture(t, former, image)
	run := func() []byte {
		t.Helper()
		return runSetupFixtureCommand(t, world, env, "", 0, "__native-rename-database", "--json")
	}
	got := run()
	if string(got) != "{\"status\":\"refused\",\"reason\":\"run native tmt upgrade first to rename tmux-team.db to tmt.db\"}\n" {
		t.Fatalf("trial rename = %s", got)
	}
	if old, err := os.ReadFile(former); err != nil || !bytes.Equal(old, image) {
		t.Fatalf("trial changed former database: %v", err)
	}
	if _, err := os.Lstat(current); !os.IsNotExist(err) {
		t.Fatalf("trial created a new name: %v", err)
	}
	root := home.Root{Dir: dir, Database: current, TrialNative: true}
	worker := upgradeCompactionWorker(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("trial delegated database rename to a replacement executable")
		return ports.Bounded{}, nil
	})
	report := runUpgradeRename(t.Context(), worker, root, "activated-replacement", home.CompanionEnv(os.Environ(), root))
	if report.Status != "refused" || report.Reason == nil || !strings.Contains(*report.Reason, "run native tmt upgrade") {
		t.Fatalf("trial upgrade rename report = %+v", report)
	}
	if err := os.Rename(former, current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tmt.db", former); err != nil {
		t.Fatal(err)
	}
	if got := string(run()); got != "{\"status\":\"current\"}\n" {
		t.Fatalf("trial rejected native link: %s", got)
	}
	if target, err := os.Readlink(former); err != nil || target != "tmt.db" {
		t.Fatalf("trial changed native link = %q, %v", target, err)
	}
}

func TestLegacyNativeHandoffProbe(t *testing.T) {
	// Probe has no Core-root dependency, even when user-home resolution fails.
	t.Setenv("HOME", "")
	for _, version := range []string{"1", "2", "3", "4"} {
		t.Run(version, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := []string{"__native-install", "--handoff-version", version, "--probe", "--json"}
			status := (application{}).run(t.Context(), args, &stdout, &stderr)
			switch {
			case flavor.Trial:
				if status != 1 || !strings.Contains(stdout.String(), "NATIVE_INSTALL_TRIAL_REFUSED") || stderr.Len() != 0 {
					t.Fatalf("trial probe exit=%d stdout=%q stderr=%q", status, stdout.String(), stderr.String())
				}
			case flavor.NativeCompatible:
				want := "{\"protocol\":" + version + "}\n"
				if status != 0 || stdout.String() != want || stderr.Len() != 0 {
					t.Fatalf("probe exit=%d stdout=%q stderr=%q, want %q", status, stdout.String(), stderr.String(), want)
				}
			default:
				if status != 1 || !strings.Contains(stdout.String(), "USAGE_ERROR") || stderr.Len() != 0 {
					t.Fatalf("unsupported probe exit=%d stdout=%q stderr=%q", status, stdout.String(), stderr.String())
				}
			}
		})
	}
}

func TestNativePRHandoffEntryBoundsAndFlavor(t *testing.T) {
	for _, protocol := range []string{"2", "4"} {
		for _, size := range []int{install.NativeHandoffLimit + 1, install.NativePRHandoffLimit + 1} {
			t.Run(fmt.Sprintf("%s/%d", protocol, size), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "transfer")
				if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0600); err != nil {
					t.Fatal(err)
				}
				stdin, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer stdin.Close()
				var stdout, stderr bytes.Buffer
				app := application{stdin: stdin}
				status := app.run(t.Context(), []string{"__native-install", "--handoff-version", protocol, "--json"}, &stdout, &stderr)
				if status != 1 || stderr.Len() != 0 {
					t.Fatalf("handoff exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
				}
				offset, err := stdin.Seek(0, io.SeekCurrent)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case flavor.Trial:
					if offset != 0 || !strings.Contains(stdout.String(), "NATIVE_INSTALL_TRIAL_REFUSED") {
						t.Fatalf("trial touched handoff stdin or returned the wrong refusal: offset=%d, %q", offset, &stdout)
					}
				case !flavor.NativeCompatible:
					if offset != 0 || !strings.Contains(stdout.String(), "USAGE_ERROR") {
						t.Fatalf("default touched handoff stdin or returned the wrong refusal: offset=%d, %q", offset, &stdout)
					}
				case size > install.NativePRHandoffLimit:
					if !strings.Contains(stdout.String(), "Installer handoff exceeds its bound.") {
						t.Fatalf("oversized PR handoff: %q", &stdout)
					}
				default:
					want := "{\"protocol\":" + protocol + ",\"installation\":null,\"error\":\"Invalid or excessive PR metadata JSON.\"}\n"
					if offset != int64(size) || stdout.String() != want {
						t.Fatalf("PR handoff below its own limit: offset=%d, %q", offset, &stdout)
					}
				}
			})
		}
	}
}

// A PR upgrade without a credential is refused before any network use, after
// the schema-ahead warning, like native prepare_upgrade (upgrade/preview.rs
// :93-127, release_http.rs MissingAuth). The schema-ahead consent alone
// changes nothing for a published channel. An unmanaged executable is
// refused as such first.
func TestNativePRPublicUpgradeRequiresCredential(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	const warning = "Warning: allowing a PR application schema ahead of latest alpha. Local data is never downgraded; returning to alpha may be unavailable until alpha catches up.\n"
	run := func(t *testing.T, executable, want, wantStderr string, selection ...string) {
		t.Helper()
		if len(selection) == 0 {
			selection = []string{"--channel", "pr42", "--allow-schema-ahead"}
		}
		app := application{
			hookFlusherExecutable: executable,
			upgradeSource: fixtureCoreUpgradeSource{
				metadata: func() (release.NativeUpgradeMetadata, error) {
					return release.NativeUpgradeMetadata{}, errors.New("fixture published metadata")
				},
				acquire: func() (release.NativeCandidate, error) { panic("a refused upgrade acquired a payload") },
			},
			upgradeRunner: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				panic("a refused upgrade started a child")
			}),
		}
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), slices.Concat([]string{"upgrade"}, selection, []string{"--yes", "--json"}), &stdout, &stderr)
		if flavor.Trial {
			want, wantStderr = "NATIVE_UPGRADE_TRIAL_REFUSED", ""
		}
		if status != 1 || stderr.String() != wantStderr || !strings.Contains(stdout.String(), want) {
			t.Fatalf("PR upgrade exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
		}
	}
	run(t, filepath.Join(t.TempDir(), "absent"), "This executable is not a managed native installation.", warning)
	if flavor.Trial {
		return
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	launcher := writeExtensionPlanRelease(t, filepath.Join(prefix, "managed"), "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	refusal := `"code":"NATIVE_PR_AUTH_REQUIRED","message":"PR channels require GitHub Actions read authentication: supply GH_TOKEN or GITHUB_TOKEN for this invocation."`
	if !flavor.NativeCompatible {
		refusal = "NATIVE_UPGRADE_INSTALLER_UNSUPPORTED"
	}
	run(t, launcher, refusal, warning)
	run(t, launcher, refusal, "", "--channel", "pr42")
	run(t, launcher, "fixture published metadata", warning, "--allow-schema-ahead")
}

func TestNativeSchemaExport(t *testing.T) {
	source := strings.Repeat("a", 40)
	args := []string{"__native-schema", "--source-sha", source, "--json"}
	if !flavor.NativeCompatible || flavor.Trial {
		var stdout, stderr bytes.Buffer
		status := (application{}).run(t.Context(), args, &stdout, &stderr)
		code := "USAGE_ERROR"
		if flavor.Trial {
			code = "NATIVE_SCHEMA_EXPORT_FAILED"
		}
		if status != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), code) {
			t.Fatalf("restricted exporter exit %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
		}
		return
	}

	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	binary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, t.Context(), binary, "../../cmd/tmt")
	got := runSetupFixtureCommand(t, world, env, binary, 0, args...)
	if bytes.Count(got, []byte("\n")) != 1 || !bytes.HasSuffix(got, []byte("\n")) {
		t.Fatalf("export is not a single JSON line: %q", got)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(got, &record); err != nil {
		t.Fatal(err)
	}
	sources, err := storage.CompiledSchemaSources()
	if err != nil {
		t.Fatal(err)
	}
	var exported []storage.CompiledSchemaSource
	if err := json.Unmarshal(record["source_files"], &exported); err != nil || !slices.Equal(exported, sources) {
		t.Fatalf("compiled source files mismatch: %v", err)
	}
	delete(record, "source_files")
	want := map[string]any{
		"schema_version": float64(1), "product": "cli", "source_sha": source,
		"databases": []any{map[string]any{"domain": "tmt-core-db", "version": float64(storage.SchemaVersion)}},
	}
	envelope := func(record map[string]json.RawMessage) map[string]any {
		t.Helper()
		fields := make(map[string]any, len(record))
		for key, raw := range record {
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				t.Fatal(err)
			}
			fields[key] = value
		}
		return fields
	}
	if gotEnvelope := envelope(record); !reflect.DeepEqual(gotEnvelope, want) {
		t.Fatalf("export envelope = %v, want %v", gotEnvelope, want)
	}
	invalidArguments := [][]string{
		{"__native-schema", "--json"},
		{"__native-schema", "--source-sha", strings.ToUpper(source), "--json"},
		{"__native-schema", "--source-sha", source[:39], "--json"},
	}
	var failures [][]byte
	for _, invalid := range invalidArguments {
		bad := runSetupFixtureCommand(t, world, env, binary, 1, invalid...)
		if !bytes.Contains(bad, []byte("USAGE_ERROR")) {
			t.Errorf("%v = %s, want USAGE_ERROR", invalid, bad)
		}
		failures = append(failures, bad)
	}
	// Native's CLI uses the last occurrence of a repeated value option.
	repeated := []string{"__native-schema", "--source-sha", strings.Repeat("b", 40), "--source-sha", source, "--json"}
	if output := runSetupFixtureCommand(t, world, env, binary, 0, repeated...); !bytes.Equal(output, got) {
		t.Fatal("repeated --source-sha did not keep the last value")
	}
	if _, failure := parse(args[:3]); failure == nil || failure.Code != "USAGE_ERROR" {
		t.Fatalf("omitting --json must be refused: %v", failure)
	}
	t.Run("native-wire", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("main Rust executable not configured")
		}
		var nativeRecord map[string]json.RawMessage
		body := runSetupFixtureCommand(t, world, env, native, 0, args...)
		if err := json.Unmarshal(body, &nativeRecord); err != nil {
			t.Fatal(err)
		}
		var nativeSources []storage.CompiledSchemaSource
		if err := json.Unmarshal(nativeRecord["source_files"], &nativeSources); err != nil || len(nativeSources) == 0 {
			t.Fatalf("native source file shape: %v", err)
		}
		delete(nativeRecord, "source_files")
		if nativeEnvelope := envelope(nativeRecord); !reflect.DeepEqual(nativeEnvelope, want) {
			t.Fatalf("native export envelope = %v, want %v", nativeEnvelope, want)
		}
		for i, invalid := range invalidArguments {
			nativeFailure := runSetupFixtureCommand(t, world, env, native, 1, invalid...)
			if !bytes.Equal(nativeFailure, failures[i]) {
				t.Errorf("%v: Go %s, native %s", invalid, failures[i], nativeFailure)
			}
		}
		if repeatedBody := runSetupFixtureCommand(t, world, env, native, 0, repeated...); !bytes.Equal(repeatedBody, body) {
			t.Fatal("native repeated --source-sha did not keep the last value")
		}
	})
	for _, name := range []string{"state", "xdg", "xdg-data", "xdg-cache", "xdg-state"} {
		if _, err := os.Lstat(filepath.Join(world, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("export touched %s: %v", name, err)
		}
	}
}

type fixtureCoreUpgradeSource struct {
	metadata func() (release.NativeUpgradeMetadata, error)
	acquire  func() (release.NativeCandidate, error)
}

func (s fixtureCoreUpgradeSource) Metadata(context.Context, release.NativeChannel, string, string) (release.NativeUpgradeMetadata, error) {
	return s.metadata()
}

func (s fixtureCoreUpgradeSource) Acquire(context.Context, release.NativeUpgradeMetadata, func(release.NativeProgress)) (release.NativeCandidate, error) {
	return s.acquire()
}

func TestPublicUpgradeComposesCompletePlan(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("the trial refuses before installation inspection")
	}
	blockPublishedExtensionTransportForTests()
	original := defaultCoreUpgradeSource
	defaultCoreUpgradeSource = func() *release.NativeSource { panic("test entered default Core acquisition") }
	t.Cleanup(func() { defaultCoreUpgradeSource = original })

	const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.5"
	executable := buildExtensionPlanCore(t)
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	archiveName := "tmt-cli-" + target + ".tar.gz"
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manifest, archive := privateExtensionArchive(t, "cli", archiveName, target, selected, "", map[string]string{"tmt": string(executable)})
	manifestPath := filepath.Join(world, "dist-manifest.json")
	archivePath := filepath.Join(world, archiveName)
	for path, data := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	candidate, err := release.VerifyNativeTransfer(archivePath, manifestPath, release.NativeReleaseEvidence{
		Version: selected, Channel: release.NativeAlpha, Target: target, ArchiveName: archiveName, ReleaseID: 52,
		ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest)),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, opsStatus, digestStatus                                                               string
		interaction                                                                                 string
		yes, drift, providerDrift, failCore, uncertain, interrupted, legacy, pinned, acceptProvider bool
	}{
		{name: "no consent", opsStatus: "consentRequired", digestStatus: "consentRequired"},
		{name: "v2 installed and missing apply", opsStatus: "changed", digestStatus: "changed", yes: true},
		{name: "human accepts frozen plan", interaction: "\x1b[A \r\n"},
		{name: "human accepts exact provider scope", interaction: "\r\n", acceptProvider: true},
		{name: "human yes keeps provider consent off", yes: true, interaction: "unread"},
		{name: "human decline has no effects", interaction: "\rn\n"},
		{name: "human cancel has no effects", interaction: "\x03"},
		{name: "target drift", opsStatus: "failed", digestStatus: "failed", yes: true, drift: true},
		{name: "provider scope drift during Core acquisition", opsStatus: "failed", digestStatus: "failed", yes: true, providerDrift: true},
		{name: "Core acquisition failure", yes: true, failCore: true},
		{name: "uncertain apply", opsStatus: "failed", digestStatus: "failed", yes: true, uncertain: true},
		{name: "interrupted extension report", opsStatus: "failed", digestStatus: "failed", yes: true, interrupted: true},
		{name: "legacy installed-only apply", opsStatus: "changed", digestStatus: "consentRequired", yes: true, legacy: true},
		{name: "pinned Core stays offline", opsStatus: "notChecked", yes: true, pinned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(stage)
			env := installProviderFixture(t, stage)
			if !flavor.NativeCompatible {
				env[flavor.EnvHome] = filepath.Join(stage, "go-state")
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			t.Setenv("TMPDIR", stage)
			if err := os.WriteFile(filepath.Join(env["PATH"], "codex"), []byte("#!/bin/sh\nexit 99\n"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(env["CODEX_HOME"], 0700); err != nil {
				t.Fatal(err)
			}
			providerSettings := filepath.Join(env["CODEX_HOME"], "hooks.json")
			const fakeSettings = "{}\n"
			const driftedSettings = "{\"fixture\":true}\n"
			if err := os.WriteFile(providerSettings, []byte(fakeSettings), 0600); err != nil {
				t.Fatal(err)
			}
			prefix := filepath.Join(stage, "managed")
			var pin string
			if tc.pinned {
				pin = previous
			}
			launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, pin, executable)
			ops := writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "", []byte("private predecessor"))
			old, err := install.InspectNativeInstallation(launcher)
			if err != nil {
				t.Fatal(err)
			}
			opsTree := filepath.Join(prefix, "lib", "tmt-ops")
			opsBefore := snapshotInstallFixture(t, opsTree)

			var calls []string
			var v2Input []byte
			var discoveryLock, callsLock sync.Mutex
			discovered := make(map[string]bool)
			child := application{
				extensionLatest: func(context.Context, string, release.NativeChannel) (string, error) {
					t.Fatal("revalidating child repeated discovery")
					return "", nil
				},
				extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
					_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					// A whole plan downloads every item at once, each on its
					// own goroutine (complete.rs run :596-611).
					callsLock.Lock()
					calls = append(calls, "acquire "+product)
					callsLock.Unlock()
					if (product != "ops" && product != "digest") || tc.legacy && product != "ops" ||
						channel != release.NativeAlpha || exact != selected || gotTarget != target {
						// Not on the test goroutine: report and fail the download.
						t.Errorf("extension acquisition %s %s %s %s", product, channel, exact, gotTarget)
						return release.NativeReleaseEvidence{}, errors.New("unexpected extension acquisition")
					}
					name := "tmt-" + product + "-" + target + ".tar.gz"
					manifest, archive := privateExtensionArchive(t, product, name, target, selected, "")
					evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: gotTarget, ArchiveName: name, ReleaseID: 53,
						ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
					return evidence, checks.Verify(evidence, manifest, archive)
				},
			}
			app := application{
				hookFlusherExecutable: launcher,
				extensionLatest: func(_ context.Context, product string, channel release.NativeChannel) (string, error) {
					discoveryLock.Lock()
					defer discoveryLock.Unlock()
					if tc.pinned || channel != release.NativeAlpha || discovered[product] {
						t.Errorf("unexpected discovery %s %s", product, channel)
					}
					discovered[product] = true
					switch product {
					case "ops", "digest":
						return selected, nil
					default:
						return "", errors.New("private release unavailable")
					}
				},
				upgradeSource: fixtureCoreUpgradeSource{
					metadata: func() (release.NativeUpgradeMetadata, error) {
						calls = append(calls, "Core metadata")
						return release.NativeUpgradeMetadata{Version: selected, Channel: release.NativeAlpha}, nil
					},
					acquire: func() (release.NativeCandidate, error) {
						calls = append(calls, "Core acquire")
						if len(discovered) != 4 {
							t.Fatalf("acquisition preceded the complete frozen preview: %v", discovered)
						}
						if tc.failCore {
							return release.NativeCandidate{}, errors.New("private acquisition refusal")
						}
						if tc.providerDrift {
							if err := os.WriteFile(providerSettings, []byte(driftedSettings), 0600); err != nil {
								t.Fatal(err)
							}
						}
						return candidate, nil
					},
				},
				upgradeRunner: extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					if spec.Args[0] == "__native-install" {
						rel, err := filepath.Rel(stage, spec.Path)
						if err != nil || !filepath.IsLocal(rel) || !strings.HasPrefix(rel, "tmt-upgrade-") ||
							filepath.Base(spec.Path) != "tmt" || filepath.Base(filepath.Dir(spec.Path)) != "candidate" {
							t.Fatalf("handoff escaped private stage: %s", spec.Path)
						}
						return clitest.RunSpec(ctx, spec)
					}
					active, err := filepath.EvalSymlinks(launcher)
					if err != nil || spec.Path != active || active == old.Executable() {
						t.Fatalf("worker did not use the elected Core: %s (%v)", spec.Path, err)
					}
					if spec.Args[0] != "__native-upgrade-extensions" {
						return clitest.RunSpec(ctx, spec)
					}
					complete := slices.Contains(spec.Args, "--complete")
					planning := slices.Contains(spec.Args, "--plan")
					switch {
					case planning && complete:
						calls = append(calls, "revalidate")
						decoded := decodeCompleteExtensionUpgradePlan(spec.Stdin)
						if decoded == nil || len(decoded.providers) != 1 || decoded.providers[0]["selected"] != tc.acceptProvider ||
							len(decoded.installed.Pending) != 1 || decoded.installed.Pending[0].Selected != selected {
							t.Fatalf("probe lost frozen consent or scope: %s", spec.Stdin)
						}
						v2Input = bytes.Clone(spec.Stdin)
						if tc.legacy {
							return ports.Bounded{ExitCode: 2, Stderr: []byte("unknown option --complete\n")}, nil
						}
					case planning && tc.legacy:
						calls = append(calls, "legacy plan")
						if decodeExtensionUpgradePlan(spec.Stdin) == nil {
							t.Fatalf("legacy probe received new scopes: %s", spec.Stdin)
						}
					case !planning && slices.Contains(spec.Args, "--yes"):
						calls = append(calls, "apply")
						if complete == tc.legacy || complete && !bytes.Equal(spec.Stdin, v2Input) {
							t.Fatalf("apply did not use the approved protocol and bytes: %v %s", spec.Args, spec.Stdin)
						}
						if tc.uncertain {
							return ports.Bounded{}, errors.New("private worker completion unknown")
						}
					default:
						t.Fatalf("unexpected worker: %v", spec.Args)
					}
					input, err := os.CreateTemp(stage, "worker-input-")
					if err != nil {
						t.Fatal(err)
					}
					defer os.Remove(input.Name())
					defer input.Close()
					if _, err := input.Write(spec.Stdin); err != nil {
						t.Fatal(err)
					}
					if _, err := input.Seek(0, io.SeekStart); err != nil {
						t.Fatal(err)
					}
					child.stdin, child.hookFlusherExecutable = input, active
					var stdout, stderr bytes.Buffer
					if tc.interrupted && !planning {
						childContext, cancel := context.WithCancel(ctx)
						cancel()
						ctx = childContext
					}
					exit := child.run(ctx, spec.Args, &stdout, &stderr)
					if tc.drift && planning {
						return ports.Bounded{
							Stdout: bytes.Replace(stdout.Bytes(), []byte(selected), []byte("1.2.3-alpha.6"), 1),
							Stderr: stderr.Bytes(), ExitCode: exit,
						}, nil
					}
					if spec.ObserveStderr != nil {
						spec.ObserveStderr(stderr.Bytes())
					}
					return ports.Bounded{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: exit}, nil
				}),
			}
			args := []string{"upgrade", "--json"}
			var raw, restored int
			var terminalInput *strings.Reader
			if tc.interaction != "" {
				args = []string{"upgrade"}
				terminalInput = strings.NewReader(tc.interaction)
				app.upgradeTerminal = &upgradeTerminal{
					interaction: clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true},
					input:       terminalInput,
					enterRaw: func() (func() error, error) {
						raw++
						return func() error { restored++; return nil }, nil
					},
				}
				app.caller = callerSelector{
					lookup: func(string) (string, bool) { return "", false },
					ancestry: extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
						return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d 1 tmt\n", os.Getpid()))}, nil
					}),
				}
			}
			if tc.yes {
				args = append(args, "--yes")
			}
			var stdout, stderr bytes.Buffer
			status := app.run(t.Context(), args, &stdout, &stderr)
			if tc.interaction != "" {
				wantCalls := []string{"Core metadata", "Core acquire", "revalidate", "apply", "acquire digest", "acquire ops"}
				wantQuestionCount, wantRaw := 1, 1
				wantExecutable := selected
				switch tc.interaction {
				case "\rn\n", "\x03":
					wantCalls, wantExecutable = []string{"Core metadata"}, previous
					if tc.interaction == "\x03" {
						wantQuestionCount = 0
					}
					if got := stdout.String() + stderr.String(); strings.Count(got, "No components were changed.") != 1 {
						t.Fatalf("missing cancellation message: %q", got)
					}
				case "unread":
					wantQuestionCount, wantRaw = 0, 0
					if terminalInput.Len() != len(tc.interaction) ||
						!strings.Contains(stdout.String(), "New provider scope requires interactive approval: tmt setup codex") {
						t.Fatalf("--yes changed the consent screen: %q", stdout.String())
					}
				}
				active, inspectErr := install.InspectNativeInstallation(launcher)
				if status != 0 || inspectErr != nil || active.State().Version != wantExecutable ||
					!slices.Equal(concurrentAcquisitionsSorted(calls), wantCalls) || raw != wantRaw || restored != wantRaw ||
					strings.Count(stderr.String(), "Upgrade? [Y/n] ") != wantQuestionCount {
					t.Fatalf("interactive upgrade status=%d active=%s (%v), calls=%v, raw=%d/%d, stdout=%q, stderr=%q",
						status, active.State().Version, inspectErr, calls, raw, restored, stdout.String(), stderr.String())
				}
				gotSettings, settingsErr := os.ReadFile(providerSettings)
				if tc.acceptProvider {
					if settingsErr != nil || !json.Valid(gotSettings) || !bytes.Contains(gotSettings, []byte("Stop")) ||
						!strings.Contains(stdout.String(), "  "+providerSettings+": ") {
						t.Fatalf("provider scope not reviewed and installed: %q (%v), output %q", gotSettings, settingsErr, stdout.String())
					}
				} else if settingsErr != nil || string(gotSettings) != fakeSettings {
					t.Fatalf("unapproved provider write: %q (%v)", gotSettings, settingsErr)
				}
				if len(wantCalls) == 1 {
					if active.Executable() != old.Executable() || !reflect.DeepEqual(snapshotInstallFixture(t, opsTree), opsBefore) {
						t.Fatal("canceled upgrade changed an installation")
					}
				}
				return
			}
			type productRow struct {
				Product, Status, Version, AvailableVersion, Hint, Message string
				Selected                                                  *bool
			}
			var result struct {
				Version       string
				Changed       bool
				Products      []productRow
				ProviderSetup []struct {
					Provider, Status, Hint string
					Selected               bool
				}
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || stderr.Len() != 0 {
				t.Fatalf("upgrade exit %d, stdout %s, stderr %s: %v", status, &stdout, &stderr, err)
			}
			wantCalls := []string{"Core metadata", "Core acquire"}
			if tc.pinned {
				wantCalls = nil
			} else if tc.yes && !tc.failCore {
				wantCalls = append(wantCalls, "revalidate")
				if !tc.drift && !tc.providerDrift {
					if tc.legacy {
						wantCalls = append(wantCalls, "legacy plan")
					}
					wantCalls = append(wantCalls, "apply")
					if !tc.uncertain && !tc.interrupted {
						if !tc.legacy {
							wantCalls = append(wantCalls, "acquire digest")
						}
						wantCalls = append(wantCalls, "acquire ops")
					}
				}
			}
			if !slices.Equal(concurrentAcquisitionsSorted(calls), wantCalls) {
				t.Fatalf("upgrade order %v, want %v, report %s", calls, wantCalls, &stdout)
			}
			body, readErr := os.ReadFile(providerSettings)
			wantSettings := fakeSettings
			if tc.providerDrift {
				wantSettings = driftedSettings
			}
			if readErr != nil || string(body) != wantSettings {
				t.Fatalf("--yes modified provider settings: %q (%v)", body, readErr)
			}
			if _, err := os.Lstat(filepath.Join(env[flavor.EnvHome], "setup-record.json")); !os.IsNotExist(err) {
				t.Fatalf("unexpected consent record: %v", err)
			}
			if tc.failCore {
				if status != 1 || result.Changed || len(result.Products) != 1 || result.Products[0].Status != "failed" || len(result.ProviderSetup) != 0 {
					t.Fatalf("failed Core result: %d %s", status, &stdout)
				}
				return
			}
			if len(result.ProviderSetup) != 1 || result.ProviderSetup[0].Provider != "codex" ||
				result.ProviderSetup[0].Status != "consentRequired" || result.ProviderSetup[0].Selected ||
				result.ProviderSetup[0].Hint != "tmt setup codex" {
				t.Fatalf("provider outcome changed consent: %s", &stdout)
			}
			products := make(map[string]productRow)
			for _, row := range result.Products {
				if _, dup := products[row.Product]; dup {
					t.Fatalf("duplicate public product: %s", &stdout)
				}
				products[row.Product] = row
			}
			opsRow, digest := products["ops"], products["digest"]
			if tc.pinned {
				if status != 0 || result.Changed || result.Version != previous || len(products) != 2 || opsRow.Status != tc.opsStatus {
					t.Fatalf("pinned result: %d %s", status, &stdout)
				}
				return
			}
			wantExit := 0
			if tc.drift || tc.providerDrift || tc.uncertain {
				wantExit = 1
			}
			if tc.interrupted {
				wantExit = 130
			}
			if status != wantExit || !result.Changed || result.Version != selected || len(products) != 5 ||
				opsRow.Status != tc.opsStatus || digest.Status != tc.digestStatus ||
				opsRow.Status == "consentRequired" && (opsRow.Version != previous || opsRow.AvailableVersion != selected || opsRow.Hint != "tmt upgrade --yes") ||
				tc.legacy && !strings.Contains(digest.Message, "does not support missing-item") {
				t.Fatalf("complete upgrade result: %d %s", status, &stdout)
			}
			for _, product := range []string{"remote", "colab"} {
				row := products[product]
				if row.Status != "failed" || row.Selected == nil || *row.Selected {
					t.Fatalf("unselected discovery failure: %s", &stdout)
				}
			}
			if tc.interrupted && digest.Message != "Upgrade interrupted; no later item was changed." {
				t.Fatalf("interruption outcome: %s", &stdout)
			}
			if tc.uncertain && (!strings.Contains(opsRow.Message, "No apply was replayed.") || !strings.Contains(digest.Message, "No apply was replayed.")) {
				t.Fatalf("uncertain outcomes were overstated: %s", &stdout)
			}
			if (tc.drift || tc.providerDrift) && opsRow.Message != errCompleteUpgradeScopeChanged.Error() {
				t.Fatalf("scope drift outcome: %s", &stdout)
			}
			if tc.opsStatus == "changed" {
				active, err := filepath.EvalSymlinks(ops)
				evidence, readErr := os.ReadFile(filepath.Join(filepath.Dir(active), "receipt.json"))
				if err != nil || readErr != nil || !bytes.Contains(evidence, []byte(selected)) || !bytes.Contains(evidence, []byte("github-release")) {
					t.Fatalf("extension was not activated from selected archive: %s (%v, %v)", evidence, err, readErr)
				}
			} else if !reflect.DeepEqual(opsBefore, snapshotInstallFixture(t, opsTree)) {
				t.Fatal("installed extension changed without a confirmed successful apply")
			}
			missing := install.ReadExtensionInstallation(prefix, "digest", Version)
			if tc.digestStatus == "changed" {
				if missing.Version == nil || *missing.Version != selected || missing.Pinned != nil {
					t.Fatalf("frozen missing release was not installed unpinned: %+v", missing)
				}
			} else if !missing.Missing {
				t.Fatal("missing extension was installed outside confirmed v2 apply")
			}
		})
	}
}

func TestActivatedUpgradeWorkersUseCapturedEnvironment(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses public upgrade before dispatch")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	root := home.Root{Dir: filepath.Join(world, "worker-root")}
	setPairedInstallFixtureRoot(env, root.Dir, false)
	for key, value := range env {
		t.Setenv(key, value)
	}
	active := filepath.Join(world, "activated")
	workerOrder := []string{"__native-refresh-skills", "__native-compact-database", "__native-refresh-integrations"}
	if flavor.NativeCompatible {
		workerOrder = slices.Insert(workerOrder, 1, "__native-rename-database")
	}
	for _, mode := range []string{"unset", "empty", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			base := []string{"HOME=" + env["HOME"], "XDG_CONFIG_HOME=" + env["XDG_CONFIG_HOME"], "PATH=" + env["PATH"], "TERM=dumb"}
			captured := append(slices.Clone(base), "TMT_GO_HOME="+filepath.Join(world, "isolated"))
			switch mode {
			case "empty":
				captured = append(captured, "TMT_HOME=")
			case "explicit":
				captured = append(captured, "TMT_HOME="+filepath.Join(world, "explicit"))
			}
			wantEnv := captured
			if !nativeWorkerCutover {
				wantEnv = append(slices.Clone(base), "TMT_HOME="+root.Dir, "TMT_GO_HOME="+root.Dir, home.EnvCompanionRoot+"="+root.Dir)
			}
			var calls []string
			runner := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if len(calls) >= len(workerOrder) {
					t.Fatalf("unexpected worker %q", spec.Args)
				}
				command := workerOrder[len(calls)]
				args := []string{command, "--json"}
				timeout, limit := 60*time.Second, 16<<10
				response := `{"status":"absent"}`
				switch command {
				case "__native-refresh-skills":
					args = []string{command, "--managed", "--json"}
					timeout, limit = 30*time.Second, 4<<20
					response = `{"refreshed":[],"skipped":[],"conflicts":[]}`
				case "__native-refresh-integrations":
					timeout, limit = 30*time.Second, 4<<20
					response = `{"integrations":[],"error":null}`
				}
				if spec.Path != active || !slices.Equal(spec.Args, args) || !slices.Equal(spec.Env, wantEnv) ||
					spec.Timeout != timeout || spec.MaxOut != limit {
					t.Fatalf("worker spec = %+v, want args %q env %q", spec, args, wantEnv)
				}
				calls = append(calls, command)
				return ports.Bounded{Stdout: []byte(response)}, nil
			})
			report := upgradeReport{}
			report.finishActivatedUpgrade(t.Context(), runner, nil, "former", active, captured)
			if !slices.Equal(calls, workerOrder) || report.failure != nil || report.skills == nil || report.skills.Status != "current" ||
				report.databaseCompaction == nil || report.databaseCompaction.Status != "absent" || report.integrations == nil {
				t.Fatalf("worker order %q, report %+v", calls, report)
			}
		})
	}
}

func TestActivatedUpgradeCutoverDisabledOutsideMergedBuild(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if nativeWorkerCutover {
		t.Skip("exercises builds without the cutover implementation")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	delete(env, "TMT_HOME")
	env["TMT_GO_HOME"] = filepath.Join(world, "isolated")
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMT_HOME", "")
	former := filepath.Join(env["XDG_CONFIG_HOME"], "tmux-team")
	if err := os.MkdirAll(former, 0700); err != nil {
		t.Fatal(err)
	}
	root, failure := (application{}).activatedWorkerRoot(true, "unexpected")
	if failure != nil || root.Dir == "" {
		t.Fatalf("guarded root = %+v, failure = %+v", root, failure)
	}
	if _, err := os.Lstat(former); err != nil {
		t.Fatalf("nonmerged build changed the former root: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(env["XDG_CONFIG_HOME"], "tmt")); !os.IsNotExist(err) {
		t.Fatalf("nonmerged build provisioned native state: %v", err)
	}
	captured := []string{"HOME=" + env["HOME"], "TMT_HOME="}
	want := []string{"HOME=" + env["HOME"], "TMT_HOME=" + root.Dir}
	if !flavor.NativeCompatible {
		want = append(want, "TMT_GO_HOME="+root.Dir, home.EnvCompanionRoot+"="+root.Dir)
	}
	if got := activatedWorkerEnv(captured, root); !slices.Equal(got, want) {
		t.Fatalf("protected worker env = %q, want %q", got, want)
	}
	if flavor.Trial {
		runner := upgradeCompactionWorker(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("trial dispatched an activated worker")
			return ports.Bounded{}, nil
		})
		var stdout, stderr bytes.Buffer
		app := application{upgradeRunner: runner}
		if status := app.run(t.Context(), []string{"upgrade", "--json"}, &stdout, &stderr); status != 1 ||
			!strings.Contains(stdout.String(), "NATIVE_UPGRADE_TRIAL_REFUSED") || stderr.Len() != 0 {
			t.Fatalf("trial upgrade exit=%d stdout=%q stderr=%q", status, &stdout, &stderr)
		}
	}
}

// Native native_install_command.rs
// an_intel_mac_is_refused_plainly_and_supported_platforms_are_not (#7275).
func TestAnIntelMacIsRefusedPlainlyAndSupportedPlatformsAreNot(t *testing.T) {
	refusal := platformRefusalFor("darwin", "amd64", "NATIVE_INSTALL_UNSUPPORTED")
	if refusal == nil || refusal.Code != "NATIVE_INSTALL_UNSUPPORTED" ||
		refusal.Message != "Intel Mac (x86_64) is not supported. Nothing was changed." {
		t.Fatalf("Intel Mac refusal = %+v", refusal)
	}
	for _, platform := range [][2]string{{"darwin", "arm64"}, {"linux", "arm64"}, {"linux", "amd64"}} {
		if refusal := platformRefusalFor(platform[0], platform[1], "X"); refusal != nil {
			t.Fatalf("%v refused: %+v", platform, refusal)
		}
	}
	if platformRefusalFor("windows", "amd64", "X") == nil {
		t.Fatal("a platform with no native artifact was not refused")
	}
}

// concurrentAcquisitionsSorted orders the trailing run of extension
// acquisitions before an exact comparison. Native starts them on worker
// threads and takes results in completion order (complete.rs run :596-611
// calls the download for every item; native_install/online.rs:430-450
// spawns the workers in thread::scope and receives over a channel), so
// their order is not defined. The comparison stays exact in what is
// defined: the same elements, the same count, nothing optional, and every
// call before them in order.
func concurrentAcquisitionsSorted(calls []string) []string {
	sorted := slices.Clone(calls)
	first := len(sorted)
	for first > 0 && strings.HasPrefix(sorted[first-1], "acquire ") {
		first--
	}
	slices.Sort(sorted[first:])
	return sorted
}
