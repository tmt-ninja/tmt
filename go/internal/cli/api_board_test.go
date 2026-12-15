package cli

import (
	"reflect"
	"strings"
	"testing"
)

// The board operations postdate the frozen native CLI. Use the ordinary
// commands of the same executable as the independent wire oracle.
func TestBoardSessionMatchesCLIWithoutChangingRecords(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		w.createdIdentity("Board Ada")
		w.jsonCommand("config", "set", "user.name", "Board Ada", "--global")
		listed := w.jsonCommand("ls")
		shown := w.jsonCommand("config", "show")
		flow := w.jsonCommand("x", "flow", "--since", "1h", "--bucket", "30m")
		before := w.everyTable()
		var stdin strings.Builder
		for _, op := range []string{"capabilities", "board.members", "board.config", "board.flow", "board.flow"} {
			stdin.WriteString(apiLine(op, map[string]any{}) + "\n")
		}
		result := w.must(w.start(w.sandbox, nil, []byte(stdin.String()), "api", "--session"))
		frames := ndjsonFrames(t, result.Stdout)
		if result.ExitCode != 0 || len(result.Stderr) != 0 || len(frames) != 5 {
			t.Fatalf("session %+v %q", frames, result.Stderr)
		}
		for _, op := range []string{"board.members", "board.config", "board.flow"} {
			if !containsValue(frames[0]["operations"].([]any), op) {
				t.Fatalf("unadvertised %s", op)
			}
		}
		if !reflect.DeepEqual(frames[1], listed) {
			t.Fatalf("members %+v want %+v", frames[1], listed)
		}
		config := map[string]any{
			"paths":      map[string]any{"global": field(shown, "paths.global")},
			"resolved":   map[string]any{"theme": field(shown, "resolved.theme"), "user": field(shown, "resolved.user")},
			"sources":    map[string]any{"user": field(shown, "sources.user")},
			"themeError": shown["themeError"],
		}
		if !reflect.DeepEqual(frames[2], config) {
			t.Fatalf("config %+v want %+v", frames[2], config)
		}
		for _, doc := range frames[3:] {
			if token, ok := doc["cursor"].(string); !ok || token == "" || doc["unchanged"] != false {
				t.Fatalf("missing full snapshot %+v", doc)
			}
			if !reflect.DeepEqual(doc["rows"], flow["rows"]) || doc["bucketMs"] != flow["bucketMs"] {
				t.Fatalf("flow %+v want %+v", doc, flow)
			}
		}
		if !reflect.DeepEqual(before, w.everyTable()) {
			t.Fatal("board reads changed stored rows")
		}
		w.requireNoTmux()
	})
}
