package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"

	"github.com/coder/websocket"
)

const threadID = "60000000-0000-4000-8000-000000000001"

// runCodexChannel supplies one fresh thread and one queued receipt frame for
// private CLI acceptance. The same executable handles foreground and app-server.
func runCodexChannel(dir, executable string) error {
	if !filepath.IsAbs(dir) || os.Getenv("CODEX_HOME") != filepath.Join(dir, "codex-home") ||
		!filepath.IsAbs(os.Getenv(flavor.EnvHome)) {
		return errors.New("fake Codex requires explicit private fixture and provider homes")
	}
	if slices.Equal(os.Args[1:], []string{"--version"}) {
		fmt.Println("codex-cli 0.160.0")
		return nil
	}
	if slices.Contains(os.Args[1:], "app-server") {
		tokenArg := slices.Index(os.Args, "--ws-token-file")
		if tokenArg < 0 || tokenArg+1 >= len(os.Args) {
			return errors.New("no private test capability path")
		}
		tokenPath := filepath.Clean(os.Args[tokenArg+1])
		root := filepath.Join(os.Getenv(flavor.EnvHome), "channels", "codex")
		if filepath.Dir(filepath.Dir(tokenPath)) != root || filepath.Base(tokenPath) != "capability" {
			return errors.New("capability must belong to the private channel generation")
		}
		info, err := os.Lstat(tokenPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() != 64 {
			return errors.New("invalid private fixture capability")
		}
		token, err := os.ReadFile(tokenPath)
		if err != nil {
			return err
		}
		if os.Getenv("TMT_GO_CODEX_SHARED_HOOK_FIXTURE") == "1" {
			go runSharedHookFixture(dir, executable)
		}
		return serve(dir, string(token))
	}
	if !privateReplyExecutable(executable) || !slices.Contains(os.Args, "--remote") || os.Getenv("TMT_CODEX_ENDPOINT_TOKEN") == "" {
		return errors.New("fresh channel foreground expected")
	}
	// The channel foreground itself (never a probe or the app-server) exits
	// at once, before its launch is admitted (exited-before-admission pair).
	if os.Getenv("TMT_GO_CODEX_FOREGROUND_EXIT") == "1" {
		os.Exit(0)
	}
	fmt.Println(composer)
	fmt.Println("← for agents · ? for shortcuts")
	if err := os.WriteFile(filepath.Join(dir, "foreground"), []byte("started"), 0600); err != nil {
		return err
	}
	frame, err := waitFile(filepath.Join(dir, "queued"))
	if err != nil {
		return err
	}
	if err := replyToFrame(executable, strings.NewReader(string(frame)+"\n\n"), os.Stdout, os.Stderr); err != nil {
		return err
	}
	_, err = waitFile(filepath.Join(dir, "exit"))
	return err
}

func waitFile(path string) ([]byte, error) {
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		b, err := os.ReadFile(path)
		if err == nil && len(b) > 0 {
			return b, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func serve(dir, token string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Fprintf(os.Stderr, "listening on: ws://%s\n", ln.Addr())
	s := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", 401)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(128 * 1024)
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     string
				Method string
				Params map[string]json.RawMessage
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			var result map[string]any
			switch req.Method {
			case "initialize":
				result = map[string]any{"userAgent": "codex_cli_rs/0.160.0 (fixture)"}
			case "initialized":
				continue
			case "thread/loaded/list":
				data := []string{}
				if _, err := os.Stat(filepath.Join(dir, "foreground")); err == nil {
					data = append(data, threadID)
				}
				result = map[string]any{"data": data}
			case "thread/read":
				if string(req.Params["threadId"]) != `"`+threadID+`"` {
					return
				}
				result = map[string]any{"thread": map[string]any{"id": threadID, "cwd": cwd, "ephemeral": false}}
			case "thread/queue/add":
				var input []map[string]string
				if string(req.Params["threadId"]) != `"`+threadID+`"` ||
					json.Unmarshal(req.Params["input"], &input) != nil || len(input) != 1 || input[0]["type"] != "text" {
					return
				}
				if err := publishQueue(dir, input[0]["text"]); err != nil {
					return
				}
				result = map[string]any{"queuedSubmission": map[string]any{"id": "fixture-queued", "clientUserMessageId": req.Params["clientUserMessageId"], "input": input}}
			default:
				return
			}
			out, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			if ws.Write(r.Context(), websocket.MessageText, out) != nil {
				return
			}
		}
	})}
	return s.Serve(ln)
}

// Publish the complete frame without permitting a second queue submission.
func publishQueue(dir, frame string) error {
	file, err := os.CreateTemp(dir, ".queued-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(frame)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), filepath.Join(dir, "queued"))
}
