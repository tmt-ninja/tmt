package ops

import (
	"strings"
	"testing"
	"time"
)

// Ports of provider/tests.rs read and cache cases.
func readProvidersText(t *testing.T, text string) ([]*Provider, *SquadError) {
	t.Helper()
	document, err := ParseTOML(text)
	if err != nil {
		t.Fatal(err)
	}
	squads, _ := TableLike(document.Get("squad"))
	table, _ := TableLike(squads.Get("p"))
	return readProviders(table, "p")
}

func testMember(id string, fields map[string]string) *Member {
	return &Member{ID: id, Name: strings.ToLower(id), Lifetime: "saved", Presence: "active", Fields: fields,
		Meta: map[string]string{}, Numbers: map[string]float64{}, Colors: map[string]string{}, Failed: map[string]bool{}}
}

func TestProvidersReadWithBoundedTimingAndRefuseMistakes(t *testing.T) {
	read, err := readProvidersText(t, "[squad.p.fields.pr_state]\nrun = [\"gh\", \"pr\", \"view\", \"{pr_link}\", \"--json\", \"state\"]\nevery = \"5m\"\ntimeout = \"2s\"\n[squad.p.fields.ctx]\nrun = [\"/usr/local/bin/ctx\", \"{member}\"]\n")
	if err != nil || read[0].Name != "pr_state" || read[1].Name != "ctx" || read[0].Every != 5*time.Minute || read[0].Timeout != 2*time.Second || read[1].Every != time.Minute || read[1].Timeout != 5*time.Second {
		t.Fatal(read, err)
	}
	for _, c := range []struct {
		key, text string
		seconds   int
	}{{"every", "10s", 10}, {"every", "+10s", 10}, {"every", "00010s", 10}, {"every", "5m", 300}, {"every", "+5m", 300}, {"every", "1h", 3600}, {"every", "+1h", 3600}, {"every", "24h", 86400}, {"every", "1440m", 86400}, {"every", "86400s", 86400}, {"timeout", "1s", 1}, {"timeout", "+5s", 5}, {"timeout", "030s", 30}} {
		parsed, err := readProvidersText(t, "[squad.p.fields.x]\nrun = [\"gh\"]\n"+c.key+" = \""+c.text+"\"\n")
		if err != nil {
			t.Fatal(c, err)
		}
		actual := parsed[0].Every
		if c.key == "timeout" {
			actual = parsed[0].Timeout
		}
		if actual != time.Duration(c.seconds)*time.Second {
			t.Errorf("%v = %v", c, actual)
		}
	}
	for _, key := range []string{"every", "timeout"} {
		for _, text := range []string{"5分", "5秒"} {
			if _, err := readProvidersText(t, "[squad.p.fields.x]\nrun = [\"gh\"]\n"+key+" = \""+text+"\"\n"); err == nil || !strings.Contains(err.Message, "squad.p.fields.x."+key) {
				t.Error(key, text, err)
			}
		}
	}
	many := ""
	for i := 0; i <= maxProviders; i++ {
		many += "[squad.p.fields.f" + string(rune('0'+i)) + "]\nrun = [\"gh\"]\n"
	}
	for text, want := range map[string]string{
		"[squad.p.fields.x]\nevery = \"1m\"\n":                   "`squad.p.fields.x` needs `run` or `preset",
		"[squad.p.fields.x]\nrun = []\n":                         "must be a program and its arguments",
		"[squad.p.fields.x]\nrun = [\"bin/gh\"]\n":               "literal program name on PATH or an absolute path",
		"[squad.p.fields.x]\nrun = [\"{prog}\"]\n":               "literal program name",
		"[squad.p.fields.x]\nrun = [\"gh\", \"{Bad}\"]\n":        "is not a field name",
		"[squad.p.fields.x]\nrun = [\"gh\"]\nevery = \"5s\"\n":   "`squad.p.fields.x.every` must be 10s-86400s",
		"[squad.p.fields.x]\nrun = [\"gh\"]\ntimeout = \"1m\"\n": "`squad.p.fields.x.timeout` must be 1s-30s",
		"[squad.p.fields.x]\nrun = [\"gh\"]\nshell = true\n":     "not a field provider setting",
		"[squad.p.fields.state]\nrun = [\"gh\"]\n":               "a field Squad reads itself",
		"[squad.p.fields.note]\nrun = [\"gh\"]\n":                "a field Squad reads itself",
		"[squad.p.fields.Bad]\nrun = [\"gh\"]\n":                 "must be named like a field",
		"[squad.p]\nfields = 3\n":                                "must be a table of fields",
		many:                                                     "at most 8",
	} {
		if _, err := readProvidersText(t, text); err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, want) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func cacheWith(field, member string, entry *Object) *ProviderCache {
	return &ProviderCache{document: Obj(field, Obj(member, entry))}
}

func ghArgv(link string) []any {
	return []any{"gh", "pr", "view", link, "--json", "number,state,isDraft,reviewDecision"}
}

func TestOnlyCurrentSuccessfulGithubStatesAndTokenColorsApply(t *testing.T) {
	providers, _ := readProvidersText(t, "[squad.p.fields.pr_state]\npreset = \"github-pr\"\nevery = \"1m\"\n")
	linked := testMember("R", map[string]string{"pr_link": "https://example.com/pull/1"})
	entry := Obj("argv", ghArgv("https://example.com/pull/1"), "value", "display changed", "color", nil, "atMs", Num(1000), "failed", false, "prState", "open")
	cache := cacheWith("pr_state", "R", entry)
	if cache.GithubPRStates(providers, linked, 2000)["pr_state"] != "open" || len(cache.GithubPRStates(providers, linked, 999)) != 0 || len(cache.GithubPRStates(providers, linked, 61001)) != 0 {
		t.Fatal("freshness")
	}
	relinked := testMember("R", map[string]string{"pr_link": "https://example.com/pull/2"})
	if len(cache.GithubPRStates(providers, relinked, 2000)) != 0 {
		t.Fatal("argv changed")
	}
	entry.Set("failed", true)
	if len(cache.GithubPRStates(providers, linked, 2000)) != 0 {
		t.Fatal("failed")
	}
	for color, want := range map[any]string{"review": "review", "magenta": "magenta", "#ff0000": "", "\x1b[31m": "", "default": "", "orange": "", nil: ""} {
		entry := Obj("argv", ghArgv("https://example.com/pull/1"), "value", "OPEN", "color", color, "atMs", Num(1000), "failed", false, "prState", nil)
		shown := testMember("R", map[string]string{"pr_link": "https://example.com/pull/1"})
		ApplyProviders(providers, []*Member{shown}, cacheWith("pr_state", "R", entry))
		if shown.Fields["pr_state"] != "OPEN" || shown.Colors["pr_state"] != want {
			t.Errorf("%v: %v %v", color, shown.Fields, shown.Colors)
		}
	}
	failed := testMember("R", map[string]string{"pr_link": "https://example.com/pull/1"})
	ApplyProviders(providers, []*Member{failed}, cacheWith("pr_state", "R", Obj("argv", ghArgv("https://example.com/pull/1"), "failed", true)))
	if failed.Fields["pr_state"] != "?" || !failed.Failed["pr_state"] || len(failed.Colors) != 0 {
		t.Fatal("failed run")
	}
}
