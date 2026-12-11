package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestExchangeSenderInterruptKeepsQueuedReplyMatchesNative(t *testing.T) {
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	t.Run("go", func(t *testing.T) { testExchangeSenderInterrupt(t, goCLI.path) })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { testExchangeSenderInterrupt(t, native) })
	}
}

func testExchangeSenderInterrupt(t *testing.T, executable string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(world, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nprintf 'unexpected\\n' >> unexpected-tmux\nexit 97\n"), 0700); err != nil {
		t.Fatal(err)
	}

	root := storagetest.Seed(t, filepath.Join(world, "state"))
	nativeRoot, goRoot := filepath.Join(world, "unused-native"), root.Dir
	if flavor.NativeCompatible {
		nativeRoot, goRoot = root.Dir, filepath.Join(world, "unused-go")
	}
	env := []string{"HOME=" + world, "PATH=" + bin, "TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	_, receiver, sender := requestIdentitiesFixture()
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(*receiver, 1); err != nil {
			return err
		}
		return tx.Identities().Insert(*sender, 1)
	})
	if err := errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const prompt = "Review the request after I stop waiting."
	const final = "Reviewed after you left."
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, executable, "talk", receiver.CanonicalName, prompt,
		"--identity", sender.CanonicalName, "--timeout", "120", "--json")
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, world, &stdout, &stderr
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	type attempt struct {
		id, status, prompt, sender, receiver string
		active, count                        int
		released                             sql.NullInt64
	}
	readAttempt := func() (row attempt, err error) {
		err = db.QueryRowContext(ctx, `SELECT request_id, status, wait_active, message_text,
			originator_identity_id, recipient_identity_id, wait_released_at_ms,
			(SELECT count(*) FROM request_attempts) FROM request_attempts`).
			Scan(&row.id, &row.status, &row.active, &row.prompt, &row.sender, &row.receiver, &row.released, &row.count)
		return row, err
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	var before attempt
	for {
		before, err = readAttempt()
		if err == nil && before.status == "queued" && before.active == 1 {
			break
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		select {
		case <-done:
			t.Fatalf("sender exited before publishing its active wait: %v: %s", waitErr, &stderr)
		case <-deadline.C:
			t.Fatalf("sender never published its active wait: status %q, active %d (%v)", before.status, before.active, err)
		case <-tick.C:
		}
	}
	if before.id == "" || before.count != 1 || before.prompt != prompt || before.sender != string(sender.ID) ||
		before.receiver != string(receiver.ID) || before.released.Valid {
		t.Fatalf("unexpected initial attempt: %+v", before)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	<-done
	if cmd.ProcessState.ExitCode() != 1 || stderr.Len() != 0 {
		t.Fatalf("interrupt: %v, exit %d, stderr %q", waitErr, cmd.ProcessState.ExitCode(), &stderr)
	}
	document := func(label string, got []byte, want map[string]any) {
		t.Helper()
		var decoded map[string]any
		if err := json.Unmarshal(got, &decoded); err != nil {
			t.Fatalf("%s did not emit one JSON document: %v", label, err)
		}
		gotJSON, _ := json.Marshal(decoded)
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("%s document = %s\nwant %s", label, gotJSON, wantJSON)
		}
	}
	// Bind the entire expected document to this arm's actual durable ID.
	// Both nativecompat binaries use "tmt"; an isolated Go build uses its name.
	cli := flavor.Binary
	suggestion := fmt.Sprintf("Inspect with '%[1]s result %[2]s --json'. The request stays queued for a later reply; do not resend solely because the observer ended. recipient pull: %[1]s inbox --identity '%[3]s' --json. recipient inspection: %[1]s x show %[2]s --incoming --identity '%[3]s' --json.",
		cli, before.id, receiver.ID)
	document("interrupt", stdout.Bytes(), map[string]any{
		"error":     map[string]any{"code": "INTERRUPTED", "message": "Interrupted while waiting for a durable reply.", "suggestion": suggestion},
		"requestId": before.id, "target": receiver.CanonicalName,
		"identity": map[string]any{"name": receiver.Name, "canonicalName": receiver.CanonicalName},
	})

	after, err := readAttempt()
	if err != nil || !after.released.Valid || after.released.Int64 <= 0 {
		t.Fatalf("observer release was not recorded: %+v (%v)", after, err)
	}
	wantAfter := before
	wantAfter.active = 0
	wantAfter.released = after.released
	if after != wantAfter {
		t.Fatalf("interrupt changed the queued attempt: got %+v, want %+v", after, wantAfter)
	}

	run := func(args ...string) []byte {
		t.Helper()
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
			Path: executable, Dir: world, Env: env, Args: append(args, "--json"),
			Timeout: 3 * time.Second, MaxOut: 16384, MaxStderr: 4096,
		})
		if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
			t.Fatalf("%s failed: %v, exit %d, stderr %q", args[0], err, result.ExitCode, result.Stderr)
		}
		return result.Stdout
	}
	var detail struct {
		Exchange struct {
			RequestID string
			Prompt    struct{ Message string }
			Reply     struct{ Receipt string }
		}
	}
	if err := json.Unmarshal(run("x", "show", before.id, "--incoming", "--identity", receiver.CanonicalName), &detail); err != nil ||
		detail.Exchange.RequestID != before.id || detail.Exchange.Prompt.Message != prompt || detail.Exchange.Reply.Receipt == "" {
		t.Fatalf("retained prompt or receipt could not be read: %v", err)
	}
	submitted := run("reply", before.id, "--receipt", detail.Exchange.Reply.Receipt, "--message", final)
	var body string
	var submittedAt int64
	if err := db.QueryRowContext(ctx, "SELECT body, submitted_at_ms FROM request_responses WHERE request_id = ?", before.id).
		Scan(&body, &submittedAt); err != nil || body != final || submittedAt <= 0 {
		t.Fatalf("final was not durably written to the same request: %q at %d (%v)", body, submittedAt, err)
	}
	document("reply", submitted, map[string]any{
		"status": "submitted", "requestId": before.id, "bodyBytes": len(final),
		"submittedAtMs": submittedAt, "notification": "unavailable",
	})
	document("result", run("result", before.id), map[string]any{
		"status": "completed", "requestId": before.id, "response": final,
		"bodyBytes": len(final), "submittedAtMs": submittedAt,
	})
	if _, err := os.Stat(filepath.Join(world, "unexpected-tmux")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected tmux invocation: %v", err)
	}
}
