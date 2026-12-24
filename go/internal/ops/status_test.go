package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of status.rs tests.
func statusMember(name string, fields map[string]string) *Member {
	m := testMember("id-"+name, fields)
	m.Name, m.Lifetime, m.Presence = name, "temporary", "offline"
	return m
}

func statusMembers() []*Member {
	return []*Member{
		statusMember("zed", map[string]string{"state": "working"}),
		statusMember("sol", map[string]string{"role": "lead", "pending": "lead items stay in the header"}),
		statusMember("amy", map[string]string{"state": "review"}),
		statusMember("kai", map[string]string{"state": "custom"}),
		statusMember("bob", map[string]string{"state": "blocked", "pending": "approve the plan"}),
	}
}

func sectionNames(document *Object, index int) []string {
	var names []string
	rows, _ := Arr(Path(Path(document, "sections").([]any)[index], "rows"))
	for _, row := range rows {
		name, _ := Str(Path(row, "name"))
		names = append(names, name)
	}
	return names
}

var plain = clistyle.Terminal{}

func sectionsFor(t *testing.T, text string) []Section {
	t.Helper()
	config, err := configAt(t, text)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := config.Sections("product")
	if err != nil {
		t.Fatal(err)
	}
	return sections
}

func TestCrewOrderShapeAndText(t *testing.T) {
	squad := &Squad{Name: "product", RoomID: "room"}
	preset := presetRows()
	crew := StatusDocument(squad, LayoutCrew, presetStates(LayoutCrew), nil, &preset, statusMembers())
	if names := sectionNames(crew, 0); !slices.Equal(names, []string{"bob", "zed", "amy", "kai"}) {
		t.Fatal(names)
	}
	minimal := StatusDocument(squad, LayoutMinimal, presetStates(LayoutMinimal), nil, &preset, statusMembers())
	if names := sectionNames(minimal, 0); !slices.Equal(names, []string{"bob", "kai", "amy", "zed"}) {
		t.Fatal(names)
	}
	want := "squad product · lead sol · layout crew\n\n" +
		"LEAD\n" +
		"  ◆  sol  -        waiting on you: lead items stay in the header\n\n" +
		"MEMBERS 4\n" +
		"  ◆  bob  blocked  waiting on you: approve the plan\n" +
		"  ○  zed  working\n" +
		"  ○  amy  review\n" +
		"  ○  kai  custom\n"
	if got := StatusText(crew, plain); got != want {
		t.Fatalf("%q", got)
	}
	since := nowMS() - 32*60_000
	Path(crew, "squad").(*Object).Set("idleAlert", Obj("enabled", true, "afterMs", Num(1_800_000)))
	rows := Path(Path(crew, "sections").([]any)[0], "rows").([]any)
	rows[1].(*Object).Set("idleAlert", Obj("state", "over", "sinceMs", Num(int64(since))))
	rows[2].(*Object).Set("idleAlert", Obj("state", "excepted", "reason", "hold", "sinceMs", Num(int64(since))))
	on := StatusText(crew, plain)
	if !strings.HasPrefix(on, "squad product · lead sol · layout crew · idle alert 30m\n") || strings.Count(on, "◷ idle 32m") != 1 || !strings.Contains(on, "zed  working  ◷ idle 32m") {
		t.Fatal(on)
	}
}

func TestUserSectionsFilterSortAndKeepTheRest(t *testing.T) {
	squad := &Squad{Name: "product", RoomID: "room"}
	preset := presetRows()
	sections := sectionsFor(t, "[[squad.product.section]]\ntitle = \"Needs me\"\nfilter = \"pending or state = blocked\"\n[[squad.product.section]]\ntitle = \"Everyone\"\nsort = [\"-name\"]\n[[squad.product.section]]\ntitle = \"Empty\"\nfilter = \"state = merged\"\n")
	document := StatusDocument(squad, LayoutCrew, presetStates(LayoutCrew), sections, &preset, statusMembers())
	if !slices.Equal(sectionNames(document, 0), []string{"bob"}) || !slices.Equal(sectionNames(document, 1), []string{"zed", "kai", "bob", "amy"}) || len(sectionNames(document, 2)) != 0 {
		t.Fatal(Encode(document))
	}
	rendered := StatusText(document, plain)
	if !strings.Contains(rendered, "NEEDS ME 1\n  ◆  bob  blocked  waiting on you") || !strings.HasSuffix(rendered, "EMPTY 0\n    (no members)\n") {
		t.Fatalf("%q", rendered)
	}
	rest := StatusDocument(squad, LayoutCrew, presetStates(LayoutCrew), sectionsFor(t, "[[squad.product.section]]\ntitle = \"Needs me\"\nfilter = \"pending\"\n"), &preset, statusMembers())
	if len(Path(rest, "sections").([]any)) != 2 || !slices.Equal(sectionNames(rest, 1), []string{"zed", "amy", "kai"}) || Path(Path(rest, "sections").([]any)[1], "title") != nil {
		t.Fatal(Encode(rest))
	}
}

func TestStatePatternsColorAndOrderRows(t *testing.T) {
	config, err := configAt(t, "[squad.product.states]\ncustom = { sort = 9 }\n[[squad.product.state_patterns]]\nmatch = \"blocked*\"\ncolor = \"blocked\"\nsort = 0\n[[squad.product.state_patterns]]\nmatch = \"review*\"\ncolor = \"review\"\nsort = 3\n[[squad.product.section]]\ntitle = \"All\"\nsort = [\"state\"]\n[squad.product]\nlayout = \"crew\"\n")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := config.States("product")
	sections, _ := config.Sections("product")
	preset := presetRows()
	for _, shape := range [][]Section{nil, sections} {
		members := []*Member{statusMember("unknown", map[string]string{"state": "unknown"}), statusMember("working", map[string]string{"state": "working"}),
			statusMember("review", map[string]string{"state": "review-on-ci"}), statusMember("blocked", map[string]string{"state": "blocked-on-ci"}),
			statusMember("custom", map[string]string{"state": "custom"}), statusMember("missing", map[string]string{})}
		members[0].Colors["state"] = "red"
		document := StatusDocument(&Squad{Name: "product", RoomID: "room"}, LayoutCrew, states, shape, &preset, members)
		if names := sectionNames(document, 0)[:4]; !slices.Equal(names, []string{"blocked", "working", "review", "custom"}) {
			t.Fatal(names)
		}
		rows := Path(Path(document, "sections").([]any)[0], "rows").([]any)
		for i, want := range []string{`"blocked"`, `"working"`, `"review"`} {
			if got := Encode(Path(rows[i], "colors", "state")); got != want {
				t.Fatal(i, got)
			}
		}
		for _, row := range rows[3:] {
			if row.(*Object).Has("colors") {
				t.Fatal(Encode(row))
			}
		}
	}
}

func TestBoundColumnsAreOneValueForRowsSectionsAndSorts(t *testing.T) {
	config, err := configAt(t, "[squad.product]\nlayout = \"crew\"\n[[squad.product.section]]\ntitle = \"Busy\"\nfilter = \"ctx\"\nsort = [\"-ctx\"]\n[squad.product.rows]\ncolumns = [\n  { name = \"member\" },\n  { name = \"ctx\", from = \"session.usage.tokens\", format = \"tokens\" },\n  { name = \"model\", from = \"session.model\" },\n]\n")
	if err != nil {
		t.Fatal(err)
	}
	used := func(name string, tokens int64) *Member {
		m := statusMember(name, map[string]string{"state": "working"})
		m.Seen = Obj("resume", Obj("driver", "claude", "model", "opus", "usage", Obj("tokens", Num(tokens))))
		return m
	}
	sections, _ := config.Sections("product")
	rows, err := config.Rows("product")
	if err != nil {
		t.Fatal(err)
	}
	document := StatusDocument(&Squad{Name: "product", RoomID: "room"}, LayoutCrew, presetStates(LayoutCrew), sections, &rows,
		[]*Member{used("amy", 250_000), statusMember("new", map[string]string{"ctx": "999k"}), used("zed", 487_123), used("kai", 1_234_567)})
	busy := Path(document, "sections").([]any)[0]
	var got []string
	for _, row := range Path(busy, "rows").([]any) {
		got = append(got, textCell(Path(row, "name"))+" "+textCell(Path(row, "fields", "ctx"))+" "+textCell(Path(row, "fields", "model")))
	}
	if !slices.Equal(got, []string{"kai 1.2M opus", "zed 487k opus", "amy 250k opus"}) {
		t.Fatal(got)
	}
	if rest := Path(document, "sections").([]any)[1]; Path(rest, "rows").([]any)[0].(*Object).Get("fields").(*Object).Has("ctx") {
		t.Fatal("unbound value kept")
	}
}

func withRows(document *Object, rows *Rows) *Object {
	value := rows.Value()
	document.Set("columns", value.Get("columns"))
	document.Set("lines", value.Get("lines"))
	return document
}

func TestLsTextUsesConfiguredColumnsAndFitting(t *testing.T) {
	legacy, _ := parseRows(t, "[p.columns]\nshow = [\"member\", \"state\", \"task\"]\n")
	preset := presetRows()
	product := withRows(StatusDocument(&Squad{Name: "product", RoomID: "room-product"}, LayoutCrew, presetStates(LayoutCrew), nil, &preset,
		[]*Member{statusMember("zed", map[string]string{"state": "working", "task": "cache room reads"})}), &legacy)
	if got := StatusText(product, plain); got != "squad product · no lead · layout crew\n\nMEMBERS 1\n  ○  zed  working  cache room reads\n" {
		t.Fatalf("%q", got)
	}
	reviews := withRows(StatusDocument(&Squad{Name: "reviews", RoomID: "room-reviews"}, LayoutCrew, presetStates(LayoutCrew), nil, &preset,
		[]*Member{statusMember("amy", map[string]string{"state": "review"})}), &legacy)
	want := "squad product · no lead · layout crew\n\nMEMBERS 1\n  ○  zed  working  cache room reads\n\nsquad reviews · no lead · layout crew\n\nMEMBERS 1\n  ○  amy  review\n\n◆ needs to know who you are: tmt ops squad me <name>\n"
	if got := StatusText(Obj("squads", []any{product, reviews}, "you", nil), plain); got != want {
		t.Fatalf("%q", got)
	}
	fitted, _ := parseRows(t, "[p.rows]\ncolumns = [{ name = \"member\", width = \"20%\" },\n           { name = \"task\", width = \"40%\", overflow = \"wrap\", max_lines = 2 }]\n")
	task := "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron"
	document := withRows(StatusDocument(&Squad{Name: "p", RoomID: "room-p"}, LayoutMinimal, presetStates(LayoutMinimal), nil, &fitted,
		[]*Member{statusMember("worker", map[string]string{"task": task})}), &fitted)
	before := Encode(document)
	var data []string
	// Without a terminal nothing is cut, so a script or an agent reads it all.
	if text := StatusText(document, plain); !strings.Contains(text, task) || strings.Contains(text, "…") {
		t.Fatalf("%q", text)
	}
	wide := 80
	for _, line := range strings.Split(StatusText(document, clistyle.Terminal{Width: &wide}), "\n") {
		if strings.HasPrefix(line, "  ") {
			data = append(data, line)
		}
	}
	if len(data) != 2 || !strings.Contains(data[0], "worker") || !strings.Contains(data[0], "alpha beta") || !strings.Contains(data[1], "…") || strings.Contains(data[1], "worker") || Encode(document) != before {
		t.Fatalf("%q", data)
	}
	width := 20
	for _, line := range strings.Split(StatusText(document, clistyle.Terminal{Width: &width}), "\n") {
		if strings.HasPrefix(line, "  ") && clistyle.DisplayWidth(line) > 20 {
			t.Fatalf("%q", line)
		}
	}
	board, _ := parseRows(t, "[p.rows]\ncolumns=[{name='member'}, {name='observed',from='usage.w1',width=7}]\nlines=[['member','observed']]")
	observed := withRows(StatusDocument(&Squad{Name: "p", RoomID: "R"}, LayoutCrew, presetStates(LayoutCrew), nil, &board,
		[]*Member{statusMember("worker", map[string]string{"pending": "approve", "observed": "42"})}), &board)
	control := mustDecode(t, Encode(observed))
	control.Set("columns", Path(control, "columns").([]any)[:1])
	control.Set("lines", []any{Path(control, "lines").([]any)[0].([]any)[:1]})
	Path(Path(observed, "sections").([]any)[0], "rows").([]any)[0].(*Object).Get("fields").(*Object).Set("observed", "999")
	if StatusText(observed, plain) != StatusText(control, plain) {
		t.Fatal("board-only value shown")
	}
}
