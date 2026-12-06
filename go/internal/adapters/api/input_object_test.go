package api

import (
	"fmt"
	"strings"
	"testing"
)

// Native api.rs::an_array_input_is_refused_for_every_operation (#7163): v1 input is an
// object. An array is refused for every operation, including the ones whose fields are
// all optional, and a non-empty array never binds by position.
func TestArrayInputIsRefusedForEveryOperation(t *testing.T) {
	refused := func(body string) bool {
		_, fault := Decode([]byte(body))
		return fault != nil && fault.Code == "API_INPUT_INVALID"
	}
	for _, operation := range []string{"forms.list", "references.resolve", "terminal.saved.list"} {
		object := fmt.Sprintf(`{"version":1,"operation":%q,"input":{}}`, operation)
		if _, fault := Decode([]byte(object)); fault != nil {
			t.Errorf("%s refuses an object: %v", operation, fault)
		}
		if array := fmt.Sprintf(`{"version":1,"operation":%q,"input":[]}`, operation); !refused(array) {
			t.Errorf("%s admits an array", operation)
		}
	}
	positional := `{"version":1,"operation":"references.resolve","input":[["00000000-0000-4000-8000-000000000001"],[]]}`
	if !refused(positional) {
		t.Errorf("admitted %s", positional)
	}
	for _, operation := range supportedOperations() {
		for _, input := range []string{"[]", " [{}]", "null", "1", `"text"`} {
			body := fmt.Sprintf(`{"version":1,"operation":%q,"identity":"A","input":%s}`, operation, input)
			if !refused(body) {
				t.Errorf("admitted %s", body)
			}
		}
	}
	// The version check still comes first: an unsupported version with an array input
	// names the version, as native does.
	if _, fault := Decode([]byte(`{"version":2,"operation":"forms.list","input":[]}`)); fault == nil ||
		fault.Code != "API_VERSION_UNSUPPORTED" {
		t.Errorf("version 2 with an array = %v", fault)
	}
	if _, fault := Decode([]byte("{\"version\":1,\"operation\":\"forms.list\",\"input\":\n {}}")); fault != nil {
		t.Errorf("leading whitespace before the object: %v", fault)
	}
}

// TestNonObjectInputAnswersMatchNativeBytes sends non-object inputs to both runtimes and
// compares the answer bytes, exit code, stderr and changed rows.
func TestNonObjectInputAnswersMatchNativeBytes(t *testing.T) {
	bodies := []string{
		`{"version":1,"operation":"forms.list","input":[]}`,
		`{"version":1,"operation":"tick.status","input":null}`,
		`{"version":1,"operation":"references.resolve","input":[["00000000-0000-4000-8000-000000000001"],[]]}`,
		`{"version":1,"operation":"storage.root","input":1}`,
		`{"version":1,"operation":"keptReplies.list","input":"text"}`,
		`{"version":2,"operation":"forms.list","input":[]}`,
	}
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		w.identity("Ada") // opens the root, so every table can be read before and after
		var got []string
		for _, body := range bodies {
			before := w.everyTable()
			res := w.runCli([]byte(body), "api")
			after := w.everyTable()
			got = append(got, fmt.Sprintf("%s\n  answer: %s|%s|%d\n  rows: %s", body,
				strings.TrimSpace(string(res.Stdout)), strings.ReplaceAll(string(res.Stderr), w.root, "<root>"),
				res.ExitCode, changedRows(t, before, after)))
		}
		answers[w.rt.name] = got
	})
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("non-object input differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}
