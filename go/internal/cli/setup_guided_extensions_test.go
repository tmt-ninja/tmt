package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestGuidedExtensionSelectionMatchesNative(t *testing.T) {
	plan := guidedExtensionPlan{
		{product: "ops", selected: true},
		{product: "remote", selected: true},
		{product: "colab", selected: true},
		{product: "digest", selected: true},
	}
	if reason := plan.toggle("remote"); reason != "Colab was unchecked because it needs Remote." ||
		plan[1].selected || plan[2].selected || !plan[0].selected || !plan[3].selected {
		t.Fatalf("uncheck Remote: %q %+v", reason, plan)
	}
	if reason := plan.toggle("colab"); reason != "Remote was checked because Colab needs it." ||
		!plan[1].selected || !plan[2].selected {
		t.Fatalf("check Colab: %q %+v", reason, plan)
	}
	if reason := plan.toggle("colab"); reason != "" || !plan[1].selected || plan[2].selected {
		t.Fatalf("uncheck Colab: %q %+v", reason, plan)
	}
	before := append(guidedExtensionPlan(nil), plan...)
	if reason := plan.toggle("squad"); reason != "" || !reflect.DeepEqual(before, plan) {
		t.Fatalf("unknown product: %q %+v", reason, plan)
	}
}

func TestGuidedExtensionPreviewMatchesNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("private release fixture requires ordinary publication")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = env["TMT_HOME"]
	root := home.Root{Dir: env["TMT_HOME"]}
	prefix := filepath.Join(env["HOME"], ".local")
	for key, value := range env {
		t.Setenv(key, value)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	executable := []byte("#!/bin/sh\n: > unexpected-exec\n")
	must(os.WriteFile(filepath.Join(env["PATH"], "tmt"), executable, 0700))
	const version = "1.2.3-alpha.4"
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, version, "", map[string]string{
		"skills/example/SKILL.md": "owned skill bytes",
	})
	must(os.WriteFile(filepath.Join(world, name), archive, 0600))
	manifestPath := filepath.Join(world, "manifest.json")
	must(os.WriteFile(manifestPath, manifest, 0600))
	_, err = install.InstallLocalExtension(t.Context(), "ops", prefix, filepath.Join(world, name),
		manifestPath, release.NativeAlpha, Version, nil)
	must(err)
	writeExtensionPlanRelease(t, prefix, "remote", "tmt-remote", "", executable)
	lock := filepath.Join(prefix, "lib", "tmt-remote", "install.lock")
	must(os.WriteFile(lock, nil, 0600))
	partial := writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", "", executable)
	must(os.Remove(partial))

	check := func(t *testing.T, wantRows, wantDiagnostics []string) guidedExtensionPlan {
		t.Helper()
		before := snapshotInstallFixture(t, world)
		plan := readGuidedExtensionPlan(root, prefix)
		var rows, diagnostics []string
		for _, row := range plan {
			if !row.selected {
				t.Fatalf("official row starts unchecked: %+v", row)
			}
			rows = append(rows, fmt.Sprintf("[x] %-7s %s", row.label(), row.description()))
			if row.failure != nil {
				if row.failure.Code != "EXTENSION_INSTALLATION_INVALID" || row.failure.Status != 1 {
					t.Fatalf("preview failure = %+v", row.failure)
				}
				diagnostics = append(diagnostics, row.failure.Message)
			}
		}
		if !reflect.DeepEqual(rows, wantRows) || !reflect.DeepEqual(diagnostics, wantDiagnostics) || plan.current() {
			t.Fatalf("preview rows = %v, want %v\ndiagnostics = %v, want %v", rows, wantRows, diagnostics, wantDiagnostics)
		}
		t.Run("native", func(t *testing.T) {
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if native == "" {
				t.Skip("native setup preview executable unavailable")
			}
			environment := make([]string, 0, len(env))
			for key, value := range env {
				environment = append(environment, key+"="+value)
			}
			out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: native, Args: []string{"setup"}, Env: environment, Dir: world, Timeout: 10 * time.Second, MaxOut: 64 << 10,
			})
			stdout, stderr := string(out.Stdout), string(out.Stderr)
			if err != nil || out.ExitCode != 1 || out.Truncated || !strings.Contains(stderr, "pass --yes to apply the plan") {
				t.Fatalf("native preview: exit=%d stdout=%q stderr=%q error=%v", out.ExitCode, stdout, stderr, err)
			}
			var nativeRows []string
			for line := range strings.Lines(stdout) {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "[x]") {
					nativeRows = append(nativeRows, line)
				}
			}
			if !reflect.DeepEqual(nativeRows, rows) {
				t.Fatalf("native preview rows = %v, want %v\nstdout=%q", nativeRows, rows, stdout)
			}
			for _, text := range diagnostics {
				if !strings.Contains(stdout, text) {
					t.Fatalf("missing native diagnostic %q in %q", text, stdout)
				}
			}
		})
		if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
			t.Fatal("official extension preview changed the private namespace")
		}
		return plan
	}
	const partialNotice = "colab has an activation but missing command links. Finish removal with: tmt extension rm colab --yes"
	rows := []string{
		"[x] ops     installed; bundled skills need setup", "[x] remote  " + version + " ready",
		"[x] colab (needs remote) needs attention; existing installation will be preserved",
		"[x] digest  install with bundled skills",
	}
	first := check(t, rows, []string{partialNotice})
	for _, name := range []string{"ops", "colab", "digest"} {
		first.toggle(name)
	}
	if !first.current() || !first[1].selected {
		t.Fatalf("only the ready Remote selection should be current: %+v", first)
	}

	must(os.WriteFile(filepath.Join(prefix, "bin", "tmt-digest"), executable, 0700))
	rows[3] = "[x] digest  needs attention; existing installation will be preserved"
	check(t, rows, []string{partialNotice,
		"digest could not be verified: No such file or directory (os error 2). Inspect with: tmt extension ls; repair with: tmt extension install digest --repair --yes"})

	must(os.Remove(lock))
	before := snapshotInstallFixture(t, world)
	row := readGuidedExtensionRow(root, prefix, "remote")
	if row.failure == nil || row.failure.Code != "EXTENSION_INSTALLATION_INVALID" ||
		row.version != nil || row.skillsCurrent {
		t.Fatalf("preview without an existing lock: %+v", row)
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("Go preview created the missing product lock or changed the private namespace")
	}
}
