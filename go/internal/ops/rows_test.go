package ops

import (
	"strings"
	"testing"
)

// Ports of rows/tests.rs.
func parseRows(t *testing.T, text string) (Rows, *SquadError) {
	t.Helper()
	document, err := ParseTOML(text)
	if err != nil {
		t.Fatal(err)
	}
	table, _ := TableLike(document.Get("p"))
	return readRowsWithWindows(table, "p", defaultTokenWindows)
}

func TestRowsReadPublishAndRefuseLikeNative(t *testing.T) {
	rows, err := parseRows(t, `
[p.rows]
columns = [
  { name = "member", min = 10 },
  { name = "state",  width = 9 },
  { name = "task",   grow = 1, min = 12 },
  { name = "pr",     width = 10, align = "right", priority = 2 },
]
lines = [
  ["member", "state", "task", "pr"],
  ["",       { field = "pending", span = 3 }],
]
`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Columns[3].Title != "PR" || *rows.Columns[3].Priority != 2 || rows.Lines[1][0].Field != nil || *rows.Lines[1][1].Field != "pending" || rows.Lines[1][1].Span != 3 {
		t.Fatalf("%+v", rows)
	}
	want := `{"columns":[{"field":"member","title":"MEMBER","width":null,"min":10,"max":null,"grow":0,"align":"left","truncate":"end","priority":null,"from":null,"format":"text"},{"field":"state","title":"STATE","width":9,"min":null,"max":null,"grow":0,"align":"left","truncate":"end","priority":null,"from":null,"format":"text"},{"field":"task","title":"TASK","width":null,"min":12,"max":null,"grow":1,"align":"left","truncate":"end","priority":null,"from":null,"format":"text"},{"field":"pr","title":"PR","width":10,"min":null,"max":null,"grow":0,"align":"right","truncate":"end","priority":2,"from":null,"format":"text"}],"lines":[[{"field":"member","span":1},{"field":"state","span":1},{"field":"task","span":1},{"field":"pr","span":1}],[{"field":null,"span":1},{"field":"pending","span":3}]]}`
	if got := Encode(rows.Value()); got != want {
		t.Fatalf("%s", got)
	}
	percent, err := parseRows(t, "[p.rows]\ncolumns = [{ name = \"member\", width = \"30%\", min = 3, max = 20 },\n           { name = \"task\", width = \"70%\", overflow = \"wrap\" }]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := Encode(percent.Value()); !strings.Contains(got, `"width":"30%"`) || !strings.Contains(got, `"format":"text","overflow":"wrap","max_lines":2}`) {
		t.Fatal(got)
	}
	legacy, err := parseRows(t, "[p.columns]\nshow = [\"member\", \"task\"]\nmember = { width = \"30%\" }\ntask = { width = \"70%\", overflow = \"wrap\", max_lines = 8 }\n")
	if err != nil || legacy.Columns[1].Overflow.MaxLines != 8 {
		t.Fatal(err)
	}
	for text, place := range map[string]string{
		"[p.rows]\ncolumns = [{ name = \"a\" }]\n[p.columns]\nshow = [\"a\"]\n": "both `rows` and `columns`",
		"[p.rows]\ncolumns = []\n":                                                                             "p.rows.columns",
		"[p.rows]\nlines = [[\"a\"]]\n":                                                                        "p.rows.columns",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nsort = 1\n":                                                   "p.rows.sort",
		"[p.rows]\ncolumns = [{ name = \"A\" }]\n":                                                             "p.rows.columns[0].name",
		"[p.rows]\ncolumns = [{ name = \"a\" }, { name = \"a\" }]\n":                                           "repeats",
		"[p.rows]\ncolumns = [{ name = \"a\", width = 0 }]\n":                                                  "p.rows.columns[0].width",
		"[p.rows]\ncolumns = [{ name = \"a\", align = \"top\" }]\n":                                            "p.rows.columns[0].align",
		"[p.rows]\ncolumns = [{ name = \"a\", truncate = \"start\" }]\n":                                       "truncate",
		"[p.rows]\ncolumns = [{ name = \"a\", min = 9, max = 3 }]\n":                                           "min <= width <= max",
		"[p.rows]\ncolumns = [{ name = \"a\", width = 5, min = 9 }]\n":                                         "min <= width <= max",
		"[p.rows]\ncolumns = [{ name = \"a\", wrap = true }]\n":                                                "not a column setting",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nlines = []\n":                                                 "p.rows.lines",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nlines = [[\"a\", \"b\"]]\n":                                   "spans more than",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nlines = [[{ field = \"a\", span = 2 }]]\n":                    "span",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nlines = [[\"Bad\"]]\n":                                        "p.rows.lines[0][0]",
		"[p.rows]\ncolumns = [{ name = \"a\" }]\nlines = [[{ field = \"a\", size = 1 }]]\n":                    "not a cell setting",
		"[p.columns]\nmember = { align = \"left\" }\n":                                                         "not a column setting",
		"[p.rows]\ncolumns = [{ name = \"member\", width = \"60%\" }, { name = \"task\", width = \"41%\" }]\n": "100%",
	} {
		if _, err := parseRows(t, text); err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, place) {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, settings := range []string{`width = "0%"`, `width = "101%"`, `width = "3.5%"`, `width = "x%"`, `width = "30"`, `width = "030%"`, `overflow = "wrap", lines = 2`, `overflow = "clip"`, `max_lines = 2`, `overflow = "ellipsis", max_lines = 2`, `overflow = "wrap", max_lines = 0`, `overflow = "wrap", max_lines = 9`} {
		if _, err := parseRows(t, "[p.rows]\ncolumns = [{ name = \"task\", "+settings+" }]\n"); err == nil || !strings.Contains(err.Message, "p.rows.columns") {
			t.Errorf("%s: %v", settings, err)
		}
	}
}

func TestTeamPresetRowsSelectTheTokenWindow(t *testing.T) {
	config, err := configAt(t, "")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := config.Rows("p")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows.Columns) != 8 || rows.Columns[5].Title != "1m" || *rows.Columns[5].Priority != 1 || len(rows.HiddenColumns) != 0 {
		t.Fatalf("%s", Encode(rows.Value()))
	}
	crew, _ := configAt(t, "[squad.p]\nlayout = \"crew\"\n")
	rows, err = crew.Rows("p")
	if err != nil || strings.Join(rows.HiddenColumns, ",") != "tok_1,tok_2,tok_3" {
		t.Fatalf("%v %v", rows.HiddenColumns, err)
	}
}

func TestTokenRateDefaultsAndLayeredOverridesAreStrict(t *testing.T) {
	read := func(text string) (TokenRate, *SquadError) {
		config, err := configAt(t, text)
		if err != nil {
			t.Fatal(err)
		}
		return config.TokenRate("p")
	}
	if rate, _ := read(""); !rate.Enabled {
		t.Fatal("team default")
	}
	for _, layout := range []string{"crew", "minimal", "pr-queue"} {
		if rate, _ := read("[squad.p]\nlayout='" + layout + "'\n"); rate.Enabled {
			t.Fatal(layout)
		}
	}
	rate, _ := read("[board.token_rate]\nenabled=false\nevery='10s'\nreduced_motion=true\n[squad.p.board.token_rate]\nenabled=true\nevery='5s'\n")
	if !rate.Enabled || !rate.ReducedMotion || rate.Every.Seconds() != 5 {
		t.Fatal(rate)
	}
	if rate, _ := read("[board.token_rate]\nwindow='5m'"); rate.Window != 300_000 {
		t.Fatal(rate)
	}
	for _, setting := range []string{"[board.token_rate]\nevery='off'", "[board.token_rate]\nevery='4s'", "[board.token_rate]\nevery='11s'", "[squad.p.board.token_rate]\nenabled=1", "[squad.p.board.token_rate]\nreduced_motion='yes'", "[squad.p.board.token_rate]\nwindow='5s'", "[squad.p.board.token_rate]\nevery=5"} {
		if _, err := read(setting); err == nil {
			t.Errorf("%q read", setting)
		}
	}
}
