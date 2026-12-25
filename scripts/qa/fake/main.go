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
// "sh:COMMAND". Ctrl-Z suspends it and Ctrl-C ends it. $HOME/suspend holds
// "itself" or "group" to stop the process or its group; without it, see suspend.
// The file $HOME/slowend says how long it needs to end, for example 2s;
// with "hold" it ends when $HOME/letend exists, or after 30 s.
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
	"strconv"
	"strings"
	"syscall"
	"time"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type agent struct {
	name, home, session, transcript, cwd, fault string
	provider                                    bool
	turn                                        int
}

// Claude names the folder of a project by its path, with a dash for all but letters and digits.
var notInAName = regexp.MustCompile("[^a-zA-Z0-9]")

func (a *agent) hook(event string, more map[string]any) {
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
	saved := stty("-g")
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
		a.turn++
		id := fmt.Sprintf("turn-%d", a.turn)
		if a.fault == "loses" && a.turn%3 == 0 {
			continue
		}
		if a.fault == "doubles" && a.turn%3 == 0 {
			a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text})
		}
		a.record("turns.jsonl", map[string]any{"at": time.Now().UnixMilli(), "session": a.session, "pid": os.Getpid(), "text": text})
		a.hook("UserPromptSubmit", map[string]any{"turn_id": id, "prompt": text})
		if seconds, ok := strings.CutPrefix(text, "/busy "); ok {
			n, _ := strconv.Atoi(seconds)
			say("BUSY %d", n)
			time.Sleep(time.Duration(n) * time.Second)
		}
		say("GOT[%.300s]", strings.ReplaceAll(text, "\n", "|"))
		a.hook("Stop", map[string]any{"turn_id": id, "stop_hook_active": false, "last_assistant_message": "ok"})
	}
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
