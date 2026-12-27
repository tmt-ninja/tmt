package spacestore

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// The browser's projectNameError reads the same names (projects.test.ts).
func TestProjectNamesMatchCommittedVector(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-page/contracts/vectors/project-name-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct{ Valid, Invalid []string }
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	if len(vector.Valid) == 0 || len(vector.Invalid) == 0 {
		t.Fatalf("%d valid and %d invalid names", len(vector.Valid), len(vector.Invalid))
	}
	for _, group := range []struct {
		name  string
		names []string
		want  bool
	}{{"valid", vector.Valid, true}, {"invalid", vector.Invalid, false}} {
		for _, name := range group.names {
			t.Run(group.name+" "+strconv.QuoteToASCII(name), func(t *testing.T) {
				if got := ValidProject(name); got != group.want {
					t.Errorf("ValidProject = %t, want %t", got, group.want)
				}
			})
		}
	}
}
