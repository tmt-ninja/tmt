package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
				if _, err := readExtensionUpgradeChildPlan(t.Context(), runner, active, env, approved); err == nil || calls != 1 {
					t.Fatalf("untrusted result fell back: %v, calls %d", err, calls)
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
  ✗ Verify       stopped; inspect the reported installation outcome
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
		strings.TrimSuffix(approved, "]}") + `,{"product":"colab","version":"1.0.0","selected":"1.1.0"}]}`,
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
	before := snapshotInstallFixture(t, world)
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
		if _, err := revalidateCompleteExtensionChildPlan(t.Context(), runner, active, env, frozen); !errors.Is(err, errExtensionUpgradeTargetsChanged) || calls != 2 {
			t.Fatalf("fallback changed scope: err=%v calls=%d", err, calls)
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
