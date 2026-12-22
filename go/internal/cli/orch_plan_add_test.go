package cli

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func orchPlanChangeCursor(t *testing.T, ctx context.Context, dbPath string) uint64 {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	return orchParityChangeCursor(t, ctx, db)
}

func runSplit(t *testing.T, ctx context.Context, bin string, env []string, dir string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env, cmd.Dir = env, dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := clitest.Run(cmd)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), stdout.String(), stderr.String()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, stdout.String(), stderr.String()
}

func TestOrchPlanAddWithoutIDOrRevisionAndFieldErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")

	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(),
		"HOME="+world,
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+root.Dir,
		"PATH="+clitest.ToolPath,
	))
	if code, out, errOut := runSplit(t, ctx, launcher, env, world, "identity", "create", "Alice", "--json"); code != 0 {
		t.Fatalf("identity create failed: %d stdout=%s stderr=%s", code, out, errOut)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO digest_receiving_settings VALUES (1,1,'{"enabled":true,"defaultReceiving":{"mode":"auto"},"members":[]}')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	writeFile := func(name, content string) string {
		path := filepath.Join(world, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	minimalPath := writeFile("minimal.json", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"paused"}}`)
	initialCursor := orchPlanChangeCursor(t, ctx, root.Database)

	// 1. Every invalid-input case names its field/position in both text and --json and changes nothing.
	for _, tc := range []struct {
		name   string
		file   string
		body   string
		field  string
		reason string
	}{
		{"empty file", "empty.json", "", "file", "empty"},
		{"invalid json", "bad-json.json", `{"name":"Quiet",`, "line 1, column 17", "invalid_json"},
		{"unknown field", "unknown.json", `{"extra":1,"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "extra", "unknown"},
		{"missing schedule", "no-schedule.json", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"fields":{}}`, "schedule", "missing"},
		{"wrong type priority", "bad-priority.json", `{"name":"Quiet","priority":"high","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "priority", "wrong_type"},
		{"duplicate name", "dup.json", `{"name":"A","name":"B","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "name", "duplicate"},
		{"invalid schedule", "bad-schedule.json", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"25:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[1]},"fields":{}}`, "schedule.start", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFile(tc.file, tc.body)

			code, out, errOut := runSplit(t, ctx, launcher, env, world, "orch", "plan", "add", "--file", path, "--json")
			if code != 1 {
				t.Fatalf("json exit = %d, want 1 (stdout=%s stderr=%s)", code, out, errOut)
			}
			var payload struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Field   string `json:"field"`
					Reason  string `json:"reason"`
					Changed *bool  `json:"changed"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("decode json error %q: %v", out, err)
			}
			if payload.Error.Code != "ORCH_INPUT_INVALID" || payload.Error.Field != tc.field ||
				payload.Error.Reason != tc.reason || payload.Error.Changed == nil || *payload.Error.Changed {
				t.Fatalf("json error = %+v, want code=ORCH_INPUT_INVALID field=%q reason=%q changed=false", payload.Error, tc.field, tc.reason)
			}
			if !strings.Contains(payload.Error.Message, tc.field) {
				t.Fatalf("json message %q missing field %q", payload.Error.Message, tc.field)
			}

			code, out, errOut = runSplit(t, ctx, launcher, env, world, "orch", "plan", "add", "--file", path)
			if code != 1 {
				t.Fatalf("text exit = %d, want 1 (stdout=%s stderr=%s)", code, out, errOut)
			}
			if !strings.Contains(errOut, tc.field) {
				t.Fatalf("text stderr %q missing field %q", errOut, tc.field)
			}
			if got := orchPlanChangeCursor(t, ctx, root.Database); got != initialCursor {
				t.Fatalf("invalid input advanced change_cursor from %d to %d", initialCursor, got)
			}
		})
	}

	// 2. Preview without id/revision generates a canonical ID at revision 1 and changes nothing.
	code, out, errOut := runSplit(t, ctx, launcher, env, world, "orch", "plan", "add", "--file", minimalPath, "--json")
	if code != 0 {
		t.Fatalf("preview failed: %d stdout=%s stderr=%s", code, out, errOut)
	}
	var preview struct {
		RequiresConsent bool `json:"requiresConsent"`
		Mutation        struct {
			Kind      string `json:"kind"`
			Candidate struct {
				ID       string `json:"id"`
				Revision uint64 `json:"revision"`
			} `json:"candidate"`
		} `json:"mutation"`
		After struct {
			Plans []struct {
				ID       string `json:"id"`
				Revision uint64 `json:"revision"`
			} `json:"plans"`
		} `json:"after"`
	}
	if err := json.Unmarshal([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.RequiresConsent || preview.Mutation.Kind != "plan.add" ||
		!core.IsCanonicalIdentityID(preview.Mutation.Candidate.ID) || preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if len(preview.After.Plans) != 1 || preview.After.Plans[0].ID != preview.Mutation.Candidate.ID {
		t.Fatalf("preview after.plans = %+v, want generated ID %q", preview.After.Plans, preview.Mutation.Candidate.ID)
	}
	if got := orchPlanChangeCursor(t, ctx, root.Database); got != initialCursor {
		t.Fatalf("preview advanced change_cursor from %d to %d", initialCursor, got)
	}

	// 3. Interactive denied ('n'), cancelled (EOF), and conflict (concurrent plan change before 'y') save nothing.
	const ptyDriver = `
import json, os, pty, select, subprocess, sys
master, slave = pty.openpty()
proc = None
try:
    proc = subprocess.Popen(sys.argv[1:], stdin=slave, stdout=subprocess.PIPE, stderr=slave, close_fds=True)
    os.close(slave)
    slave = -1
    buf = b""
    prompted = False
    while True:
        r, _, _ = select.select([master], [], [], 30)
        if not r:
            raise TimeoutError("timed out waiting for PTY output")
        try:
            chunk = os.read(master, 4096)
        except OSError:
            chunk = b""
        if not chunk:
            break
        buf += chunk
        if not prompted and b"[y/N]" in buf:
            prompted = True
            sys.stdout.write("PROMPT\n")
            sys.stdout.flush()
            reply = sys.stdin.readline()
            if reply == "EOF\n":
                os.write(master, b"\x04")
            else:
                os.write(master, reply.encode("utf-8"))
    out = proc.stdout.read().decode("utf-8", "replace")
    code = proc.wait(timeout=30)
    sys.stdout.write(json.dumps({"code": code, "stdout": out, "pty": buf.decode("utf-8", "replace")}) + "\n")
    sys.stdout.flush()
finally:
    if slave >= 0:
        os.close(slave)
    os.close(master)
    if proc is not None and proc.poll() is None:
        proc.kill()
        proc.wait(timeout=5)
`
	runInteractive := func(t *testing.T, answer string, beforeAnswer func()) (int, string, string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "python3", "-u", "-c", ptyDriver, launcher, "orch", "plan", "add", "--file", minimalPath)
		cmd.Env, cmd.Dir = env, world
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := clitest.Start(cmd); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(stdout)
		line, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "PROMPT" {
			_ = stdin.Close()
			_ = cmd.Wait()
			t.Fatalf("expected PROMPT, got %q (err=%v, stderr=%s)", line, err, stderr.String())
		}
		if beforeAnswer != nil {
			beforeAnswer()
		}
		if answer == "" {
			_, _ = io.WriteString(stdin, "EOF\n")
		} else {
			_, _ = io.WriteString(stdin, answer)
		}
		_ = stdin.Close()
		resultLine, err := reader.ReadString('\n')
		if waitErr := cmd.Wait(); waitErr != nil || err != nil {
			t.Fatalf("pty driver failed: waitErr=%v readErr=%v line=%q stderr=%s", waitErr, err, resultLine, stderr.String())
		}
		var result struct {
			Code   int    `json:"code"`
			Stdout string `json:"stdout"`
			PTY    string `json:"pty"`
		}
		if err := json.Unmarshal([]byte(resultLine), &result); err != nil {
			t.Fatalf("decode pty result %q: %v", resultLine, err)
		}
		return result.Code, result.Stdout, result.PTY
	}

	t.Run("denied interactive write changes nothing", func(t *testing.T) {
		code, _, ptyOut := runInteractive(t, "n\n", nil)
		if code != 0 || !strings.Contains(ptyOut, "Not saved.") {
			t.Fatalf("denied write: exit=%d pty=%q", code, ptyOut)
		}
		if got := orchPlanChangeCursor(t, ctx, root.Database); got != initialCursor {
			t.Fatalf("denied write advanced change_cursor from %d to %d", initialCursor, got)
		}
	})

	t.Run("cancelled interactive write changes nothing", func(t *testing.T) {
		code, _, ptyOut := runInteractive(t, "", nil)
		if code != 0 || !strings.Contains(ptyOut, "Not saved.") {
			t.Fatalf("cancelled write: exit=%d pty=%q", code, ptyOut)
		}
		if got := orchPlanChangeCursor(t, ctx, root.Database); got != initialCursor {
			t.Fatalf("cancelled write advanced change_cursor from %d to %d", initialCursor, got)
		}
	})

	t.Run("plans changed between preview and approval returns conflict", func(t *testing.T) {
		rivalPath := writeFile("rival.json", `{"name":"Rival","priority":20,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"awake"}}`)
		var cursorAfterRival uint64
		code, _, ptyOut := runInteractive(t, "y\n", func() {
			rCode, rOut, rErr := runSplit(t, ctx, launcher, env, world, "orch", "plan", "add", "--file", rivalPath, "--yes", "--json")
			if rCode != 0 {
				t.Fatalf("concurrent plan add failed: %d stdout=%s stderr=%s", rCode, rOut, rErr)
			}
			cursorAfterRival = orchPlanChangeCursor(t, ctx, root.Database)
		})
		if code != 5 {
			t.Fatalf("conflict exit = %d, want 5 (pty=%q)", code, ptyOut)
		}
		if got := orchPlanChangeCursor(t, ctx, root.Database); got != cursorAfterRival {
			t.Fatalf("conflicted write changed cursor from %d to %d", cursorAfterRival, got)
		}
		// Verify only Rival exists.
		lCode, lOut, lErr := runSplit(t, ctx, launcher, env, world, "orch", "plan", "ls", "--json")
		if lCode != 0 {
			t.Fatalf("plan ls failed: %d stdout=%s stderr=%s", lCode, lOut, lErr)
		}
		var list struct {
			Plans []struct {
				Name string `json:"name"`
			} `json:"plans"`
		}
		if err := json.Unmarshal([]byte(lOut), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Plans) != 1 || list.Plans[0].Name != "Rival" {
			t.Fatalf("plans after conflict = %+v, want only Rival", list.Plans)
		}
	})

	// 4. Approved write without id/revision keeps the same generated ID between preview and apply.
	code, out, errOut = runSplit(t, ctx, launcher, env, world, "orch", "plan", "add", "--file", minimalPath, "--yes", "--json")
	if code != 0 {
		t.Fatalf("plan add --yes failed: %d stdout=%s stderr=%s", code, out, errOut)
	}
	var saved struct {
		Changed bool `json:"changed"`
		Preview struct {
			Mutation struct {
				Candidate struct {
					ID       string `json:"id"`
					Revision uint64 `json:"revision"`
				} `json:"candidate"`
			} `json:"mutation"`
		} `json:"preview"`
	}
	if err := json.Unmarshal([]byte(out), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Changed || !core.IsCanonicalIdentityID(saved.Preview.Mutation.Candidate.ID) ||
		saved.Preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("unexpected saved result: %+v", saved)
	}

	// 5. plan set still requires id and existing revision.
	code, out, errOut = runSplit(t, ctx, launcher, env, world, "orch", "plan", "set", "Quiet", "--file", minimalPath, "--json")
	if code != 1 || !strings.Contains(out, `"field":"id"`) || !strings.Contains(out, `"reason":"missing"`) || !strings.Contains(out, `"changed":false`) {
		t.Fatalf("plan set without id = %d stdout=%s stderr=%s", code, out, errOut)
	}
	stalePath := writeFile("stale.json", `{"id":"`+saved.Preview.Mutation.Candidate.ID+`","name":"Quiet","revision":2,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"anyone"}}`)
	code, out, errOut = runSplit(t, ctx, launcher, env, world, "orch", "plan", "set", "Quiet", "--file", stalePath, "--yes", "--json")
	if code != 5 || !strings.Contains(out, `"code":"ORCH_CONFLICT"`) {
		t.Fatalf("plan set stale revision = %d stdout=%s stderr=%s", code, out, errOut)
	}
}
