//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	ciHeadA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ciHeadB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	ciHeadC = "cccccccccccccccccccccccccccccccccccccccc"
	ciHeadD = "dddddddddddddddddddddddddddddddddddddddd"
)

// ciExample is the CI example of the cron guide, saved as the check job that the
// guide describes. Its gh is fake and answers from files.
type ciExample struct {
	*checkWorld
	answers, state string
}

func newCIExample(t *testing.T) *ciExample {
	t.Helper()
	w := newCheckWorld(t)
	guide, err := os.ReadFile("../ops/guides/tmt-ops/references/cron.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(guide), "### Example: finished CI")
	block := func(lang string) string {
		_, rest, ok := strings.Cut(section, "\n```"+lang+"\n")
		body, _, closed := strings.Cut(rest, "\n```\n")
		if !found || !ok || !closed {
			t.Fatalf("the guide has no %s block", lang)
		}
		return body + "\n"
	}
	e := &ciExample{checkWorld: w, answers: t.TempDir(), state: filepath.Join(t.TempDir(), "new", "squad.txt")}
	// The real gh applies --jq to each page, as jq does to the one page here.
	w.install("gh", `printf '%s\n' "$3" >> "`+e.answers+`/calls"
[ "$1 $2 $4" = 'api --paginate --jq' ] || { echo "unexpected: $*" >&2; exit 2; }
file="`+e.answers+`/$(printf '%s' "$3" | tr '/?&=' '____')"
[ -f "$file" ] || { echo "HTTP 502: $3" >&2; exit 1; }
PATH="$PATH:/usr/local/bin:/opt/homebrew/bin" exec jq -r "$5" "$file"
`)
	script := filepath.Join(t.TempDir(), "ci-watch.sh")
	if err := os.WriteFile(script, []byte(block("sh")), 0600); err != nil {
		t.Fatal(err)
	}
	var job map[string]any
	if err := json.Unmarshal([]byte(block("json")), &job); err != nil {
		t.Fatal(err)
	}
	job["ownerIdentityId"] = w.owner
	probe := job["check"].(map[string]any)["probe"].(map[string]any)
	probe["file"], probe["args"] = script, []string{"o/r", "tui-", e.state}
	data, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "ci-watch.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	w.json(0, "orch", "job", "add", "--file", file, "--yes")
	w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	return e
}

func (e *ciExample) file(path string) string {
	return filepath.Join(e.answers, strings.NewReplacer("/", "_", "?", "_", "&", "_", "=", "_").Replace("repos/o/r/"+path))
}

func (e *ciExample) answer(path, document string) {
	e.Helper()
	if err := os.WriteFile(e.file(path), []byte(document), 0600); err != nil {
		e.Fatal(err)
	}
}

func (e *ciExample) pulls(rows ...string) {
	e.Helper()
	e.answer("pulls?state=open&per_page=100", "["+strings.Join(rows, ",")+"]")
}

func ciPull(number, head, branch, draft string) string {
	return `{"number":` + number + `,"draft":` + draft + `,"head":{"sha":"` + head + `","ref":"` + branch + `"}}`
}

func ciRun(workflow, id, status, conclusion, name string) string {
	if conclusion != "null" {
		conclusion = `"` + conclusion + `"`
	}
	return `{"workflow_id":` + workflow + `,"event":"pull_request","id":` + id + `,"status":"` + status + `","conclusion":` + conclusion + `,"name":"` + name + `"}`
}

func (e *ciExample) head(sha, checks, statuses string, runs ...string) {
	e.Helper()
	e.answer("actions/runs?head_sha="+sha+"&per_page=100", `{"workflow_runs":[`+strings.Join(runs, ",")+`]}`)
	e.answer("commits/"+sha+"/check-runs?per_page=100", `{"check_runs":[`+checks+`]}`)
	e.answer("commits/"+sha+"/status?per_page=100", `{"state":"pending","statuses":[`+statuses+`]}`)
}

// run starts the job once and returns its result and how many calls it made.
func (e *ciExample) run(status string) (result map[string]any, calls int) {
	e.Helper()
	path := filepath.Join(e.answers, "calls")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		e.Fatal(err)
	}
	exit := 0
	if status == "error" {
		exit = 1
	}
	result = e.json(exit, "orch", "job", "send", "j1", "--yes")["result"].(map[string]any)
	if result["status"] != status {
		e.Fatalf("result = %v, want %s", result, status)
	}
	made, err := os.ReadFile(path)
	if err != nil {
		e.Fatal(err)
	}
	return result, strings.Count(string(made), "\n")
}

func (e *ciExample) reports(calls int, want string) {
	e.Helper()
	result, made := e.run("alert")
	if got := result["probeOutput"]; got != want || made != calls {
		e.Fatalf("%d calls reported\n%v\nwant %d calls and\n%s", made, got, calls, want)
	}
}

func (e *ciExample) quiet(calls int) {
	e.Helper()
	if _, made := e.run("ok"); made != calls {
		e.Fatalf("a quiet run made %d calls, want %d", made, calls)
	}
}

func TestTheCIExampleReportsEachHeadOnce(t *testing.T) {
	e := newCIExample(t)
	const ok, bad = "success", "failure"
	e.pulls(ciPull("1", ciHeadA, "tui-1/a", "false"), ciPull("12", ciHeadB, "tui-2/b", "false"),
		ciPull("3", ciHeadC, "gui-1/other", "false"), ciPull("4", ciHeadD, "tui-3/draft", "true"))
	e.head(ciHeadA, "", "", ciRun("7", "70", "completed", bad, "Site"), ciRun("8", "80", "in_progress", "null", "CI"))
	e.head(ciHeadB, "", "")
	e.quiet(3) // no daily limit is set, and a head that still runs costs one call

	// Only the newest run of a workflow counts, and another app's check does too.
	e.head(ciHeadA, `{"name":"build","id":5,"status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}`, "",
		ciRun("7", "70", "completed", "cancelled", "Site"), ciRun("7", "71", "completed", ok, "Site"), ciRun("8", "80", "completed", ok, "CI"))
	e.head(ciHeadB, `{"name":"Pages","id":6,"status":"in_progress","conclusion":null,"app":{"slug":"other"}}`, "", ciRun("8", "81", "completed", ok, "CI"))
	e.reports(7, "#1 tui-1/a aaaaaaaaaaaa: all green")
	e.quiet(4)
	e.head(ciHeadB, `{"name":"Pages","id":6,"status":"completed","conclusion":"timed_out","app":{"slug":"other"}}`,
		`{"context":"legal","id":9,"state":"error"}`, ciRun("8", "81", "completed", bad, "CI"))
	e.reports(4, "#12 tui-2/b bbbbbbbbbbbb: failed: Pages, CI, legal")
	e.quiet(1)

	// A new head is new, and a closed pull request leaves the state.
	e.pulls(ciPull("1", ciHeadC, "tui-1/a", "false"))
	e.head(ciHeadC, "", "", ciRun("8", "82", "completed", "skipped", "CI"))
	e.quiet(2) // skipped alone is not green
	e.head(ciHeadC, "", "", ciRun("8", "82", "completed", ok, "CI"))
	e.reports(4, "#1 tui-1/a cccccccccccc: all green")
	if state, err := os.ReadFile(e.state); err != nil || string(state) != "1 "+ciHeadC+"\n" {
		t.Fatalf("state = %q, %v", state, err)
	}
}

func TestTheCIExampleFailsLoudly(t *testing.T) {
	e := newCIExample(t)
	fails := func(want string) {
		t.Helper()
		result, _ := e.run("error")
		if failure := result["error"].(map[string]any); failure["code"] != "probe_exit" || !strings.Contains(failure["message"].(string), want) {
			t.Fatalf("failure = %v, want %q", failure, want)
		}
		if _, err := os.Stat(e.state); !os.IsNotExist(err) {
			t.Fatalf("a failed run wrote its state: %v", err)
		}
	}
	fails("HTTP 502")
	e.pulls(ciPull("1", ciHeadA, "tui-1/a", "false"), ciPull("2", ciHeadB, "tui-1/b", "false"))
	e.head(ciHeadA, "", "", ciRun("8", "80", "completed", "success", "CI"))
	fails("could not read actions/runs?head_sha=" + ciHeadB)
	e.head(ciHeadB, "", "", ciRun("8", "81", "completed", "success", "CI"))
	if err := os.Remove(e.file("commits/" + ciHeadB + "/status?per_page=100")); err != nil {
		t.Fatal(err)
	}
	fails("could not read commits/" + ciHeadB + "/status")
	var many []string
	for range 13 {
		many = append(many, ciPull("1", ciHeadA, "tui-1/a", "false"))
	}
	e.pulls(many...)
	fails("more than 12")
	// Nothing was marked, so the finished head is still reported.
	e.pulls(ciPull("1", ciHeadA, "tui-1/a", "false"))
	e.reports(4, "#1 tui-1/a aaaaaaaaaaaa: all green")
}
