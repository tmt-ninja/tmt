package check

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	signedInClaude = `echo '{"loggedIn":true,"authMethod":"claude.ai"}'`
	signedInAgy    = `echo 'Signed in as person@example.com (Google OAuth).'`
)

// kind is one evaluator with a fake executable. No test can start a real
// provider or use an account.
type kind struct {
	name     string
	builtIn  *drivers.Evaluator
	version  string
	signIn   string
	envelope func(answer string) string // how this CLI hands in an answer
}

func kinds() []kind {
	wrap := func(before, after string) func(string) string {
		return func(answer string) string { return before + strings.ReplaceAll(answer, "\n", " ") + after }
	}
	return []kind{
		{"claude", &claude.Evaluator, "2.1.354 (Claude Code)", signedInClaude, wrap(`{"is_error":false,"subtype":"success","total_cost_usd":0.0004,"modelUsage":{"m":{"inputTokens":2,"outputTokens":5,"cacheReadInputTokens":3,"cacheCreationInputTokens":4}},"structured_output":`, "}")},
		{"agy", &agy.Evaluator, "1.6.1", signedInAgy, wrap(`{"event":"init","init":{"tools":["finish"]}}`+"\n"+`{"event":"step_update","step_update":{"state":"DONE","step_type":"finish"}}`+"\n"+
			`{"event":"result","result":{"status":"SUCCESS","response":"prose {}","usage":{"input_tokens":6,"output_tokens":5,"cache_read_tokens":3},"structured_output":`, "}}")},
		{"codex", &codex.Evaluator, "codex-cli 0.179.0", "echo 'Logged in using ChatGPT' >&2", func(answer string) string {
			text, err := json.Marshal(answer)
			if err != nil {
				panic(err)
			}
			return `{"type":"turn.started"}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":` + string(text) + "}}\n" +
				`{"type":"turn.completed","usage":{"input_tokens":9,"cached_input_tokens":3,"output_tokens":5}}` + "\n"
		}},
		{"local", nil, "", "", wrap("", "")},
	}
}

type bench struct {
	Runner
	folders   string
	bin       string
	evaluator Evaluator
	request   Request
}

func folderIn(parent string) func(context.Context) (string, func(), error) {
	return func(context.Context) (string, func(), error) {
		dir, err := os.MkdirTemp(parent, "tmt-run-")
		return dir, func() { os.RemoveAll(dir) }, err
	}
}

// newBench installs a fake whose judging run is body. Its directory is $BENCH.
func newBench(t *testing.T, k kind, body string) *bench {
	t.Helper()
	b := &bench{folders: t.TempDir(), bin: t.TempDir(), evaluator: Evaluator{Name: k.name, BuiltIn: k.builtIn}}
	b.Runner = Runner{Process: process.Runner{}, Folder: folderIn(b.folders), Getenv: func(name string) string {
		return map[string]string{"HOME": "/fixture/home", "LANG": "C", "TMUX": "leak", "TMT_IDENTITY": "leak", "ANTHROPIC_API_KEY": "leak",
			"CLAUDE_CONFIG_DIR": "leak", "GEMINI_API_KEY": "leak", "OPENAI_API_KEY": "leak"}[name]
	}}
	script := "#!/bin/sh\nBENCH='" + b.bin + "'\n"
	if k.builtIn != nil {
		script += "case \"$1\" in --version) echo '" + k.version + "'; exit;; " + k.builtIn.SignInArgs[0] + ") " + k.signIn + "; exit;; esac\n"
	}
	path := filepath.Join(b.bin, k.name)
	if err := os.WriteFile(path, []byte(script+body), 0700); err != nil {
		t.Fatal(err)
	}
	if k.builtIn == nil {
		b.evaluator.Argv = []string{path, "--model", "a b"}
	}
	facts := "seat-a idle"
	b.request = Request{Instruction: "Report idle seats.", Facts: &facts, Path: b.bin + ":/usr/bin:/bin", Model: "m-1", Effort: "low", Timeout: 5 * time.Second}
	if k.builtIn != nil && k.builtIn.EnforcesBudget {
		b.request.MaxBudgetMicroUSD = 10_000
	}
	return b
}

func (b *bench) run(t *testing.T) Outcome {
	t.Helper()
	out := b.Evaluate(t.Context(), b.evaluator, b.request)
	if left, err := os.ReadDir(b.folders); err != nil || len(left) != 0 {
		t.Fatalf("private files were left: %v, %v", left, err)
	}
	return out
}

func (b *bench) answers(t *testing.T, output string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(b.bin, "answer"), []byte(output), 0600); err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, out Outcome, code core.CheckErrorCode) {
	t.Helper()
	if out.Result.Status != core.CheckError || out.Result.Error == nil || out.Result.Error.Code != code {
		t.Fatalf("result = %+v %+v, want error %s", out.Result, out.Result.Error, code)
	}
}

const giveAnswer = `cat "$BENCH/answer"`

func TestEveryEvaluatorIsHeldToTheSameAnswers(t *testing.T) {
	var table struct {
		Fields map[string]string `json:"fields"`
		Valid  []string          `json:"valid"`
		Bad    []struct {
			Name   string              `json:"name"`
			Answer string              `json:"answer"`
			Code   core.CheckErrorCode `json:"code"`
		} `json:"bad"`
	}
	data, err := os.ReadFile("../../core/testdata/check_answers.json")
	if err != nil || json.Unmarshal(data, &table) != nil || len(table.Valid) == 0 || len(table.Bad) == 0 {
		t.Fatalf("answer table: %v", err)
	}
	for _, k := range kinds() {
		t.Run(k.name, func(t *testing.T) {
			b := newBench(t, k, giveAnswer)
			b.request.Fields = table.Fields
			for _, answer := range table.Valid {
				b.answers(t, k.envelope(answer))
				if out := b.run(t); out.Result.Status != core.CheckAlert || len(out.Result.Items) != 1 {
					t.Errorf("valid answer %.60s = %+v", answer, out.Result)
				}
			}
			for _, bad := range table.Bad {
				b.answers(t, k.envelope(bad.Answer))
				out := b.run(t)
				if out.Result.Status != core.CheckError || out.Result.Error == nil {
					t.Errorf("%s = %+v", bad.Name, out.Result)
				} else if k.builtIn == nil && out.Result.Error.Code != bad.Code {
					t.Errorf("%s = %s, want %s", bad.Name, out.Result.Error.Code, bad.Code)
				}
			}
			valid := k.envelope(table.Valid[0])
			for name, tc := range map[string]struct {
				body string
				code core.CheckErrorCode
			}{
				"non-zero exit": {giveAnswer + "; exit 3", core.CheckEvaluatorExit},
				"too large":     {"head -c 300000 /dev/zero | tr '\\0' ' '; " + giveAnswer, core.CheckEvaluatorExit},
				"timeout":       {"sleep 20", core.CheckEvaluatorTimeout},
			} {
				b := newBench(t, k, tc.body)
				b.answers(t, valid)
				b.request.Fields = table.Fields
				if name == "timeout" {
					b.request.Timeout = 300 * time.Millisecond
				}
				out := b.run(t)
				if out.Result.Error == nil || out.Result.Error.Code != tc.code || !out.Started {
					t.Errorf("%s = %+v %+v", name, out.Result, out.Result.Error)
				}
			}
		})
	}
}

const quiet = `{"status":"ok","summary":"fine","items":[],"fields":{}}`

func TestChildrenGetOnlyTheAllowlist(t *testing.T) {
	for _, k := range kinds() {
		b := newBench(t, k, `env > "$BENCH/env"; pwd > "$BENCH/pwd"; `+giveAnswer)
		b.answers(t, k.envelope(quiet))
		b.request.Path = "/approved:" + b.request.Path
		if out := b.run(t); out.Result.Status != core.CheckOK {
			t.Fatalf("%s = %+v", k.name, out.Result)
		}
		env := read(t, b.bin, "env")
		if strings.Contains(env, "leak") || !strings.Contains(env, "HOME=/fixture/home") {
			t.Errorf("%s saw %s", k.name, env)
		}
		path := b.bin + ":/usr/bin:/bin"
		if k.builtIn == nil {
			path = b.request.Path
		}
		if !strings.Contains("\n"+env, "\nPATH="+path+"\n") {
			t.Errorf("%s PATH: %s", k.name, env)
		}
		if dir := read(t, b.bin, "pwd"); !strings.Contains(dir, "tmt-run-") {
			t.Errorf("%s ran in %s", k.name, dir)
		}
	}
}

// Control characters grow sixfold in JSON. Linux refuses an argument of 128 KiB.
func TestABuiltInEvaluatorRefusesAnInputThatIsTooLong(t *testing.T) {
	control := strings.Repeat("\x01", core.MaxCheckProbeOutput)
	for _, k := range kinds()[:3] {
		b := newBench(t, k, `touch "$BENCH/called"; `+giveAnswer)
		b.answers(t, k.envelope(quiet))
		b.request.Instruction, b.request.Facts = strings.Repeat("\x01", core.MaxCheckMessageBytes), &control
		out := b.run(t)
		wantCode(t, out, core.CheckProbeOutput)
		if _, err := os.Stat(filepath.Join(b.bin, "called")); err == nil || out.Started || !strings.Contains(out.Result.Error.Message, "114688 bytes") {
			t.Errorf("%s: started %v, %+v", k.name, out.Started, out.Result.Error)
		}
		// The longest instruction alone, and the longest readable input, both fit.
		b.request.Facts = nil
		if out := b.run(t); out.Result.Status != core.CheckOK {
			t.Errorf("%s: instruction alone: %+v", k.name, out.Result.Error)
		}
		quotes := strings.Repeat(`"`, core.MaxCheckProbeOutput)
		b.request.Instruction, b.request.Facts = strings.Repeat(`"`, core.MaxCheckMessageBytes), &quotes
		if out := b.run(t); out.Result.Status != core.CheckOK {
			t.Errorf("%s: longest readable input: %+v", k.name, out.Result.Error)
		}
	}
}

// npm installs a CLI as a link to a script whose interpreter is next to the link.
func TestABuiltInEvaluatorFindsItsInterpreter(t *testing.T) {
	for _, k := range kinds()[:3] {
		b := newBench(t, k, giveAnswer)
		b.answers(t, k.envelope(quiet))
		link, target := filepath.Join(b.bin, k.name), filepath.Join(t.TempDir(), "cli.js")
		script := strings.Replace(read(t, b.bin, k.name), "#!/bin/sh\n", "#!/usr/bin/env tmt-fixture-node\n", 1)
		interpreter := "#!/bin/sh\necho \"$2\" >> '" + b.bin + "/calls'\nexec /bin/sh \"$@\"\n"
		for path, text := range map[string]string{target: script, filepath.Join(b.bin, "tmt-fixture-node"): interpreter} {
			if err := os.WriteFile(path, []byte(text), 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if out := b.run(t); out.Result.Status != core.CheckOK || out.Path == link {
			t.Errorf("%s = %+v %+v", k.name, out, out.Result.Error)
		}
		if calls := strings.Split(strings.TrimSpace(read(t, b.bin, "calls")), "\n"); len(calls) != 3 || calls[0] != "--version" || calls[1] != k.builtIn.SignInArgs[0] {
			t.Errorf("%s: the interpreter ran for %q", k.name, calls)
		}
		if err := os.Remove(filepath.Join(b.bin, "tmt-fixture-node")); err != nil {
			t.Fatal(err)
		}
		ready := b.Ready(t.Context(), b.evaluator, b.request.Path)
		if want := "Could not run " + k.name + ": --version exited with status 127. A check needs " + k.builtIn.MinVersion + " or later."; ready.Detail != want {
			t.Errorf("without its interpreter: %q, want %q", ready.Detail, want)
		}
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCustomCommandGetsFilesAndOneDocument(t *testing.T) {
	k := kinds()[3]
	b := newBench(t, k, `cat > "$BENCH/stdin"; cp instruction.txt facts.txt schema.json "$BENCH"; printf '%s|' "$@" > "$BENCH/args"; `+giveAnswer)
	b.answers(t, quiet)
	facts := "閒置 \"47\" 分鐘\n$(exit 9)"
	b.request.Facts = &facts
	if out := b.run(t); out.Result.Status != core.CheckOK || out.CostMicroUSD != nil || out.InputTokens != nil {
		t.Fatalf("outcome = %+v", out)
	}
	var document struct {
		Version     int            `json:"version"`
		Instruction string         `json:"instruction"`
		Facts       *string        `json:"facts"`
		Schema      map[string]any `json:"schema"`
	}
	if err := json.Unmarshal([]byte(read(t, b.bin, "stdin")), &document); err != nil || document.Version != 1 ||
		document.Instruction != b.request.Instruction || document.Facts == nil || *document.Facts != facts || document.Schema["type"] != "object" {
		t.Fatalf("document = %+v, %v", document, err)
	}
	if read(t, b.bin, "facts.txt") != facts || read(t, b.bin, "instruction.txt") != b.request.Instruction ||
		read(t, b.bin, "schema.json") != string(core.CheckResultSchema(nil)) || read(t, b.bin, "args") != "--model|a b|" {
		t.Fatal("the files or arguments differ from the request")
	}
	b.request.Facts = nil
	b.run(t)
	if !strings.Contains(read(t, b.bin, "stdin"), `"facts":null`) {
		t.Fatal("a check without a script must say that it has no facts")
	}
}

func TestBuiltInUsage(t *testing.T) {
	for _, k := range kinds()[:3] {
		b := newBench(t, k, giveAnswer)
		b.answers(t, k.envelope(quiet))
		out := b.run(t)
		if out.InputTokens == nil || *out.InputTokens != 9 || *out.OutputTokens != 5 || (out.CostMicroUSD != nil) != k.builtIn.ReportsCost {
			t.Errorf("%s usage = %+v", k.name, out)
		}
	}
}

func TestReadinessNamesTheReason(t *testing.T) {
	claudeKind, agyKind := kinds()[0], kinds()[1]
	codexKind := kinds()[2]
	old, broken, key, out, token := claudeKind, claudeKind, claudeKind, agyKind, codexKind
	token.signIn = "echo 'Logged in using access token' >&2"
	old.version, broken.version = "2.1.353", "unknown"
	key.signIn, out.signIn = `echo '{"loggedIn":true,"authMethod":"api_key"}'`, "echo 'Not signed in.'; exit 1"
	for name, tc := range map[string]struct {
		kind  kind
		state State
		code  core.CheckErrorCode
	}{
		"ready claude":  {claudeKind, Ready, ""},
		"ready agy":     {agyKind, Ready, ""},
		"ready codex":   {codexKind, Ready, ""},
		"codex token":   {token, NotSignedIn, core.CheckNotSignedIn},
		"old":           {old, TooOld, core.CheckEvaluatorVersion},
		"no version":    {broken, TooOld, core.CheckEvaluatorVersion},
		"other sign-in": {key, NotSignedIn, core.CheckNotSignedIn},
		"signed out":    {out, NotSignedIn, core.CheckNotSignedIn},
	} {
		b := newBench(t, tc.kind, `touch "$BENCH/called"; exit 9`)
		ready := b.Ready(t.Context(), b.evaluator, b.request.Path)
		if ready.State != tc.state || strings.Contains(ready.Detail+ready.Method, "person@example.com") {
			t.Errorf("%s = %+v", name, ready)
		}
		if tc.code != "" {
			wantCode(t, b.run(t), tc.code)
		}
		if _, err := os.Stat(filepath.Join(b.bin, "called")); tc.code != "" && err == nil {
			t.Errorf("%s: the evaluator was started", name)
		}
	}
	b := newBench(t, claudeKind, "")
	b.request.Path = t.TempDir()
	wantCode(t, b.run(t), core.CheckEvaluatorMissing)
	b.evaluator = Evaluator{Name: "never", BuiltIn: &drivers.Evaluator{Unsupported: "It cannot judge"}}
	if ready := b.Ready(t.Context(), b.evaluator, b.bin); ready.State != Unsupported || ready.Detail != "It cannot judge." {
		t.Errorf("unsupported = %+v", ready)
	}
	b.evaluator = Evaluator{Name: "gone", Argv: []string{filepath.Join(b.bin, "gone")}}
	wantCode(t, b.run(t), core.CheckEvaluatorMissing)
}

func TestAgyThatIgnoresItsAgentFails(t *testing.T) {
	k := kinds()[1]
	b := newBench(t, k, `cat .agents/agents/tmt-evaluator.md > "$BENCH/agent"; `+giveAnswer)
	// The recorded form of a refused call, then a type that nobody knows yet.
	for _, step := range []string{`{"state":"ERROR","step_type":"tool","tool_name":"read_file"}`, `{"state":"DONE","step_type":"new"}`} {
		b.answers(t, `{"event":"step_update","step_update":`+step+"}\n"+k.envelope(quiet))
		wantCode(t, b.run(t), core.CheckEvaluatorExit)
	}
	if agent := read(t, b.bin, "agent"); !strings.Contains(agent, "tools: [finish]\ninheritCustomizations: false\ninheritMcp: false\n") {
		t.Fatalf("agent file = %s", agent)
	}
}

// The example in the contract, with a stand-in for the user's model CLI.
func TestContractExampleJudgesWithTheUsersOwnModel(t *testing.T) {
	contract, err := os.ReadFile("../../../../contracts/evaluators-v1.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(contract), "```sh judge-local\n")
	script, _, found := strings.Cut(after, "```")
	if !found {
		t.Fatal("the contract has no judge-local example")
	}
	bin := t.TempDir()
	for name, text := range map[string]string{
		"judge-local": script,
		"my-llm": `#!/bin/sh
[ "$1 $2 $3 $5 $6" = "run local-model --system --json-schema schema.json" ] || exit 3
[ "$4" = "Report idle seats." ] && [ "$(cat)" = "seat-a idle" ] && [ -s schema.json ] || exit 4
echo '{"status":"alert","summary":"One seat is idle.","items":[{"target":"seat-a","reason":"idle","suggestedAction":"check it"}],"fields":{}}'
`} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	runner := Runner{Process: process.Runner{}, Folder: folderIn(t.TempDir()), Getenv: func(string) string { return "" }}
	facts := "seat-a idle"
	out := runner.Evaluate(t.Context(), Evaluator{Name: "local", Argv: []string{filepath.Join(bin, "judge-local")}},
		Request{Instruction: "Report idle seats.", Facts: &facts, Path: bin + ":/usr/bin:/bin", Timeout: 20 * time.Second})
	if out.Result.Status != core.CheckAlert || len(out.Result.Items) != 1 || out.CostMicroUSD != nil {
		t.Fatalf("outcome = %+v", out.Result)
	}
}

// TMT's own part names no provider; only a driver may.
func TestNoProviderNameInTheSharedCode(t *testing.T) {
	names := drivers.NativeExecutables()
	for _, path := range []string{"evaluate.go", "../storage/evaluators.go", "../drivers/evaluator.go", "../../core/job_check.go"} {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`).Match(text) {
				t.Errorf("%s names %s", path, name)
			}
		}
	}
}
