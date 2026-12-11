package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type loadedThread struct {
	id, cwd string
}

type fixtureState struct {
	mu     sync.Mutex
	thread *loadedThread
}

func (s *fixtureState) current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.thread == nil {
		return ""
	}
	return s.thread.id
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params object          `json:"params"`
}

func serve(args []string) error {
	tokenPath, err := flag(args, "--ws-token-file")
	if err != nil {
		return err
	}
	token, err := os.ReadFile(tokenPath)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	fmt.Fprintln(os.Stderr, "listening on: ws://"+listener.Addr().String())
	event("server-started")

	state := &fixtureState{}
	if _, enabled := os.LookupEnv("MOCK_DIGEST_HOOKS"); enabled {
		go digestSteps(args, state.current)
	}
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != "Bearer "+string(token) {
				http.Error(writer, "unauthorized", http.StatusUnauthorized)
				return
			}
			socket, err := websocket.Accept(writer, req, nil)
			if err != nil {
				return
			}
			defer socket.CloseNow()
			if err := state.connection(req.Context(), socket); err != nil {
				fmt.Fprintln(os.Stderr, "fixture connection:", err)
			}
		}),
	}
	return server.Serve(listener)
}

func (s *fixtureState) connection(ctx context.Context, socket *websocket.Conn) error {
	// All requests are fixture-owned and carry a JSON-RPC correlation ID.
	socket.SetReadLimit(1 << 20)
	for {
		operation, cancel := context.WithTimeout(ctx, 90*time.Second)
		var req request
		err := wsjson.Read(operation, socket, &req)
		if err == nil {
			err = s.respond(operation, socket, req)
		}
		cancel()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || websocket.CloseStatus(err) != -1 {
				return nil
			}
			return err
		}
	}
}

func (s *fixtureState) respond(ctx context.Context, socket *websocket.Conn, req request) error {
	var result object
	switch req.Method {
	case "initialize":
		result = object{"userAgent": "codex_cli_rs/0.160.0"}
	case "initialized":
		return nil
	case "thread/start":
		cwd, _ := req.Params["cwd"].(string)
		realCWD, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			return err
		}
		thread := newID()
		s.mu.Lock()
		if s.thread != nil {
			s.mu.Unlock()
			return errors.New("only one thread per owned endpoint")
		}
		s.thread = &loadedThread{id: thread, cwd: realCWD}
		s.mu.Unlock()
		record(object{"event": "thread-start", "params": req.Params, "thread": thread})
		result = threadResult(thread, cwd)
	case "thread/loaded/list":
		threads := []string{}
		if id := s.current(); id != "" {
			threads = append(threads, id)
		}
		result = object{"data": threads}
	case "thread/read":
		s.mu.Lock()
		thread := s.thread
		s.mu.Unlock()
		if thread == nil || req.Params["threadId"] != thread.id {
			return errors.New("read does not match the loaded thread")
		}
		result = object{"thread": object{"id": thread.id, "cwd": thread.cwd, "ephemeral": false}}
	case "thread/resume":
		var failure object
		result, failure = s.resume(req.Params)
		if failure != nil {
			return wsjson.Write(ctx, socket, object{"id": req.ID, "error": failure})
		}
	case "thread/queue/add":
		return s.enqueue(ctx, socket, req)
	default:
		return fmt.Errorf("unexpected method %s", req.Method)
	}
	if err := wsjson.Write(ctx, socket, object{"id": req.ID, "result": result}); err != nil {
		return err
	}
	if model, eager := os.LookupEnv("MOCK_EAGER_HOOK_MODEL"); req.Method == "thread/start" && eager {
		return hook(s.current(), "startup", model)
	}
	return nil
}

func (s *fixtureState) resume(params object) (object, object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	requested, _ := params["threadId"].(string)
	if s.thread != nil {
		if s.thread.id != requested {
			panic("resume does not match the attached thread")
		}
		event("attached")
		return object{}, nil
	}
	record(object{"event": "thread-resume", "params": params, "thread": requested})
	switch os.Getenv("MOCK_RESUME_FAILURE") {
	case "refused":
		return nil, object{"code": -32603, "message": "fixture resume refused"}
	case "mismatch":
		requested = "33333333-3333-4333-8333-333333333333"
	}
	cwd, _ := params["cwd"].(string)
	s.thread = &loadedThread{id: requested, cwd: cwd}
	return threadResult(requested, cwd), nil
}

func threadResult(thread, cwd string) object {
	return object{"cwd": cwd, "thread": object{"id": thread}}
}

func (s *fixtureState) enqueue(ctx context.Context, socket *websocket.Conn, req request) error {
	id := s.current()
	if id == "" || req.Params["threadId"] != id {
		return errors.New("queue does not match the loaded thread")
	}
	input, _ := req.Params["input"].([]any)
	if len(input) == 0 {
		return errors.New("queue requires text input")
	}
	first, _ := input[0].(object)
	content, ok := first["text"].(string)
	if !ok {
		return errors.New("queue requires text input")
	}
	record(object{"event": "queue", "content": content, "id": req.ID})
	switch os.Getenv("MOCK_RECEIPT") {
	case "lost":
		_ = socket.CloseNow()
		return net.ErrClosed
	case "internal":
		return wsjson.Write(ctx, socket, object{"id": req.ID, "error": object{
			"code": -32603, "message": "internal failure after possible enqueue",
		}})
	case "archived":
		message := fmt.Sprintf("session %[1]s is archived. Run `codex unarchive %[1]s` to unarchive it first.", id)
		return wsjson.Write(ctx, socket, object{"id": req.ID, "error": object{"code": -32600, "message": message}})
	}
	submission := object{"id": newID(), "clientUserMessageId": req.Params["clientUserMessageId"], "input": input}
	if err := wsjson.Write(ctx, socket, object{"id": req.ID, "result": object{"queuedSubmission": submission}}); err != nil {
		return err
	}
	if model, enabled := os.LookupEnv("MOCK_HOOK_MODEL"); enabled {
		if err := hook(id, "resume", model); err != nil {
			return err
		}
	}
	if _, enabled := os.LookupEnv("MOCK_ACTIVITY_HOOKS"); enabled {
		if err := activity(id); err != nil {
			return err
		}
	}
	record(object{"event": "channel", "content": content})
	return nil
}

func newID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
