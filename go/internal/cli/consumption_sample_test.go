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

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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
}
