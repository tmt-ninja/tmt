package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var (
	orchWriteInstant = regexp.MustCompile(`\b1[0-9]{12}\b`)
	orchWriteDigest  = regexp.MustCompile(`"previewDigest":"[^"]*"`)
	orchWriteClock   = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+[+-]\d\d:\d\d\[[^\]]+\]`)
)

// TestOrchConfigWriteMatchesNative pins native orch_command/write.rs for orch
// focus and orch leads set (CLI-33), and the CLI rows of the earlier route
// allow and talks resume ports, step by step on one private world each: the
// preview, the consented apply, the human output and the refusals. Instants
// and digests are masked; identity IDs are replaced by their names.
func TestOrchConfigWriteMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	runtimes := []orchParityRuntime{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, orchParityRuntime{"native", native, "TMT_HOME"})
	}
	steps := [][]string{
		{"orch", "focus", "Alice", "2h", "--json"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		// The Digest tick publishes its receiving settings (seeded).
		{"<publish digest>"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		{"orch", "focus", "Alice", "off", "--yes", "--json"},
		{"orch", "focus", "Alice", "off", "--yes", "--json"},
		{"orch", "focus", "Alice", "31d", "--json"},
		{"orch", "focus", "Alice", "1.0001ms", "--json"},
		{"orch", "focus", "Nobody", "2h", "--json"},
		{"orch", "focus", "Bob", "90m", "--yes"},
		{"orch", "focus", "Bob", "1h"},
		{"orch", "leads", "set", "Alice", "Bob", "--yes", "--json"},
		{"orch", "leads", "set", "Alice", "Alice", "--json"},
		{"orch", "leads", "set", "Nobody", "--json"},
		{"orch", "leads", "set", "--yes", "--json"},
		{"orch", "leads", "set", "Bob", "--yes"},
		{"orch", "plan", "add", "--file", "quiet.json", "--json"},
		{"orch", "plan", "add", "--file", "quiet.json", "--yes", "--json"},
		{"orch", "plan", "add", "--file", "quiet.json", "--yes", "--json"},
		{"orch", "plan", "add", "--file", "rival.json", "--json"},
		{"orch", "plan", "set", "Quiet", "--file", "quiet-off.json", "--yes", "--json"},
		{"orch", "plan", "set", "Quiet", "--file", "quiet-off.json", "--yes", "--json"},
		{"orch", "plan", "set", "Nope", "--file", "quiet-off.json", "--json"},
		{"orch", "plan", "add", "--file", "bad.json", "--json"},
		{"orch", "plan", "add", "--file", "missing.json", "--json"},
		{"orch", "plan", "rm", "Quiet", "--json"},
		{"orch", "plan", "rm", "Quiet", "--yes"},
		{"orch", "plan", "rm", "Quiet", "--yes", "--json"},
		{"orch", "route", "allow", "Alice", "Bob", "--until", "30m", "--json"},
		{"orch", "route", "allow", "Alice", "Bob", "--until", "30m", "--yes", "--json"},
		{"orch", "route", "allow", "Alice", "Nobody", "--json"},
		{"orch", "talks", "resume", "Alice", "Bob", "--json"},
		{"orch", "talks", "resume", "Alice", "Bob", "--yes", "--json"},
		{"orch", "talks", "resume", "Alice", "Alice", "--json"},
		{"orch", "talks", "resume", "Alice", "Alice", "--yes", "--json"},
		{"orch", "route", "allow", "Bob", "Alice", "--until", "1h"},
	}
	results := runOrchParitySteps(t, ctx, runtimes, steps, false, map[string]string{
		"quiet.json":     orchPlanFixture(1, true, "Quiet", 10),
		"quiet-off.json": orchPlanFixture(1, false, "Quiet", 10),
		"rival.json":     strings.Replace(orchPlanFixture(1, true, "Rival", 10), "2222", "3333", 1),
		"bad.json":       `{"id":"x"}`,
	})
	compareOrchParity(t, steps, results)
	// No row may attribute an actor: every one ran as a person.
	for i, got := range results["go"] {
		if strings.Contains(got, `"actorId"`) || strings.Contains(got, "PANE_NOT_FOUND") {
			t.Fatalf("Go %v resolved a caller: %s", steps[i], got)
		}
	}
	byStep := map[string]string{
		"orch plan add --file quiet.json --yes --json":           `"changed":true`,
		"orch plan add --file rival.json --json":                 "ORCH_CONFLICT",
		"orch plan set Quiet --file quiet-off.json --yes --json": "",
		"orch plan set Nope --file quiet-off.json --json":        "ORCH_PLAN_NOT_FOUND",
		"orch plan add --file bad.json --json":                   "ORCH_INPUT_INVALID",
		"orch plan rm Quiet --json":                              `"kind":"plan.rm","plan":"22222222-2222-4222-8222-222222222222"`,
		"orch plan rm Quiet --yes --json":                        "ORCH_PLAN_NOT_FOUND",
	}
	// Each expectation holds for the step's first occurrence.
	for i, step := range steps {
		key := strings.Join(step, " ")
		if want := byStep[key]; want != "" && !strings.Contains(results["go"][i], want) {
			t.Fatalf("Go %v = %s; missing %q", step, results["go"][i], want)
		}
		delete(byStep, key)
	}
	for i, want := range map[int]string{
		1: "ORCH_RECEIVING_UNAVAILABLE", 3: `"changed":true`, 4: `"changed":true`, 5: `"changed":true`,
		6: `"changed":false`, 7: "status=1 ", 9: "status=3 ", 12: `"changed":true`, 15: `"identityIds":[]`,
	} {
		if !strings.Contains(results["go"][i], want) {
			t.Fatalf("Go %v = %s; missing %q", steps[i], results["go"][i], want)
		}
	}
}

func TestTalkRouteRefusalMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	runtimes := []orchParityRuntime{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, orchParityRuntime{"native", native, "TMT_HOME"})
	}
	steps := [][]string{
		{"<publish digest>"},
		{"orch", "plan", "add", "--file", "paused.json", "--yes", "--json"},
		{"talk", "Bob", "private message", "--identity", "Alice", "--detach", "--json"},
		{"orch", "route", "allow", "Alice", "Bob", "--until", "1h", "--yes", "--json"},
		{"talk", "Bob", "first", "--identity", "Alice", "--detach", "--json"},
		{"talk", "Bob", "second", "--identity", "Alice", "--timeout", "1", "--json"},
		{"talk", "Bob", "third", "--identity", "Alice", "--detach"},
		{"orch", "talks", "resume", "Alice", "Bob", "--yes", "--json"},
	}
	results := runOrchParitySteps(t, ctx, runtimes, steps, true, map[string]string{
		"paused.json": strings.Replace(orchPlanFixture(1, true, "Paused", 1), `"state":"focus"`, `"sending":"paused","talkLimit":1`, 1),
	})
	compareOrchParity(t, steps, results)
	rows := results["go"]
	for _, want := range []string{"status=0", `"status":"held"`, `"notification":"held"`, `"waitingFor":"person"`, "orch talks resume"} {
		if !strings.Contains(rows[5], want) {
			t.Errorf("missing %q in %s", want, rows[5])
		}
	}
	if !strings.Contains(rows[6], "the talk limit for this pair is reached, so it waits for a person. Nothing reached Bob.") ||
		!strings.Contains(rows[7], `"released":["<req-3>","<req-4>"]`) {
		t.Fatalf("hold and resume: %v", rows[6:])
	}
	for _, want := range []string{"status=5", "ORCH_ROUTE_RESTRICTED", "Not sent: the sender may not message other agents right now (plan 22222222-2222-4222-8222-222222222222). Nothing reached Bob and nothing was stored.", "orch route allow", "<req-1>"} {
		if !strings.Contains(results["go"][2], want) {
			t.Errorf("missing %q in %s", want, results["go"][2])
		}
	}
}

// orchPlanFixture is a native plan candidate document.
func orchPlanFixture(revision int, enabled bool, name string, priority int) string {
	return `{"id":"22222222-2222-4222-8222-222222222222","name":"` + name + `","revision":` + strconv.Itoa(revision) +
		`,"priority":` + strconv.Itoa(priority) + `,"enabled":` + strconv.FormatBool(enabled) +
		`,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"focus"}}`
}

type orchParityRuntime struct{ name, executable, rootKey string }

// orchParityJobID is a job's random UUID where a job answer names it, and
// orchParityRequestID a request id a job send created.
var (
	orchParityJobID     = regexp.MustCompile(`"(id|jobId)":"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"`)
	orchParityRequestID = regexp.MustCompile(`req_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// runOrchParitySteps runs each step in a fresh private world per runtime
// (a seeded state root, identities Alice and Bob, no tmux server; the
// guard keeps caller discovery off the default tmux namespace, so every
// actor is a person, native identity_context::optional) and returns each
// step's status and masked output. Files are written into the world after
// the identities exist; "<Alice>" and "<Bob>" in them become their ids,
// and a body "<symlink>NAME" makes the file a symbolic link to NAME.
// Identity ids print as their names; instants, digests and clocks are
// masked, and with maskJobIDs a job's random UUID in an "id" or "jobId"
// field and a created request id are numbered by first use; identity and
// plan ids are never masked.
func runOrchParitySteps(t *testing.T, ctx context.Context, runtimes []orchParityRuntime, steps [][]string,
	maskJobIDs bool, files map[string]string) map[string][]string {
	t.Helper()
	results := map[string][]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			rt.rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath))
		run := func(args ...string) (int, string) {
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Env, cmd.Dir = env, world
			out, err := clitest.CombinedOutput(cmd)
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return exit.ExitCode(), string(out)
			} else if err != nil {
				t.Fatal(err)
			}
			return 0, string(out)
		}
		names, ids := map[string]string{}, map[string]string{}
		for _, name := range []string{"Alice", "Bob"} {
			status, out := run("identity", "create", name, "--json")
			var created struct {
				Identity struct {
					ID string `json:"id"`
				} `json:"identity"`
			}
			if err := json.Unmarshal([]byte(out), &created); status != 0 || err != nil || created.Identity.ID == "" {
				t.Fatalf("%s identity create %s: %d %s", rt.name, name, status, out)
			}
			names[created.Identity.ID], ids[name] = name, created.Identity.ID
		}
		// Reads order members by identity id, and each runtime draws its
		// own random ids. Swap the names when needed so Alice always holds
		// the smaller id and both runtimes list the same order.
		if ids["Alice"] > ids["Bob"] {
			for _, rename := range [][2]string{{"Alice", "Swap"}, {"Bob", "Alice"}, {"Swap", "Bob"}} {
				if status, out := run("identity", "mv", rename[0], rename[1]); status != 0 {
					t.Fatalf("%s identity mv %s %s: %d %s", rt.name, rename[0], rename[1], status, out)
				}
			}
			ids["Alice"], ids["Bob"] = ids["Bob"], ids["Alice"]
			names[ids["Alice"]], names[ids["Bob"]] = "Alice", "Bob"
		}
		for name, body := range files {
			if target, ok := strings.CutPrefix(body, "<symlink>"); ok {
				if err := os.Symlink(target, filepath.Join(world, name)); err != nil {
					t.Fatal(err)
				}
				continue
			}
			body = strings.NewReplacer("<Alice>", ids["Alice"], "<Bob>", ids["Bob"]).Replace(body)
			if err := os.WriteFile(filepath.Join(world, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var jobs, requests []string
		for _, step := range steps {
			if step[0] == "<publish digest>" {
				db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: root.Database,
					RawQuery: url.Values{"_pragma": {"busy_timeout(5000)"}}.Encode()}).String())
				if err == nil {
					_, err = db.ExecContext(ctx, `INSERT INTO digest_receiving_settings VALUES
						(1,1,'{"enabled":true,"defaultReceiving":{"mode":"auto"},"members":[]}')`)
					err = errors.Join(err, db.Close())
				}
				if err != nil {
					t.Fatal(err)
				}
				results[rt.name] = append(results[rt.name], "published")
				continue
			}
			var status int
			var out string
			switch step[0] {
			case "<read populated why>":
				out = readPopulatedOrchWhy(t, ctx, root.Database, ids["Alice"], run)
			case "<check preview fences>":
				out = checkOrchPreviewFences(t, ctx, root.Database, run)
			case "<check plan selectors>":
				out = checkOrchPlanSelectors(t, ctx, root.Database, run)
			case "<check retained talks>":
				out = checkOrchRetainedTalks(t, ctx, root, core.IdentityID(ids["Alice"]), core.IdentityID(ids["Bob"]), run)
			case "<check timed routes>":
				out = checkOrchTimedRoutes(t, ctx, root.Database, ids["Alice"], ids["Bob"], run)
			case "<check orchestration pages>":
				out = checkOrchPaging(t, ctx, root, ids["Alice"], ids["Bob"], run)
			default:
				status, out = run(step...)
			}
			text := strings.ReplaceAll(strings.TrimSpace(out), filepath.Base(rt.executable)+" ", "<tmt> ")
			for id, name := range names {
				text = strings.ReplaceAll(text, id, "<"+name+">")
			}
			if maskJobIDs {
				text = orchParityJobID.ReplaceAllStringFunc(text, func(field string) string {
					key, id, _ := strings.Cut(field, ":")
					index := slices.Index(jobs, id)
					if index < 0 {
						jobs, index = append(jobs, id), len(jobs)
					}
					return key + `:"<job-` + strconv.Itoa(index+1) + `>"`
				})
				text = orchParityRequestID.ReplaceAllStringFunc(text, func(id string) string {
					index := slices.Index(requests, id)
					if index < 0 {
						requests, index = append(requests, id), len(requests)
					}
					return "<req-" + strconv.Itoa(index+1) + ">"
				})
			}
			text = orchWriteDigest.ReplaceAllString(text, `"previewDigest":"<digest>"`)
			text = orchWriteInstant.ReplaceAllString(text, "<t>")
			text = orchWriteClock.ReplaceAllString(text, "<clock>")
			results[rt.name] = append(results[rt.name], "status="+strconv.Itoa(status)+" "+text)
		}
	}
	return results
}

// compareOrchParity logs Go's rows and fails at the first native difference.
func compareOrchParity(t *testing.T, steps [][]string, results map[string][]string) {
	t.Helper()
	for i, step := range steps {
		got := results["go"][i]
		t.Logf("go %v: %s", step, got)
		if native, ok := results["native"]; ok && native[i] != got {
			at := 0
			for at < len(got) && at < len(native[i]) && got[at] == native[i][at] {
				at++
			}
			from := max(at-200, 0)
			t.Fatalf("%v differs at %d\nGo:     %s\nnative: %s", step, at, got[from:min(at+300, len(got))],
				native[i][from:min(at+300, len(native[i]))])
		}
	}
}
