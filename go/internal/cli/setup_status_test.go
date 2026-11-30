package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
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

func TestSetupStatusReadsNativeSettingsAndConsentWithoutWrites(t *testing.T) {
	type fixture struct {
		world, root string
		env         map[string]string
		files       map[string][]byte
	}
	prepare := func(t *testing.T, native bool) fixture {
		t.Helper()
		world := t.TempDir()
		env := installProviderFixture(t, world)
		root := filepath.Join(world, "go-state")
		if native {
			root = env["TMT_HOME"]
		}
		claude := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
		codex := filepath.Join(env["CODEX_HOME"], "hooks.json")
		agy := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
		actualAgy := filepath.Join(world, "owned-hooks.json")
		record := map[string]any{"version": 1, "hooks": []map[string]any{
			{"driver": "claude", "settings": claude, "launcher": "/private/fixture/tmt", "usage": false},
		}, "perLaunch": []map[string]any{{"driver": "pi", "usage": true}}}
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{
			claude:                                   []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/private/fixture/tmt' __hook claude","timeout":3}]}]}}`),
			codex:                                    []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/private/fixture/tmt' __hook codex","timeout":3}]}]}}`),
			actualAgy:                                []byte(`{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":3}]}}`),
			filepath.Join(root, "setup-record.json"): raw,
		}
		for file, body := range files {
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(agy), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(actualAgy, agy); err != nil {
			t.Fatal(err)
		}
		return fixture{world, root, env, files}
	}
	installAllowanceFixture := func(t *testing.T, f fixture) {
		t.Helper()
		hash := sha256.New()
		mod := filepath.Join(f.env["CLAUDE_CONFIG_DIR"], "skills", "tmt-allowance")
		for _, name := range []string{".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.mjs"} {
			source := filepath.Join("..", "..", "..", "drivers", "claude", "plugins", "tmt-allowance", name)
			body, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(hash, "%s\x00%d\x00", name, len(body))
			hash.Write(body)
			target := filepath.Join(mod, name)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, body, 0600); err != nil {
				t.Fatal(err)
			}
			f.files[target] = body
		}
		markerPath := filepath.Join(mod, ".tmt-managed.json")
		marker := []byte(fmt.Sprintf(`{"owner":"tmt","digest":"%x"}`, hash.Sum(nil)))
		if err := os.WriteFile(markerPath, marker, 0600); err != nil {
			t.Fatal(err)
		}
		f.files[markerPath] = marker
		recordPath := filepath.Join(f.root, "setup-record.json")
		enabled := bytes.Replace(f.files[recordPath], []byte(`"usage":false`), []byte(`"usage":true`), 1)
		if err := os.WriteFile(recordPath, enabled, 0600); err != nil {
			t.Fatal(err)
		}
		f.files[recordPath] = enabled
	}
	observeAllowance := func(t *testing.T, f fixture) {
		t.Helper()
		metadata := filepath.Join(f.env["CLAUDE_CONFIG_DIR"], ".claude.json")
		allowance := filepath.Join(f.root, "claude", "allowance.json")
		for path, body := range map[string]string{
			metadata:  `{"oauthAccount":{"accountUuid":"fixture-account"}}`,
			allowance: `{"version":2,"accounts":{"fixture-account":{"provider":"claude","observedAtMs":1,"windows":[]}}}`,
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			f.files[path] = []byte(body)
		}
	}
	goFixture := prepare(t, false)
	for name, value := range goFixture.env {
		t.Setenv(name, value)
	}
	t.Setenv(flavor.EnvHome, goFixture.root)

	run := func(t *testing.T, f fixture, executable string, want int, args ...string) []byte {
		t.Helper()
		if executable == "" {
			var stdout, stderr bytes.Buffer
			if got := systemApplication().run(t.Context(), args, &stdout, &stderr); got != want || stderr.Len() != 0 {
				t.Fatalf("Go %v: %d %s %s", args, got, &stdout, &stderr)
			}
			return stdout.Bytes()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = f.world
		cmd.Env = tmuxtest.GuardEnv()
		for key, value := range f.env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		body, err := clitest.Output(cmd)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != want {
				t.Fatalf("native %v = %v %s", args, err, body)
			}
		} else if want != 0 {
			t.Fatalf("native %v unexpectedly passed: %s", args, body)
		}
		return body
	}
	decode := func(t *testing.T, f fixture, body []byte) setupStatusReport {
		t.Helper()
		var report setupStatusReport
		if err := json.Unmarshal(body, &report); err != nil || len(report.Integrations) == 0 {
			t.Fatalf("status report = %s (%v)", body, err)
		}
		for i, row := range report.Integrations {
			if row.SettingsPath != "" {
				rel, err := filepath.Rel(f.world, row.SettingsPath)
				if err != nil || strings.HasPrefix(rel, "../") {
					t.Fatalf("settings path outside fixture: %s (%v)", row.SettingsPath, err)
				}
				report.Integrations[i].SettingsPath = rel
			}
			report.Integrations[i].Diagnostic = strings.ReplaceAll(row.Diagnostic, flavor.Binary+" setup ", "tmt setup ")
		}
		return report
	}
	checkFiles := func(t *testing.T, f fixture) {
		t.Helper()
		for path, before := range f.files {
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
				t.Fatalf("status changed %s: %q (%v)", path, after, err)
			}
		}
		for _, database := range []string{"tmt.db", "tmt-go.db"} {
			if _, err := os.Lstat(filepath.Join(f.root, database)); !os.IsNotExist(err) {
				t.Fatalf("status opened %s: %v", database, err)
			}
		}
	}
	full := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "--status", "--json"))
	if len(full.Integrations) != 4 || full.Integrations[0].Provider != "claude" || full.Integrations[0].Usage ||
		full.Integrations[0].Mod == nil || full.Integrations[0].Mod.State != "absent" ||
		full.Integrations[1].Provider != "codex" || !full.Integrations[1].Usage ||
		full.Integrations[2].Provider != "agy" || !full.Integrations[2].Usage ||
		full.Integrations[3].Provider != "pi" || !full.Integrations[3].PerLaunch || !full.Integrations[3].Usage {
		t.Fatalf("combined status = %+v", full)
	}
	single := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "pi", "--status", "--json"))
	if len(single.Integrations) != 1 || !reflect.DeepEqual(single.Integrations[0], full.Integrations[3]) {
		t.Fatalf("explicit Pi status = %+v", single)
	}
	blocked := run(t, goFixture, "", 2, "setup", "claude", "--usage", "--yes", "--json")
	if !bytes.Contains(blocked, []byte("SETUP_WRITES_DISABLED")) {
		t.Fatalf("write gate = %s", blocked)
	}
	checkFiles(t, goFixture)

	installAllowanceFixture(t, goFixture)
	allowance := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "claude", "--status", "--json"))
	row := allowance.Integrations[0]
	if !row.Usage || row.Mod == nil || row.Mod.State != "current" || !row.Mod.WaitingForFirstSession {
		t.Fatalf("native-shaped allowance fixture = %+v", row)
	}
	checkFiles(t, goFixture)

	observeAllowance(t, goFixture)
	observed := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "claude", "--status", "--json"))
	if observed.Integrations[0].Mod == nil || observed.Integrations[0].Mod.WaitingForFirstSession {
		t.Fatalf("observed allowance fixture = %+v", observed)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native != "" {
		nativeFixture := prepare(t, true)
		for _, variant := range []struct {
			provider []string
			want     setupStatusReport
		}{{nil, full}, {[]string{"pi"}, single}} {
			args := append([]string{"setup", "--status", "--json"}, variant.provider...)
			if nativeReport := decode(t, nativeFixture, run(t, nativeFixture, native, 0, args...)); !reflect.DeepEqual(nativeReport, variant.want) {
				t.Fatalf("native status %+v, Go %+v", nativeReport, variant.want)
			}
		}
		checkFiles(t, nativeFixture)
		installAllowanceFixture(t, nativeFixture)
		if nativeAllowance := decode(t, nativeFixture, run(t, nativeFixture, native, 0, "setup", "claude", "--status", "--json")); !reflect.DeepEqual(nativeAllowance, allowance) {
			t.Fatalf("native allowance %+v, Go %+v", nativeAllowance, allowance)
		}
		observeAllowance(t, nativeFixture)
		if nativeObserved := decode(t, nativeFixture, run(t, nativeFixture, native, 0, "setup", "claude", "--status", "--json")); !reflect.DeepEqual(nativeObserved, observed) {
			t.Fatalf("native observed allowance %+v, Go %+v", nativeObserved, observed)
		}
		checkFiles(t, nativeFixture)
	}
	checkFiles(t, goFixture)

	codex := filepath.Join(goFixture.env["CODEX_HOME"], "hooks.json")
	if err := os.WriteFile(codex, []byte(`{"hooks":{"SessionStart":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	errorBody := run(t, goFixture, "", 1, "setup", "codex", "--status", "--json")
	if !bytes.Contains(errorBody, []byte("SETUP_ERROR")) {
		t.Fatalf("selected malformed status = %s", errorBody)
	}
	rows := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "--status", "--json")).Integrations
	if rows[1].Usage || !strings.HasPrefix(rows[1].Diagnostic, "codex: Provider settings must be valid JSON") {
		t.Fatalf("aggregate malformed status = %+v", rows)
	}
}
