package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ports of provider/tests.rs refresh cases.
func TestProviderOutputIsOneCleanLineOrAValueWithAColor(t *testing.T) {
	show := func(o providerOutcome) string {
		if o.empty {
			return "<empty>"
		}
		if o.color != nil {
			return o.value + "|" + *o.color
		}
		return o.value
	}
	for input, want := range map[string]string{"OPEN\n": "OPEN", "  first\nsecond\n": "first", "a\x1b[31mb\x07": "a[31mb",
		`{"value": "487k", "color": "review"}`: "487k|review", `{"value": 12, "color": "Not A Token"}`: "12", "\n": "<empty>",
		`{"color": "review"}`: "<empty>", strings.Repeat("x", 500): strings.Repeat("x", providerValueLimit)} {
		if got := show(lineOutcome([]byte(input))); got != want {
			t.Errorf("%q = %q", input, got)
		}
	}
	pr := func(state, draft, review string) []byte {
		return []byte(`{"number":412,"state":"` + state + `","isDraft":` + draft + `,"reviewDecision":"` + review + `"}`)
	}
	for _, c := range []struct{ state, draft, review, value, pr string }{
		{"OPEN", "false", "", "#412 open", "open"}, {"OPEN", "true", "", "#412 draft", "draft"},
		{"OPEN", "false", "APPROVED", "#412 open · approved", "open"}, {"OPEN", "false", "CHANGES_REQUESTED", "#412 open · changes requested", "open"},
		{"OPEN", "false", "REVIEW_REQUIRED", "#412 open · review required", "open"}, {"MERGED", "false", "APPROVED", "#412 merged", "merged"},
		{"CLOSED", "false", "", "#412 closed", "closed"},
	} {
		if o := githubPROutcome(pr(c.state, c.draft, c.review)); o.failed || o.value != c.value || *o.prState != c.pr {
			t.Errorf("%v = %+v", c, o)
		}
	}
	for _, bad := range []string{"", "not json", `{"state":"OPEN"}`, string(pr("LOCKED", "false", ""))} {
		if !githubPROutcome([]byte(bad)).failed {
			t.Errorf("%q not failed", bad)
		}
	}
}

func TestDueProviderRunsFollowArgvIntervalAndSaveTheCache(t *testing.T) {
	dir := t.TempDir()
	cache := &ProviderCache{path: filepath.Join(dir, "p.json"), document: Obj()}
	providers, _ := readProvidersText(t, "[squad.p.fields.pr_state]\nrun = [\"gh\", \"pr\", \"view\", \"{pr_link}\"]\n")
	linked := testMember("R", map[string]string{"pr_link": "https://example.com/pull/1"})
	members := []*Member{linked, testMember("S", map[string]string{}), testMember("T", map[string]string{"pr_link": "--repo=evil/x"})}
	jobs := dueProviderJobs(providers, members, cache, 1_000)
	if len(jobs) != 1 || jobs[0].member != "R" || strings.Join(jobs[0].argv, " ") != "gh pr view https://example.com/pull/1" {
		t.Fatal(jobs)
	}
	cache.record(jobs[0], providerOutcome{value: "OPEN"}, 1_000)
	if len(dueProviderJobs(providers, members, cache, 60_999)) != 0 || len(dueProviderJobs(providers, members, cache, 61_000)) != 1 {
		t.Fatal("interval")
	}
	shown := cloneMembers(members)
	ApplyProviders(providers, shown, cache)
	if shown[0].Fields["pr_state"] != "OPEN" || shown[2].Fields["pr_state"] != "" {
		t.Fatal(shown[0].Fields)
	}
	cache.record(jobs[0], providerOutcome{failed: true}, 3_000)
	shown = cloneMembers([]*Member{linked})
	ApplyProviders(providers, shown, cache)
	if shown[0].Fields["pr_state"] != "?" || !shown[0].Failed["pr_state"] {
		t.Fatal("failed run")
	}
	if err := cache.save(); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(cache.path)
	if info.Mode().Perm() != 0o600 || !strings.Contains(Encode(cache.document), `"failed":true`) {
		t.Fatal(Encode(cache.document))
	}
}

func TestProviderProgramsRunDirectlyAndFailuresAreFailedRuns(t *testing.T) {
	dir := t.TempDir()
	write := func(name, script string) string {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte(script), 0o700)
		return path
	}
	ok := write("ok", "#!/bin/sh\necho '{\"number\":7,\"state\":\"OPEN\",\"isDraft\":false,\"reviewDecision\":\"APPROVED\"}'\n")
	out := write("out", "#!/bin/sh\necho 'please run: gh auth login' >&2\nexit 4\n")
	echo := write("echo-args", "#!/bin/sh\nprintf '%s|' \"$@\"\n")
	slow := write("slow", "#!/bin/sh\nexec sleep 5\n")
	job := func(argv []string, output providerOutput, timeout time.Duration) providerJob {
		return providerJob{field: "pr", member: "R", argv: argv, timeout: timeout, output: output}
	}
	if o := executeProvider(job([]string{ok, "https://github.com/acme/app/pull/7"}, outputGithubPR, 5*time.Second)); o.value != "#7 open · approved" || *o.prState != "open" {
		t.Fatalf("%+v", o)
	}
	for _, argv := range [][]string{{out}, {filepath.Join(dir, "missing")}} {
		if !executeProvider(job(argv, outputGithubPR, 5*time.Second)).failed {
			t.Errorf("%v not failed", argv)
		}
	}
	if o := executeProvider(job([]string{echo, "a b", "$(id)"}, outputLine, 5*time.Second)); o.value != "a b|$(id)|" {
		t.Fatalf("%+v", o)
	}
	start := time.Now()
	if o := executeProvider(job([]string{slow}, outputLine, 200*time.Millisecond)); !o.failed || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout %+v %v", o, time.Since(start))
	}
}
