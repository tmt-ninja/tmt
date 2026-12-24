//go:build darwin || linux

package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Every command that the help of tmt orch shows does its work as it is printed,
// with the example files as they are printed but for the agent's ID.
func TestEveryOrchHelpExampleWorks(t *testing.T) {
	shown := 0
	for _, page := range helpTopicPaths() {
		if page != "orch" && !strings.HasPrefix(page, "orch ") {
			continue
		}
		_, examples, found := strings.Cut(helpStyleCodes.Replace(helpPages()[page]), "\nExamples:\n")
		if !found {
			t.Errorf("the help of %s shows no example", page)
		}
		for line := range strings.Lines(examples) {
			command, isCommand := strings.CutPrefix(strings.TrimSpace(line), flavor.Binary+" ")
			if !isCommand {
				continue
			}
			shown++
			t.Run(command, func(t *testing.T) {
				w := newOrchExampleWorld(t, page)
				args := strings.Fields(command)
				if before, quoted, ok := strings.Cut(command, " '"); ok {
					args = append(strings.Fields(before), strings.TrimSuffix(quoted, "'"))
				}
				answer := "y\n"
				if strings.HasPrefix(command, "orch job approve ") {
					answer = args[3] + "\n"
				}
				w.terminal(0, answer, args...)
			})
		}
	}
	if shown < 30 {
		t.Fatalf("found only %d examples", shown)
	}
}

// fillExample puts the one ID that a reader has to look up in its place.
func fillExample(t *testing.T, example, placeholder, id string) string {
	t.Helper()
	if strings.Count(example, placeholder) != 1 {
		t.Fatalf("example = %s", example)
	}
	return strings.Replace(example, placeholder, id, 1)
}

// newOrchExampleWorld has the agents, jobs, plan and files that the examples name.
func newOrchExampleWorld(t *testing.T, page string) *checkWorld {
	t.Helper()
	w := newCheckWorld(t)
	t.Chdir(t.TempDir())
	write := func(name, text string) {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"worker-1", "worker-2", "reviewer", "tmt-lead", "core-lead"} {
		w.json(0, "identity", "create", name)
	}
	write("quiet.json", newOrchPlan("Quiet", "20"))
	saved := w.json(0, "orch", "plan", "add", "--file", "quiet.json", "--yes")
	plan := exampleFile(t, "orch plan add")
	if page == "orch plan set" || page == "orch preview" {
		quiet := orchCandidate(saved)
		plan = fillExample(t, exampleFile(t, page), "<ID of the plan, from "+flavor.Binary+" orch plan show Quiet --json>", quiet["id"].(string))
	}
	write("plan.json", plan)
	write("job.json", fillExample(t, exampleFile(t, "orch job add"), "<ID of the agent, from "+flavor.Binary+" identity ls --json>", w.owner))
	w.json(0, "orch", "job", "add", "--file", "job.json", "--yes")
	db, err := sql.Open("sqlite", filepath.Join(w.root, home.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE sqlite_sequence SET seq=29 WHERE name='orchestration_jobs'"); err != nil {
		t.Fatal(err)
	}
	w.define([]string{"add"}, map[string]any{"probe": map[string]any{"lang": "sh", "code": "exit 0", "timeoutMs": 5000}})
	return w
}

// A plan file that does not say which version it replaces could undo another
// change. The refusal says so and where the version is.
func TestAPlanFileWithoutItsVersionSaysWhereItIs(t *testing.T) {
	w := newOrchPlanWorld(t)
	w.write(newOrchPlan("Quiet nights", "20"))
	plan := orchCandidate(w.json(0, "orch", "plan", "add", "--file", w.file, "--yes"))
	before := w.stored()
	show := flavor.Binary + " orch plan show 'Quiet nights' --json"
	for _, test := range []struct {
		field, id string
		args      []string
		want      []string
	}{
		{"id", "", []string{"orch", "plan", "set", "Quiet nights"}, []string{"later change is lost", show}},
		{"revision", `"id":"` + plan["id"].(string) + `",`, []string{"orch", "plan", "set", "Quiet nights"}, []string{"later change is lost", show}},
		{"id", "", []string{"orch", "preview"}, []string{flavor.Binary + " orch plan ls --json", flavor.Binary + " orch plan add --file "}},
	} {
		w.write(strings.Replace(newOrchPlan("Quiet nights", "21"), "{", "{"+test.id, 1))
		refused := w.json(1, append(test.args, "--file", w.file)...)["error"].(map[string]any)
		message := refused["message"].(string)
		if refused["field"] != test.field || refused["reason"] != "missing" {
			t.Errorf("%v = %v", test.args, refused)
		}
		for _, want := range test.want {
			if !strings.Contains(message, want) {
				t.Errorf("%v says %q, want %q", test.args, message, want)
			}
		}
	}
	if after := w.stored(); after != before {
		t.Fatalf("a refused change saved %q, before %q", after, before)
	}
}
