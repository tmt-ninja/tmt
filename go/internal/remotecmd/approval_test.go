package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestApprovalStreamsOneFrozenDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	exe, err := clitest.CachedBuild(ctx, "../../cmd/tmt-remote")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("/tmp", "approve-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	core := filepath.Join(root, "core")
	if err := os.WriteFile(core, []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state", "remote")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, control.Socket)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-1111-4111-8111-111111111111"
	for _, row := range []struct{ label, op, input, want string }{
		{"confirm", "approve", "{\"op\":\"confirm\"}\n", "confirm"},
		{"duplicate", "approve", "{\"op\":\"confirm\",\"op\":\"confirm\"}\n", "refuse"},
		{"plain", "approve", "yes\n", "refuse"},
		{"eof", "approve", "", "refuse"},
		{"cancel", "cancel", "", ""},
	} {
		t.Run(row.label, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, row.op, id, "--json")
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + core, "TMT_HOME=" + filepath.Join(root, "home"), "PATH=/usr/bin:/bin", "NO_COLOR=1"}
			cmd.Stdin = strings.NewReader(row.input)
			var out, diagnostic bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &diagnostic
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cancel()
					_ = cmd.Wait()
				}
			}()
			deadline, _ := ctx.Deadline()
			if err := listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			conn, err := listener.AcceptUnix()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			read := func() fields {
				line, err := reader.ReadBytes('\n')
				if err != nil {
					t.Fatal(err)
				}
				var d fields
				if json.Unmarshal(line, &d) != nil {
					t.Fatal("bad control line")
				}
				return d
			}
			if q := read(); len(q) != 2 || q.text("op") != row.op || q.text("operationId") != id {
				t.Fatal("wrong held operation")
			}
			if row.op == "approve" {
				if _, err := fmt.Fprintln(conn, "{\"event\":\"held\",\"message\":\"frozen\"}"); err != nil {
					t.Fatal(err)
				}
				if decision := read(); len(decision) != 1 || decision.text("op") != row.want {
					t.Fatal("wrong confirmation", decision)
				}
			}
			if _, err := fmt.Fprintln(conn, "{\"event\":\"ended\",\"state\":\"done\"}"); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			waited = true
			if err != nil || diagnostic.Len() != 0 {
				t.Fatal("owner failed", err, diagnostic.String())
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if row.op == "approve" {
				if len(lines) != 2 || checkDocument(t, lines[0]).text("message") != "frozen" {
					t.Fatal("missing preview")
				}
				lines = lines[1:]
			}
			if len(lines) != 1 || checkDocument(t, lines[0]).text("state") != "done" {
				t.Fatal("missing result")
			}
		})
	}
}
