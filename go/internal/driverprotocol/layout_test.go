package driverprotocol

import (
	"maps"
	"strings"
	"testing"
)

type object = map[string]any

func layoutSplit(first, second any) object {
	return object{"split": "columns", "ratio": 0.37, "first": first, "second": second}
}

func layoutWindow(id string, edits object) object {
	window := object{"id": id, "name": "team", "active": false, "focused": nil, "zoomed": false, "floating": []any{},
		"root": object{"pane": "term_" + id}}
	maps.Copy(window, edits)
	return window
}

func layoutAnswer(serverID any, sessions ...any) object {
	return object{"ok": object{"serverId": serverID, "sessions": append([]any{}, sessions...)}}
}

func layoutSession(id string, windows ...any) object {
	return object{"id": id, "name": "work", "windows": append([]any{}, windows...)}
}

func TestDecodeLayout(t *testing.T) {
	g := herdrGrammar(t)
	decode := func(answer object) (LayoutResponse, *DecodeError) {
		t.Helper()
		found, refused, err := Decode[*Grammar, LayoutResponse](g, mustJSON(t, answer))
		if refused != nil {
			t.Fatal(refused)
		}
		return found, err
	}
	whole := layoutSession("s1", layoutWindow("1", object{"active": true, "focused": "term_3", "zoomed": true, "later": 1,
		"root":     layoutSplit(object{"pane": "term_1"}, object{"split": "rows", "ratio": 0.6, "first": object{"pane": "term_2"}, "second": object{"pane": "term_3"}}),
		"floating": []any{"term_4"}}))
	whole["detached"] = []any{"term_5"}
	found, err := decode(layoutAnswer("a4146a9d-85f1", whole, layoutSession("s2")))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(found.Sessions[0].Windows[0].Root.Panes(), " "); got != "term_1 term_2 term_3" {
		t.Fatalf("the tree holds %q", got)
	}
	if _, err := decode(layoutAnswer(nil)); err != nil {
		t.Fatalf("a server without sessions is refused: %v", err)
	}

	deep := object{"pane": "term_0"}
	for range 65 {
		deep = layoutSplit(object{"pane": "term_1"}, deep)
	}
	detachedTwice := layoutSession("s1", layoutWindow("1", nil))
	detachedTwice["detached"] = []any{"term_1"}
	window := func(edits object) object { return layoutAnswer(nil, layoutSession("s1", layoutWindow("1", edits))) }
	for name, bad := range map[string]object{
		"pane twice in the tree":     window(object{"root": layoutSplit(object{"pane": "term_1"}, object{"pane": "term_1"})}),
		"pane in tree and floating":  window(object{"floating": []any{"term_1"}}),
		"pane in window and out":     layoutAnswer(nil, detachedTwice),
		"pane in two windows":        layoutAnswer(nil, layoutSession("s1", layoutWindow("1", nil), layoutWindow("2", object{"root": object{"pane": "term_1"}}))),
		"window twice":               layoutAnswer(nil, layoutSession("s1", layoutWindow("1", nil), layoutWindow("1", object{"root": object{"pane": "term_2"}}))),
		"session twice":              layoutAnswer(nil, layoutSession("s1"), layoutSession("s1")),
		"two active windows":         layoutAnswer(nil, layoutSession("s1", layoutWindow("1", object{"active": true}), layoutWindow("2", object{"active": true}))),
		"empty window":               window(object{"root": nil}),
		"focus elsewhere":            window(object{"focused": "term_9"}),
		"zoomed without a focus":     window(object{"zoomed": true}),
		"foreign pane ID":            window(object{"root": object{"pane": "%1"}}),
		"empty cell":                 window(object{"root": object{}}),
		"pane and split":             window(object{"root": object{"pane": "term_1", "split": "rows", "ratio": 0.5, "first": object{"pane": "term_2"}, "second": object{"pane": "term_3"}}}),
		"parts without a split":      window(object{"root": object{"pane": "term_1", "first": object{"pane": "term_2"}}}),
		"half a split":               window(object{"root": layoutSplit(object{"pane": "term_1"}, nil)}),
		"unknown split":              window(object{"root": object{"split": "diagonal", "ratio": 0.5, "first": object{"pane": "term_1"}, "second": object{"pane": "term_2"}}}),
		"ratio of the whole":         window(object{"root": object{"split": "rows", "ratio": 1, "first": object{"pane": "term_1"}, "second": object{"pane": "term_2"}}}),
		"too deep":                   window(object{"root": deep}),
		"control character in name":  window(object{"name": "a\x1bb"}),
		"long name":                  window(object{"name": strings.Repeat("n", 257)}),
		"window ID with a space":     layoutAnswer(nil, layoutSession("s1", layoutWindow("1 2", object{"root": object{"pane": "term_1"}}))),
		"session ID too long":        layoutAnswer(nil, layoutSession(strings.Repeat("s", 65))),
		"empty server ID":            layoutAnswer(""),
		"missing server ID":          {"ok": object{"sessions": []any{}}},
		"missing sessions":           {"ok": object{"serverId": nil}},
		"no answer about the window": layoutAnswer(nil, layoutSession("s1", object{"id": "1"})),
	} {
		if _, err := decode(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
