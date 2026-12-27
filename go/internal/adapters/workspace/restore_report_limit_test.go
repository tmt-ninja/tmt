package workspace

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native write_report (tmt-cli workspace_restore_command.rs :30-48) writes
// one document for both hosts: over the limit it removes windows, panes,
// revival and members from the object it holds, sets truncated, and writes
// what is left, whatever its size. Here a list with names stays, as short rows. The object is serde_json's map under
// preserve_order (rust/Cargo.toml), whose remove is swap_remove: the last
// member takes the removed one's place. truncated is inserted last.
func TestRestoreReportOverTheLimitIsWrittenAsNative(t *testing.T) {
	big := strings.Repeat("x", maxDocumentBytes)
	// early has a removed member before two others: its removal moves the
	// last member into its place.
	type early struct {
		Version int      `json:"version"`
		Members []string `json:"members"`
		Status  string   `json:"status"`
		Error   string   `json:"error"`
	}
	// said already has the member native inserts: it is last, so the
	// removal moves it, and the insert then sets it where it is.
	type said struct {
		Version   int      `json:"version"`
		Members   []string `json:"members"`
		Status    string   `json:"status"`
		Error     string   `json:"error"`
		Truncated bool     `json:"truncated"`
	}
	type document struct {
		Version int      `json:"version"`
		Status  string   `json:"status"`
		Members []string `json:"members,omitempty"`
		Windows []string `json:"windows,omitempty"`
		Error   string   `json:"error"`
	}
	// builtin has the members of native's built-in document in its order
	// (workspace_restore_command/builtin.rs :441-455), before `report` is
	// assigned: the file never holds that member.
	type builtin struct {
		Version    int      `json:"version"`
		Host       string   `json:"host"`
		Name       *string  `json:"name"`
		Generation *string  `json:"generation"`
		Digest     string   `json:"digest"`
		Fresh      bool     `json:"fresh"`
		Status     string   `json:"status"`
		Members    []string `json:"members"`
		Failures   []string `json:"failures"`
	}
	for _, test := range []struct {
		name string
		in   any
		want string
	}{
		// Native's own unit (workspace_restore_command.rs :1168-1177).
		{"native's unit: the per-pane lists go, the verdict stays",
			map[string]any{"status": "partial", "panes": []string{big}},
			`{"status":"partial","truncated":true}`},
		{"the built-in document's failures take its members' place",
			builtin{Version: 1, Host: "pty", Digest: "d", Fresh: true, Status: "partial", Members: []string{big}, Failures: []string{"f"}},
			`{"version":1,"host":"pty","name":null,"generation":null,"digest":"d","fresh":true,"status":"partial","failures":["f"],"truncated":true}`},
		{"a removed member's place is taken by the last one",
			early{Version: 1, Members: []string{big}, Status: "partial", Error: "e"},
			`{"version":1,"error":"e","status":"partial","truncated":true}`},
		{"truncated already there keeps the place the removals left it",
			said{Version: 1, Members: []string{big}, Status: "partial", Error: "e"},
			`{"version":1,"truncated":true,"status":"partial","error":"e"}`},
		{"the built-in document loses its members and says so, in its own order",
			document{Version: 1, Status: "partial", Members: []string{big}, Error: "e"},
			`{"version":1,"status":"partial","error":"e","truncated":true}`},
		{"a document still over the limit without them is written as it is",
			document{Version: 1, Status: "failed", Windows: []string{"w"}, Error: big},
			`{"version":1,"status":"failed","error":"` + big + `","truncated":true}`},
		{"every member keeps its name, its state and the reason",
			map[string]any{"members": []BuiltinRestoreRow{{IdentityID: "id", Name: "worker", Status: "failed", Reason: "ended", Message: "failed (ended)",
				Retry: new("tmt resume -- worker"), Tail: &big}}},
			`{"members":[{"identityId":"id","name":"worker","status":"failed","reason":"ended","message":"failed (ended)","retry":"tmt resume -- worker"}],"truncated":true}`},
		{"every pane of an open in another host does too",
			map[string]any{"panes": []OpenedPane{{RestoreOmission{Recorded: "%1", Native: &big, Name: "worker", Status: "needs_you", Message: "needs you (<why>)"}, "core"}}},
			`{"panes":[{"recorded":"%1","name":"worker","status":"needs_you","message":"needs you (<why>)","session":"core"}],"truncated":true}`},
		{"a document within the limit is written whole",
			document{Version: 1, Status: "restored", Windows: []string{"w"}, Error: ""},
			`{"version":1,"status":"restored","windows":["w"],"error":""}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			path, err := WriteBuiltinRestoreReport(root, test.in)
			if err != nil {
				t.Fatalf("the report was refused: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != test.want {
				show := func(text string) string {
					if len(text) > 160 {
						return text[:80] + " ... " + text[len(text)-70:]
					}
					return text
				}
				t.Errorf("report file (%d bytes)\n got: %s\nwant: %s", len(got), show(string(got)), show(test.want))
			}
		})
	}
}
