package colabdecoder

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestProjectOnlyReadMatchesTheFullReply asks every native read frame again
// without its merged state: the same verdict and projection, nothing merged.
func TestProjectOnlyReadMatchesTheFullReply(t *testing.T) {
	reads, refused := 0, 0
	for _, row := range readNativeRows(t) {
		request, err := readRequest(strings.NewReader(row.Frame))
		if err != nil {
			t.Fatal(err)
		}
		if request.MergeOnly || request.Records != nil {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			full, fullErr := execute(request, false)
			only := request
			only.ProjectOnly = true
			reply, err := execute(only, false)
			if (err == nil) != (fullErr == nil) {
				t.Fatalf("project-only verdict %v; full verdict %v", err, fullErr)
			}
			if err != nil {
				refused++
				return
			}
			reads++
			want, got := replyFields(t, full), replyFields(t, reply)
			if want["merged"] == "" || got["merged"] != "" {
				t.Fatalf("merged: full %q, project-only %q", want["merged"], got["merged"])
			}
			if !reflect.DeepEqual(got["projection"], want["projection"]) {
				t.Fatalf("projection = %v; want %v", got["projection"], want["projection"])
			}
		})
	}
	if reads == 0 || refused == 0 {
		t.Fatalf("corpus covered %d reads and %d refusals; want both", reads, refused)
	}
}

func replyFields(t *testing.T, reply []byte) map[string]any {
	t.Helper()
	value, err := decodeProjectionJSON(reply)
	if err != nil {
		t.Fatal(err)
	}
	return value.(map[string]any)
}

// TestProjectOnlyNeverDropsAnEdit: a merge and an own edit answer with an
// update, so neither may ask for a reply without one.
func TestProjectOnlyNeverDropsAnEdit(t *testing.T) {
	frame := `{"version":1,"namespace":"own","baseline":"","updates":[],"project_only":true`
	if request, err := readRequest(strings.NewReader(frame + "}")); err != nil || !request.ProjectOnly {
		t.Fatalf("plain read = %+v, %v", request, err)
	}
	for _, extra := range []string{`,"merge_only":true`, `,"records":[]`} {
		if _, err := readRequest(strings.NewReader(frame + extra + "}")); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s = %v; want refused", extra, err)
		}
	}
	for _, c := range []struct {
		batch     Batch
		mergeOnly bool
		want      bool
	}{
		{Batch{Namespace: "own"}, false, true},
		{Batch{Namespace: "own"}, true, false},
		{Batch{Namespace: "own", Records: json.RawMessage(`[]`)}, false, false},
	} {
		sent, err := readRequest(strings.NewReader(string(wireBatch(c.batch, c.mergeOnly, false))))
		if err != nil || sent.ProjectOnly != c.want {
			t.Fatalf("%+v merge=%v sends project_only %v, %v", c.batch, c.mergeOnly, sent.ProjectOnly, err)
		}
	}
}
