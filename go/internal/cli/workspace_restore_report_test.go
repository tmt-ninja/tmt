package cli

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// The tmux restore's two documents are native's bytes
// (workspace_restore_command.rs:572-584): the report file is written from
// the literal before `report` is assigned, so it has no report member and
// always has `revival`; the printed document ends with `report` and loses
// `revival` only when a layout-only restore revived nothing.
func TestWorkspaceRestoreDocumentsAreNativeBytes(t *testing.T) {
	const head = `{"version":1,"socket":"/tmp/s","name":null,"generation":null,"digest":"d","layoutOnly":`
	const body = `,"status":"completed","sessions":[],"windows":[],"panes":[],"fallbacks":[],"failures":[]`
	settle := func(layoutOnly bool, fail bool, result workspace.LayoutRestoreResult) (file, printed string) {
		t.Helper()
		report := workspaceRestoreReport{Version: 1, Socket: "/tmp/s", Digest: "d", LayoutOnly: layoutOnly,
			Status: "completed", LayoutRestoreResult: result}
		report.settle(func(document any) (string, error) {
			// The bytes handed to the writer are the file's bytes.
			data, ok := document.(json.RawMessage)
			if !ok {
				t.Fatalf("the report file is written from %T, want the document's own bytes", document)
			}
			file = string(data)
			if fail {
				return "", errors.New("read-only")
			}
			return "/state/restore-last.json", nil
		})
		// As output prints it: no HTML escaping.
		data, err := restoreJSON(report.JSON())
		if err != nil {
			t.Fatal(err)
		}
		return file, string(data)
	}
	empty := workspace.LayoutRestoreResult{Sessions: []workspace.RestoreSessionResult{}, Windows: []workspace.RestoreCoordinate{},
		Panes: []workspace.RestoreCoordinate{}, Fallbacks: []workspace.RestoreFallback{}, Failures: []string{}}
	for _, test := range []struct {
		name          string
		layoutOnly    bool
		fail          bool
		file, printed string
	}{
		{"a full restore that revives nothing keeps an empty revival", false, false,
			head + `false` + body + `,"revival":[]}`,
			head + `false` + body + `,"revival":[],"report":"/state/restore-last.json"}`},
		{"a layout-only restore prints no revival, and its file still has it", true, false,
			head + `true` + body + `,"revival":[]}`,
			head + `true` + body + `,"report":"/state/restore-last.json"}`},
		{"an unwritten report prints null", false, true,
			head + `false` + body + `,"revival":[]}`,
			head + `false` + body + `,"revival":[],"report":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			file, printed := settle(test.layoutOnly, test.fail, empty)
			if file != test.file {
				t.Errorf("file\n got %s\nwant %s", file, test.file)
			}
			if printed != test.printed {
				t.Errorf("printed\n got %s\nwant %s", printed, test.printed)
			}
		})
	}
	// serde_json escapes none of `<`, `>` and `&`.
	t.Run("a failure text keeps its angle brackets and ampersand", func(t *testing.T) {
		marked := empty
		marked.Failures = []string{"Session <a&b>: stopped"}
		const failures = `"failures":["Session <a&b>: stopped"]`
		file, printed := settle(false, false, marked)
		if !strings.Contains(file, failures) || !strings.Contains(printed, failures) {
			t.Errorf("file %s\nprinted %s\nwant both to hold %s", file, printed, failures)
		}
	})
	// Over 1 MiB the pane numbers go. Nobody who was saved goes unnamed, and
	// the board finds each row by its recorded pane.
	t.Run("a document over the limit still names everybody in both", func(t *testing.T) {
		large := empty
		large.Panes = []workspace.RestoreCoordinate{{Recorded: strings.Repeat("x", 1024*1024)}}
		large.Revival = []workspace.RestoreOmission{
			{Recorded: "%1", Native: new("%7"), Name: "alice", Status: "started", Message: "resumed", Steps: &workspace.StartSteps{}},
			{Recorded: "%2", Name: "bob", Status: "needs_you", Message: "needs you (its folder is gone)"}}
		const truncated = `,"status":"completed","sessions":[],"windows":[],"revival":[` +
			`{"recorded":"%1","name":"alice","status":"started","message":"resumed"},` +
			`{"recorded":"%2","name":"bob","status":"needs_you","message":"needs you (its folder is gone)"}` +
			`],"fallbacks":[],"failures":[],"truncated":true`
		file, printed := settle(false, false, large)
		if want := head + `false` + truncated + `}`; file != want {
			t.Errorf("file\n got %.600s\nwant %s", file, want)
		}
		if want := head + `false` + truncated + `,"report":"/state/restore-last.json"}`; printed != want {
			t.Errorf("printed\n got %.600s\nwant %s", printed, want)
		}
	})
	// The real writer keeps the document's bytes.
	t.Run("the written file is the document", func(t *testing.T) {
		root := home.Root{Dir: t.TempDir()}
		marked := empty
		marked.Failures = []string{"Session <a&b>: stopped"}
		report := workspaceRestoreReport{Version: 1, Socket: "/tmp/s", Digest: "d", Status: "partial", LayoutRestoreResult: marked}
		report.settle(func(document any) (string, error) { return workspace.WriteRestoreReport(root, document) })
		if report.Report == nil {
			t.Fatal("the report was not written")
		}
		data, err := os.ReadFile(*report.Report)
		const want = head + `false,"status":"partial","sessions":[],"windows":[],"panes":[],"fallbacks":[],` +
			`"failures":["Session <a&b>: stopped"],"revival":[]}`
		if err != nil || string(data) != want {
			t.Errorf("file\n got %s (%v)\nwant %s", data, err, want)
		}
	})
	// Native's failed document (:558-559): version, status, error.
	t.Run("a failed restore's file", func(t *testing.T) {
		data, err := restoreJSON(failedRestoreDocument(&output.Failure{Code: "WORKSPACE_RESTORE_UNAVAILABLE", Message: "stopped"}))
		const want = `{"version":1,"status":"failed","error":{"code":"WORKSPACE_RESTORE_UNAVAILABLE","message":"stopped"}}`
		if err != nil || string(data) != want {
			t.Errorf("failed file\n got %s (%v)\nwant %s", data, err, want)
		}
	})
}
