package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestCompletionInspectsStartupWithoutChangingIt(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, filepath.Join(world, "go"))
	t.Setenv("ZDOTDIR", world)
	t.Setenv("SHELL", "/bin/zsh")
	path := filepath.Join(world, ".zshrc")
	setup := "source <(" + flavor.Binary + " __completion-script zsh)\ncommand compinit\n" + flavor.Binary + " __completion-script bash\n"
	if err := os.WriteFile(path, []byte(setup), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if status := (application{}).run(context.Background(), []string{"completion", "--json"}, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("completion status %d: %q, %q", status, &stdout, &stderr)
	}
	var report completionReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Installed || report.File != path || report.Line != completionSetupLine("zsh") ||
		report.Detected == nil || *report.Detected != "zsh" || !slices.Equal(report.Warnings, []string{
		"Line 1 precedes any recognized compinit call; place completion after compinit.",
		"Line 3 mentions completion but is not a recognized setup line for this shell; inspect it manually.",
		"Multiple completion lines found; remove duplicates manually.",
	}) {
		t.Fatalf("completion report: %+v", report)
	}
	if actual, err := os.ReadFile(path); err != nil || string(actual) != setup {
		t.Fatalf("startup changed: %q, %v", actual, err)
	}
	if _, err := os.Stat(filepath.Join(world, "go")); !os.IsNotExist(err) {
		t.Fatalf("completion created data: %v", err)
	}
}

func TestCompletionEmitsLiteralCandidatesAndRunnableSetup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"__complete", "--literal", "--", "iden"}, "identity\n"},
		{[]string{"__complete", "--literal", "--", "identity", "sta"}, "status\n"},
		{[]string{"__complete", "--literal", "--", "talk", "--de"}, "--delay\n--detach\n"},
		{[]string{"__complete", "--", "identity", "sta"}, "static\n"},
		{[]string{"__complete", "--", "talk", "--de"}, "static\n"},
		{[]string{"__complete", "--", "run", "worker", "--j"}, "command\n2\n"},
	} {
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), tt.args, &stdout, &stderr); status != 0 ||
			stderr.Len() != 0 || stdout.String() != tt.want {
			t.Fatalf("%q exit %d: %q, %q", tt.args, status, &stdout, &stderr)
		}
	}
	for _, shell := range completionShells {
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), []string{"__completion-script", shell}, &stdout, &stderr); status != 0 ||
			stderr.Len() != 0 || !strings.Contains(stdout.String(), flavor.Binary+" __complete --literal ") {
			t.Fatalf("%s script exit %d: %q, %q", shell, status, &stdout, &stderr)
		}
		if shell == "bash" || shell == "zsh" {
			for _, word := range []string{"--save", "marked"} {
				if !strings.Contains(stdout.String(), word) {
					t.Errorf("%s script missing %q", shell, word)
				}
			}
			for _, word := range []string{"--wait", "--team", "--config", "--verbose", "--debug"} {
				if strings.Contains(stdout.String(), word) {
					t.Errorf("%s script exposes %q", shell, word)
				}
			}
		}
	}
}

func TestExtensionCompletionUsesPrivatePathAndNativeBounds(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
	for key, value := range env {
		t.Setenv(key, value)
	}
	for name, body := range map[string]string{
		"fixture": "test \"$#\" = 4 && test \"$1\" = __complete && test \"$2\" = -- && test \"$3\" = 'two words' && test -z \"$4\" || exit 3\n" +
			"printf '%s\\n' 'two words' \"quote's\" --option files",
		"fail":     "printf 'discard\\n'; exit 4",
		"empty":    "printf '\\n'",
		"timeout":  "exec /bin/sleep 10",
		"limit":    "while :; do printf '%01024d\\n' 0; done",
		"nul":      "printf 'discard\\000me\\n'",
		"api":      "exit 4",
		"identity": "exit 4",
		"Identity": "exit 4",
	} {
		script := "#!/bin/sh\nprintf '%s\\n' \"$0\" >> \"$HOME/extension-runs\"\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(env["PATH"], "tmt-"+name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("tmt-fixture", filepath.Join(env["PATH"], "tmt-fixture-alias")); err != nil {
		t.Fatal(err)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	check := func(want string, words ...string) {
		t.Helper()
		args := append([]string{"__complete", "--"}, words...)
		if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != want {
			t.Fatalf("Go %q = %q, want %q", args, got, want)
		}
		if native != "" {
			if got := string(runSetupFixtureCommand(t, world, env, native, 0, args...)); got != want {
				t.Fatalf("native %q = %q, want %q", args, got, want)
			}
		}
	}

	check("root\nempty\nfail\nfixture\nfixture-alias\nlimit\nnul\ntimeout\n", "")
	check("root\nfixture\nfixture-alias\n", "help", "fi")
	if _, err := os.Stat(filepath.Join(env["HOME"], "extension-runs")); !os.IsNotExist(err) {
		t.Fatalf("root completion executed a candidate: %v", err)
	}
	const candidates = "two words\nquote's\n--option\nfiles\n"
	check("candidates\n"+candidates, "fixture", "two words", "")
	for _, name := range []string{"missing", "fail", "empty", "timeout", "limit", "nul"} {
		check("files\n", name, "")
	}
	for _, tt := range []struct {
		words []string
		want  string
	}{
		{[]string{"fixture", "two words", ""}, candidates},
		{[]string{"missing", ""}, ""},
		{[]string{"help", "fi"}, "fixture\nfixture-alias\n"},
	} {
		args := append([]string{"__complete", "--literal", "--"}, tt.words...)
		if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != tt.want {
			t.Fatalf("literal %q = %q, want %q", tt.words, got, tt.want)
		}
	}
	for _, key := range []string{"TMT_HOME", "TMT_GO_HOME"} {
		if _, err := os.Stat(env[key]); !os.IsNotExist(err) {
			t.Fatalf("completion provisioned %s: %v", key, err)
		}
	}
}

func TestIdentityCompletionRanksPrivateCandidatesWithoutWriting(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
	for key, value := range env {
		t.Setenv(key, value)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	check := func(want string, words ...string) {
		t.Helper()
		args := append([]string{"__complete", "--"}, words...)
		if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != want {
			t.Fatalf("Go %q = %q, want %q", args, got, want)
		}
		if flavor.NativeCompatible && native != "" {
			if got := string(runSetupFixtureCommand(t, world, env, native, 0, args...)); got != want {
				t.Fatalf("native %q = %q, want %q", args, got, want)
			}
		}
	}
	const launchers = "claude\ncodex\nagy\npi\n"
	check("identities\n"+launchers, "run", "")
	check("identities\n", "resume", "")
	check("command\n1\n", "run", "claude", "")
	check("command\n2\n", "run", "gemini", "")
	check("command\n4\n", "run", "--host", "pty", "worker", "bash", "--")
	check("static\n", "identity", "sta")
	check("static\n", "run", "--resume", "worker", "--")
	if _, err := os.Stat(env[flavor.EnvHome]); !os.IsNotExist(err) {
		t.Fatalf("completion provisioned a home: %v", err)
	}

	root := storagetest.Seed(t, env[flavor.EnvHome])
	dsn := url.URL{Scheme: "file", Path: root.Database}
	conn, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(t.Context(), `
		PRAGMA journal_mode=DELETE;
		INSERT INTO identities (id, name, canonical_name, lifetime, created_at, updated_at) VALUES
			('00000000-0000-4000-8000-000000000001', 'Alpha', 'alpha', 'temporary', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
			('00000000-0000-4000-8000-000000000002', 'Zulu', 'zulu', 'saved', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
			('00000000-0000-4000-8000-000000000003', 'A_percent%', 'a_percent%', 'saved', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
			('00000000-0000-4000-8000-000000000004', 'Retired', 'retired', 'saved', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
			('00000000-0000-4000-8000-000000000005', 'claude', 'claude', 'temporary', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');
		UPDATE identities SET retired_at_ms=1 WHERE name='Retired';
		INSERT INTO identity_session_preferences (identity_id, remembered_harness, runtime_mode, provider_session_id)
			SELECT id, 'claude', 'default', 'session-fixture' FROM identities WHERE name='Alpha';
		PRAGMA user_version=1;
		DELETE FROM _migrations WHERE version = (SELECT MAX(version) FROM _migrations);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	check("identities\nA_percent%\nZulu\nAlpha\nclaude\n", "talk", "")
	check("identities\nA_percent%\n", "send", "A_")
	check("identities\n", "identity", "show", "%")
	check("identities\nAlpha\n", "resume", "AL")
	check("identities\nAlpha\n", "run", "--resume", "")
	check("identities\nAlpha\n", "talk", "--identity=AL")
	check("identities\nAlpha\n", "talk", "--identity", "AL")
	check("identities\nA_percent%\n", "add", "%14", "A_")
	check("identities\nA_percent%\nZulu\nAlpha\n"+launchers, "run", "")
	check("command\n2\n", "run", "claude", "")
	check("command\n1\n", "run", "codex", "--identity=x")
	args := []string{"__complete", "--literal", "--", "talk", "--identity=AL"}
	if got := string(runSetupFixtureCommand(t, world, env, "", 0, args...)); got != "--identity=Alpha\n" {
		t.Fatalf("literal %q = %q", args, got)
	}
	after, err := os.ReadFile(root.Database)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("completion changed database bytes: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("completion left %s: %v", suffix, err)
		}
	}

	unreadable := filepath.Join(world, "unreadable")
	if err := os.Mkdir(unreadable, 0700); err != nil {
		t.Fatal(err)
	}
	badDB := filepath.Join(unreadable, filepath.Base(root.Database))
	corrupt := bytes.Repeat([]byte("invalid!"), 512)
	if err := os.WriteFile(badDB, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	env[flavor.EnvHome] = unreadable
	t.Setenv(flavor.EnvHome, unreadable)
	check("static\n", "run", "claude", "")
	if after, err := os.ReadFile(badDB); err != nil || !bytes.Equal(corrupt, after) {
		t.Fatalf("completion changed unreadable database bytes: %v", err)
	}
}

func TestBashCompletionDelegatesWithShiftedWords(t *testing.T) {
	world := t.TempDir()
	script := filepath.Join(world, "completion.bash")
	var completion bytes.Buffer
	if err := writeCompletionScript(&completion, "bash"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, completion.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	entry := "_tmt_go_complete"
	if flavor.NativeCompatible {
		entry = "_tmt"
	}
	fake := "#!/bin/sh\n" +
		"test \"$#\" = 6 && test \"$1\" = __complete && test \"$2\" = -- && test \"$3\" = run && " +
		"test \"$4\" = 'named identity' && test \"$5\" = fixture && test \"$6\" = 'two words' || exit 4\n" +
		"printf 'command\\n2\\n'\n"
	if err := os.WriteFile(filepath.Join(world, flavor.Binary), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	spec := ports.ProcessSpec{
		Path: "/bin/bash",
		Args: []string{"--noprofile", "--norc", "-c", `
source "$1"
_fixture_complete() {
    if [[ $COMP_CWORD == 1 && ${#COMP_WORDS[@]} == 2 &&
          $1 == fixture && $2 == 'two words' && $3 == fixture ]]; then
        COMPREPLY=('matched candidate')
    fi
}
complete -F _fixture_complete fixture
COMP_WORDS=("$2" run 'named identity' fixture 'two words')
COMP_CWORD=4
"$3"
printf '%s\n' "${COMPREPLY[@]}"

COMP_WORDS=("$2" x ackall --)
COMP_CWORD=3
"$3"
printf '%s\n' "${COMPREPLY[@]}"
`, "completion-test", script, flavor.Binary, entry},
		Dir: world,
		Env: []string{"HOME=" + world, "PATH=" + world, "TMT_HOME=" + filepath.Join(world, "state"),
			"TMUX_TMPDIR=" + t.TempDir()},
		Timeout: 3 * time.Second,
		MaxOut:  4096,
	}
	result, err := clitest.RunSpec(t.Context(), spec)
	if err != nil || result.ExitCode != 0 || len(result.Stderr) != 0 || string(result.Stdout) != "matched candidate\n--identity\n--incoming\n--json\n--help\n" {
		t.Fatalf("bash delegation: %#v, %v", result, err)
	}
}

func TestZshCompletionOffersScopedOptions(t *testing.T) {
	world := t.TempDir()
	shell := "/bin/zsh"
	if _, err := os.Stat(shell); os.IsNotExist(err) {
		t.Skip("zsh is unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	var completion bytes.Buffer
	if err := writeCompletionScript(&completion, "zsh"); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(world, "completion.zsh")
	if err := os.WriteFile(script, completion.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	spec := ports.ProcessSpec{
		Path: shell,
		Args: []string{"-f", "-c", `
compdef() { :; }
compadd() { printf '%s\n' "${candidates[@]}"; }
source "$1"
words=("$2" x ackall --)
CURRENT=4
_tmt_go_static
`, "completion-test", script, flavor.Binary},
		Dir: world,
		Env: []string{"HOME=" + world, "PATH=" + world, "TMT_HOME=" + filepath.Join(world, "state"),
			"TMUX_TMPDIR=" + t.TempDir()},
		Timeout: 3 * time.Second, MaxOut: 4096,
	}
	result, err := clitest.RunSpec(t.Context(), spec)
	want := "--incoming\n--json\n--help\n--identity\n"
	if err != nil || result.ExitCode != 0 || len(result.Stderr) != 0 || string(result.Stdout) != want {
		t.Fatalf("zsh completion: exit %d, stdout %q, stderr %q, error %v", result.ExitCode, result.Stdout, result.Stderr, err)
	}
}

func TestGeneratedCompletionMatchesNativeShellCandidates(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" || !flavor.NativeCompatible {
		t.Skip("requires nativecompat and TMT_GO_PARITY_NATIVE")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	tmuxDir := t.TempDir()
	homeDir := env["HOME"]
	goBin := filepath.Join(world, "go-bin")
	for _, path := range []string{goBin, filepath.Join(world, "native-bin")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	goExecutable := filepath.Join(goBin, "tmt")
	buildPrivateFixture(t, t.Context(), goExecutable, "../../cmd/tmt-go")
	nativeBin := filepath.Join(world, "native-bin")
	if err := os.Symlink(native, filepath.Join(nativeBin, "tmt")); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"tmt-sample":   "#!/bin/sh\n[ \"$1\" = __complete ] && [ \"$2\" = -- ] && [ \"$3\" = 'literal tail' ] || exit 1\nprintf 'answer one\\nanswer two\\n'\n",
		"tmt-fallback": "#!/bin/sh\nexit 1\n",
		"tmt-leaf":     "#!/bin/sh\nexit 9\n",
	} {
		if err := os.WriteFile(filepath.Join(env["PATH"], name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(world, "fixture-value.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, env["TMT_HOME"])
	dsn := url.URL{Scheme: "file", Path: root.Database}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	_, insertErr := db.ExecContext(t.Context(), `
		PRAGMA journal_mode=DELETE;
		INSERT INTO identities (id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES ('00000000-0000-4000-8000-000000000001','Alpha Example','alpha example','saved','2026-01-01T00:00:00.000Z','2026-01-01T00:00:00.000Z')`)
	if err := errors.Join(insertErr, db.Close()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		words  []string
		input  string
		expect string
	}{
		{"root", []string{"re"}, "tmt re", "reply"},
		{"root extension", []string{"le"}, "tmt le", "leaf"},
		{"run flags", []string{"run", "--"}, "tmt run --", "--model"},
		{"inline identity", []string{"talk", "--identity=Al"}, "tmt talk --identity=Al", "Alpha"},
		{"extension tail", []string{"sample", "literal tail", "ans"}, "tmt sample 'literal tail' ans", "answer"},
		{"files", []string{"fallback", "fixture-v"}, "tmt fallback fixture-v", "fixture-value.txt"},
	}
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			shellPath := filepath.Join("/bin", shell)
			if _, err := os.Stat(shellPath); os.IsNotExist(err) {
				t.Skipf("%s is unavailable", shellPath)
			} else if err != nil {
				t.Fatal(err)
			}
			coreEnvs := make([][]string, 0, 2)
			for _, binary := range []struct{ executable, dir string }{{native, nativeBin}, {goExecutable, goBin}} {
				child := []string{
					"HOME=" + homeDir, "ZDOTDIR=" + homeDir, "XDG_CONFIG_HOME=" + env["XDG_CONFIG_HOME"],
					"TMT_HOME=" + root.Dir, "PATH=" + binary.dir + ":" + env["PATH"], "TMUX_TMPDIR=" + tmuxDir,
					"TERM=xterm", "LC_ALL=C",
				}
				spec := ports.ProcessSpec{Path: binary.executable, Args: []string{"__completion-script", shell},
					Dir: world, Env: child, Timeout: 5 * time.Second, MaxOut: 512 << 10}
				out, err := clitest.RunSpec(t.Context(), spec)
				if err != nil || out.ExitCode != 0 || out.Truncated || len(out.Stderr) != 0 {
					t.Fatalf("generate %s completion: %d %q, %v", shell, out.ExitCode, out.Stderr, err)
				}
				script := filepath.Join(binary.dir, "completion")
				if err := os.WriteFile(script, out.Stdout, 0600); err != nil {
					t.Fatal(err)
				}
				coreEnvs = append(coreEnvs, append(child, "FIXTURE_COMPLETION="+script))
			}
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					paired := make([][]string, 0, 2)
					for _, child := range coreEnvs {
						candidates := shellCompletionCandidates(t, shellPath, world, child, test.words, test.input)
						if !slices.ContainsFunc(candidates, func(s string) bool { return strings.Contains(s, test.expect) }) {
							t.Fatalf("%s %q returned %q, want %q", shell, test.input, candidates, test.expect)
						}
						paired = append(paired, candidates)
					}
					if !slices.Equal(paired[0], paired[1]) {
						t.Errorf("native %q\nGo %q", paired[0], paired[1])
					}
				})
			}
		})
	}
	if after, err := os.ReadFile(root.Database); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("shell completion rewrote fixture: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("shell completion left %s: %v", suffix, err)
		}
	}
}

func shellCompletionCandidates(t *testing.T, shellPath, dir string, env []string, words []string, input string) []string {
	t.Helper()
	args := append([]string{"--noprofile", "--norc", "-c", bashCaptureCompletions, "fixture", "tmt"}, words...)
	var capture string
	if filepath.Base(shellPath) == "zsh" {
		temp := t.TempDir()
		setup := filepath.Join(temp, "init.zsh")
		capture = filepath.Join(temp, "matches")
		if err := os.WriteFile(setup, []byte(zshCaptureCompletions), 0600); err != nil {
			t.Fatal(err)
		}
		env = append(slices.Clone(env), "FIXTURE_INIT="+setup, "FIXTURE_MATCHES="+capture)
		args = []string{"-f", "-c", zshCompletionDriver, "fixture", input}
	}
	spec := ports.ProcessSpec{Path: shellPath, Args: args, Dir: dir, Env: env, Timeout: 8 * time.Second, MaxOut: 64 << 10}
	out, err := clitest.RunSpec(t.Context(), spec)
	if err != nil || out.ExitCode != 0 || out.Truncated || len(out.Stderr) != 0 {
		t.Fatalf("complete %q: %d %q %q, %v", input, out.ExitCode, out.Stdout, out.Stderr, err)
	}
	raw := out.Stdout
	if capture != "" {
		raw, err = os.ReadFile(capture)
		if err != nil {
			t.Fatal(err)
		}
	}
	candidates := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	return candidates
}

const bashCaptureCompletions = `
source "$FIXTURE_COMPLETION"
registration=$(complete -p tmt)
[[ $registration =~ ' -F '([^ ]+) ]] || exit 3
function_name=${BASH_REMATCH[1]}
COMP_WORDS=("$@")
COMP_CWORD=$(($# - 1))
"$function_name" tmt "${COMP_WORDS[COMP_CWORD]}" "${COMP_WORDS[COMP_CWORD-1]}"
printf '%s\n' "${COMPREPLY[@]}"
`
const zshCaptureCompletions = `
TMOUT=6
PROMPT='fixture> '
RPROMPT=''
autoload -Uz compinit
# -u: a completion directory that others can write (a hosted runner's are)
# makes compinit ask whether to go on and wait for a key; this fixture reads
# no completion file but its own, so it takes them as they are.
compinit -u -D
source "$FIXTURE_COMPLETION"

compadd() {
    local -a fixture_candidates
    if (( ! ${argv[(Ie)-A]} && ! ${argv[(Ie)-D]} && ! ${argv[(Ie)-O]} )); then
        builtin compadd -A fixture_candidates "$@"
        if (( $#fixture_candidates )); then
            print -rl -- "${fixture_candidates[@]}" >> "$FIXTURE_MATCHES"
        fi
    fi
    builtin compadd "$@"
}
_fixture_complete() {
    zle complete-word
    zle kill-whole-line
    print -r -- '__FIXTURE_DONE__'
}
zle -N _fixture_complete
bindkey '^I' _fixture_complete
: > "$FIXTURE_MATCHES"
print -r -- '__FIXTURE_READY__'
`
const zshCompletionDriver = `
zmodload zsh/zpty || exit 3
zmodload zsh/zselect || exit 3
typeset -F SECONDS
zpty -b fixture /bin/zsh -f || exit 4
trap 'zpty -d fixture 2>/dev/null' EXIT
# Reads the pty until the marker appears. A shell that never prints it is
# reported with what it did print, within the caller's bound: a blocking read
# would wait for the marker until the caller killed this driver, and say nothing.
fixture_wait() {
    local chunk
    local -F limit=$(( SECONDS + 6 ))
    device=''
    while (( SECONDS < limit )); do
        if zpty -r fixture chunk; then
            device+=$chunk
            [[ $device == *$1* ]] && return 0
        else
            zselect -t 2
        fi
    done
    print -r -- "no $1 within 6 s; the pty showed: ${(qqqq)device}" >&2
    return 1
}
zpty -w fixture 'source "$FIXTURE_INIT"'
fixture_wait __FIXTURE_READY__ || exit 5
zpty -w -n fixture "$1"$'\t'
fixture_wait __FIXTURE_DONE__ || exit 6
`
