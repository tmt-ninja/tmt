package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ls end to end against a scripted tmt: Core reads, staleness cache,
// requests overlay and digest enrichment.
func TestLsListsSquadsThroughCore(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	global := filepath.Join(root, "config", "config.toml")
	os.MkdirAll(filepath.Dir(global), 0o700)
	os.WriteFile(filepath.Join(root, "config", "ops.toml"), []byte("[squad.product]\nlayout = \"crew\"\n[squad.product.reminders]\nenabled = true\n[tabs.mine]\nfilter = \"pending\"\n"), 0o600)
	room := "33333333-3333-4333-8333-333333333333"
	core := fakeTMT(t, `log=`+root+`/calls; echo "$*" >> "$log"
if [ "$1" = api ]; then
  read -r request
  echo "$request" >> "$log"
  case "$request" in
    *'"user.identity"'*) printf '{"identityId":"99999999-9999-4999-8999-999999999999","name":"ben"}\n';;
    *'"rooms.roster"'*) printf '{"room":{"id":"`+room+`"},"members":[{"id":"L1","name":"sol","lifetime":"saved","status":null,"metadata":{"squad.product.lead.marker":"true","squad.product.task":"plan"}},{"id":"W1","name":"zed","lifetime":"saved","status":{"activity":"working"},"metadata":{"squad.product.state":"working","squad.product.task":"cache reads","squad.product.pending":"approve?","other":"x"}}]}\n';;
    *'"notes.read"'*) printf '{"identityId":"L1","content":"notes"}\n';;
    *'"requests.list"'*) printf '{"items":[],"nextBefore":null}\n';;
    *'"digest.policy.show"'*) printf '{"policies":[{"identityId":"L1","revision":1,"active":false,"digestUntilMs":0,"remainingMs":0,"heldCount":0},{"identityId":"W1","revision":2,"active":true,"digestUntilMs":5,"remainingMs":4,"heldCount":1}]}\n';;
    *) printf '{"error":{"code":"API_INPUT_INVALID","message":"no"}}\n'; exit 1;;
  esac
  exit 0
fi
case "$*" in
  "config show --json") printf '{"paths":{"global":"`+global+`"}}\n';;
  "room list --json") printf '{"rooms":[{"id":"`+room+`","name":"squad-product"},{"id":"x","name":"general"}]}\n';;
  "ls --json"|"ls --room `+room+` --json") printf '{"identities":[{"id":"W1","presence":"active","pane":"%%5","target":"s:1.0","cwd":"/w"}]}\n';;
  "inbox --identity 99999999-9999-4999-8999-999999999999 --limit 200 --json") printf '{"items":[{"requestId":"q1","from":{"identityId":"W1"},"preview":"which branch?","preparedAtMs":1}],"more":false}\n';;
  *) printf '{"error":{"code":"UNKNOWN","message":"unexpected %s"}}\n' "$*"; exit 1;;
esac`)
	config, err := LoadConfig(core)
	if err != nil {
		t.Fatal(err)
	}
	document, err := lsDocument(core, config, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	squad := Path(document, "squads").([]any)[0]
	if Encode(Path(squad, "squad", "attention")) != `{"state":"waiting","waiting":1,"blocked":0}` ||
		Encode(Path(squad, "squad", "lead", "name")) != `"sol"` ||
		Encode(Path(document, "you")) != `{"id":"99999999-9999-4999-8999-999999999999","name":"ben","source":"recorded"}` {
		t.Fatal(Encode(document))
	}
	row := Path(Path(squad, "sections").([]any)[0], "rows").([]any)[0]
	for path, want := range map[string]string{
		"pending": `"approve?"`, "presence": `"active"`, "pane": `{"id":"%5","target":"s:1.0","cwd":"/w"}`,
		"waitingOnYou": `[{"requestId":"q1","preview":"which branch?","preparedAtMs":1}]`, "annotation": "null",
		"digest": `{"active":true,"digestUntilMs":5,"remainingMs":4,"heldCount":1}`,
	} {
		if got := Encode(Path(row, path)); got != want {
			t.Errorf("%s = %s", path, got)
		}
	}
	if state, _ := Str(Path(row, "staleness", "state")); state != "fresh" {
		t.Fatal(Encode(Path(row, "staleness")))
	}
	if state, _ := Str(Path(squad, "squad", "notesStaleness", "state")); state != "fresh" {
		t.Fatal(Encode(Path(squad, "squad", "notesStaleness")))
	}
	text := StatusText(document, plain)
	if !strings.HasPrefix(text, "squad product · lead sol · layout crew\n\nLEAD\n") || !strings.Contains(text, "◆  zed  working  cache reads") {
		t.Fatalf("%q", text)
	}
	leads, err := TabDocument(core, config, "leads")
	if err != nil {
		t.Fatal(err)
	}
	if got := Encode(Path(leads, "sections")); !strings.Contains(got, `"name":"sol"`) || !strings.Contains(got, `"squad":"product"`) || Encode(leads.Get("tab")) != `"leads"` {
		t.Fatal(Encode(leads))
	}
	all, err := TabDocument(core, config, "all")
	if err != nil {
		t.Fatal(err)
	}
	if got := Encode(Path(all, "sections")); got != `[{"title":null,"rows":[{"name":"product","squad":"product","state":"waiting","fields":{"squad":"product","lead":"sol","members":"1","waiting":"1","blocked":"0"}}]}]` {
		t.Fatal(got)
	}
	mine, err := TabDocument(core, config, "tab:mine")
	if err != nil {
		t.Fatal(err)
	}
	rows := Path(Path(mine, "sections").([]any)[0], "rows").([]any)
	if len(rows) != 1 || Encode(Path(rows[0], "name")) != `"zed"` || Encode(Path(rows[0], "digest", "heldCount")) != "1" || Encode(Path(mine, "squad", "attention", "waiting")) != "1" {
		t.Fatal(Encode(mine))
	}
	if text := StatusText(all, plain); !strings.HasPrefix(text, "tab all\n\nMEMBERS 1\n") {
		t.Fatalf("%q", text)
	}
	if _, err := TabDocument(core, config, "nope"); err == nil || err.Message != "Tab 'nope' does not exist." {
		t.Fatal(err)
	}
	cached, _ := filepath.Glob(filepath.Join(root, "cache", "tmt-ops", "staleness", "*-"+room+".json"))
	if len(cached) != 1 {
		t.Fatal(cached)
	}
}

func TestAggregateListNamesUnavailableRoster(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("FIXTURE_DIR", root)
	core := fakeTMT(t, `echo "$*" >> "$FIXTURE_DIR/starts"
case "$*" in
  "config show --json") printf '{"paths":{"global":"%s/config.toml"}}' "$FIXTURE_DIR";;
  "ls --json") echo '{"identities":[]}';;
  "api --session")
    while read -r request; do
      case "$request" in
        *'"user.identity"'*) echo '{"identityId":"ben","name":"Ben"}';;
        *'"board.rooms"'*) echo '{"rooms":[{"name":"squad-product","id":"p"},{"name":"squad-reviews","id":"r"}]}';;
        *'"board.inbox"'*) echo '{"items":[],"more":false}';;
        *'"rooms.roster"'*'"room":"p"'*) echo '{"members":[]}';;
        *'"requests.list"'*) echo '{"items":[],"nextBefore":null}';;
        *'"rooms.roster"'*'"room":"r"'*)
          echo reviews >> "$FIXTURE_DIR/calls"
          if [ -e "$FIXTURE_DIR/healthy" ]; then echo '{"members":[]}'
          else echo '{"error":{"code":"API_UNAVAILABLE","message":"Operation could not be confirmed."}}'; fi;;
        *) exit 9;;
      esac
    done;;
  *) exit 9;;
esac`)
	t.Setenv("TMT_EXECUTABLE", core.Executable())
	status, out, stderr := run(t, "squad", "ls", "--json")
	const want = `{"error":{"code":"API_UNAVAILABLE","message":"rooms.roster for squad reviews: Operation could not be confirmed."}}`
	if status != 1 || strings.TrimSpace(out) != want || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, out, stderr)
	}
	if calls, err := os.ReadFile(filepath.Join(root, "calls")); err != nil || string(calls) != "reviews\n" {
		t.Fatalf("expected one failed roster read, got %q (%v)", calls, err)
	}

	// The number of tmt processes does not grow with the number of squads.
	for _, file := range []string{"starts", "calls"} {
		if err := os.Remove(filepath.Join(root, file)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "healthy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if status, out, stderr = run(t, "squad", "ls", "--json"); status != 0 || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, out, stderr)
	}
	starts, err := os.ReadFile(filepath.Join(root, "starts"))
	if err != nil || string(starts) != "config show --json\napi --session\nls --json\n" {
		t.Fatalf("tmt processes: %q (%v)", starts, err)
	}
}
