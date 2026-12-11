package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestInstallHerdrNativeConsentChecksAndPreservesDotfilesLink(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	type fixture struct {
		env               map[string]string
		world, link, real string
	}
	const original = "[ui]\ntheme = \"dark\"\n"
	prepare := func(t *testing.T) fixture {
		t.Helper()
		world := t.TempDir()
		env := installProviderFixture(t, world)
		keyTool := "#!/bin/sh\n[ \"$#\" -eq 2 ] && [ \"$1\" = config ] && [ \"$2\" = check ] && [ -f \"$HERDR_CONFIG_PATH\" ] || exit 95\nif [ \"$TMT_FIXTURE_HERDR_REJECT\" = 1 ]; then printf 'validation\\nfixture rejects this block\\n'; exit 1; fi\n"
		if err := os.WriteFile(filepath.Join(env["PATH"], "herdr"), []byte(keyTool), 0700); err != nil {
			t.Fatal(err)
		}
		// Native detect_launcher takes the first executable tmt on PATH, so both
		// runtimes must name this one and the block is compared as written.
		if err := os.WriteFile(filepath.Join(env["PATH"], "tmt"), []byte("#!/bin/sh\nexit 95\n"), 0700); err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(world, "dotfiles", "herdr.toml")
		if err := os.Mkdir(filepath.Dir(real), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(real, []byte(original), 0640); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(world, "herdr.toml")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		env["HERDR_CONFIG_PATH"] = link
		return fixture{env, world, link, real}
	}
	goFixture := prepare(t)
	for name, value := range goFixture.env {
		t.Setenv(name, value)
	}
	t.Setenv(flavor.EnvHome, filepath.Join(goFixture.world, "go-state"))
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	nativeFixture := prepare(t)

	run := func(t *testing.T, f fixture, executable, reject string, flags ...string) herdrKeysInstallReport {
		t.Helper()
		args := append([]string{"install", "herdr", "--json"}, flags...)
		var body []byte
		if executable == "" {
			t.Setenv("TMT_FIXTURE_HERDR_REJECT", reject)
			var stdout, stderr bytes.Buffer
			if status := systemApplication().run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
				t.Fatalf("Go %v: %d %s %s", args, status, &stdout, &stderr)
			}
			body = stdout.Bytes()
		} else {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, args...)
			cmd.Dir = f.world
			cmd.Env = append(tmuxtest.GuardEnv(), "TMT_FIXTURE_HERDR_REJECT="+reject)
			for name, value := range f.env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
			var err error
			body, err = clitest.CombinedOutput(cmd)
			if err != nil {
				t.Fatalf("native %v: %v %s", args, err, body)
			}
		}
		var report herdrKeysInstallReport
		if err := json.Unmarshal(body, &report); err != nil || report.Keys.Path != f.link {
			t.Fatalf("Herdr report = %s (%v)", body, err)
		}
		if path, err := os.Readlink(f.link); err != nil || path != f.real {
			t.Fatalf("configuration symlink was replaced: %s (%v)", path, err)
		}
		return report
	}
	check := func(t *testing.T, f fixture, executable string) []herdrKeysInstallReport {
		t.Helper()
		printed := run(t, f, executable, "0")
		rejected := run(t, f, executable, "1", "--yes")
		for _, want := range []struct {
			report herdrKeysInstallReport
			reason string
		}{{printed, "no consent to edit it"}, {rejected, "fixture rejects this block"}} {
			keys := want.report.Keys
			if keys.Status != "printed" || keys.Reason == nil || *keys.Reason != want.reason {
				t.Fatalf("print refusal: %+v want %q", keys, want.reason)
			}
		}
		if data, err := os.ReadFile(f.real); err != nil || string(data) != original {
			t.Fatalf("unconsented or rejected edit changed original: %q (%v)", data, err)
		}
		installed := run(t, f, executable, "0", "--yes")
		repeated := run(t, f, executable, "0")
		if installed.Keys.Status != "installed" || repeated.Keys.Status != "current" {
			t.Fatalf("publication statuses: %+v %+v", installed, repeated)
		}
		if data, err := os.ReadFile(f.real); err != nil || string(data) != original+"\n"+installed.Keys.Block {
			t.Fatalf("publication changed bytes outside the block: %q (%v)", data, err)
		}
		if info, err := os.Stat(f.real); err != nil || info.Mode().Perm() != 0640 {
			t.Fatalf("configuration mode = %v (%v)", info, err)
		}
		reports := []herdrKeysInstallReport{printed, rejected, installed, repeated}
		for i := range reports {
			keys := &reports[i].Keys
			keys.Path = "<herdr-config>"
			keys.Block = strings.ReplaceAll(keys.Block, f.world, "<world>")
			// The trial keeps the same-file rule: another build on PATH is
			// never written, so it names the running executable.
			want := "'<world>/fake-bin/tmt'"
			if flavor.Trial && executable == "" {
				running, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				want = "'" + running + "'"
			}
			if !strings.Contains(keys.Block, "\ncommand = \""+want+" ops squad back\"\n") {
				t.Fatalf("the Herdr command does not name the launcher %s: %s", want, keys.Block)
			}
		}
		return reports
	}
	goReports := check(t, goFixture, "")
	// The trial keeps the same-file launcher rule, so its block differs from
	// native's by design: the merged build is the pair, the trial runs alone.
	if native != "" && !flavor.Trial {
		if nativeReports := check(t, nativeFixture, native); !reflect.DeepEqual(nativeReports, goReports) {
			t.Fatalf("Herdr reports differ: Go %+v; native %+v", goReports, nativeReports)
		}
	}
}
