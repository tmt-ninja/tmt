// Command colab-runtime-fixture is the tiny Colab archive peer for the
// public-install and upgrade proof scripts. It has no product asset dependency.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
)

// Frozen portable bytes and digests from tmt-test-support's colab-runtime-fixture.
// Keep these independent of both the real product and the verifier.
const (
	index        = "<!doctype html><script src=\"./assets/app.js\"></script><link href=\"./assets/app.css\" rel=\"stylesheet\">tiny embedded app\n"
	assetVersion = "857325387e43cef19fed2b08e79f7034154570dd48ffa2ca0e11636002008455"
	sha          = "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"
	declaration  = `{"hosting":{"version":1,"files":[{"path":"/index.html","sha256":"` + sha + `","length":1,"contentType":"text/html","csp":"default-src 'none'"}]}}`
)

// serde_json preserves insertion order in the original example.
type hostedFile struct {
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	Length      int    `json:"length"`
	ContentType string `json:"contentType"`
	CSP         string `json:"csp"`
}

type bundle struct {
	Version int          `json:"version"`
	Digest  string       `json:"manifestDigest"`
	Files   []hostedFile `json:"files"`
}

type deployment struct {
	Version     int    `json:"version"`
	Digest      string `json:"declarationDigest"`
	Declaration string `json:"declaration"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	variant := "valid"
	if len(args) > 0 && args[0] == "--fixture-variant" {
		if len(args) < 2 {
			return errors.New("missing fixture variant")
		}
		variant, args = args[1], args[2:]
	}
	switch variant {
	case "valid", "PLACEHOLDER", "CORRUPT_ASSET", "STARTUP_FAILURE", "LEAK_SOCKET", "REQUEST_BARRIER", "LEGACY_INDEX", "WRONG_DIGEST", "MISSING_VERSIONED_ASSET":
	default:
		return errors.New("unknown fixture variant")
	}
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	switch {
	case slices.Equal(args, []string{"skill"}):
		_, err := fmt.Println("Colab fixture skill")
		return err
	case slices.Equal(args, []string{"--version"}):
		_, err := fmt.Println("colab 0.1.0-alpha.1")
		return err
	case slices.Equal(args, []string{"hosting-bundle", "--json"}):
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		exe, err = filepath.EvalSymlinks(exe)
		if err != nil {
			return err
		}
		file := hostedFile{filepath.Join(filepath.Dir(exe), "dist-hosted/index.html"), sha, 1, "text/html", "default-src 'none'"}
		return out.Encode(bundle{1, "773117f410fc293b6dcef1129e1c23f68fb873b1fc4e0cea2571a6649a24f730", []hostedFile{file}})
	case slices.Equal(args, []string{"deploy-declaration", "--json"}):
		return out.Encode(deployment{1, "d943d71bc09b4e554b1b34e0a787373cd01640489f6ae26ea90586ef4498aa3b", declaration})
	case slices.Equal(args, []string{"serve", "--json"}):
		return serve(variant)
	default:
		return errors.New("unexpected fixture command")
	}
}

func serve(variant string) error {
	for _, key := range []string{"TMT_COLAB_APP_DIR", "GITHUB_TOKEN"} {
		if _, set := os.LookupEnv(key); set {
			return errors.New("ambient runtime overrides")
		}
	}
	home, ok := os.LookupEnv("TMT_HOME")
	if !ok {
		return errors.New("missing state")
	}
	if _, ok := os.LookupEnv("TMT_EXECUTABLE"); !ok {
		return errors.New("missing core selector")
	}
	dir := filepath.Join(home, "colab")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	socket := filepath.Join(dir, "door.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	listener.SetUnlinkOnClose(variant != "LEAK_SOCKET" && variant != "STARTUP_FAILURE")
	defer listener.Close()
	if err = os.Chmod(socket, 0600); err != nil {
		return err
	}
	ctx, stop := interrupt.NotifyTermination(context.Background())
	defer stop()
	if variant == "STARTUP_FAILURE" {
		fmt.Fprintln(os.Stderr, "COLAB_APP_UNAVAILABLE")
		os.Exit(1)
	}
	if err = json.NewEncoder(os.Stdout).Encode(map[string]string{"socket": socket, "state": "mounted"}); err != nil {
		return err
	}
	cancel := context.AfterFunc(ctx, func() { listener.Close() })
	defer cancel()
	for ctx.Err() == nil {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
				break
			}
			return err
		}
		err = respond(conn, variant)
		conn.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func respond(conn net.Conn, variant string) error {
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if variant == "REQUEST_BARRIER" {
		fmt.Fprintln(os.Stderr, "COLAB_FIXTURE_REQUEST_ACCEPTED")
	}
	var request strings.Builder
	var buf [1024]byte
	for request.Len() < 8192 && !strings.Contains(request.String(), "\r\n\r\n") {
		n, err := conn.Read(buf[:])
		request.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	route := ""
	if fields := strings.Fields(request.String()); len(fields) > 1 {
		route = fields[1]
	}
	version := assetVersion
	if variant == "WRONG_DIGEST" {
		version = strings.Repeat("0", 64)
	}
	if !strings.Contains(request.String(), "tmt-device-context:") {
		return response(conn, 403, "text/plain", "DENIED")
	}
	if route == "/assets/colab-module.js" {
		_, err := fmt.Fprintf(conn, "HTTP/1.1 307 Response\r\nLocation: ./%s/colab-module.js\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", version)
		return err
	}
	switch strings.TrimPrefix(route, "/assets/"+version+"/") {
	case "/", "/index.html":
		body := strings.ReplaceAll(index, `"./assets/`, `"./assets/`+version+"/")
		if variant == "PLACEHOLDER" {
			body = "<html>build the app</html>"
		} else if variant == "LEGACY_INDEX" {
			body = index
		}
		return response(conn, 200, "text/html", body)
	case "/renderer.html":
		return response(conn, 200, "text/html", "<!doctype html>tiny renderer\n")
	case "/mockup-renderer.html":
		return response(conn, 200, "text/html", "<!doctype html>tiny mockup renderer\n")
	case "/reader.html":
		return response(conn, 200, "text/html", "<!doctype html>tiny reader\n")
	case "/assets/app.js", "app.js":
		if route == "/assets/app.js" && variant == "CORRUPT_ASSET" {
			return response(conn, 200, "text/javascript", "changed byte\n")
		}
		return response(conn, 200, "text/javascript", "console.log('embedded fixture');\n")
	case "/assets/app.css", "app.css":
		if route != "/assets/app.css" && variant == "MISSING_VERSIONED_ASSET" {
			break
		}
		return response(conn, 200, "text/css", "body { color: blue; }\n")
	case "colab-module.js":
		return response(conn, 200, "text/javascript", "export const fixture = true;\n")
	case "/THIRD-PARTY-NOTICES.txt":
		return response(conn, 200, "text/plain", "Tiny app attribution\n")
	}
	return response(conn, 404, "text/plain", "NOT FOUND")
}

func response(out io.Writer, status int, mime, body string) error {
	_, err := fmt.Fprintf(out, "HTTP/1.1 %d Response\r\nContent-Type: %s; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, mime, len(body), body)
	return err
}
