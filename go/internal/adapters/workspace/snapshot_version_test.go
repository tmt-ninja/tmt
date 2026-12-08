package workspace

import (
	"errors"
	"strings"
	"testing"
)

// Native adapters/src/workspace/tests.rs:208
// codec_refuses_unknown_versions_and_inconsistent_structure: a saved
// workspace of another version is not read, and neither is one whose pane
// names a window the document does not have.
func TestSnapshotRefusesAnUnknownVersionAndAPaneOfAMissingWindow(t *testing.T) {
	body := string(snapshotFixture(t, "/tmp/example/socket", 1, 1))
	if _, err := DecodeSnapshot([]byte(body)); err != nil {
		t.Fatalf("the fixture itself: %v", err)
	}
	for name, mutation := range map[string][2]string{
		"version 2":                  {`"version":1`, `"version":2`},
		"version 0":                  {`"version":1`, `"version":0`},
		"a pane of a missing window": {`"window":"@1"`, `"window":"@missing"`},
	} {
		changed := strings.Replace(body, mutation[0], mutation[1], 1)
		if changed == body {
			t.Fatalf("%s: the mutation did not touch the fixture: %s", name, body)
		}
		if _, err := DecodeSnapshot([]byte(changed)); !errors.Is(err, errSnapshot) {
			t.Errorf("%s was read: %v", name, err)
		}
	}
}
