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
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
