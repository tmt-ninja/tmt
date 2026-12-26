package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestReadExtensionUpgradeChildPlanUsesPrivateExecutable(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses before reading the receipt")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	values := installProviderFixture(t, world)
	prefix := values["PREFIX"]
	launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "1.2.3-alpha.4", []byte("private pinned fixture"))
	active, err := install.InspectNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	env := tmuxtest.GuardEnv()
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	env = append(env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1")
	approved := []byte(emptyExtensionPlan)
	if flavor.NativeCompatible {
		probe := []string{"__native-upgrade-extensions", "--json", "--plan", "--progress"}
		before := snapshotInstallFixture(t, world)

		for _, legacy := range []bool{false, true} {
			var argv [][]string
			guarded := extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				argv = append(argv, spec.Args)
				relative, err := filepath.Rel(prefix, spec.Path)
				resolved, resolveErr := filepath.EvalSymlinks(spec.Path)
				if err != nil || resolveErr != nil || relative == "." || !filepath.IsLocal(relative) ||
					resolved != spec.Path || spec.Path != active.Executable() || spec.Path == launcher ||
					!slices.Equal(spec.Env, env) || !bytes.Equal(spec.Stdin, approved) ||
					spec.Timeout != 180*time.Second || spec.MaxOut != 64<<10 {
					t.Fatalf("parent probe escaped the exact private worker or input contract: %q %v", spec.Path, spec.Args)
				}
				if legacy && len(argv) == 1 {
					// Model an older parser's completed exit with usage diagnostics.
					// Any real child below is still the same receipt-bound fixture.
					return ports.Bounded{ExitCode: 2, Stderr: []byte("unknown option --progress\n")}, nil
				}
				spec.Dir = world
				return clitest.RunSpec(ctx, spec)
			})
			result, err := readExtensionUpgradeChildPlan(t.Context(), guarded, active, env, approved)
			if err != nil || result.plan == nil || result.progress == legacy || !json.Valid(result.document) {
				t.Fatalf("legacy=%v: %+v, %v", legacy, result, err)
			}
			wantArgv := [][]string{probe}
			if legacy {
				wantArgv = append(wantArgv, probe[:3])
			}
			if !reflect.DeepEqual(argv, wantArgv) || len(result.plan.Products) != 1 ||
				result.plan.Products[0].Status != "skippedPinned" ||
				!bytes.Contains(result.document, []byte("tmt extension upgrade ops --unpin")) {
				t.Fatalf("legacy=%v: args %q, document %s", legacy, argv, result.document)
			}
		}
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("read-only parent planning changed the private fixture")
		}
	}

	t.Run("refuse-malformed-and-uncertain", func(t *testing.T) {
		success := ports.Bounded{Stdout: approved, Stderr: []byte(extensionProgressCapability)}
		for _, tc := range []struct {
			name string
			out  ports.Bounded
			err  error
		}{
			{"wrong capability", ports.Bounded{Stdout: approved, Stderr: []byte("{\"upgradeProgress\":2}\n")}, nil},
			{"extra diagnostics", ports.Bounded{Stdout: approved, Stderr: append([]byte(extensionProgressCapability), 'x')}, nil},
			{"malformed stdout", ports.Bounded{Stdout: []byte("{\"products\":[],\"pending\":[],\"extra\":0}"), Stderr: success.Stderr}, nil},
			{"ordinary failure", ports.Bounded{ExitCode: 1, Stdout: approved, Stderr: success.Stderr}, nil},
			{"signal", ports.Bounded{ExitCode: -1, Stdout: approved}, nil},
			{"unexpected status", ports.Bounded{ExitCode: 3, Stdout: approved}, nil},
			{"truncated exit 2", ports.Bounded{ExitCode: 2, Truncated: true}, nil},
			{"over-bound exit 2", ports.Bounded{ExitCode: 2, Stdout: make([]byte, (64<<10)+1)}, nil},
			{"timeout with valid report", success, context.DeadlineExceeded},
			{"unconfirmed cleanup", ports.Bounded{ExitCode: 2}, process.ErrChildCleanupUnconfirmed},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				runner := extensionTestRunner(func(_ context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
					calls++
					return tc.out, tc.err
				})
				_, err := readExtensionUpgradeChildPlan(t.Context(), runner, active, env, approved)
				if err == nil || calls != 1 {
					t.Fatalf("untrusted result fell back: %v, calls %d", err, calls)
				}
				// Native shows its runner error inside EXTENSION_UPGRADE_FAILED
				// (extensions.rs completed, process.rs :122-131).
				if want := map[string]string{
					"unexpected status":         "External command failed: Exit { code: Some(3), signal: None }",
					"timeout with valid report": "External command failed: Timeout",
					"unconfirmed cleanup":       "External command failed: Io (cleanup failed)",
				}[tc.name]; want != "" && err.Error() != want {
					t.Fatalf("worker failure = %q, want %q", err, want)
				}
			})
		}
	})

	t.Run("legacy-at-most-once", func(t *testing.T) {
		calls := 0
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			calls++
			return ports.Bounded{ExitCode: 2}, nil
		})
		if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, active, env, approved); err == nil || calls != 2 {
			t.Fatalf("repeated fallback: %v, calls %d", err, calls)
		}
	})

	t.Run("receipt-drift-before-fallback", func(t *testing.T) {
		calls := 0
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			calls++
			path := filepath.Join(filepath.Dir(active.Executable()), "receipt.json")
			raw, err := os.ReadFile(path)
			if err != nil || !bytes.Contains(raw, []byte("1.2.3-alpha.4")) {
				t.Fatalf("read exact fixture receipt: %v", err)
			}
			if err := os.WriteFile(path, bytes.Replace(raw, []byte("1.2.3-alpha.4"), []byte("1.2.3-alpha.5"), 1), 0600); err != nil {
				t.Fatal(err)
			}
			return ports.Bounded{ExitCode: 2}, nil
		})
		if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, active, env, approved); err == nil || calls != 1 {
			t.Fatalf("receipt drift allowed the fallback: %v, calls %d", err, calls)
		}
	})
}

func TestReadExtensionUpgradeChildPlanRefusesBeforeLaunch(t *testing.T) {
	runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("an unverified or canceled plan started a process")
		return ports.Bounded{}, nil
	})
	var unverified install.NativeInstallation
	if flavor.Trial {
		if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, unverified, nil, nil); !errors.Is(err, install.ErrTrialInstallation) {
			t.Fatalf("trial plan error = %v", err)
		}
		return
	}
	if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, unverified, nil, []byte("{")); !errors.Is(err, errInvalidExtensionUpgradeReport) {
		t.Fatalf("malformed approval error = %v", err)
	}
	if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, unverified, nil, nil); err == nil {
		t.Fatal("unverified Core admitted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readExtensionUpgradeChildPlan(ctx, runner, unverified, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled plan error = %v", err)
	}
}

func TestApplyExtensionUpgradeChildPlanUsesExactPrivateWorker(t *testing.T) {
	if flavor.Trial {
		never := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("trial ran an apply worker")
			return ports.Bounded{}, nil
		})
		if _, err := applyExtensionUpgradeChildPlan(t.Context(), never, nil, nil, extensionUpgradeChildPlan{}, nil); !errors.Is(err, install.ErrTrialInstallation) {
			t.Fatalf("trial apply = %v", err)
		}
		return
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	values := installProviderFixture(t, world)
	prefix := values["PREFIX"]
	launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "", []byte("private predecessor"))
	active, err := install.InspectNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	env := tmuxtest.GuardEnv()
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	env = append(env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1")

	const ops = `{"product":"ops","version":"1.2.3-alpha.3","selected":"1.2.3-alpha.9"}`
	const remote = `{"product":"remote","version":"1.2.3-alpha.4","selected":"1.2.3-alpha.9"}`
	approved := []byte(`{"products":[{"product":"digest","status":"skippedPinned","version":"1.0.0","hint":"old wording"}],"pending":[` + ops + `]}`)
	revalidation := []byte(`{"products":[{"product":"digest","status":"skippedPinned","version":"1.0.0","hint":"new wording"}],"pending":[` + ops + `]}`)
	expectedInput := `{"products":[],"pending":[` + ops + `]}`
	plan := extensionUpgradeChildPlan{active: active, plan: decodeExtensionUpgradePlan(revalidation)}
	if flavor.NativeCompatible {
		before := snapshotInstallFixture(t, world)
		for _, progress := range []bool{false, true} {
			plan.progress = progress
			calls := 0
			wantArgs := []string{"__native-upgrade-extensions", "--json", "--yes"}
			if progress {
				wantArgs = append(wantArgs, "--progress")
			}
			guarded := extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				relative, err := filepath.Rel(prefix, spec.Path)
				resolved, resolveErr := filepath.EvalSymlinks(spec.Path)
				if err != nil || resolveErr != nil || relative == "." || !filepath.IsLocal(relative) ||
					spec.Path != resolved || spec.Path != active.Executable() || spec.Path == launcher ||
					!slices.Equal(spec.Args, wantArgs) || string(spec.Stdin) != expectedInput || !slices.Equal(spec.Env, env) ||
					spec.Timeout != 180*time.Second || spec.MaxOut != 64<<10 {
					t.Fatalf("apply fixture escaped its exact path or request: %q %v", spec.Path, spec.Args)
				}
				spec.Dir = world
				if progress && (spec.MaxStderr != 1<<20 || spec.ObserveStderr == nil) ||
					!progress && (spec.MaxStderr != 0 || spec.ObserveStderr != nil) {
					t.Fatal("incorrect stderr stream admission")
				}
				out, err := clitest.RunSpec(ctx, spec)
				if progress && string(out.Stderr) != `{"version":1,"product":"ops","event":{"kind":"failed"}}`+"\n" {
					t.Fatalf("private stale worker progress = %q", out.Stderr)
				}
				return out, err
			})
			result, err := applyExtensionUpgradeChildPlan(t.Context(), guarded, env, approved, plan, nil)
			if err != nil || calls != 1 || !bytes.Contains(result, []byte("EXTENSION_UPGRADE_PLAN_INVALID")) ||
				!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
				t.Fatalf("progress=%v: verified stale apply = %s, %v, calls %d", progress, result, err, calls)
			}
		}
	}

	t.Run("native-rendered-success-and-failure", func(t *testing.T) {
		// The snapshots come from native_progress.rs InstallProgress on a
		// plain stream, rendering the same events with its native Live view.
		const success = `  Upgrading ops 1.2.3
  ⠹ Download     ────────────────────────  0 B of 4 B
  · Verify
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  · Verify
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ⠹ Verify       checking release record and archive
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ✓ Verify       checksum matches the release record; archive checked
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ✓ Verify       checksum matches the release record; archive checked
  ⠹ Activate     publishing verified release
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ✓ Verify       checksum matches the release record; archive checked
  ⠹ Activate     settling bundled agent skills
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ✓ Verify       checksum matches the release record; archive checked
  ✓ Activate     release and bundled skills ready
`
		const failure = `  Upgrading ops 1.2.3
  ⠹ Download     ────────────────────────  0 B of 4 B
  · Verify
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  · Verify
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ⠹ Verify       checking release record and archive
  · Activate
  Upgrading ops 1.2.3
  ✓ Download     ━━━━━━━━━━━━━━━━━━━━━━━━  4 B of 4 B
  ✕ Verify       stopped; inspect the reported installation outcome
  · Activate
`
		const beginning = `{"version":1,"product":"ops","event":{"kind":"selected","version":"1.2.3","archive_bytes":4}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":4,"total_bytes":4}}
{"version":1,"product":"ops","event":{"kind":"downloaded"}}
{"version":1,"product":"ops","event":{"kind":"verifying"}}
`
		const settled = `{"version":1,"product":"ops","event":{"kind":"verified"}}
{"version":1,"product":"ops","event":{"kind":"activating"}}
{"version":1,"product":"ops","event":{"kind":"activated"}}
{"version":1,"product":"ops","event":{"kind":"settled","warning":false}}
`
		const failed = `{"version":1,"product":"ops","event":{"kind":"failed"}}` + "\n"
		for _, tc := range []struct {
			name, frames, result, want string
			exit                       int
		}{
			{"success", beginning + settled, `{"products":[{"product":"ops","status":"changed","version":"1.2.3-alpha.9"}]}`, success, 0},
			{"failure", beginning + failed, `{"products":[{"product":"ops","status":"failed","error":{"code":"PRIVATE","message":"private failure"}}]}`, failure, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, asJSON := range []bool{false, true} {
					var out bytes.Buffer
					display := newExtensionUpgradeProgress(&out, asJSON)
					want := tc.want
					if asJSON {
						want = ""
					} else {
						display.terminal = clistyle.Terminal{}
						display.now = func() time.Time { return time.Unix(0, 0) }
					}
					var observe func([]byte)
					injected := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
						observe = spec.ObserveStderr
						for _, b := range []byte(tc.frames) {
							observe([]byte{b})
						}
						if out.String() != want {
							t.Fatalf("rendered before worker completion (JSON=%t):\n%s\nwant:\n%s", asJSON, &out, want)
						}
						return ports.Bounded{Stdout: []byte(tc.result), Stderr: []byte(tc.frames), ExitCode: tc.exit}, nil
					})
					plan.progress = true
					got, err := applyExtensionUpgradeChildPlan(t.Context(), injected, env, approved, plan, display)
					if err != nil || string(got) != tc.result {
						t.Fatalf("result %s: %v", got, err)
					}
					observe([]byte(strings.ReplaceAll(failed, "ops", "digest")))
					if out.String() != want {
						t.Fatalf("late worker observation redrew the closed view: %s", &out)
					}
				}
			})
		}
	})

	t.Run("observed-result-validation", func(t *testing.T) {
		plan.progress = true
		const progress = `{"version":1,"product":"ops","event":{"kind":"settled","warning":false}}` + "\n"
		const result = `{"products":[{"product":"ops","status":"changed","version":"1.2.3-alpha.9"}]}`
		for _, tc := range []struct {
			name, stderr string
			deliver      bool
			valid        bool
			truncated    bool
			err          error
		}{
			{name: "split progress", stderr: progress, deliver: true, valid: true},
			{name: "malformed progress", stderr: "{bad}\n", deliver: true},
			{name: "partial progress", stderr: strings.TrimSuffix(progress, "\n"), deliver: true},
			{name: "unobserved progress", stderr: progress},
			{name: "stdout limit", stderr: progress, deliver: true, truncated: true, err: process.ErrOutputLimit},
			{name: "timeout", stderr: progress, deliver: true, err: context.DeadlineExceeded},
			{name: "uncertain cleanup", stderr: progress, deliver: true, err: process.ErrChildCleanupUnconfirmed},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					calls++
					if tc.deliver {
						for _, b := range []byte(tc.stderr) {
							spec.ObserveStderr([]byte{b})
						}
					}
					return ports.Bounded{Stdout: []byte(result), Stderr: []byte(tc.stderr), Truncated: tc.truncated}, tc.err
				})
				body, err := applyExtensionUpgradeChildPlan(t.Context(), runner, env, approved, plan, nil)
				if calls != 1 || (err == nil) != tc.valid || tc.valid && string(body) != result ||
					!tc.valid && body != nil || tc.err != nil && !errors.Is(err, tc.err) {
					t.Fatalf("observed result = %s, %v, calls %d", body, err, calls)
				}
			})
		}
	})

	t.Run("remote-budget-and-no-replay", func(t *testing.T) {
		const pendingOnly = `{"products":[],"pending":[` + remote + "," + ops + `]}`
		decision := []byte(`{"products":[],"pending":[` + ops + "," + remote + `]}`)
		revalidated := extensionUpgradeChildPlan{active: active, plan: decodeExtensionUpgradePlan([]byte(pendingOnly))}
		const partial = `{"products":[{"product":"ops","status":"changed","version":"1.2.3-alpha.9"},{"product":"remote","status":"failed","error":{"code":"REFUSED","message":"private failure"}}]}`
		for _, tc := range []struct {
			name  string
			out   ports.Bounded
			err   error
			valid bool
		}{
			{"partial", ports.Bounded{ExitCode: 1, Stdout: []byte(partial)}, nil, true},
			{"timeout", ports.Bounded{Stdout: []byte(partial)}, context.DeadlineExceeded, false},
			{"cleanup", ports.Bounded{ExitCode: 1, Stdout: []byte(partial)}, process.ErrChildCleanupUnconfirmed, false},
			{"exit mismatch", ports.Bounded{Stdout: []byte(partial)}, nil, false},
			{"apply does not negotiate", ports.Bounded{ExitCode: 2}, nil, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				attempts := 0
				runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					attempts++
					if spec.Timeout != 335*time.Second || spec.Path != active.Executable() ||
						!slices.Equal(spec.Args, []string{"__native-upgrade-extensions", "--json", "--yes"}) ||
						string(spec.Stdin) != pendingOnly {
						t.Fatalf("frozen Remote apply spec %q %v %s", spec.Path, spec.Args, spec.Stdin)
					}
					return tc.out, tc.err
				})
				got, err := applyExtensionUpgradeChildPlan(t.Context(), runner, env, decision, revalidated, nil)
				if attempts != 1 || (err == nil) != tc.valid || tc.valid && string(got) != partial ||
					tc.err != nil && !errors.Is(err, tc.err) {
					t.Fatalf("apply = %s, %v, attempts %d", got, err, attempts)
				}
			})
		}
	})
}

func TestApplyExtensionUpgradeChildPlanRejectsChangedTargetsBeforeLaunch(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refusal is covered separately")
	}
	const approved = `{"products":[{"product":"digest","status":"unchanged","version":"1.0.0"}],"pending":[{"product":"ops","version":"1.0.0","selected":"1.1.0"}]}`
	never := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("apply ran before matching frozen targets")
		return ports.Bounded{}, nil
	})
	for _, changed := range []string{
		strings.Replace(approved, `"selected":"1.1.0"`, `"selected":"1.2.0"`, 1),
		strings.Replace(approved, `"unchanged"`, `"skippedPinned"`, 1),
		strings.Replace(approved, `"version":"1.0.0"`, `"version":"1.0.1"`, 1),
		strings.Replace(approved, `"ops","version":"1.0.0"`, `"ops","version":"1.0.1"`, 1),
		strings.TrimSuffix(approved, "]}") + `,{"product":"page","version":"1.0.0","selected":"1.1.0"}]}`,
		emptyExtensionPlan,
	} {
		plan := extensionUpgradeChildPlan{plan: decodeExtensionUpgradePlan([]byte(changed))}
		if _, err := applyExtensionUpgradeChildPlan(t.Context(), never, nil, []byte(approved), plan, nil); !errors.Is(err, errExtensionUpgradeTargetsChanged) {
			t.Fatalf("changed approval %s: %v", changed, err)
		}
	}
	empty := extensionUpgradeChildPlan{plan: decodeExtensionUpgradePlan([]byte(emptyExtensionPlan))}
	if result, err := applyExtensionUpgradeChildPlan(t.Context(), never, nil, []byte(emptyExtensionPlan), empty, nil); err != nil || string(result) != `{"products":[]}`+"\n" {
		t.Fatalf("no pending targets = %s, %v", result, err)
	}
}

func TestExtensionUpgradeChildResultCorrelatesPendingProducts(t *testing.T) {
	pending := []extensionUpgradePlanPending{{Product: "ops", Selected: "1.1.0"}, {Product: "digest", Selected: "1.2.0"}}
	for _, tc := range []struct {
		products string
		status   int
		valid    bool
	}{
		{`{"product":"digest","status":"changed","version":"1.2.0"},{"product":"ops","status":"unchanged","version":"1.1.0"}`, 0, true},
		{`{"product":"ops","status":"skippedPinned","version":"1.0.0"},{"product":"digest","status":"failed","error":{"code":"REFUSED","message":"failed"}}`, 1, true},
		{`{"product":"digest","status":"changed","version":"1.2.0"},{"product":"ops","status":"unchanged","version":"1.1.0"}`, 1, false},
		{`{"product":"digest","status":"changed","version":"1.2.0"}`, 0, false},
		{`{"product":"digest","status":"changed","version":"1.1.0"},{"product":"ops","status":"changed","version":"1.1.0"}`, 0, false},
		{`{"product":"digest","status":"changed","version":"1.2.0"},{"product":"digest","status":"changed","version":"1.2.0"}`, 0, false},
		{`{"product":"remote","status":"changed","version":"1.2.0"},{"product":"ops","status":"changed","version":"1.1.0"}`, 0, false},
		{`{"product":"ops","status":"skippedPinned","version":"1.0.0"},{"product":"digest","status":"failed","error":{"code":"REFUSED"}}`, 1, false},
	} {
		out := ports.Bounded{ExitCode: tc.status, Stdout: []byte(`{"products":[` + tc.products + `]}`)}
		if got := validExtensionUpgradeChildResult(out, pending, false); got != tc.valid {
			t.Errorf("result %s (exit %d) accepted=%v, want %v", out.Stdout, tc.status, got, tc.valid)
		}
		out.Stderr = []byte(extensionProgressCapability)
		if validExtensionUpgradeChildResult(out, pending, false) {
			t.Errorf("legacy apply accepted stderr: %s", out.Stdout)
		}
	}
}

func TestRevalidateCompleteExtensionChildPlan(t *testing.T) {
	checked := []string{"__native-upgrade-extensions", "--json", "--plan", "--progress", "--complete"}
	old := checked[:4]
	if flavor.Trial {
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("trial started a child")
			return ports.Bounded{}, nil
		})
		if _, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, install.NativeInstallation{}, nil, nil); !errors.Is(err, install.ErrTrialInstallation) {
			t.Fatalf("trial probe: %v", err)
		}
		return
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	values := installProviderFixture(t, world)
	if !flavor.NativeCompatible {
		values[flavor.EnvHome] = filepath.Join(world, "go-state")
	}
	prefix := values["PREFIX"]
	launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "1.2.3-alpha.4", []byte("private pinned fixture"))
	active, err := install.InspectNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	env := tmuxtest.GuardEnv()
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	env = append(env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1")
	root := home.Root{Dir: values[flavor.EnvHome]}
	approved := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan,
		strings.Replace(completePlanMissingOps, "ops", "digest", 1), "")))
	frozen := prepareCompleteExtensionProducts(t.Context(), root, prefix, false, approved, nil).withDefaults(false)
	wire, err := encodeCompleteExtensionUpgradePlan(frozen)
	if err != nil {
		t.Fatal(err)
	}
	assertPrivate := func(t *testing.T, spec ports.ProcessSpec) {
		t.Helper()
		relative, err := filepath.Rel(prefix, spec.Path)
		resolved, resolveErr := filepath.EvalSymlinks(spec.Path)
		if err != nil || resolveErr != nil || relative == "." || !filepath.IsLocal(relative) ||
			resolved != spec.Path || spec.Path != active.Executable() || spec.Path == launcher ||
			!slices.Equal(spec.Env, env) || spec.Timeout != extensionUpgradeChildBudget || spec.MaxOut != extensionUpgradePlanLimit {
			t.Fatalf("probe escaped the exact private executable or process contract: %q, %v", spec.Path, spec.Args)
		}
	}
	if flavor.NativeCompatible {
		before := snapshotInstallFixture(t, world)
		for _, legacy := range []bool{false, true} {
			var args [][]string
			runner := extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				assertPrivate(t, spec)
				args = append(args, spec.Args)
				if len(args) == 1 {
					if !slices.Equal(spec.Args, checked) || !bytes.Equal(spec.Stdin, wire) {
						t.Fatalf("v2 probe changed the frozen input or argv: %v, %s", spec.Args, spec.Stdin)
					}
					if legacy {
						// A clean old parser rejection may carry diagnostic output.
						return ports.Bounded{ExitCode: 2, Stderr: []byte("unknown option --complete\n")}, nil
					}
				} else if len(args) != 2 || !legacy || !slices.Equal(spec.Args, old) {
					t.Fatalf("unexpected call %d: %v", len(args), spec.Args)
				} else if legacy := decodeExtensionUpgradePlan(spec.Stdin); legacy == nil || len(legacy.Products) != 1 ||
					legacy.Products[0].Product != "ops" {
					t.Fatalf("fallback did not send just the frozen installed plan: %s", spec.Stdin)
				} else if !bytes.Contains(spec.Stdin, []byte("tmt extension upgrade ops --unpin")) {
					t.Fatalf("fallback lost the installed report fields: %s", spec.Stdin)
				}
				spec.Dir = world
				out, err := clitest.RunSpec(ctx, spec)
				if !legacy && err == nil && !bytes.Contains(out.Stdout, []byte(`"status":"pending","selected":true`)) {
					t.Fatalf("fixture did not return differing presentation selections: %s", out.Stdout)
				}
				return out, err
			})
			got, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, frozen)
			if err != nil || got.active.Executable() != active.Executable() || !bytes.Equal(got.document, wire) ||
				(got.legacy != nil) != legacy || !bytes.Contains(got.document, []byte(`"status":"pending","selected":false`)) {
				t.Fatalf("legacy=%t probe=%+v (%v)", legacy, got, err)
			}
			if legacy && (len(args) != 2 || got.legacy.plan == nil || got.legacy.plan.Products[0].Status != "skippedPinned") ||
				!legacy && len(args) != 1 {
				t.Fatalf("legacy=%t calls=%v probe=%+v", legacy, args, got)
			}
		}
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("read-only probes changed the private fixture")
		}
	}

	capability := []byte(completeExtensionUpgradeCapability)
	for _, tc := range []struct {
		name      string
		out       ports.Bounded
		err, want error
	}{
		{name: "missing capability", out: ports.Bounded{Stdout: wire}, want: errCompleteUpgradeUnconfirmed},
		{name: "extra diagnostics", out: ports.Bounded{Stdout: wire, Stderr: append(bytes.Clone(capability), '\n')}, want: errCompleteUpgradeUnconfirmed},
		{name: "ordinary failure", out: ports.Bounded{ExitCode: 1, Stdout: wire, Stderr: capability}, want: errCompleteUpgradeUnconfirmed},
		{name: "signaled", out: ports.Bounded{ExitCode: -1}, want: errCompleteUpgradeUnconfirmed},
		{name: "invalid v2", out: ports.Bounded{Stdout: []byte(emptyExtensionPlan), Stderr: capability}, want: errCompleteUpgradeScopeChanged},
		{name: "target drift", out: ports.Bounded{Stdout: bytes.ReplaceAll(wire, []byte("1.2.3-alpha.4"), []byte("1.2.3-alpha.5")), Stderr: capability}, want: errCompleteUpgradeScopeChanged},
		{name: "provider drift", out: ports.Bounded{Stdout: bytes.Replace(wire, []byte(`"providers":[]`), []byte(`"providers":[`+completePlanClaude+`]`), 1), Stderr: capability}, want: errCompleteUpgradeScopeChanged},
		{name: "unsupported but truncated", out: ports.Bounded{ExitCode: 2, Truncated: true}, want: errInvalidExtensionUpgradeReport},
		{name: "unsupported but oversized", out: ports.Bounded{ExitCode: 2, Stderr: make([]byte, extensionUpgradePlanLimit+1)}, want: errInvalidExtensionUpgradeReport},
		{name: "unsupported but cleanup failed", out: ports.Bounded{ExitCode: 2}, err: process.ErrChildCleanupUnconfirmed, want: process.ErrChildCleanupUnconfirmed},
		{name: "timeout", err: context.DeadlineExceeded, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				assertPrivate(t, spec)
				calls++
				return tc.out, tc.err
			})
			result, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, frozen)
			if !errors.Is(err, tc.want) || calls != 1 || result.document != nil || result.legacy != nil {
				t.Fatalf("result=%+v err=%v calls=%d", result, err, calls)
			}
		})
	}
	t.Run("remote restart budget", func(t *testing.T) {
		remote := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(
			`{"products":[],"pending":[{"product":"remote","version":"1.2.3","selected":"1.2.4"}]}`, "", "")))
		runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if spec.Timeout != extensionUpgradeChildBudget+install.RemoteUpgradeRestartBound {
				t.Fatalf("unexpected Remote probe timeout: %v", spec.Timeout)
			}
			spec.Timeout = extensionUpgradeChildBudget
			assertPrivate(t, spec)
			return ports.Bounded{Stdout: spec.Stdin, Stderr: capability}, nil
		})
		if _, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, remote); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("refused before launch", func(t *testing.T) {
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("a canceled or malformed approval launched a child")
			return ports.Bounded{}, nil
		})
		if _, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, nil); !errors.Is(err, errInvalidExtensionUpgradeReport) {
			t.Fatalf("invalid approval: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := revalidateCompleteExtensionChildPlan(ctx, runner, active, env, frozen); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled approval: %v", err)
		}
	})

	t.Run("legacy target drift", func(t *testing.T) {
		calls := 0
		runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			assertPrivate(t, spec)
			calls++
			if calls == 1 {
				return ports.Bounded{ExitCode: 2}, nil
			}
			if !slices.Equal(spec.Args, old) {
				t.Fatalf("unexpected fallback command: %v", spec.Args)
			}
			return ports.Bounded{Stdout: []byte(emptyExtensionPlan), Stderr: []byte(extensionProgressCapability)}, nil
		})
		result, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, frozen)
		if err != nil || !errors.Is(result.legacyErr, errExtensionUpgradeTargetsChanged) || result.legacy != nil || calls != 2 {
			t.Fatalf("fallback changed scope: result=%+v err=%v calls=%d", result, err, calls)
		}
		// Native complete.rs:99-123 with extensions.rs:85-93 and :423-433: one
		// failed "extensions" row in native's words, every offer left waiting
		// with the missing-item sentence, and no further child. No native arm
		// can reach this: it needs an activated older release, and native's
		// release source has no test seam.
		outcome := finishCompleteUpgradeLegacy(t.Context(), runner, env, frozen, nil, result.legacyErr, io.Discard, io.Discard, true)
		if calls != 2 || outcome.Interrupted || len(outcome.Products) != 1+len(frozen.missing) || len(outcome.Providers) != len(frozen.providers) {
			t.Fatalf("legacy outcome = %s / %s, calls=%d", outcome.Products, outcome.Providers, calls)
		}
		command := flavor.Binary + " upgrade"
		var phase extensionUpgradePlanRow
		if err := json.Unmarshal(outcome.Products[0], &phase); err != nil || phase.Product != "extensions" || phase.Status != "failed" ||
			phase.Hint != command || phase.Error == nil || phase.Error.Code != "EXTENSION_UPGRADE_FAILED" ||
			phase.Error.Message != "The installed executable could not complete extension upgrades: "+
				"The installed extensions or selected targets changed after the upgrade preview. No extension was changed. Run "+command+
				" again; no fallback to the previous executable was attempted." {
			t.Fatalf("phase failure row = %s (%v)", outcome.Products[0], err)
		}
		for _, raw := range outcome.Products[1:] {
			var row struct{ Status, Message string }
			if err := json.Unmarshal(raw, &row); err != nil || row.Message != "This CLI does not support missing-item upgrade plans; rerun from a newer CLI." ||
				row.Status != "consentRequired" && row.Status != "failed" {
				t.Fatalf("missing row = %s (%v)", raw, err)
			}
		}
		for _, raw := range outcome.Providers {
			if bytes.Contains(raw, []byte(`"status":"pending"`)) || bytes.Contains(raw, []byte(`"status":"failed"`)) {
				t.Fatalf("provider row = %s", raw)
			}
		}
	})
	t.Run("receipt drift before fallback", func(t *testing.T) {
		calls := 0
		runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			assertPrivate(t, spec)
			calls++
			path := filepath.Join(filepath.Dir(active.Executable()), "receipt.json")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, bytes.Replace(raw, []byte("1.2.3-alpha.4"), []byte("1.2.3-alpha.5"), 1), 0600); err != nil {
				t.Fatal(err)
			}
			return ports.Bounded{ExitCode: 2}, nil
		})
		if _, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, frozen); err == nil || calls != 1 {
			t.Fatalf("drift admitted another child: %v calls=%d", err, calls)
		}
	})
}

func TestParseCompleteExtensionChildResultNative(t *testing.T) {
	approved := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3"}],"pending":[{"product":"remote","version":"1.2.3","selected":"1.2.4"}]}`,
		completePlanMissingOps+","+completePlanMissingDigest, completePlanClaude+","+strings.Replace(completePlanNext, "unknown", "", 1))))
	if approved == nil {
		t.Fatal("approval fixture refused")
	}
	const ops = `{"product":"ops","status":"changed","version":"1.2.3-alpha.4","details":{"opaque":true}}`
	const remote = `{"product":"remote","status":"changed","version":"1.2.4"}`
	const digest = `{"product":"digest","status":"consentRequired"}`
	const claude = `{"provider":"claude","status":"changed"}`
	const next = `{"provider":"","status":"needsApproval"}`
	report := func(products, providers, interrupted string) string {
		return `{"products":[` + products + `],"providers":[` + providers + `],"interrupted":` + interrupted + "}"
	}
	goodProducts, goodProviders := ops+","+remote+","+digest, claude+","+next
	good := report(goodProducts, goodProviders, "false")
	failed := strings.Replace(good, digest, `{"product":"digest","status":"failed"}`, 1)
	interrupted := strings.Replace(failed, `"interrupted":false`, `"interrupted":true`, 1)
	for _, tc := range []struct {
		name, doc string
		code      int
		valid     bool
	}{
		{"exit zero", good, 0, true},
		{"exit one", failed, 1, true},
		{"exit 130", interrupted, 130, true},
		{"row order", report(remote+","+digest+","+ops, next+","+claude, "false"), 0, true},
		{"last member wins", strings.Replace(good, ops, `{"status":"bad",`+ops[1:], 1), 0, true},
		{"missing product", report(remote+","+digest, goodProviders, "false"), 0, false},
		{"unexpected product", strings.Replace(good, "digest", "page", 1), 0, false},
		{"duplicate product", report(ops+","+remote+","+ops, goodProviders, "false"), 0, false},
		{"unapproved version", strings.Replace(good, "1.2.4", "1.2.5", 1), 0, false},
		{"declined product changed", strings.Replace(good, digest, `{"product":"digest","status":"changed","version":"1.2.3-alpha.4"}`, 1), 0, false},
		{"declined provider changed", strings.Replace(good, next, `{"provider":"","status":"changed"}`, 1), 0, false},
		{"missing provider name cannot match an empty name", strings.Replace(good, next, `{"status":"needsApproval"}`, 1), 0, false},
		{"duplicate provider", report(goodProducts, claude+","+claude, "false"), 0, false},
		{"unknown provider", strings.Replace(good, "claude", "codex", 1), 0, false},
		{"missing provider", report(goodProducts, claude, "false"), 0, false},
		{"wrong product status", strings.Replace(good, `"status":"consentRequired"`, `"status":"skipped"`, 1), 0, false},
		{"wrong provider status", strings.Replace(good, next, `{"provider":"","status":"skippedPinned"}`, 1), 0, false},
		{"failed with zero", failed, 0, false},
		{"success with one", good, 1, false},
		{"false with 130", good, 130, false},
		{"true with one", interrupted, 1, false},
		{"non-bool", report(goodProducts, goodProviders, "null"), 0, false},
		{"extra root key", good[:len(good)-1] + `,"extra":false}`, 0, false},
		{"at limit", good + strings.Repeat(" ", extensionUpgradePlanLimit-len(good)), 0, true},
		{"over limit", good + strings.Repeat(" ", extensionUpgradePlanLimit+1-len(good)), 0, false},
		{"over depth", strings.Replace(good, "true", strings.Repeat("[", 130)+"0"+strings.Repeat("]", 130), 1), 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, valid := parseCompleteExtensionChildResult([]byte(tc.doc), tc.code, approved)
			if valid != tc.valid || valid && (len(result.Products) != 3 || len(result.Providers) != 2 || result.Interrupted != (tc.code == 130)) {
				t.Fatalf("valid=%t result=%+v", valid, result)
			}
			if valid && tc.doc == good && string(result.Products[0]) != ops {
				t.Fatalf("approved row lost payload: %s", result.Products[0])
			}
		})
	}
}

func TestApplyCompleteExtensionChildPlanUsesExactPrivateWorker(t *testing.T) {
	if flavor.Trial {
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("trial launched a child")
			return ports.Bounded{}, nil
		})
		if _, err := applyCompleteExtensionChildPlan(t.Context(), runner, nil, completeExtensionChildPlan{}, nil); !errors.Is(err, install.ErrTrialInstallation) {
			t.Fatalf("trial apply: %v", err)
		}
		return
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	values := installProviderFixture(t, world)
	if !flavor.NativeCompatible {
		values[flavor.EnvHome] = filepath.Join(world, "go-state")
	}
	prefix := values["PREFIX"]
	launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	active, err := install.InspectNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	env := tmuxtest.GuardEnv()
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	env = append(env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1")
	const page = `{"product":"page","action":"install","version":"1.2.3-alpha.4","channel":"alpha","status":"pending","selected":true,"hint":"fixture"}`
	wire := []byte(completePlanFixture(emptyExtensionPlan, page, ""))
	revalidated := completeExtensionChildPlan{active: active, document: wire}
	check := func(t *testing.T, spec ports.ProcessSpec) {
		t.Helper()
		relative, err := filepath.Rel(prefix, spec.Path)
		resolved, resolveErr := filepath.EvalSymlinks(spec.Path)
		if err != nil || resolveErr != nil || relative == "." || !filepath.IsLocal(relative) ||
			resolved != spec.Path || spec.Path != active.Executable() || spec.Path == launcher ||
			!bytes.Equal(spec.Stdin, wire) || !slices.Equal(spec.Env, env) ||
			!slices.Equal(spec.Args, []string{"__native-upgrade-extensions", "--json", "--yes", "--progress", "--complete"}) ||
			spec.Timeout != extensionUpgradeChildBudget || spec.MaxOut != extensionUpgradePlanLimit ||
			spec.MaxStderr != extensionProgressLimit || spec.ObserveStderr == nil {
			t.Fatalf("unexpected private apply spec: %q %v", spec.Path, spec.Args)
		}
	}
	if flavor.NativeCompatible {
		before := snapshotInstallFixture(t, world)
		calls := 0
		guarded := extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			calls++
			check(t, spec)
			spec.Dir = world
			return clitest.RunSpec(ctx, spec)
		})
		result, err := applyCompleteExtensionChildPlan(t.Context(), guarded, env, revalidated, nil)
		if err != nil || calls != 1 || len(result.Products) != 1 || len(result.Providers) != 0 || result.Interrupted ||
			!bytes.Contains(result.Products[0], []byte("The page extension requires Remote. Remote is not ready.")) ||
			!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatalf("private dependency refusal: %+v %v calls=%d", result, err, calls)
		}
	}

	const changed = `{"products":[{"product":"page","status":"changed","version":"1.2.3-alpha.4"}],"providers":[],"interrupted":false}`
	const canceled = `{"products":[{"product":"page","status":"failed"}],"providers":[],"interrupted":true}`
	const progress = "{\"version\":1,\"product\":\"page\",\"event\":{\"kind\":\"settled\",\"warning\":false}}\n"
	for _, tc := range []struct {
		name, output, stderr   string
		code                   int
		err, want              error
		truncated, omitObserve bool
	}{
		{name: "success", output: changed, stderr: progress},
		{name: "interrupted report", output: canceled, code: 130},
		{name: "unsupported on apply", code: 2, want: errCompleteApplyUnconfirmed},
		{name: "signaled", code: -1, want: errCompleteApplyUnconfirmed},
		{name: "timeout with output", output: changed, err: context.DeadlineExceeded, want: errCompleteApplyUnconfirmed},
		{name: "unconfirmed cleanup", output: changed, err: process.ErrChildCleanupUnconfirmed, want: errCompleteApplyUnconfirmed},
		{name: "truncated", output: changed, truncated: true, want: errCompleteApplyUnconfirmed},
		{name: "malformed stdout", output: "{}", want: errCompleteApplyReport},
		{name: "missing observed progress", output: changed, stderr: progress, omitObserve: true, want: errCompleteApplyProgress},
		{name: "malformed progress", output: changed, stderr: "not progress\n", want: errCompleteApplyProgress},
		{name: "partial progress", output: changed, stderr: strings.TrimSuffix(progress, "\n"), want: errCompleteApplyProgress},
		{name: "over progress limit", output: changed, stderr: strings.Repeat("x", extensionProgressLimit+1), want: errCompleteApplyUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var displayOutput bytes.Buffer
			display := newExtensionUpgradeProgress(&displayOutput, false)
			calls := 0
			var observe func([]byte)
			runner := extensionTestRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				check(t, spec)
				observe = spec.ObserveStderr
				if !tc.omitObserve {
					split := len(tc.stderr) / 2
					observe([]byte(tc.stderr[:split]))
					observe([]byte(tc.stderr[split:]))
				}
				return ports.Bounded{ExitCode: tc.code, Stdout: []byte(tc.output), Stderr: []byte(tc.stderr), Truncated: tc.truncated}, tc.err
			})
			result, err := applyCompleteExtensionChildPlan(t.Context(), runner, env, revalidated, display)
			if !errors.Is(err, tc.want) || calls != 1 || tc.err != nil && !errors.Is(err, tc.err) ||
				tc.want == nil && (len(result.Products) != 1 || result.Interrupted != (tc.code == 130)) {
				t.Fatalf("outcome=%+v err=%v calls=%d", result, err, calls)
			}
			if tc.name == "success" && !strings.Contains(displayOutput.String(), "Installing page") {
				t.Fatalf("missing install progress: %s", &displayOutput)
			}
			rendered := displayOutput.String()
			observe([]byte(progress))
			if rendered != displayOutput.String() {
				t.Fatal("late frame repainted the closed display")
			}
		})
	}
	t.Run("legacy and invalid approval refuse before launch", func(t *testing.T) {
		runner := extensionTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			t.Fatal("legacy or invalid approval launched a child")
			return ports.Bounded{}, nil
		})
		for _, plan := range []completeExtensionChildPlan{
			{active: active},
			{active: active, document: wire, legacy: &extensionUpgradeChildPlan{}},
		} {
			if _, err := applyCompleteExtensionChildPlan(t.Context(), runner, env, plan, nil); !errors.Is(err, errInvalidExtensionUpgradeReport) {
				t.Fatalf("plan admission: %v", err)
			}
		}
	})
}
