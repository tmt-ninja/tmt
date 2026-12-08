package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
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
			data, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			file = string(data)
			if fail {
				return "", errors.New("read-only")
			}
			return "/state/restore-last.json", nil
		})
		data, err := json.Marshal(report.JSON())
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
	// Native write_report (:30-48): a document over 1 MiB loses windows,
	// panes and revival and gains truncated, in the file and in what is
	// printed, since native prints the document it wrote.
	t.Run("a document over the limit is truncated in both", func(t *testing.T) {
		large := empty
		large.Panes = []workspace.RestoreCoordinate{{Recorded: strings.Repeat("x", 1024*1024)}}
		const truncated = `,"status":"completed","sessions":[],"fallbacks":[],"failures":[],"truncated":true`
		file, printed := settle(false, false, large)
		if want := head + `false` + truncated + `}`; file != want {
			t.Errorf("file\n got %.300s\nwant %s", file, want)
		}
		if want := head + `false` + truncated + `,"report":"/state/restore-last.json"}`; printed != want {
			t.Errorf("printed\n got %.300s\nwant %s", printed, want)
		}
	})
	// Native's failed document (:558-559): version, status, error.
	t.Run("a failed restore's file", func(t *testing.T) {
		data, err := json.Marshal(failedRestoreDocument(&output.Failure{Code: "WORKSPACE_RESTORE_UNAVAILABLE", Message: "stopped"}))
		const want = `{"version":1,"status":"failed","error":{"code":"WORKSPACE_RESTORE_UNAVAILABLE","message":"stopped"}}`
		if err != nil || string(data) != want {
			t.Errorf("failed file\n got %s (%v)\nwant %s", data, err, want)
		}
	})
}
