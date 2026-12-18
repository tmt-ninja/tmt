//go:build darwin || linux

package fixtures_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func archivePeer(t *testing.T, name string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	binary := filepath.Join(t.TempDir(), name)
	if err := clitest.LinkBuild(ctx, binary, "./"+name); err != nil {
		t.Fatal(err)
	}
	return binary
}

func archiveContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func archiveEnv(t *testing.T, cmd *exec.Cmd, root string) {
	cmd.Dir = root
	cmd.Env = append(tmuxtest.GuardEnv(), "TMT_HOME="+root, "HOME="+t.TempDir(), "TMT_EXECUTABLE="+cmd.Path)
}

func TestRecordingCLIReplacesItselfAndRecordsOnlyTwoArguments(t *testing.T) {
	bin := archivePeer(t, "recording-cli-fixture")
	root := t.TempDir()
	delegate := filepath.Join(root, "actual '$ cli")
	log := filepath.Join(root, "commands log")
	if err := clitest.LinkScript(delegate, `#!/bin/sh
printf '%s\n' "$$" "$TMT_HOME" "$@"
exit 23
`); err != nil {
		t.Fatal(err)
	}
	config := func(exe, file string) {
		data, err := json.Marshal(map[string]string{"executable": exe, "log": file})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(filepath.Dir(bin), "NATIVE-INSTALL.md"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range [][2]string{{"relative", log}, {delegate, "relative"}} {
		config(bad[0], bad[1])
		cmd := exec.CommandContext(archiveContext(t), bin)
		archiveEnv(t, cmd, root)
		if out, err := clitest.CombinedOutput(cmd); err == nil || !strings.Contains(string(out), "must be absolute") {
			t.Fatal(string(out), err)
		}
	}
	config(delegate, log)
	for _, args := range [][]string{{"fixture", "inspect", "$literal;"}, {"version"}, {}} {
		cmd := exec.CommandContext(archiveContext(t), bin, args...)
		archiveEnv(t, cmd, root)
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 23 {
			t.Fatal(string(out), err)
		}
		want := fmt.Sprintf("%d\n%s\n", cmd.Process.Pid, root)
		for _, arg := range args {
			want += arg + "\n"
		}
		if string(out) != want {
			t.Fatalf("got %q want %q", out, want)
		}
	}
	if data, err := os.ReadFile(log); err != nil || string(data) != "fixture inspect\nversion \n \n" {
		t.Fatalf("%q %v", data, err)
	}
}

// Literal wire bytes from the Rust example, including preserve_order and the
// portable declaration whose digest the independent archive verifier checks.
func TestColabArchiveCommands(t *testing.T) {
	bin := archivePeer(t, "colab-runtime-fixture")
	dir, err := filepath.EvalSymlinks(filepath.Dir(bin))
	if err != nil {
		t.Fatal(err)
	}
	const metadata = `{"path":"/index.html","sha256":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","length":1,"contentType":"text/html","csp":"default-src 'none'"}`
	manifest := `{"version":1,"files":[` + metadata + `]}`
	decl := `{"hosting":` + manifest + `}`
	hosted := strings.Replace(metadata, "/index.html", filepath.Join(dir, "dist-hosted/index.html"), 1)
	for args, want := range map[string]string{
		"skill":                     "Colab fixture skill",
		"--version":                 "colab 0.1.0-alpha.1",
		"hosting-bundle --json":     fmt.Sprintf(`{"version":1,"manifestDigest":"%x","files":[%s]}`, sha256.Sum256([]byte(manifest)), hosted),
		"deploy-declaration --json": fmt.Sprintf(`{"version":1,"declarationDigest":"%x","declaration":%q}`, sha256.Sum256([]byte(decl)), decl),
	} {
		cmd := exec.CommandContext(archiveContext(t), bin, strings.Fields(args)...)
		archiveEnv(t, cmd, t.TempDir())
		if out, err := clitest.CombinedOutput(cmd); err != nil || string(out) != want+"\n" {
			t.Fatalf("%s: %q %v, want %q", args, out, err, want)
		}
	}
	for _, test := range []struct{ args, env, why string }{
		{"--fixture-variant", "", "missing fixture variant"},
		{"--fixture-variant unknown skill", "", "unknown fixture variant"},
		{"serve", "", "unexpected fixture command"},
		{"serve --json", "TMT_COLAB_APP_DIR=", "ambient runtime overrides"},
		{"serve --json", "GITHUB_TOKEN=", "ambient runtime overrides"},
		{"--fixture-variant STARTUP_FAILURE serve --json", "", "COLAB_APP_UNAVAILABLE"},
	} {
		root := shortArchiveRoot(t)
		cmd := exec.CommandContext(archiveContext(t), bin, strings.Fields(test.args)...)
		archiveEnv(t, cmd, root)
		if test.env != "" {
			cmd.Env = append(cmd.Env, test.env)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := clitest.Output(cmd)
		if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), test.why) {
			t.Fatal(test.args, string(out), stderr.String(), err)
		}
	}
}

func shortArchiveRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "arch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

func TestColabArchiveWireAndFailureVariants(t *testing.T) {
	bin := archivePeer(t, "colab-runtime-fixture")
	const digest = "857325387e43cef19fed2b08e79f7034154570dd48ffa2ca0e11636002008455"
	const raw = "<!doctype html><script src=\"./assets/app.js\"></script><link href=\"./assets/app.css\" rel=\"stylesheet\">tiny embedded app\n"
	for _, variant := range []string{"valid", "LEAK_SOCKET", "REQUEST_BARRIER", "CORRUPT_ASSET", "MISSING_VERSIONED_ASSET", "PLACEHOLDER", "LEGACY_INDEX", "WRONG_DIGEST"} {
		t.Run(variant, func(t *testing.T) {
			root := shortArchiveRoot(t)
			socket := filepath.Join(root, "colab", "door.sock")
			cmd := exec.CommandContext(archiveContext(t), bin, "--fixture-variant", variant, "serve", "--json")
			archiveEnv(t, cmd, root)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err = clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			ready, err := bufio.NewReader(stdout).ReadString('\n')
			if err != nil || ready != fmt.Sprintf("{\"socket\":%q,\"state\":\"mounted\"}\n", socket) {
				t.Fatal(ready, err)
			}
			if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0600 || info.Mode()&os.ModeSocket == 0 {
				t.Fatal(info, err)
			}
			calls := 0
			check := func(route string, device bool, want string) {
				t.Helper()
				conn, err := net.DialTimeout("unix", socket, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				header := ""
				if device {
					header = "tmt-device-context: fixture\r\n"
				}
				if _, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\n%s\r\n", route, header); err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(io.LimitReader(conn, 8192))
				if err != nil || string(data) != want {
					t.Fatalf("%s = %q %v want %q", route, data, err, want)
				}
				calls++
			}
			wire := func(code int, mime, body string) string {
				return fmt.Sprintf("HTTP/1.1 %d Response\r\nContent-Type: %s; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", code, mime, len(body), body)
			}
			version := digest
			if variant == "WRONG_DIGEST" {
				version = strings.Repeat("0", 64)
			}
			index := strings.ReplaceAll(raw, "./assets/", "./assets/"+version+"/")
			if variant == "PLACEHOLDER" {
				index = "<html>build the app</html>"
			} else if variant == "LEGACY_INDEX" {
				index = raw
			}
			check("/", true, wire(200, "text/html", index))
			if variant == "valid" {
				check("/", false, wire(403, "text/plain", "DENIED"))
				check("/missing", true, wire(404, "text/plain", "NOT FOUND"))
				check("/index.html", true, wire(200, "text/html", index))
				check("/reader.html", true, wire(200, "text/html", "<!doctype html>tiny reader\n"))
				check("/renderer.html", true, wire(200, "text/html", "<!doctype html>tiny renderer\n"))
				check("/mockup-renderer.html", true, wire(200, "text/html", "<!doctype html>tiny mockup renderer\n"))
				check("/THIRD-PARTY-NOTICES.txt", true, wire(200, "text/plain", "Tiny app attribution\n"))
				check("/assets/colab-module.js", true, "HTTP/1.1 307 Response\r\nLocation: ./"+version+"/colab-module.js\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				check("/assets/"+version+"/colab-module.js", true, wire(200, "text/javascript", "export const fixture = true;\n"))
			}
			js := "console.log('embedded fixture');\n"
			check("/assets/"+version+"/app.js", true, wire(200, "text/javascript", js))
			if variant == "CORRUPT_ASSET" {
				js = "changed byte\n"
			}
			check("/assets/app.js", true, wire(200, "text/javascript", js))
			css := wire(200, "text/css", "body { color: blue; }\n")
			check("/assets/app.css", true, css)
			if variant == "MISSING_VERSIONED_ASSET" {
				css = wire(404, "text/plain", "NOT FOUND")
			}
			check("/assets/"+version+"/app.css", true, css)
			if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			if err = cmd.Wait(); err != nil {
				t.Fatal(err, stderr.String())
			}
			want := ""
			if variant == "REQUEST_BARRIER" {
				want = strings.Repeat("COLAB_FIXTURE_REQUEST_ACCEPTED\n", calls)
			}
			if stderr.String() != want {
				t.Fatal(stderr.String())
			}
			_, err = os.Lstat(socket)
			if variant == "LEAK_SOCKET" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("socket not removed", err)
			}
		})
	}
}
