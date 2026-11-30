package cli

import (
	"bytes"
	"database/sql"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestUsageSampleWorkerAdmitsExactPrivateCodexSource(t *testing.T) {
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	t.Run("Go", func(t *testing.T) { verifyUsageSampleWorker(t, build.path) })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { verifyUsageSampleWorker(t, native) })
	}
}

func verifyUsageSampleWorker(t *testing.T, executable string) {
	t.Helper()
	ctx := t.Context()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	provider := filepath.Join(world, "codex")
	sourceDir := filepath.Join(provider, "sessions", "2026", "11", "30")
	if err := os.MkdirAll(sourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("HOME", world)
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:", "#{pane_id}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return server.Socket + "," + pid + ",0", true
		case "TMUX_PANE":
			return pane, true
		default:
			return "", false
		}
	}
	var stdout, stderr bytes.Buffer
	if status := app.run(ctx, []string{"name", "Sampler", "-s", "--json"}, &stdout, &stderr); status != 0 {
		t.Fatalf("name: %d %s %s", status, &stdout, &stderr)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	var binding *core.Binding
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("sampler")
		if err != nil {
			return err
		}
		if identity == nil {
			return fmt.Errorf("missing sampler fixture identity")
		}
		binding, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	})
	closeErr := store.Close()
	if err != nil || closeErr != nil || binding == nil || binding.PaneIncarnation == nil {
		t.Fatalf("fixture binding %v: %v, %v", binding, err, closeErr)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const session = "44444444-4444-4444-8444-444444444444"
	_, err = db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running', runtime_pid=?1,
		runtime_start_identity=?2, observed_provider_session_id=?3, launch_owner_pid=?1, launch_owner_start_identity=?2 WHERE id=?4;
		INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?5,'codex','codex','embedded',?3)`, binding.PanePID, *binding.PaneIncarnation, session, binding.ID, binding.IdentityID)
	if err != nil {
		t.Fatal(err)
	}
	const sourceName = "rollout-2026-11-30T00-00-00-" + session + ".jsonl"
	const privateText = "FAKE-SAMPLE-MESSAGE-MUST-NOT-BE-PUBLISHED"
	input := `{"type":"response_item","payload":{"type":"message","content":[{"text":"` + privateText + `"}]}}` + "\n" +
		`{"timestamp":"2026-11-30T00:00:00.123Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":8},"model_context_window":8000,"total_token_usage":{"input_tokens":120,"output_tokens":25,"cached_input_tokens":30,"total_tokens":145}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(sourceDir, sourceName), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	request := usageSampleRequest{Identity: binding.IdentityID, Binding: binding.ID, OwnerPID: binding.PanePID, OwnerStart: *binding.PaneIncarnation}
	nativeRoot := filepath.Join(world, "unused-native")
	if flavor.NativeCompatible {
		nativeRoot = root.Dir
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeRoot, "TMT_GO_HOME="+root.Dir,
		"CODEX_HOME="+provider, "TMT_SAMPLE_DEBUG=worker", "PATH="+clitest.ToolPath)
	run := func(raw []byte, status int, output string) {
		t.Helper()
		got, err := clitest.RunSpec(ctx, ports.ProcessSpec{
			Path: executable, Args: []string{"__consumption-sample"}, Env: env, Dir: world,
			Stdin: raw, Timeout: 5 * time.Second, MaxOut: 4096,
		})
		if err != nil || got.ExitCode != status || string(got.Stdout) != output || len(got.Stderr) != 0 || got.Truncated {
			t.Fatalf("worker: exit %d, stdout %q, stderr %q, error %v", got.ExitCode, got.Stdout, got.Stderr, err)
		}
	}
	encoded := func(r usageSampleRequest) []byte {
		t.Helper()
		wire, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}
	assertNoSample := func() {
		t.Helper()
		var rows int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM consumption_sources").Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("unexpected sample source rows %d: %v", rows, err)
		}
	}

	run([]byte(`{"unknown":true}`), -1, "")
	run(bytes.Repeat([]byte{' '}, 4097), -1, "")
	run(encoded(request), 0, "Skipped")
	assertNoSample()
	hooks := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook codex","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(filepath.Join(provider, "hooks.json"), []byte(hooks), 0600); err != nil {
		t.Fatal(err)
	}
	wrong := request
	wrong.OwnerStart += " stale"
	run(encoded(wrong), 0, "Skipped")
	assertNoSample()
	run(encoded(request), 0, "CounterCommitted")
	var driver, locator, latest string
	err = db.QueryRowContext(ctx, "SELECT driver,locator,latest FROM consumption_sources WHERE identity_id=?", binding.IdentityID).
		Scan(&driver, &locator, &latest)
	if err != nil || driver != "codex" || locator != filepath.Join("2026", "11", "30", sourceName) ||
		!strings.Contains(latest, `"inputTokens":120`) || !strings.Contains(latest, `"outputTokens":25`) ||
		strings.Contains(latest, privateText) || strings.Contains(latest, provider) {
		t.Fatalf("retained sample %q %q %q: %v", driver, locator, latest, err)
	}

	const child = "55555555-5555-4555-8555-555555555555"
	const childFile = "rollout-2026-11-30T00-01-00-" + child + ".jsonl"
	childMeta := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"parent_thread_id\":%q,\"cwd\":%q}}\n", child, session, provider)
	if err := os.WriteFile(filepath.Join(sourceDir, childFile), []byte(childMeta+input), 0600); err != nil {
		t.Fatal(err)
	}
	run(encoded(request), 0, "CounterCommitted")
	err = db.QueryRowContext(ctx, "SELECT latest FROM consumption_sources WHERE identity_id=?", binding.IdentityID).Scan(&latest)
	if err != nil || !strings.Contains(latest, "\"inputTokens\":240") || !strings.Contains(latest, "\"outputTokens\":50") ||
		strings.Contains(latest, privateText) || strings.Contains(latest, provider) {
		t.Fatalf("retained family sample %q: %v", latest, err)
	}
	var path, base, retained string
	err = db.QueryRowContext(ctx, "SELECT file,base,state FROM consumption_family_files WHERE identity_id=? AND child=? AND parent=?",
		binding.IdentityID, child, session).Scan(&path, &base, &retained)
	if err != nil || path != filepath.Join("2026", "11", "30", childFile) || base != "{\"input\":0,\"output\":0,\"cached\":0}" ||
		strings.Contains(retained, privateText) || strings.Contains(retained, provider) {
		t.Fatalf("retained member %q %q: %v", path, base, err)
	}
}

func TestAllowanceIntakePublishesNativeBytes(t *testing.T) {
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	config := env["CLAUDE_CONFIG_DIR"]
	goRoot := filepath.Join(world, "go-state")
	nativeRoot := filepath.Join(world, "native-state")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(world, flavor.Binary)
	settings := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook claude","timeout":3}]}]}}`, launcher)
	for name, body := range map[string]string{
		"settings.json": settings,
		".claude.json":  `{"oauthAccount":{"accountUuid":"fake-account","emailAddress":"unrelated@example.invalid"}}`,
	} {
		if err := os.WriteFile(filepath.Join(config, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	payload := []byte(`{"rateLimits":[{"kind":"seven_day","percentUsed":42.25,"resetsAt":"2099-12-02T00:00:00Z"},{"kind":"five_hour","percentUsed":12,"resetsAt":"2099-12-01T00:00:00Z"}]}`)
	run := func(executable, root string, native bool, stdin []byte) {
		t.Helper()
		var childEnv = append(tmuxtest.GuardEnv(), "TMT_GO_HOME="+goRoot)
		for key, value := range env {
			if key != "TMT_HOME" {
				childEnv = append(childEnv, key+"="+value)
			}
		}
		if native || flavor.NativeCompatible {
			childEnv = append(childEnv, "TMT_HOME="+root)
		} else {
			childEnv = append(childEnv, "TMT_HOME="+nativeRoot)
		}
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: executable, Args: []string{"__allowance", "claude"}, Dir: world,
			Env: childEnv, Stdin: stdin, Timeout: 5 * time.Second, MaxOut: 4096,
		})
		if err != nil || result.ExitCode != 0 || len(result.Stdout)+len(result.Stderr) != 0 || result.Truncated {
			t.Fatalf("allowance callback was not silent and successful: %+v (%v)", result, err)
		}
	}
	path := filepath.Join(goRoot, "claude", "allowance.json")
	run(build.path, goRoot, false, make([]byte, 4097))
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("oversized intake published a file: %v", err)
	}
	run(build.path, goRoot, false, payload)
	generated, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(generated, []byte(`"usedPercent":12.0`)) {
		t.Fatalf("Go callback did not publish the observation: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(goRoot, flavor.DatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("intake created SQLite: %v", err)
	}
	t.Run("native", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if !flavor.NativeCompatible || native == "" {
			t.Skip("native-compatible oracle unavailable")
		}
		run(native, nativeRoot, true, payload)
		want, err := os.ReadFile(filepath.Join(nativeRoot, "claude", "allowance.json"))
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Accounts map[string]core.UsageRateLimits `json:"accounts"`
		}
		if err := json.Unmarshal(want, &wire); err != nil {
			t.Fatal(err)
		}
		fixedRoot := home.Root{Dir: filepath.Join(world, "fixed-clock")}
		input := func() ([]byte, error) { return payload, nil }
		now := func() uint64 { return wire.Accounts["fake-account"].ObservedAtMs }
		if err := claude.ReceiveAllowance(fixedRoot, env["HOME"], config, input, now); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(fixedRoot.Dir, "claude", "allowance.json"))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("fixed-clock Go: %s\nnative: %s\n%v", got, want, err)
		}
	})
}
