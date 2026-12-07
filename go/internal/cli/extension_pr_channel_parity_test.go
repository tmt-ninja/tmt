package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestExtensionPRChannelRefusalWithoutCredentials pins the CLI-41a divergence
// where it can be pinned without a network: no invocation token, and every
// proxy variable pointing at a loopback listener that only counts.
//
// Native accepts a PR channel for an extension and refuses when it builds its
// authenticated client (native_install/online.rs:186-187 for an install,
// upgrade.rs client_for_selection :265-277 for an upgrade; the text is
// release_http.rs MissingAuth :23-27, reported by extension_install_command.rs
// failure :199-221). With a token it would discover and download and then
// refuse on the schema, which cannot be paired here. Go refuses the channel
// itself, before any network or credential use (extension_install_entry.go).
// Neither arm installs anything: the code and the text differ.
func TestExtensionPRChannelRefusalWithoutCredentials(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial refuses installation commands before reading the channel")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	const nativeText = "PR channels require GitHub Actions read authentication: supply GH_TOKEN or GITHUB_TOKEN for this invocation. Inspect with: tmt extension ls"
	type refusal struct{ code, message string }
	arms := []struct {
		name, executable string
		install, upgrade refusal
		native           bool
	}{{name: "Go", executable: build.path,
		install: refusal{"USAGE_ERROR", "Local extension installation requires the stable or alpha channel."},
		upgrade: refusal{"USAGE_ERROR", "Published release channel required."}}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, struct {
			name, executable string
			install, upgrade refusal
			native           bool
		}{name: "Rust", executable: native, native: true,
			install: refusal{"EXTENSION_INSTALL_FAILED", nativeText},
			upgrade: refusal{"EXTENSION_UPGRADE_FAILED", nativeText}})
	}
	for _, arm := range arms {
		t.Run(arm.name, func(t *testing.T) {
			// Nothing can leave the machine: the listener accepts on loopback,
			// counts the connection and closes it.
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var connections atomic.Int64
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					connections.Add(1)
					_ = conn.Close()
				}
			}()
			proxy := "http://" + listener.Addr().String()
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env, err := clitest.Environment([]string{
				"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
				"TMT_HOME=" + filepath.Join(world, "native"), "TMT_GO_HOME=" + filepath.Join(world, "go"),
				"PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C",
				"HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy, "ALL_PROXY=" + proxy,
				"http_proxy=" + proxy, "https_proxy=" + proxy, "all_proxy=" + proxy,
				"NO_PROXY=", "no_proxy=",
			})
			if err != nil {
				t.Fatal(err)
			}
			// The child has no invocation token, whatever the runner has.
			for _, entry := range env {
				if key, _, _ := strings.Cut(entry, "="); key == "GH_TOKEN" || key == "GITHUB_TOKEN" {
					t.Fatalf("the child environment carries %s", key)
				}
			}
			run := func(args ...string) (refusal, int, string) {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: arm.executable, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 64 << 10,
				})
				raw := "stdout " + string(result.Stdout) + " stderr " + string(result.Stderr)
				if err != nil || result.Truncated {
					t.Fatalf("%q did not complete: %v, %s", args, err, raw)
				}
				var document struct {
					Error struct{ Code, Message string }
				}
				if err := json.Unmarshal(result.Stdout, &document); err != nil {
					t.Fatalf("%q printed no JSON document: %v, %s", args, err, raw)
				}
				return refusal{document.Error.Code, document.Error.Message}, result.ExitCode, raw
			}

			// A product that is not installed, on a prefix that does not exist.
			fresh := filepath.Join(world, "fresh-prefix")
			got, status, raw := run("extension", "install", "ops", "--channel", "pr12", "--prefix", fresh, "--yes", "--json")
			if got != arm.install || status != 1 {
				t.Errorf("install refusal = %+v, exit %d, want %+v, exit 1: %s", got, status, arm.install, raw)
			}
			if _, err := os.Lstat(fresh); !os.IsNotExist(err) {
				t.Errorf("the refused install created its prefix: %v", err)
			}

			// An installed, unpinned alpha release.
			prefix := filepath.Join(world, "prefix")
			writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "", []byte("#!/bin/sh\nexit 49\n"))
			before := snapshotInstallFixture(t, prefix)
			got, status, raw = run("extension", "upgrade", "ops", "--channel", "pr12", "--prefix", prefix, "--yes", "--json")
			if got != arm.upgrade || status != 1 {
				t.Errorf("upgrade refusal = %+v, exit %d, want %+v, exit 1: %s", got, status, arm.upgrade, raw)
			}
			// Go refuses before it touches the prefix. Native inspects the
			// installation first, under its installation lock, and leaves
			// that lock file behind: nothing else may differ on either arm.
			after := snapshotInstallFixture(t, prefix)
			var changed []string
			for path, entry := range after {
				if previous, existed := before[path]; !existed {
					changed = append(changed, fmt.Sprintf("added %s mode %v body %q", strings.TrimPrefix(path, prefix), entry.mode, entry.body))
				} else if !reflect.DeepEqual(previous, entry) {
					changed = append(changed, "changed "+strings.TrimPrefix(path, prefix))
				}
			}
			for path := range before {
				if _, kept := after[path]; !kept {
					changed = append(changed, "removed "+strings.TrimPrefix(path, prefix))
				}
			}
			slices.Sort(changed)
			var want []string
			if arm.native {
				want = []string{fmt.Sprintf("added /lib/tmt-ops/install.lock mode %v body %q", fs.FileMode(0600), "")}
			}
			if !slices.Equal(changed, want) {
				t.Errorf("the refused upgrade changed its prefix: %q, want %q", changed, want)
			}

			// Go refuses before any network use. Native's order is recorded,
			// not required: its final document above is what is asserted.
			if count := connections.Load(); !arm.native && count != 0 {
				t.Errorf("Go opened %d connections before refusing", count)
			} else if arm.native {
				t.Logf("native opened %d connections before refusing without a token", count)
				if count != 0 {
					// Shown in a job that runs without -v.
					fmt.Fprintf(os.Stdout, "EXTENSION_PR_CHANNEL native opened %d connections before the missing-authentication refusal\n", count)
				}
			}
		})
	}
}
