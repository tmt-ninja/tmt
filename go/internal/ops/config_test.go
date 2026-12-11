package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ports of config.rs read-time tests.
func configAt(t *testing.T, text string) (*Config, *SquadError) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ops.toml")
	if text != "" {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return ReadConfig(path)
}

func TestAllowanceBudgetsAreOptInAndValidated(t *testing.T) {
	empty, err := configAt(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if budgets, _ := empty.AllowanceBudgets(); len(budgets) != 0 {
		t.Fatal("empty")
	}
	valid := `
[[board.allowance.budgets]]
name = "Anthropic work"
provider = "anthropic"
limit = 500
period = "month"
[[board.allowance.budgets]]
name = "OpenAI week"
provider = "openai"
limit = 12.50
period = "week"
`
	config, err := configAt(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	budgets, _ := config.AllowanceBudgets()
	if !slices.Equal(budgets, []AllowanceBudget{{"Anthropic work", "anthropic", 500_000_000, "month"}, {"OpenAI week", "openai", 12_500_000, "week"}}) {
		t.Fatalf("%+v", budgets)
	}
	for _, c := range [][3]string{
		{"Anthropic work", " ", "name"},
		{`provider = "anthropic"`, `provider = "claude"`, "provider"},
		{"limit = 500", "limit = -1", "limit"},
		{"limit = 500", "limit = nan", "limit"},
		{`period = "month"`, `period = "year"`, "period"},
		{`period = "month"`, "scope = \"test\"\nperiod = \"month\"", "scope"},
	} {
		_, err := configAt(t, strings.Replace(valid, c[0], c[1], 1))
		if err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, c[2]) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestLinkHandlersAreExplicitValidatedRunBindings(t *testing.T) {
	config, err := configAt(t, "[links]\ngh='run gh issue view {path}'")
	if err != nil {
		t.Fatal(err)
	}
	links, _ := config.Links()
	argv, problem := links["gh"].Argv(Obj("fields", Obj("path", "a b;$(id)")))
	if problem != "" || !slices.Equal(argv, []string{"gh", "issue", "view", "a b;$(id)"}) {
		t.Fatal(argv, problem)
	}
	if _, problem := links["gh"].Argv(Obj("fields", Obj("path", "--repo=evil"))); problem == "" {
		t.Fatal("option-like path")
	}
	for _, value := range []string{"gh='open {path}'", "tmt='run tmt {path}'", "gh='run {path}'", "gh='run gh {name}'", "gh=42"} {
		if _, err := configAt(t, "[links]\n"+value); err == nil {
			t.Errorf("%s read", value)
		}
	}
}

func TestRemindersArePerSquadTeamEnabledByDefaultAndBounded(t *testing.T) {
	config, err := configAt(t, "[squad.product.reminders]\nenabled = true\nstale_after = \"30m\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := config.Reminders("product"); r != (Reminders{true, 30 * time.Minute}) {
		t.Fatal(r)
	}
	if r, _ := config.Reminders("other"); r != (Reminders{true, 30 * time.Minute}) {
		t.Fatal(r)
	}
	for value, seconds := range map[string]int{"60s": 60, "1m": 60, "0005m": 300, "1h": 3600, "24h": 86400, "1440m": 86400, "86400s": 86400} {
		config, err := configAt(t, "[squad.product.reminders]\nstale_after = \""+value+"\"\n")
		if err != nil {
			t.Fatal(err)
		}
		if r, _ := config.Reminders("product"); r.StaleAfter != time.Duration(seconds)*time.Second || !r.Enabled {
			t.Errorf("%s = %v", value, r)
		}
	}
	for _, setting := range []string{"enabled = 1", "enabled = \"true\"", "stale_after = 60", "extra = true", "stale_after = \"59s\"", "stale_after = \"25h\"", "stale_after = \"1.5m\"", "stale_after = \"+1m\"", "stale_after = \"-1m\""} {
		config, err := configAt(t, "[squad.product.reminders]\n"+setting+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := config.Reminders("product"); err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Errorf("%s: %v", setting, err)
		}
	}
}

func TestTabsAndSectionsValidateLikeNative(t *testing.T) {
	config, err := configAt(t, "[tabs]\norder = [\"leads\", \"squad:product\", \"tab:mine\"]\n[tabs.mine]\nfilter = \"pending\"\n[[squad.product.section]]\ntitle = \"Waiting\"\nfilter = \"pending\"\nsort = [\"-state\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	tabs, _ := config.Tabs()
	if !slices.Equal(tabs.Order, []string{tabLeads, "product", "@tab:mine"}) || tabs.Pin != nil || len(tabs.User) != 1 || tabs.User[0].Selection.Title != "mine" {
		t.Fatalf("%+v", tabs)
	}
	sections, _ := config.Sections("product")
	if len(sections) != 1 || sections[0].Sort[0] != (SortKey{"state", true}) || !sections[0].Includes(mapRow{"pending": "x"}) {
		t.Fatalf("%+v", sections)
	}
	for text, message := range map[string]string{
		"[tabs]\norder = [\"tab:gone\"]":          "`tabs.order` references undefined `tabs.gone`.",
		"[tabs]\nhide = [\"x\", \"x\"]":            "`tabs.hide` names `x` twice.",
		"[tabs.colors]\nwaiting = \"orange\"":     "`tabs.colors.waiting` must be " + lookNames() + ".",
		"[tabs.leads]\nbind = { esc = \"jump\" }": "`tabs.leads.bind.esc`: Esc is reserved for stepping back; use `q` to quit",
		"me = \"\"":                               "`me` must be a non-empty identity name.",
		"[board]\nview = \"huge\"":                "`board.view` must be members, team, focus, notes, detail or wide.",
	} {
		if _, err := configAt(t, text); err == nil || err.Message != message {
			t.Errorf("%q: %v", text, err)
		}
	}
}
