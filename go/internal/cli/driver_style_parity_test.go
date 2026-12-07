package cli

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestListPaintsDriverAddressesLikeNative is the human row for the driver
// address colour (native cli/src/driver_style.rs:7 token, used by
// binding_command/presentation.rs:421): with colour forced, `ls` paints each
// member's address with its driver's hue role, and a neutral or unknown
// driver dimmed. One offline member per hue class, each with a remembered
// session so that it has an address without a pane: Amber (claude), Green
// (codex), Neutral (pi) and a driver that is not built in.
//
// Colour is forced with CLICOLOR_FORCE and NO_COLOR is absent. Go reads the
// variable itself (clistyle/terminal.go); native leaves the decision to
// anstream. If an arm prints no escape on a pipe, that is the finding.
func TestListPaintsDriverAddressesLikeNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial build never creates a store")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	type arm struct{ name, executable, rootKey string }
	arms := []arm{{"Go", build.path, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, arm{"Rust", native, "TMT_HOME"})
	}
	members := []struct{ name, driver string }{
		{"Amber", "claude"}, {"Green", "codex"}, {"Neutral", "pi"}, {"Unknown", "fixture-agent"},
	}
	outputs := map[string]string{}
	for _, arm := range arms {
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(world, "home"), 0700); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(world, "root")
		env := []string{
			"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
			"TMT_HOME=" + filepath.Join(world, "unused-native"), "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
			arm.rootKey + "=" + root, "PATH=" + clitest.ToolPath, "LC_ALL=C", "CLICOLOR_FORCE=1",
		}
		for _, entry := range env {
			if strings.HasPrefix(entry, "NO_COLOR=") {
				t.Fatal("NO_COLOR is set for the child")
			}
		}
		run := func(args ...string) string {
			t.Helper()
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: arm.executable, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 64 << 10,
			})
			if err != nil || result.Truncated || result.ExitCode != 0 {
				t.Fatalf("%s %q: %v, exit %d, stdout %q stderr %q", arm.name, args, err, result.ExitCode, result.Stdout, result.Stderr)
			}
			return string(result.Stdout)
		}
		for _, member := range members {
			run("identity", "create", member.name, "--json")
		}
		dsn := url.URL{Scheme: "file", Path: home.DatabaseIn(root)}
		db, err := sql.Open("sqlite", dsn.String())
		if err != nil {
			t.Fatal(err)
		}
		for _, member := range members {
			if _, err := db.ExecContext(t.Context(), `INSERT INTO identity_session_preferences
				(identity_id, remembered_harness, runtime_mode, provider_session_id)
				SELECT id, ?1, 'default', 'session-' || ?1 FROM identities WHERE name = ?2
				ON CONFLICT(identity_id) DO UPDATE SET remembered_harness = excluded.remembered_harness,
					runtime_mode = excluded.runtime_mode, provider_session_id = excluded.provider_session_id`,
				member.driver, member.name); err != nil {
				_ = db.Close()
				t.Fatalf("%s: remember %s: %v", arm.name, member.driver, err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		listed := run("ls")
		t.Logf("DRIVER_ADDRESS_COLOUR arm=%s ls=%q", arm.name, listed)
		for _, member := range members {
			// The human row shows the short form of the session.
			if !strings.Contains(listed, member.driver+":session-") {
				t.Errorf("%s: %s has no %s address: %q", arm.name, member.name, member.driver, listed)
			}
		}
		if !strings.Contains(listed, "\x1b[") {
			t.Errorf("%s printed no colour on a pipe under CLICOLOR_FORCE: %q", arm.name, listed)
		}
		// Go's own mapping, so the Go arm is pinned without the native one:
		// waiting is yellow, working green, neutral and unknown dimmed.
		if arm.name == "Go" {
			for _, cell := range []string{"\x1b[33mclaude:session-\x1b[0m", "\x1b[32mcodex:session-\x1b[0m",
				"\x1b[2mpi:session-\x1b[0m", "\x1b[2mfixture-agent:session-\x1b[0m"} {
				if !strings.Contains(listed, cell) {
					t.Errorf("Go: no cell %q in %q", cell, listed)
				}
			}
		}
		outputs[arm.name] = listed
	}
	if native, paired := outputs["Rust"]; paired && native != outputs["Go"] {
		t.Errorf("ls differs:\n Go   %q\n Rust %q", outputs["Go"], native)
	}
}
