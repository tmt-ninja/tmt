package ops

import (
	"slices"
	"testing"
)

// Ports of action.rs tests.
func actionRow(t *testing.T) any {
	t.Helper()
	row, err := Decode([]byte(`{"name":"auth-fix","state":"blocked","pending":null,"note":"needs a call",
		"pane":{"id":"%5","target":"crew:2.0","cwd":"/w/app 3"},
		"fields":{"task":"rotate; $(rm -rf ~) ` + "`id`" + ` \"quoted\" *.rs","worktree":"-rf /","pr_link":"https://example.com/pull/412"}}`))
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func mustAction(t *testing.T, line string) *Action {
	t.Helper()
	a, problem := ParseAction(line)
	if problem != "" {
		t.Fatalf("%q: %s", line, problem)
	}
	return a
}

func TestActionsParseFillAndRefuseLikeNative(t *testing.T) {
	row := actionRow(t)
	argv, problem := mustAction(t, `run code --wait "{cwd} (lead)" --task={task} --dir={worktree}`).Argv(row)
	want := []string{"code", "--wait", "/w/app 3 (lead)", "--task=rotate; $(rm -rf ~) `id` \"quoted\" *.rs", "--dir=-rf /"}
	if problem != "" || !slices.Equal(argv, want) {
		t.Fatalf("run = %q, %s", argv, problem)
	}
	if _, problem := mustAction(t, "run code --wait {worktree}").Argv(row); problem != "worktree starts with '-' and would be read as an option; refused" {
		t.Fatal(problem)
	}
	if _, problem := mustAction(t, "run code {pending}").Argv(row); problem != "pending is empty for this row" {
		t.Fatal(problem)
	}
	copied, _ := mustAction(t, "copy - [{name}]({pr_link}) {state}").Args[0].Fill(TemplateParameters{Row: row})
	if copied != "- [auth-fix](https://example.com/pull/412) blocked" {
		t.Fatal(copied)
	}
	if mustAction(t, "copy").Args[0].Source() != defaultCopy || len(mustAction(t, "open").Args) != 0 {
		t.Fatal("copy/open defaults")
	}
	if l, _ := mustAction(t, "annotate").Args[0].Literal(); l != "lead" {
		t.Fatal("annotate default")
	}
	for _, d := range []string{"left", "right", "up", "down"} {
		if l, _ := mustAction(t, "swap "+d).Args[0].Literal(); l != d {
			t.Fatal(d)
		}
	}
	board, _ := Decode([]byte(`{"name":"a; $(touch /never)","fields":{"board_pane":"%99"}}`))
	pane := mustAction(t, "run echo {board_pane} {{left-of}} {name}")
	if !pane.NeedsBoardPane() {
		t.Fatal("board pane")
	}
	if _, problem := pane.Argv(board); problem == "" {
		t.Fatal("board_pane from row data")
	}
	if argv, _ := pane.ArgvWithBoardPane(board, "%1"); !slices.Equal(argv, []string{"echo", "%1", "{left-of}", "a; $(touch /never)"}) {
		t.Fatal(argv)
	}
	for _, line := range []string{"launch", "jump now", "open {a} {b}", "run", "run {program}", "run ./local", "run code {Bad}", "run code {unclosed", "run code }", "run code \"open", "annotate everyone", "copy {two words}", "refresh please", "swap", "swap next", "swap {pane}", "swap left right"} {
		if _, problem := ParseAction(line); problem == "" {
			t.Errorf("%q parsed", line)
		}
	}
	for _, event := range []string{"enter", "o", "Y", "x", "f5", "ctrl-r", "click", "double-click", "j", "k", "q", "/", "?", "up", "down", "left", "right"} {
		if !validEvent(event) {
			t.Errorf("%q invalid", event)
		}
	}
	for _, event := range []string{"ctrl-c", "ctrl-", "hold", "f13", "", "ab", "é", "alt-", "alt-click", "alt-double-click", "alt-B", "alt-ctrl-b"} {
		if validEvent(event) {
			t.Errorf("%q valid", event)
		}
	}
	line := "x"
	if _, problem := parseBindings([]bindingEntry{{"esc", &line}}, "bind"); problem != "`bind.esc`: Esc is reserved for stepping back; use `q` to quit" {
		t.Fatal(problem)
	}
}
