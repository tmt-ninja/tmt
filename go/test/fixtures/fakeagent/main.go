// fakeagent is a Claude or Codex, by the name it is started as, that runs its
// own turns: it reports its hooks, answers a handoff, resumes a session and
// ends on TERM. A file <name>-<mode> in TMT_FAKE_AGENT/mode changes it:
// stubborn ignores TERM, die exits at start, login waits for a key before its
// session starts, silent leaves a handoff unanswered, slow holds its answer to
// one while the file exists, work holds the turn a "work" prompt starts while
// the file exists, still leaves the prompt it was started with alone. Every
// start, turn and end is a line in TMT_FAKE_AGENT/log.jsonl. What a hook says
// on stderr, such as a spent budget, is in TMT_FAKE_AGENT/hooks.log.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
)

// record is one line of the log a test reads.
type record struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Pane    string `json:"pane"`
	Session string `json:"session,omitempty"`
	Resumed bool   `json:"resumed,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
}

type agent struct {
	name, dir, tmt string
	session, model string
	effort, prompt string
	resumed, began bool
	hooks          map[string][]string
	answer         *regexp.Regexp
}

func main() {
	a := &agent{name: filepath.Base(os.Args[0]), dir: os.Getenv("TMT_FAKE_AGENT"), tmt: os.Getenv("TMT_EXECUTABLE"),
		hooks:  map[string][]string{},
		answer: regexp.MustCompile(`reply (req_[0-9a-f-]+) --receipt (v2_[A-Za-z0-9_-]+)`)}
	if !filepath.IsAbs(a.dir) || !filepath.IsAbs(a.tmt) || a.name != "claude" && a.name != "codex" {
		fmt.Fprintln(os.Stderr, "fakeagent needs a private directory, a pinned tmt and a provider name")
		os.Exit(2)
	}
	if err := a.run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (a *agent) mode(name string) string { return filepath.Join(a.dir, "mode", a.name+"-"+name) }

func (a *agent) is(name string) bool {
	_, err := os.Stat(a.mode(name))
	return err == nil
}

func (a *agent) log(kind, prompt string) error {
	line, err := json.Marshal(record{Kind: kind, Name: a.name, Pane: os.Getenv("TMUX_PANE"), Session: a.session,
		Resumed: a.resumed, Model: a.model, Effort: a.effort, Prompt: prompt})
	if err != nil {
		return err
	}
	return a.append("log.jsonl", string(line)+"\n")
}

func (a *agent) append(name, text string) error {
	file, err := os.OpenFile(filepath.Join(a.dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString(text)
	return err
}

// hold waits while the test keeps the mode's file.
func (a *agent) hold(name string) {
	for a.is(name) {
		time.Sleep(50 * time.Millisecond)
	}
}

// fire runs the event's hooks one after another, as the providers do.
func (a *agent) fire(event string, body map[string]any) error {
	body["hook_event_name"], body["session_id"], body["model"] = event, a.session, a.model
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for _, command := range a.hooks[event] {
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()))
		cmd.Stdin = strings.NewReader(string(encoded))
		var out, said strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &said
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s hook: %w: %s%s", event, err, out.String(), said.String())
		}
		if said.Len() > 0 {
			if err := a.append("hooks.log", fmt.Sprintf("%s %s %s: %s", a.name, os.Getenv("TMUX_PANE"), event, said.String())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *agent) begin() error {
	if a.began {
		return nil
	}
	a.began = true
	source := "startup"
	if a.resumed {
		source = "resume"
	}
	return a.fire("SessionStart", map[string]any{"source": source})
}

func (a *agent) turn(text string) error {
	// Codex starts its session in its first turn.
	if err := a.begin(); err != nil {
		return err
	}
	id := newID()
	if err := a.fire("UserPromptSubmit", map[string]any{"prompt": text, "turn_id": id}); err != nil {
		return err
	}
	if err := a.log("prompt", text[:min(len(text), 200)]); err != nil {
		return err
	}
	if text == "work" {
		a.hold("work")
	}
	if found := a.answer.FindStringSubmatch(text); found != nil && !a.is("silent") {
		a.hold("slow")
		if out, err := exec.Command(a.tmt, "reply", found[1], "--receipt", found[2], "--message", "notes saved").CombinedOutput(); err != nil {
			return fmt.Errorf("reply: %w: %s", err, out)
		}
	}
	if err := a.log("stop", ""); err != nil {
		return err
	}
	return a.fire("Stop", map[string]any{"stop_hook_active": false, "last_assistant_message": "done", "turn_id": id})
}

func (a *agent) arguments(args []string) {
	for i := 0; i < len(args); i++ {
		next := func() string {
			if i+1 == len(args) {
				return ""
			}
			i++
			return args[i]
		}
		switch arg := args[i]; arg {
		case "--":
			a.prompt, i = strings.Join(args[i+1:], " "), len(args)
		case "--resume":
			a.session, a.resumed = next(), true
		case "resume":
			a.resumed = true
		case "--model":
			a.model = next()
		case "--effort":
			a.effort = next()
		case "--settings":
			a.claudeHooks(next())
		case "-c":
			value := next()
			if strings.HasPrefix(value, "hooks=") {
				a.codexHooks()
			}
			if effort, ok := strings.CutPrefix(value, "model_reasoning_effort="); ok {
				a.effort = strings.Trim(effort, `"`)
			}
		default:
			if a.name == "codex" && a.resumed && len(arg) == 36 {
				a.session = arg
			}
		}
	}
}

func (a *agent) claudeHooks(settings string) {
	var document struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if json.Unmarshal([]byte(settings), &document) != nil {
		return
	}
	for event, groups := range document.Hooks {
		for _, group := range groups {
			for _, hook := range group.Hooks {
				a.hooks[event] = append(a.hooks[event], hook.Command)
			}
		}
	}
}

func (a *agent) codexHooks() {
	run := "'" + a.tmt + "' "
	for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit"} {
		a.hooks[event] = []string{run + "__hook codex"}
	}
	a.hooks["Stop"] = []string{run + "__hook codex --activity-only", run + "__digest-hook codex --discover-launch"}
}

// remember writes the transcript a later resume looks for.
func (a *agent) remember() error {
	dir, file := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "fake"), a.session+".jsonl"
	if a.name == "codex" {
		if a.resumed {
			return nil
		}
		now := time.Now()
		dir = filepath.Join(os.Getenv("CODEX_HOME"), "sessions", now.Format("2006/01/02"))
		file = "rollout-" + now.Format("2006-01-02T15-04-05") + "-" + file
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, file), []byte("{}\n"), 0o600)
}

func (a *agent) run(args []string) error {
	a.model = map[string]string{"claude": "claude-opus-5-6", "codex": "gpt-6.3-astra"}[a.name]
	a.arguments(args)
	if a.session == "" {
		a.session = newID()
	}
	if err := a.log("start", a.prompt[:min(len(a.prompt), 200)]); err != nil {
		return err
	}
	terminated, release := interrupt.NotifyTermination(context.Background())
	defer release()
	if a.is("die") {
		return fmt.Errorf("fatal: could not start")
	}
	if a.is("login") {
		fmt.Println("Select login method:")
		_, _ = os.Stdin.Read(make([]byte, 1))
	}
	if err := a.remember(); err != nil {
		return err
	}
	if a.name == "claude" {
		if err := a.begin(); err != nil {
			return err
		}
	}
	if a.prompt != "" && !a.is("still") {
		if err := a.turn(a.prompt); err != nil {
			return err
		}
	}
	input := make(chan string, 64)
	go func() {
		for buffer := make([]byte, 65536); ; {
			count, err := os.Stdin.Read(buffer)
			if err != nil {
				close(input)
				return
			}
			input <- string(buffer[:count])
		}
	}()
	var typed string
	for {
		// A paste arrives in pieces; its turn starts once it is quiet.
		var quiet <-chan time.Time
		if strings.Contains(typed, "\n") {
			quiet = time.After(300 * time.Millisecond)
		}
		select {
		case <-terminated.Done():
			if !a.is("stubborn") {
				return a.end()
			}
			if err := a.log("ignored", ""); err != nil {
				return err
			}
			release()
			terminated, release = interrupt.NotifyTermination(context.Background())
		case text, open := <-input:
			if !open {
				return a.end()
			}
			typed += text
		case <-quiet:
			text := strings.TrimSpace(typed)
			typed = ""
			// Lines typed during a turn arrive together with the next one.
			if slices.Contains(strings.Split(text, "\n"), "/quit") {
				return a.end()
			}
			if text != "" {
				if err := a.turn(text); err != nil {
					return err
				}
			}
		}
	}
}

func (a *agent) end() error {
	if err := a.log("end", ""); err != nil {
		return err
	}
	return a.fire("SessionEnd", map[string]any{"reason": "other"})
}

func newID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	raw[6], raw[8] = raw[6]&15|64, raw[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
}
