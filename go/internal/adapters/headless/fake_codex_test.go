//go:build darwin || linux

package headless

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const fakeCodexEnv = "TMT_TEST_FAKE_CODEX"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeCodexEnv); dir != "" {
		fakeCodex(dir)
		return
	}
	os.Exit(clitest.RunGuarded(m, false))
}

// fakeCodex speaks the part of Codex 0.180.0's app-server protocol that the
// adapter uses, in the shapes that the real one showed. What it is told
// decides what its turn does. dir has config.json, its settings, and
// takes received.jsonl, everything it read.
func fakeCodex(dir string) {
	received, _ := os.OpenFile(dir+"/received.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	say := func(value any) {
		line, _ := json.Marshal(value)
		fmt.Println(string(line))
	}
	note := func(method string, params map[string]any) {
		params["threadId"] = "thread-1"
		say(map[string]any{"method": method, "params": params})
	}
	turns := 0
	turn, asked, exits := "", "", false
	end := func(status string) {
		over := turn
		turn = ""
		note("turn/completed", map[string]any{"turn": map[string]any{"id": over, "status": status}})
	}
	item := func(method string, fields map[string]any) {
		note(method, map[string]any{"turnId": turn, "item": fields})
	}
	command := map[string]any{"type": "commandExecution", "id": "item-1", "command": "/bin/zsh -lc 'touch x'", "status": "inProgress"}
	files := map[string]any{"type": "fileChange", "id": "item-2", "status": "inProgress",
		"changes": []any{map[string]any{"path": "/work/note.txt", "kind": map[string]string{"type": "add"}, "diff": "hello\n"}}}
	ask := func(id int, method string, params map[string]any) {
		if params["threadId"] == nil {
			params["threadId"] = "thread-1"
		}
		params["turnId"] = turn
		asked = fmt.Sprint(id)
		say(map[string]any{"id": id, "method": method, "params": params})
	}
	var sleeping *exec.Cmd
	begin := func(text string) string {
		turns++
		turn = fmt.Sprint("turn-", turns)
		began := turn
		note("turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
		item("item/completed", map[string]any{"type": "userMessage", "id": "said", "content": []any{map[string]any{"type": "text", "text": text}}})
		switch word, rest, _ := strings.Cut(text, " "); word {
		case "notify":
			var event struct {
				Method string
				Params map[string]any
			}
			if err := json.Unmarshal([]byte(rest), &event); err != nil {
				panic(err)
			}
			note(event.Method, event.Params)
		case "plan":
			item("item/completed", map[string]any{"type": "plan", "id": "plan", "text": "Review it"})
			end("completed")
		case "running":
			item("item/started", map[string]any{"type": "commandExecution", "id": "job", "command": rest})
		case "url":
			ask(13, "mcpServer/elicitation/request", map[string]any{"serverName": "trial", "mode": "url", "url": "https://example.invalid"})
		case "say":
			note("item/agentMessage/delta", map[string]any{"itemId": "text-1", "delta": rest[:1]})
			item("item/completed", map[string]any{"type": "agentMessage", "id": "text-1", "phase": "final_answer", "text": rest})
			end("completed")
		case "review":
			note("item/autoApprovalReview/completed", map[string]any{"turnId": turn, "reviewId": "r", "review": map[string]string{"status": rest}})
			fallthrough
		case "command":
			item("item/started", command)
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "/bin/zsh -lc 'touch x'",
				"cwd": "/work", "reason": "May I?"})
		case "files":
			item("item/started", files)
			ask(8, "item/fileChange/requestApproval", map[string]any{"itemId": "item-2"})
		case "question":
			ask(0, "item/tool/requestUserInput", map[string]any{"itemId": "item-3", "questions": []any{
				map[string]any{"id": "color", "header": "Color", "question": "Which?", "isOther": true,
					"options": []any{map[string]string{"label": "Red"}, map[string]string{"label": "Green"}}}}})
		case "form":
			ask(9, "mcpServer/elicitation/request", map[string]any{"serverName": "trial", "mode": "form", "message": "Fill in",
				"requestedSchema": map[string]any{"type": "object", "required": []string{"count"}, "properties": map[string]any{
					"count": map[string]string{"type": "integer"}, "size": map[string]any{"type": "string", "enum": []string{"small", "big"}}}}})
		case "tool":
			ask(10, "mcpServer/elicitation/request", map[string]any{"serverName": "trial", "mode": "form", "message": "Allow it?",
				"_meta": map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_name": "write_note", "tool_params": map[string]string{"text": "hi"}}})
		case "nowhere", "typed":
			ask(12, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "ls",
				"kind": map[string]any{"typed": "writeStdin"}[word], "cwd": map[string]any{"typed": "/work"}[word]})
		case "helper":
			ask(12, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "ls", "cwd": "/work", "threadId": "thread-2"})
		case "patch":
			change := map[string]any{"path": "/work/a", "kind": map[string]any{"type": "update", "move_path": "/work/b"}, "diff": rest}
			if rest == "" {
				delete(change, "diff")
			}
			if rest == "large" {
				change["diff"] = strings.Repeat("x", questionBytes+1)
			}
			item("item/started", map[string]any{"type": "fileChange", "id": "item-4", "changes": []any{change}})
			ask(12, "item/fileChange/requestApproval", map[string]any{"itemId": "item-4"})
		case "wider":
			ask(12, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "ls", "cwd": "/work",
				"additionalPermissions":  map[string]any{"network": map[string]bool{"enabled": true}},
				"networkApprovalContext": map[string]string{"host": "example.com", "protocol": "https"}})
		case "twice":
			// The same ID again, with no word that the first one is over.
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "one", "cwd": "/work"})
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "two", "cwd": "/work"})
		case "quiet":
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "quiet", "cwd": "/work"})
			asked = "" // It never says that the answer came.
		case "vague":
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "ls", "cwd": "/work"})
			note("turn/completed", map[string]any{})
			note("turn/completed", map[string]any{"turn": map[string]any{"id": "another", "status": "completed"}})
		case "exits":
			ask(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "item-1", "command": "exit", "cwd": "/work"})
			asked = ""
			exits = true
		case "flood":
			for range 3 * eventQueue {
				note("item/agentMessage/delta", map[string]any{"itemId": "text-1", "delta": "x"})
			}
		case "broken":
			fmt.Println(`{"method":"turn/completed","params":{"turn":`)
		case "wordy":
			fmt.Println("a library's own word")
			end("completed")
		case "deaf":
			_, _ = os.Stdin.Read(make([]byte, 1))
			time.Sleep(time.Hour)
		case "odd":
			ask(11, "account/chatgptAuthTokens/refresh", map[string]any{})
		case "finish-sleep":
			if sleeping != nil {
				_ = sleeping.Process.Kill()
				_ = sleeping.Wait()
				sleeping = nil
			}
			end("completed")
		case "run":
			// As Codex does: a group of its own, so it outlives this process.
			child := exec.Command("/bin/sleep", "300")
			sys.OwnProcessGroup(child)
			_ = child.Start()
			sleeping = child
			_ = os.WriteFile(dir+"/pid.new", fmt.Append(nil, child.Process.Pid), 0600)
			_ = os.Rename(dir+"/pid.new", dir+"/pid")
			item("item/started", command)
		}
		return began
	}
	lines := bufio.NewScanner(os.Stdin)
	lines.Buffer(nil, 4<<20)
	for lines.Scan() {
		_, _ = received.Write(append(lines.Bytes(), '\n'))
		var message struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ThreadID, ExpectedTurnID, ApprovalsReviewer string
				Input                                       []struct{ Text string }
			}
			Result json.RawMessage
			Error  json.RawMessage
		}
		_ = json.Unmarshal(lines.Bytes(), &message)
		reply := func(result any) { say(map[string]any{"id": message.ID, "result": result}) }
		switch message.Method {
		case "initialize", "initialized":
			if message.ID != nil {
				version := "0.180.0"
				if body, err := os.ReadFile(dir + "/version"); err == nil {
					version = string(body)
				}
				reply(map[string]string{"userAgent": "fake/" + version + " (system)"})
			}
		case "config/read":
			settings, _ := os.ReadFile(dir + "/config.json")
			var layered struct {
				Layers json.RawMessage `json:"layers"`
			}
			_ = json.Unmarshal(settings, &layered)
			if layered.Layers == nil {
				layered.Layers = fmt.Appendf(nil, `[{"name":{"type":"user"},"config":%s}]`, settings)
			}
			reply(map[string]any{"config": json.RawMessage(settings), "layers": layered.Layers})
		case "thread/start", "thread/resume":
			id := message.Params.ThreadID
			if message.Method == "thread/start" {
				id = "thread-1"
			}
			answer := map[string]any{"thread": map[string]string{"id": id}}
			reviewer := message.Params.ApprovalsReviewer
			if forced, err := os.ReadFile(dir + "/reviewer"); err == nil {
				reviewer = string(forced)
			}
			if reviewer != "" {
				answer["approvalsReviewer"] = reviewer
			}
			reply(answer)
		case "turn/start":
			text := message.Params.Input[0].Text
			if text == "silence" {
				time.Sleep(time.Hour)
			}
			began := begin(text)
			reply(map[string]any{"turn": map[string]string{"id": began}})
		case "turn/steer":
			if message.Params.ExpectedTurnID != turn || message.Params.Input[0].Text == "late" {
				if turn != "" {
					end("completed")
				}
				say(map[string]any{"id": message.ID, "error": map[string]any{"code": -32600, "message": "no active turn to steer"}})
				continue
			}
			reply(map[string]string{"turnId": turn})
		case "thread/queue/add":
			reply(map[string]string{})
		case "turn/interrupt":
			reply(map[string]string{})
			if turn != "" {
				end("interrupted")
			}
		case "":
			if exits {
				return
			}
			if asked != "" && string(message.ID) == asked {
				asked = ""
				note("serverRequest/resolved", map[string]any{"requestId": message.ID})
				item("item/completed", command)
				end("completed")
			}
		}
	}
}
