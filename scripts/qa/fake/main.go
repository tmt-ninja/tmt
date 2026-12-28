// Command fake stands in for a provider in a private QA world. Installed as
// "claude", "codex", "agy" or "pi" it reports its session through the real TMT hooks and
// answers each line; under any other name it only records its input.
//
// Its records are the truth that a case compares with, never the screen:
//
//	$HOME/agents/<pid>      provider, session and how it started
//	$HOME/input/<pid>       every byte it received
//	$HOME/turns.jsonl       one line per message, with the session
//	$HOME/hooks.jsonl       what TMT answered to each hook; a provider reads it as context
//
// Lines it understands: /exit, /quit, /crash, /half-clear, "/busy SECONDS" and
// "sh:COMMAND". A line with [[lost]] reaches no turn, as behind a dialog of the provider, and one with
// [[report]] is followed by the prompt Claude gives itself when a background command ends. Ctrl-Z suspends it and Ctrl-C ends it. $HOME/suspend holds
// "itself" or "group" to stop the process or its group; without it, see suspend.
// The file $HOME/slowend says how long it needs to end, for example 2s;
// with "hold" it ends when $HOME/letend exists, or after 30 s.
// The file $HOME/steps says how many steps each turn of Claude or Codex has; its transcript tells them.
// With the file $HOME/joins a message that comes during such a turn joins it after the next step, as in both.
// Esc ends such a turn as Claude does: a line in the transcript, and no Stop hook.
// With the file $HOME/quiet it ends a turn without words when the text has the word in that file.
// The file $HOME/report has words between | in its first line and a text below: a turn whose text has one of them ends with that text.
// With the file $HOME/pastemarks it reports a pasted text of several lines as Claude Code does 2.1.358:
// between marks of its own. The record in turns.jsonl stays as it was pasted.
// "codex app-server" is Codex without a screen: a message with "ask:" and one of command, files, long, choose
// waits for the answer, which $HOME/answers.jsonl keeps; "ask:work" and "ask:run" work until they are interrupted,
// and "ask:limit", "ask:signedout", "ask:unknown", "ask:die" and "ask:crash" end or stop as those words say.
// With "ask:play" it sends the rows of $HOME/play.json: each has a method with params, an id when it is a request,
// or the end of the turn as "end" with "words" or "error". Its turn also ends when every request is answered.
// The file $HOME/oldserver holds the version that it says instead of 0.180.0.
// "ask:reviewed" waits while Codex reviews an action itself, "ask:denied" goes on after it refused one, and
// "ask:silent" ends without a word after that. The file $HOME/automatic sets that reviewer in its configuration.
// The file $HOME/noserver makes it refuse every conversation, and $HOME/untrusted trust no folder.
// The file $HOME/answer holds the last words of its turns; empty, a turn ends without an answer.
// While the file $HOME/loading exists it has started but does not read its terminal yet, as a provider that still
// loads. With "drop" in it, it then drops what was typed before, as Codex does.
// The file $HOME/flood makes it print numbered lines without a pause.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type agent struct {
	name, home, session, transcript, cwd, fault string
	provider                                    bool
	turn                                        int
	escape                                      atomic.Bool
}

// Claude names the folder of a project by its path, with a dash for all but letters and digits.
var notInAName = regexp.MustCompile("[^a-zA-Z0-9]")

func (a *agent) hook(event string, more map[string]any) {
	if _, err := os.Stat(filepath.Join(a.home, "nohooks")); err == nil && len(os.Args) > 1 && slices.Contains(os.Args[1:], "app-server") {
		return
	}
	if !a.provider {
		return
	}
	body := map[string]any{"hook_event_name": event, "session_id": a.session, "transcript_path": a.transcript, "cwd": a.cwd, "model": "fake"}
	for key, value := range more {
		body[key] = value
	}
	if a.name == "agy" || a.name == "pi" {
		if body = a.own(event, body); body == nil {
			return
		}
	}
	in, _ := json.Marshal(body)
	hook := exec.Command("tmt", "__hook", a.name)
	hook.Stdin = bytes.NewReader(in)
	hook.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()))
	out, err := hook.CombinedOutput()
	row := map[string]any{"at": time.Now().UnixMilli(), "event": event, "session": a.session, "output": string(out)}
	if err != nil {
		row["error"] = err.Error()
	}
	a.record("hooks.jsonl", row)
}

// own says the same in the words of agy (its hooks.md) and of the bridge that TMT gives to Pi.
func (a *agent) own(event string, said map[string]any) map[string]any {
	if a.name == "pi" {
		body := map[string]any{"session_id": a.session, "session_file": a.transcript, "model": "fake", "idle": event != "UserPromptSubmit"}
		switch event {
		case "SessionStart":
			body["event"], body["reason"], body["startup_ready"] = "session_start", said["source"], said["source"] == "startup"
		case "UserPromptSubmit":
			body["event"], body["prompt"] = "before_agent_start", said["prompt"]
		case "Stop":
			body["event"], body["aborted"], body["final_text"] = "agent_settled", false, said["last_assistant_message"]
		case "SessionEnd":
			body["event"] = "session_shutdown"
		}
		return body
	}
	body := map[string]any{"conversationId": a.session, "transcriptPath": a.transcript, "modelName": "fake", "hookEventName": event}
	switch event {
	case "UserPromptSubmit":
		body["hookEventName"], body["invocationNum"], body["initialNumSteps"], body["lastUserInput"] = "PreInvocation", 0, a.turn, said["prompt"]
	case "Stop":
		body["executionNum"], body["terminationReason"], body["fullyIdle"], body["finalModelOutput"] = 1, "NO_TOOL_CALL", true, said["last_assistant_message"]
	case "SessionEnd":
		return nil // agy has no such event.
	}
	return body
}

func (a *agent) record(file string, row map[string]any) {
	line, _ := json.Marshal(row)
	if f, err := os.OpenFile(filepath.Join(a.home, file), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		f.Write(append(line, '\n'))
		f.Close()
	}
}

func say(format string, values ...any) { fmt.Printf(format+"\r\n", values...) }

func stty(args ...string) string {
	c := exec.Command("stty", args...)
	c.Stdin = os.Stdin
	out, _ := c.Output()
	return strings.TrimSpace(string(out))
}

func main() {
	a := &agent{name: filepath.Base(os.Args[0]), home: os.Getenv("HOME")}
	a.provider = a.name == "claude" || a.name == "codex" || a.name == "agy" || a.name == "pi"
	args := os.Args[1:]
	if a.provider && len(args) > 0 && (args[0] == "--version" || args[0] == "-V") {
		fmt.Println(map[string]string{"claude": "2.1.0 (Claude Code)", "codex": "codex-cli 0.150.0", "agy": "1.6.4", "pi": "1.10.0"}[a.name])
		return
	}
	fault, _ := os.ReadFile(filepath.Join(a.home, "fault")) // A deliberate mistake that a case has to catch.
	a.fault = strings.TrimSpace(string(fault))
	id := make([]byte, 16)
	rand.Read(id)
	id[6], id[8] = id[6]&15|64, id[8]&63|128
	a.session = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	source, resume := "startup", false
	for i, arg := range args {
		switch {
		case resume && uuid.MatchString(arg) && a.fault != "forgets":
			a.session, source, resume = arg, "resume", false
		case arg == "--resume" || arg == "resume" || arg == "--conversation" || arg == "--session":
			resume = true
		case arg == "--session-id" && i+1 < len(args):
			a.session = args[i+1]
		}
	}
	a.cwd, _ = os.Getwd()
	for _, dir := range []string{"agents", "input"} {
		os.MkdirAll(filepath.Join(a.home, dir), 0o700)
	}
	pid := strconv.Itoa(os.Getpid())
	record, _ := json.Marshal(map[string]any{"provider": a.name, "session": a.session, "source": source, "args": args})
	os.WriteFile(filepath.Join(a.home, "agents", pid), record, 0o600)
	if a.provider {
		dir := filepath.Join(a.home, ".claude/projects", notInAName.ReplaceAllString(a.cwd, "-"))
		a.transcript = filepath.Join(dir, a.session+".jsonl")
		if a.name == "codex" {
			dir = filepath.Join(a.home, ".codex/sessions/2026/01/01")
			a.transcript = filepath.Join(dir, "rollout-2026-01-01T00-00-00-"+a.session+".jsonl")
		} else if a.name == "pi" {
			dir = filepath.Join(a.home, ".pi/agent/sessions", notInAName.ReplaceAllString(a.cwd, "-"))
			a.transcript = filepath.Join(dir, "2026-01-01T00-00-00_"+a.session+".jsonl")
		} else if a.name == "claude" {
			os.Setenv("CLAUDECODE", "1")
			os.Setenv("CLAUDE_CODE_SESSION_ID", a.session)
			os.Setenv("CLAUDE_PID", pid)
		}
		if _, err := os.Stat(a.transcript); err != nil && source == "resume" {
			fmt.Println("No conversation found with session ID:", a.session) // As Claude Code answers.
			os.Exit(1)
		}
		os.MkdirAll(dir, 0o700)
		if f, err := os.OpenFile(a.transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			if a.name == "pi" {
				fmt.Fprintf(f, "{\"type\":\"session\",\"id\":%q}\n", a.session)
			} else {
				fmt.Fprintf(f, "{\"type\":\"user\",\"sessionId\":%q}\n", a.session)
			}
			f.Close()
		}
	}
	input, _ := os.OpenFile(filepath.Join(a.home, "input", pid), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)

	if question, err := os.ReadFile(filepath.Join(a.home, "signin")); err == nil && a.provider { // It never started a conversation, so no hook runs.
		if string(question) == "trust" {
			say("Do you trust the files in this folder? 1. Yes, proceed  2. No, exit") // As Claude Code asks in a new folder.
		} else {
			say("Select login method: 1. Subscription  2. API key   (sign in first)")
		}
		os.Remove(a.transcript)
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if a.name == "codex" && strings.Contains(" "+strings.Join(args, " ")+" ", " app-server ") {
		a.serve()
		return
	}
	saved := stty("-g")
	drop := false
	for {
		text, err := os.ReadFile(filepath.Join(a.home, "loading"))
		if err != nil {
			break
		}
		drop = strings.TrimSpace(string(text)) == "drop"
		time.Sleep(20 * time.Millisecond)
	}
	if drop {
		c := exec.Command("python3", "-c", "import termios; termios.tcflush(0, termios.TCIFLUSH)")
		c.Stdin = os.Stdin
		c.Run()
	}
	stty("raw", "-echo")
	leave := func(code int) {
		if text, err := os.ReadFile(filepath.Join(a.home, "slowend")); err == nil { // Before its report: TMT cannot know yet that it ends.
			wait, _ := time.ParseDuration(strings.TrimSpace(string(text)))
			time.Sleep(wait)
			for i := 0; i < 300 && strings.TrimSpace(string(text)) == "hold"; i++ {
				if _, err := os.Stat(filepath.Join(a.home, "letend")); err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		if a.provider {
			a.hook("SessionEnd", map[string]any{"reason": "prompt_input_exit"})
		}
		fmt.Print("\x1b[?2004l")
		stty(saved)
		os.Exit(code)
	}
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() { <-ended; leave(0) }()
	go flood(filepath.Join(a.home, "flood"))
	fmt.Print("\x1b[?2004h")
	if _, err := os.Stat(filepath.Join(a.home, "quietstart")); err != nil { // Codex reports its session only in a turn.
		a.hook("SessionStart", map[string]any{"source": source})
	}
	say("READY %s pid=%s %s session=%s", a.name, pid, source, a.session)

	// Like a real provider, it goes on reading while a turn runs and queues what arrives.
	lines := make(chan string, 1000)
	go a.turns(lines, leave)
	var line []byte
	buffer := make([]byte, 65536)
	paste := false
	for {
		n, err := os.Stdin.Read(buffer)
		if n > 0 {
			input.Write(buffer[:n])
			if n == 1 && buffer[0] == 0x1b && !paste {
				a.escape.Store(true)
				continue
			}
		}
		if err != nil {
			leave(0)
		}
		for _, c := range buffer[:n] {
			line = append(line, c)
			switch {
			case bytes.HasSuffix(line, []byte("\x1b[200~")):
				line, paste = line[:len(line)-6], true
			case bytes.HasSuffix(line, []byte("\x1b[201~")):
				line, paste = line[:len(line)-6], false
			case c == '\r' && !paste:
				lines <- string(line[:len(line)-1])
				line = nil
			case c == 3 && a.provider:
				leave(0)
			case c == 26 && a.provider:
				line = nil
				stty(saved)
				say("suspended")
				a.suspend()
				stty("raw", "-echo")
				say("BACK")
			}
		}
	}
}

// suspend waits for SIGCONT. Claude Code asks its group to stop and waits; in the
// built-in host the kernel drops that request, so the process is never "stopped".
func (a *agent) suspend() {
	how, _ := os.ReadFile(filepath.Join(a.home, "suspend"))
	switch strings.TrimSpace(string(how)) {
	case "itself":
		syscall.Kill(os.Getpid(), syscall.SIGSTOP)
	case "group":
		syscall.Kill(0, syscall.SIGSTOP)
	default:
		resumed := make(chan os.Signal, 1)
		signal.Notify(resumed, syscall.SIGCONT)
		syscall.Kill(0, syscall.SIGTSTP)
		<-resumed
		signal.Stop(resumed)
	}
}

func (a *agent) turns(lines <-chan string, leave func(int)) {
	for text := range lines {
		text = strings.Trim(text, "\x1b \t")
		if a.provider && (text == "/exit" || text == "/quit") { // TMT ends Codex with /quit.
			if _, err := os.Stat(filepath.Join(a.home, "stays")); err == nil { // An agent that asks or works first, and goes on.
				say("STAYS")
				time.Sleep(3 * time.Second)
				a.hook("UserPromptSubmit", map[string]any{"turn_id": "stays", "prompt": text})
				a.hook("Stop", map[string]any{"turn_id": "stays", "stop_hook_active": false, "last_assistant_message": "ok"})
				continue
			}
			leave(0)
		}
		if text == "/half-clear" { // The first half of /clear: the old conversation ended, the new one did not start yet.
			a.hook("SessionEnd", map[string]any{"reason": "clear"})
			continue
		}
		if text == "/crash" {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		if text == "" {
			continue
		}
		if command, ok := strings.CutPrefix(text, "sh:"); ok { // What an agent's own shell tool runs.
			out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput()
			say("%s %v", strings.ReplaceAll(string(out), "\n", "\r\n"), err)
			continue
		}
		if strings.Contains(text, "[[lost]]") {
			say("Unknown command: /something")
			continue
		}
		a.turn++
		id := fmt.Sprintf("turn-%d", a.turn)
		if a.fault == "loses" && a.turn%3 == 0 {
			continue
		}
		if a.fault == "doubles" && a.turn%3 == 0 {
			a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text})
		}
		a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text})
		a.hook("UserPromptSubmit", map[string]any{"turn_id": id, "prompt": a.reported(text)})
		if seconds, ok := strings.CutPrefix(text, "/busy "); ok {
			n, _ := strconv.Atoi(seconds)
			say("BUSY %d", n)
			time.Sleep(time.Duration(n) * time.Second)
		}
		if strings.Contains(text, "[[report]]") {
			time.Sleep(500 * time.Millisecond)
			a.hook("UserPromptSubmit", map[string]any{"turn_id": id, "prompt": "<task-notification>\n<status>completed</status>\n</task-notification>"})
			time.Sleep(500 * time.Millisecond)
		}
		if !a.steps(text, id, lines) {
			say("Interrupted")
			continue
		}
		say("GOT[%.300s]", strings.ReplaceAll(text, "\n", "|"))
		a.hook("Stop", map[string]any{"turn_id": id, "stop_hook_active": false, "last_assistant_message": a.lastWords(text)})
	}
}

// steps writes what a working agent writes to its transcript: the prompt, then words and a tool for each step.
func (a *agent) steps(prompt, turn string, lines <-chan string) bool {
	text, _ := os.ReadFile(filepath.Join(a.home, "steps"))
	count, _ := strconv.Atoi(strings.TrimSpace(string(text)))
	if !a.provider || count == 0 {
		return true
	}
	a.escape.Store(false)
	if a.name == "codex" {
		a.codexSteps(count, turn, lines)
		return true
	}
	write := func(kind string, content any) {
		row, _ := json.Marshal(map[string]any{"type": kind, "sessionId": a.session, "uuid": fmt.Sprintf("%s-%d", a.session, time.Now().UnixNano()),
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": kind, "content": content}})
		if f, err := os.OpenFile(a.transcript, os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(row, '\n'))
			f.Close()
		}
	}
	write("user", prompt)
	for n := 1; n <= count; n++ {
		tool := fmt.Sprintf("tool-%d-%d", a.turn, n)
		time.Sleep(700 * time.Millisecond)
		write("assistant", []any{map[string]any{"type": "text", "text": fmt.Sprintf("Step %d of the work", n)}})
		write("assistant", []any{map[string]any{"type": "tool_use", "id": tool, "name": "Bash", "input": map[string]any{"command": "ls"}}})
		time.Sleep(700 * time.Millisecond)
		write("user", []any{map[string]any{"type": "tool_result", "tool_use_id": tool, "content": "ok"}})
		if a.escape.Load() {
			write("user", []any{map[string]any{"type": "text", "text": "[Request interrupted by user]"}})
			return false
		}
		a.join(turn, lines)
	}
	return true
}

// codexSteps are the same steps as a rollout of Codex tells them.
func (a *agent) codexSteps(count int, turn string, lines <-chan string) {
	write := func(kind string, payload map[string]any) {
		row, _ := json.Marshal(map[string]any{"timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "type": kind, "payload": payload})
		if f, err := os.OpenFile(a.transcript, os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(row, '\n'))
			f.Close()
		}
	}
	write("event_msg", map[string]any{"type": "task_started"})
	for n := 1; n <= count; n++ {
		tool := fmt.Sprintf("tool-%d-%d", a.turn, n)
		time.Sleep(700 * time.Millisecond)
		write("response_item", map[string]any{"type": "message", "role": "assistant", "phase": "commentary",
			"content": []any{map[string]any{"type": "output_text", "text": fmt.Sprintf("Step %d of the work", n)}}})
		write("response_item", map[string]any{"type": "function_call", "name": "exec_command", "call_id": tool, "arguments": `{"cmd":"ls"}`})
		time.Sleep(700 * time.Millisecond)
		write("response_item", map[string]any{"type": "function_call_output", "call_id": tool})
		a.join(turn, lines)
	}
	write("event_msg", map[string]any{"type": "task_complete"})
}

// join takes what was typed since the last step into the turn that runs.
func (a *agent) join(turn string, lines <-chan string) {
	if _, err := os.Stat(filepath.Join(a.home, "joins")); err != nil {
		return
	}
	for len(lines) > 0 {
		text := strings.Trim(<-lines, "\x1b \t")
		if text == "" {
			continue
		}
		a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text})
		a.hook("UserPromptSubmit", map[string]any{"turn_id": turn, "prompt": a.reported(text)})
	}
}

// lastWords is what the agent says at the end of a turn: "ok", the text of $HOME/report or $HOME/answer, or nothing for a text that has a word of $HOME/quiet.
func (a *agent) lastWords(text string) string {
	if word, err := os.ReadFile(filepath.Join(a.home, "quiet")); err == nil && strings.Contains(text, strings.TrimSpace(string(word))) {
		return ""
	}
	if report, err := os.ReadFile(filepath.Join(a.home, "report")); err == nil {
		asked, words, _ := strings.Cut(string(report), "\n")
		for _, word := range strings.Split(asked, "|") {
			if word != "" && strings.Contains(text, word) {
				return strings.TrimSpace(words)
			}
		}
	}
	if words, err := os.ReadFile(filepath.Join(a.home, "answer")); err == nil {
		return string(words)
	}
	return "ok"
}

// reported is the prompt as the provider tells it to its hooks.
func (a *agent) reported(text string) string {
	if _, err := os.Stat(filepath.Join(a.home, "pastemarks")); err != nil || a.name != "claude" || !strings.ContainsAny(text, "\r\n") {
		return text
	}
	return fmt.Sprintf("\n\n<pasted_content id=\"%04x\">\n%s\n</pasted_content id=\"%04x\">\n", a.turn, text, a.turn)
}

func flood(file string) {
	for n := 0; ; {
		if _, err := os.Stat(file); err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		for range 20 {
			n++
			say("line %06d abcdefghijklmnopqrstuvwxyz 中文測試", n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// serve speaks the part of the Codex app-server protocol that TMT's runner uses.
func (a *agent) serve() {
	is := func(name string) bool { _, err := os.Stat(filepath.Join(a.home, name)); return err == nil }
	send := func(row map[string]any) { line, _ := json.Marshal(row); fmt.Println(string(line)) }
	turn, asked, method := "", 0, ""
	open := map[string]string{} // the requests of "ask:play" that wait for an answer
	note := func(event string, params map[string]any) {
		params["threadId"], params["turnId"] = a.session, turn
		send(map[string]any{"method": event, "params": params})
	}
	item := func(event string, body map[string]any) { note("item/"+event, map[string]any{"item": body}) }
	end := func(status, words string) {
		if status == "completed" {
			item("completed", map[string]any{"type": "agentMessage", "id": "text-" + turn, "text": words})
			a.hook("Stop", map[string]any{"turn_id": turn, "stop_hook_active": false, "last_assistant_message": words})
		}
		note("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": status}})
		turn, method = "", ""
		clear(open)
	}
	play := func() {
		var rows []struct {
			Method, End, Words string
			ID                 json.RawMessage
			Params, Error      map[string]any
		}
		text, _ := os.ReadFile(filepath.Join(a.home, "play.json"))
		if err := json.Unmarshal(text, &rows); err != nil {
			panic(err)
		}
		for _, row := range rows {
			switch {
			case row.Error != nil:
				ended := turn
				turn = ""
				clear(open)
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": a.session, "turnId": ended,
					"turn": map[string]any{"id": ended, "status": "failed", "error": row.Error}}})
			case row.End != "":
				end(row.End, row.Words)
			case row.ID != nil:
				open[string(row.ID)] = row.Method
				row.Params["threadId"], row.Params["turnId"] = a.session, turn
				send(map[string]any{"id": row.ID, "method": row.Method, "params": row.Params})
			default:
				note(row.Method, row.Params)
			}
		}
	}
	ask := func(what string, params map[string]any) {
		asked, method = asked+1, what
		params["threadId"], params["turnId"], params["itemId"] = a.session, turn, fmt.Sprintf("item-%d", asked)
		send(map[string]any{"id": 100 + asked, "method": what, "params": params})
	}
	begun := false
	input := json.NewDecoder(os.Stdin)
	for {
		var message struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Cwd, ThreadID, ApprovalsReviewer string
				Input                            []struct{ Text string }
			}
			Result, Error json.RawMessage
		}
		if input.Decode(&message) != nil {
			if begun {
				a.hook("SessionEnd", map[string]any{"reason": "prompt_input_exit"})
			}
			return
		}
		reply := func(result any) { send(map[string]any{"id": message.ID, "result": result}) }
		switch message.Method {
		case "initialize":
			version := "0.180.0"
			if old, err := os.ReadFile(filepath.Join(a.home, "oldserver")); err == nil {
				version = strings.TrimSpace(string(old))
			}
			reply(map[string]any{"userAgent": "fake/" + version})
		case "config/read":
			projects := map[string]any{message.Params.Cwd: map[string]any{"trust_level": "trusted"}}
			if is("untrusted") {
				projects = nil
			}
			config := map[string]any{"projects": projects, "sandbox_mode": "read-only", "approval_policy": "on-request"}
			if is("automatic") {
				config["approvals_reviewer"] = "auto_review"
			}
			reply(map[string]any{"config": config, "layers": []any{map[string]any{"name": map[string]any{"type": "user"}, "config": config}}})
		case "thread/start", "thread/resume":
			if is("noserver") {
				send(map[string]any{"id": message.ID, "error": map[string]any{"code": -32600, "message": "the test refuses it"}})
				continue
			}
			source := "startup"
			if message.Params.ThreadID != "" {
				a.session, source = message.Params.ThreadID, "resume"
			}
			record, _ := json.Marshal(map[string]any{"provider": a.name, "session": a.session, "source": source, "args": os.Args[1:], "server": true})
			os.WriteFile(filepath.Join(a.home, "agents", strconv.Itoa(os.Getpid())), record, 0o600)
			reply(map[string]any{"thread": map[string]any{"id": a.session}, "approvalsReviewer": message.Params.ApprovalsReviewer})
			begun = true
			a.hook("SessionStart", map[string]any{"source": source})
		case "turn/start", "turn/steer":
			text := ""
			for _, part := range message.Params.Input {
				text += part.Text
			}
			a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text, "server": true})
			if message.Method == "turn/steer" {
				reply(map[string]any{"turnId": turn})
				a.hook("UserPromptSubmit", map[string]any{"turn_id": turn, "prompt": text})
				continue
			}
			a.turn++
			turn = fmt.Sprintf("turn-%d-%d", os.Getpid(), a.turn)
			reply(map[string]any{"turn": map[string]any{"id": turn}})
			note("turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
			item("completed", map[string]any{"type": "userMessage", "id": "said-" + turn, "content": []any{map[string]any{"type": "text", "text": text}}})
			a.hook("UserPromptSubmit", map[string]any{"turn_id": turn, "prompt": text})
			switch {
			case strings.Contains(text, "ask:play"):
				play()
			case strings.Contains(text, "ask:command"):
				ask("item/commandExecution/requestApproval", map[string]any{"command": "git push origin main", "cwd": a.cwd, "reason": "The tests pass, and the change is ready."})
			case strings.Contains(text, "ask:files"), strings.Contains(text, "ask:long"):
				diff := "@@ -1,2 +1,3 @@\n-old line\n+new line\n+another line\n"
				if strings.Contains(text, "ask:long") {
					for n := range 120 {
						diff += fmt.Sprintf("+line %d of the change\n", n+1)
					}
				}
				changes := []any{map[string]any{"path": "src/cart.ts", "kind": map[string]any{"type": "update"}, "diff": diff},
					map[string]any{"path": "src/old.ts", "kind": map[string]any{"type": "update", "move_path": "src/new.ts"}, "diff": ""}}
				item("started", map[string]any{"type": "fileChange", "id": fmt.Sprintf("item-%d", asked+1), "changes": changes, "status": "inProgress"})
				ask("item/fileChange/requestApproval", map[string]any{})
			case strings.Contains(text, "ask:choose"):
				ask("item/tool/requestUserInput", map[string]any{"questions": []any{map[string]any{"id": "q1", "header": "Database", "question": "Which database should the tests use?", "isOther": true, "isSecret": false,
					"options": []any{map[string]any{"label": "SQLite", "description": "Fast, in one file"}, map[string]any{"label": "Postgres", "description": "As in production"}}}}})
			case strings.Contains(text, "ask:limit"), strings.Contains(text, "ask:signedout"):
				info, words := "usageLimitExceeded", "You have hit your usage limit."
				if strings.Contains(text, "ask:signedout") {
					info, words = "unauthorized", "Please sign in again."
				}
				ended := turn
				turn = ""
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": a.session, "turnId": ended,
					"turn": map[string]any{"id": ended, "status": "failed", "error": map[string]any{"message": words, "codexErrorInfo": info}}}})
			case strings.Contains(text, "ask:unknown"):
				ask("item/somethingNew/request", map[string]any{})
			case strings.Contains(text, "ask:run"):
				item("started", map[string]any{"type": "commandExecution", "id": "item-run", "command": "npm run e2e", "cwd": a.cwd, "status": "inProgress"})
			case strings.Contains(text, "ask:die"):
				ask("item/commandExecution/requestApproval", map[string]any{"command": "git push origin main", "cwd": a.cwd, "reason": "The tests pass."})
				// Its runner ends with the question open, as in a power cut.
				time.AfterFunc(2*time.Second, func() {
					if runner := os.Getppid(); runner > 1 {
						syscall.Kill(runner, syscall.SIGKILL)
					}
					os.Exit(1)
				})
			case strings.Contains(text, "ask:crash"):
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
			case strings.Contains(text, "ask:reviewed"), strings.Contains(text, "ask:denied"), strings.Contains(text, "ask:silent"):
				review := func(event, status string) {
					note("item/autoApprovalReview/"+event, map[string]any{"reviewId": "review-" + turn, "review": map[string]any{"status": status, "rationale": "It pushes to a shared branch."}})
				}
				review("started", "inProgress")
				if strings.Contains(text, "ask:reviewed") {
					continue
				}
				review("completed", "denied")
				if strings.Contains(text, "ask:denied") {
					end("completed", "I left the branch alone.")
					continue
				}
				note("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": "completed"}})
				turn = ""
			case strings.Contains(text, "ask:work"):
			default:
				end("completed", a.lastWords(text))
			}
		case "turn/interrupt":
			reply(map[string]any{})
			if turn != "" {
				end("interrupted", "")
			}
		case "":
			if what, ok := open[string(message.ID)]; ok {
				a.record("answers.jsonl", map[string]any{"at": time.Now().UnixMilli(), "method": what, "id": message.ID, "answer": message.Result, "refused": message.Error != nil})
				delete(open, string(message.ID))
				note("serverRequest/resolved", map[string]any{"requestId": message.ID})
				if len(open) == 0 && message.Error == nil {
					end("completed", "I got your answer")
				}
				continue
			}
			if string(message.ID) != strconv.Itoa(100+asked) || method == "" {
				continue
			}
			a.record("answers.jsonl", map[string]any{"at": time.Now().UnixMilli(), "method": method, "answer": message.Result})
			method = ""
			note("serverRequest/resolved", map[string]any{"requestId": 100 + asked})
			end("completed", "I got your answer")
		}
	}
}
