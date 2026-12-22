package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const newPlanDocument = `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],` +
	`"schedule":{"kind":"always"},"fields":{"sending":"paused"}}`

type planAddWorld struct {
	t             *testing.T
	ctx           context.Context
	dir, launcher string
	env           []string
}

func newPlanAddWorld(t *testing.T, ctx context.Context, launcher string) planAddWorld {
	t.Helper()
	dir := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(dir, "state"))
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+dir,
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"), flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath))
	return planAddWorld{t: t, ctx: ctx, dir: dir, launcher: launcher, env: env}
}

func (w planAddWorld) run(args ...string) (int, string) {
	w.t.Helper()
	cmd := exec.CommandContext(w.ctx, w.launcher, args...)
	cmd.Env, cmd.Dir = w.env, w.dir
	out, err := clitest.CombinedOutput(cmd)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out)
	} else if err != nil {
		w.t.Fatal(err)
	}
	return 0, string(out)
}

func (w planAddWorld) write(name, body string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

type storedPlans struct {
	ConfigurationRevision uint64 `json:"configurationRevision"`
	Plans                 []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Revision uint64 `json:"revision"`
	} `json:"plans"`
}

func (w planAddWorld) stored() storedPlans {
	w.t.Helper()
	status, out := w.run("orch", "plan", "ls", "--json")
	var plans storedPlans
	if err := json.Unmarshal([]byte(out), &plans); status != 0 || err != nil {
		w.t.Fatalf("plan ls: %d %s %v", status, out, err)
	}
	return plans
}

func (w planAddWorld) requireStored(revision uint64, names ...string) {
	w.t.Helper()
	got := w.stored()
	var have []string
	for _, plan := range got.Plans {
		have = append(have, plan.Name)
	}
	if got.ConfigurationRevision != revision || strings.Join(have, ",") != strings.Join(names, ",") {
		w.t.Fatalf("stored revision %d plans %v, want %d %v", got.ConfigurationRevision, have, revision, names)
	}
}

// onTerminal runs an interactive command on a private terminal made by
// script(1), calls atPrompt while it waits for consent, answers, and returns
// everything the terminal showed.
func (w planAddWorld) onTerminal(answer string, atPrompt func(), args ...string) (int, string) {
	w.t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		w.t.Fatal(err)
	}
	command := append([]string{w.launcher}, args...)
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(w.ctx, script, append([]string{"-q", "/dev/null"}, command...)...)
	} else {
		for i, arg := range command {
			command[i] = core.CommandWord(arg)
		}
		cmd = exec.CommandContext(w.ctx, script, "-q", "-e", "-c", strings.Join(command, " "), "/dev/null")
	}
	cmd.Env, cmd.Dir = w.env, w.dir
	input, err := cmd.StdinPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := clitest.Start(cmd); err != nil {
		w.t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	var shown strings.Builder
	buffer := make([]byte, 4096)
	for !strings.Contains(shown.String(), "[y/N] ") {
		n, err := output.Read(buffer)
		shown.Write(buffer[:n])
		if err != nil {
			w.t.Fatalf("no consent prompt: %v: %s", err, shown.String())
		}
	}
	if atPrompt != nil {
		atPrompt()
	}
	if _, err := io.WriteString(input, answer+"\n"); err != nil {
		w.t.Fatal(err)
	}
	rest, err := io.ReadAll(output)
	if err != nil {
		w.t.Fatal(err)
	}
	shown.Write(rest)
	var exit *exec.ExitError
	if err := cmd.Wait(); errors.As(err, &exit) {
		return exit.ExitCode(), shown.String()
	} else if err != nil {
		w.t.Fatal(err)
	}
	return 0, shown.String()
}

type planAddOutput struct {
	Error struct {
		Code    string `json:"code"`
		Field   string `json:"field"`
		Reason  string `json:"reason"`
		Changed *bool  `json:"changed"`
	} `json:"error"`
	Changed         bool `json:"changed"`
	RequiresConsent bool `json:"requiresConsent"`
	Mutation        struct {
		Candidate struct {
			ID       string `json:"id"`
			Revision uint64 `json:"revision"`
		} `json:"candidate"`
	} `json:"mutation"`
	Preview *planAddOutput `json:"preview"`
}

func (w planAddWorld) json(want int, args ...string) planAddOutput {
	w.t.Helper()
	status, out := w.run(append(args, "--json")...)
	var got planAddOutput
	if err := json.Unmarshal([]byte(out), &got); status != want || err != nil {
		w.t.Fatalf("%v: %d %s %v", args, status, out, err)
	}
	return got
}

func TestOrchPlanAddNamesTheRefusedInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	w := newPlanAddWorld(t, ctx, launcher)
	edit := func(old, new string) string { return strings.Replace(newPlanDocument, old, new, 1) }
	for _, tc := range []struct{ name, body, field, reason string }{
		{"empty", "", "file", "empty"},
		{"json", "{\n  \"name\": }", "file", "invalid JSON at line 2"},
		{"unknown", edit(`"enabled"`, `"color":1,"enabled"`), "color", "unknown field"},
		{"nested unknown", edit(`"sending"`, `"colour"`), "fields.colour", "unknown field"},
		{"missing", edit(`"priority":10,`, ``), "priority", "missing"},
		{"type", edit(`"priority":10`, `"priority":"high"`), "priority", "expected a 32-bit integer"},
		{"duplicate", edit(`"priority":10`, `"name":"Again","priority":10`), "name", "duplicate field"},
		{"schedule missing", edit(`"schedule":{"kind":"always"},`, ``), "schedule", "missing"},
		{"schedule", edit(`{"kind":"always"}`, `{"kind":"daily","start":"25:00","end":"07:00"}`),
			"schedule.start", "must be an HH:MM time"},
		{"target", edit(`{"kind":"all"}`, `{"kind":"identity"}`), "targets[0].id", "missing"},
		{"revision", edit(`"name"`, `"revision":2,"name"`), "revision", "must be 1 or omitted"},
	} {
		w.write("plan.json", tc.body)
		got := w.json(1, "orch", "plan", "add", "--file", "plan.json", "--yes")
		if got.Error.Code != "ORCH_INPUT_INVALID" || got.Error.Field != tc.field ||
			!strings.Contains(got.Error.Reason, tc.reason) || got.Error.Changed == nil || *got.Error.Changed {
			t.Errorf("%s: %+v", tc.name, got.Error)
		}
		status, text := w.run("orch", "plan", "add", "--file", "plan.json")
		if status != 1 || !strings.Contains(text, tc.field+": "+tc.reason) {
			t.Errorf("%s text: %d %s", tc.name, status, text)
		}
	}
	if got := w.json(1, "orch", "plan", "add", "--file", "absent.json"); got.Error.Field != "file" {
		t.Errorf("absent: %+v", got.Error)
	}
	w.requireStored(0)
}

func TestOrchPlanAddWithoutIDOrRevision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	w := newPlanAddWorld(t, ctx, launcher)
	w.write("plan.json", newPlanDocument)
	w.write("rival.json", strings.NewReplacer("Quiet", "Rival", `"priority":10`, `"priority":20`).Replace(newPlanDocument))

	preview := w.json(0, "orch", "plan", "add", "--file", "plan.json")
	if !preview.RequiresConsent || !core.ValidUUID(preview.Mutation.Candidate.ID) || preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("preview: %+v", preview)
	}
	w.requireStored(0)

	if status, shown := w.onTerminal("n", nil, "orch", "plan", "add", "--file", "plan.json"); status != 0 || !strings.Contains(shown, "Not saved.") {
		t.Fatalf("cancelled: %d %s", status, shown)
	}
	w.requireStored(0)

	// A plan saved while consent is pending refuses the approved write.
	status, shown := w.onTerminal("y", func() {
		w.json(0, "orch", "plan", "add", "--file", "rival.json", "--yes")
	}, "orch", "plan", "add", "--file", "plan.json")
	if status != 5 || !strings.Contains(shown, "Orchestration changed") {
		t.Fatalf("conflict: %d %s", status, shown)
	}
	w.requireStored(1, "Rival")

	// A denied write saves nothing: receiving needs a published Digest tick.
	w.write("focus.json", strings.NewReplacer("Quiet", "Focus", `"priority":10`, `"priority":40`,
		`"sending":"paused"`, `"state":"focus"`).Replace(newPlanDocument))
	if got := w.json(1, "orch", "plan", "add", "--file", "focus.json", "--yes"); got.Error.Code != "ORCH_RECEIVING_UNAVAILABLE" {
		t.Fatalf("denied: %+v", got.Error)
	}
	w.requireStored(1, "Rival")

	added := w.json(0, "orch", "plan", "add", "--file", "plan.json", "--yes")
	if !added.Changed || added.Preview == nil {
		t.Fatalf("added: %+v", added)
	}
	w.requireStored(2, "Quiet", "Rival")
	if plan := w.stored().Plans[0]; plan.ID != added.Preview.Mutation.Candidate.ID || plan.Revision != 1 {
		t.Fatalf("stored %+v, previewed %+v", plan, added.Preview.Mutation)
	}

	for field, document := range map[string]string{
		"name":     strings.Replace(newPlanDocument, `"priority":10`, `"priority":30`, 1),
		"priority": strings.Replace(newPlanDocument, "Quiet", "Other", 1),
	} {
		w.write("plan.json", document)
		got := w.json(5, "orch", "plan", "add", "--file", "plan.json", "--yes")
		if got.Error.Code != "ORCH_CONFLICT" || got.Error.Field != field || got.Error.Reason != "duplicate" {
			t.Errorf("%s: %+v", field, got.Error)
		}
		if _, text := w.run("orch", "plan", "add", "--file", "plan.json"); !strings.Contains(text, field+": duplicate") {
			t.Errorf("%s text: %s", field, text)
		}
	}
	// plan set still needs the stored id and revision.
	w.write("plan.json", newPlanDocument)
	if got := w.json(1, "orch", "plan", "set", "Quiet", "--file", "plan.json", "--yes"); got.Error.Field != "id" || got.Error.Reason != "missing" {
		t.Errorf("set: %+v", got.Error)
	}
	w.requireStored(2, "Quiet", "Rival")
}
