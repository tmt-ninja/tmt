package driverprotocol

import (
	"maps"
	"strings"
	"testing"
)

func TestDecodeHostStatus(t *testing.T) {
	session := func(id string) any { return object{"id": id, "name": "work"} }
	many := make([]any, 0, 257)
	for i := range 257 {
		many = append(many, session(strings.Repeat("a", i%60+1)+string(rune('a'+i/60))))
	}
	for name, test := range map[string]struct {
		edits object
		good  bool
	}{
		"running":                  {object{}, true},
		"truncated":                {object{"truncated": true}, true},
		"empty truncated":          {object{"truncated": true, "sessions": []any{}}, false},
		"key setup":                {object{"keys": object{}}, false},
		"not installed":            {object{"installed": false, "running": false, "version": nil, "sessions": []any{}}, true},
		"not running":              {object{"running": false, "sessions": []any{}}, true},
		"runs without a program":   {object{"installed": false}, false},
		"sessions without running": {object{"running": false}, false},
		"empty version":            {object{"version": ""}, false},
		"long version":             {object{"version": strings.Repeat("1", 65)}, false},
		"a session twice":          {object{"sessions": []any{session("s1"), session("s1")}}, false},
		"a bad session":            {object{"sessions": []any{session("S 1")}}, false},
		"257 sessions":             {object{"sessions": many}, false},
		"no version member":        {object{"version": "gone"}, false},
	} {
		answer := object{"installed": true, "running": true, "version": "1.0.1", "sessions": []any{session("s1")}, "keys": nil, "truncated": false}
		maps.Copy(answer, test.edits)
		if name == "no version member" {
			delete(answer, "version")
		}
		_, refused, err := Decode[*Grammar, HostStatusResponse](herdrGrammar(t), mustJSON(t, object{"ok": answer}))
		if refused != nil || (err == nil) != test.good {
			t.Errorf("%s: %v, %v", name, refused, err)
		}
	}
}

func TestHostStatusTitle(t *testing.T) {
	caps := herdrLike()
	for _, title := range []string{"", "a\nb", strings.Repeat("x", 33), "Terminal"} {
		caps.Title = &title
		if _, err := GrammarFromCapabilities(&caps); (err == nil) != (title == "Terminal") {
			t.Fatalf("title %q: %v", title, err)
		}
	}
}
