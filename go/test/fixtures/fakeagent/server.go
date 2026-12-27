package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

// serve is `codex app-server` with one client on its pipes: the same turns
// and hooks as with a screen. A "please ask" prompt waits for the answer to a
// command, and "please run" starts one that goes on. The mode untrusted has no trust for any folder, and refuse opens no
// conversation.
func (a *agent) serve(args []string) error {
	a.model = "gpt-6.3-astra"
	a.arguments(args)
	terminated, release := interrupt.NotifyTermination(context.Background())
	defer release()
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		input := bufio.NewScanner(os.Stdin)
		input.Buffer(nil, 4<<20)
		for input.Scan() {
			lines <- append([]byte(nil), input.Bytes()...)
		}
	}()
	say := func(value map[string]any) {
		line, _ := json.Marshal(value)
		fmt.Println(string(line))
	}
	turns, turn, asked := 0, "", ""
	var queued string
	note := func(method string, params map[string]any) {
		params["threadId"], params["turnId"] = a.session, turn
		say(map[string]any{"method": method, "params": params})
	}
	finish := func(text string) error {
		if err := a.turn(text); err != nil {
			return err
		}
		note("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "text-" + turn, "text": "done"}})
		note("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": "completed"}})
		turn = ""
		return nil
	}
	for {
		var line []byte
		var open bool
		select {
		case <-terminated.Done():
			return a.leaveServer()
		case line, open = <-lines:
			if !open {
				return a.leaveServer()
			}
		}
		var message struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Cwd, ThreadID, ApprovalsReviewer string
				Input                            []struct{ Text string }
			}
			Result json.RawMessage
		}
		if err := json.Unmarshal(line, &message); err != nil {
			return err
		}
		reply := func(result any) { say(map[string]any{"id": message.ID, "result": result}) }
		switch message.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "fake/0.180.0"})
		case "config/read":
			projects := map[string]any{message.Params.Cwd: map[string]string{"trust_level": "trusted"}}
			if a.is("untrusted") {
				projects = nil
			}
			config := map[string]any{"projects": projects, "sandbox_mode": "read-only", "approval_policy": "on-request"}
			if a.is("automatic") {
				config["approvals_reviewer"] = "guardian_subagent"
			}
			reply(map[string]any{"config": config, "layers": []any{map[string]any{"name": map[string]string{"type": "user"}, "config": config}}})
		case "thread/start", "thread/resume":
			if a.is("refuse") {
				say(map[string]any{"id": message.ID, "error": map[string]any{"code": -32600, "message": "the test refuses it"}})
				continue
			}
			if a.session, a.resumed = message.Params.ThreadID, message.Params.ThreadID != ""; !a.resumed {
				a.session = newID()
			}
			if err := a.log("start", "headless"); err != nil {
				return err
			}
			if err := a.append("named.jsonl", string(line)+"\n"); err != nil {
				return err
			}
			if err := a.remember(); err != nil {
				return err
			}
			reply(map[string]any{"thread": map[string]string{"id": a.session}, "approvalsReviewer": message.Params.ApprovalsReviewer})
		case "thread/queue/add":
			queued = message.Params.Input[0].Text
			reply(map[string]string{})
		case "turn/interrupt":
			if err := a.log("interrupt", turn); err != nil {
				return err
			}
			reply(map[string]string{})
			if turn != "" {
				note("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": "interrupted"}})
				turn, asked = "", ""
			}
			if queued == "" {
				continue
			}
			fallthrough
		case "turn/start":
			turns++
			turn = fmt.Sprint("turn-", turns)
			text := queued
			queued = ""
			if message.Method == "turn/start" {
				text = message.Params.Input[0].Text
				reply(map[string]any{"turn": map[string]string{"id": turn}})
			}
			note("turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
			if strings.Contains(text, "please ask") {
				asked = "71"
				say(map[string]any{"id": 71, "method": "item/commandExecution/requestApproval", "params": map[string]any{
					"threadId": a.session, "turnId": turn, "itemId": "item-1", "command": "touch x", "cwd": "/work", "reason": "May I?"}})
				continue
			}
			if strings.Contains(text, "please run") {
				// Codex gives each command a process group of its own.
				command := exec.Command("/bin/sleep", "300")
				process.OwnProcessGroup(command)
				if err := command.Start(); err != nil {
					return err
				}
				if err := a.log("command", fmt.Sprint(command.Process.Pid, os.Getppid())); err != nil {
					return err
				}
				continue
			}
			if err := finish(text); err != nil {
				return err
			}
		case "":
			if asked == "" || string(message.ID) != asked {
				continue
			}
			asked = ""
			if err := a.log("answer", string(message.Result)); err != nil {
				return err
			}
			if err := finish("ask"); err != nil {
				return err
			}
		}
	}
}

// leaveServer: one that only told its settings had no session to end.
func (a *agent) leaveServer() error {
	if a.session == "" {
		return nil
	}
	if !a.began {
		return a.log("end", "")
	}
	return a.end()
}
