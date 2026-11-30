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
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestAPISessionStopsOnMalformedFrameAfterSchemaAdvance(t *testing.T) {
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	t.Run("Go", func(t *testing.T) { verifyAPISchemaFence(t, build.path, flavor.EnvHome) })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { verifyAPISchemaFence(t, native, "TMT_HOME") })
	}
}

func verifyAPISchemaFence(t *testing.T, executable, rootEnv string) {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "api", "--session")
	cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, rootEnv+"="+root.Dir, "PATH="+clitest.ToolPath)
	cmd.Dir = world
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	lines := bufio.NewReader(output)
	send := func(frame string) {
		t.Helper()
		if _, err := io.WriteString(input, frame); err != nil {
			t.Fatal(err)
		}
	}
	send(`{"version":1,"operation":"changes.cursor","input":{}}` + "\n")
	line, err := lines.ReadSlice('\n')
	if err != nil || string(line) != `{"cursor":0,"usage":0}`+"\n" {
		t.Fatalf("open session got %q: %v", line, err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := db.ExecContext(ctx, "INSERT INTO _migrations VALUES (?, 'future-schema', 'fixture')", storage.SchemaVersion+1)
	if err := errors.Join(writeErr, db.Close()); err != nil {
		t.Fatal(err)
	}
	send("{malformed\n" + `{"version":1,"operation":"capabilities","input":{}}` + "\n")
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	line, err = lines.ReadSlice('\n')
	var response struct {
		Error struct{ Code, Message string }
	}
	if err != nil || json.Unmarshal(line, &response) != nil || response.Error.Code != "API_SESSION_STALE" ||
		response.Error.Message != "Core storage changed schema; reopen the API session with the current executable." {
		t.Fatalf("stale response %q: %v", line, err)
	}
	if trailing, err := lines.ReadSlice('\n'); !errors.Is(err, io.EOF) || len(trailing) != 0 {
		t.Fatalf("stale process served another frame %q: %v", trailing, err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 1 || stderr.Len() != 0 {
		t.Fatalf("stale exit %v, stderr %q", err, &stderr)
	}
}
