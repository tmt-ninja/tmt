package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
)

// The built-in restore's two documents are native's bytes
// (workspace_restore_command/builtin.rs :441-457, write_report
// workspace_restore_command.rs :30-48): the report file is written from the
// document before `report` is assigned, so it has no report member; what is
// printed is that same document, as written, with `report` added last (null
// when the file could not be written). Over the limit a member's output is
// left out and `truncated` is set, in the file and in print; who it is and why
// it does not run stays.
func TestBuiltinWorkspaceRestoreDocumentsAreNativeBytes(t *testing.T) {
	const head = `{"version":1,"host":"pty","name":null,"generation":"g1","digest":"d","fresh":false,"status":"partial"`
	settle := func(tail *string, fail bool) (file, printed string) {
		t.Helper()
		generation := "g1"
		report := builtinRestoreReport{Version: 1, Host: "pty", Generation: &generation, Digest: "d", Status: "partial",
			Members:  []workspace.BuiltinRestoreRow{{IdentityID: "i", Name: "Member", Status: "failed", Reason: "r", Message: "m <&>", Tail: tail}},
			Failures: []string{"f <&>"}}
		report.settle(func(document any) (string, error) {
			// The file's bytes: the document's own when it is given as
			// bytes, else what the writer would encode.
			data, ok := document.(json.RawMessage)
			if !ok {
				encoded, err := restoreJSON(document)
				if err != nil {
					t.Fatal(err)
				}
				data = encoded
			}
			// The writer's own step for a document over the limit.
			limited, err := workspace.LimitRestoreReport(data)
			if err != nil {
				t.Fatal(err)
			}
			file = string(limited)
			if fail {
				return "", errors.New("read-only")
			}
			return "/state/restore-last-pty.json", nil
		})
		data, err := restoreJSON(report.JSON())
		if err != nil {
			t.Fatal(err)
		}
		return file, string(data)
	}
	const row = `,"members":[{"identityId":"i","name":"Member","cwd":null,"status":"failed","reason":"r","message":"m <&>","retry":null,"tail":null}]`
	const failures = `,"failures":["f <&>"]`
	const short = `,"members":[{"identityId":"i","name":"Member","status":"failed","reason":"r","message":"m <&>"}]`
	big := strings.Repeat("x", 1024*1024)
	for _, test := range []struct {
		name          string
		tail          *string
		fail          bool
		file, printed string
	}{
		{"the file has no report member and the printed document ends with it", nil, false,
			head + row + failures + `}`,
			head + row + failures + `,"report":"/state/restore-last-pty.json"}`},
		{"an unwritten report prints null", nil, true,
			head + row + failures + `}`,
			head + row + failures + `,"report":null}`},
		{"over the limit every member is still named, in the file and in print", &big, false,
			head + short + failures + `,"truncated":true}`,
			head + short + failures + `,"truncated":true,"report":"/state/restore-last-pty.json"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			file, printed := settle(test.tail, test.fail)
			show := func(text string) string {
				if len(text) > 400 {
					return text[:200] + " ... " + text[len(text)-160:]
				}
				return text
			}
			if file != test.file {
				t.Errorf("report file\n got: %s\nwant: %s", show(file), show(test.file))
			}
			if printed != test.printed {
				t.Errorf("printed document\n got: %s\nwant: %s", show(printed), show(test.printed))
			}
		})
	}
}
