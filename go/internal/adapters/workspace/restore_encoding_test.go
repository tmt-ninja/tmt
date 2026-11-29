package workspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestWorkspaceRestoreEncodingAdaptsToLiveTmuxWithoutReassigningLeaves(t *testing.T) {
	legacy := layoutWithChecksum("80x24,0,0{39x24,0,0,7,40x24,40,0,8}")
	reversed := `{"V":2,"L":{"t":"h","w":80,"h":24,"x":0,"y":0,"c":[{"t":"p","w":39,"h":24,"x":0,"y":0,"i":1,"I":"%7"},{"t":"p","w":40,"h":24,"x":40,"y":0,"i":0,"I":"%8"}]}}`
	ordered := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(reversed, `"i":1`, `"i":9`), `"i":0`, `"i":1`), `"i":9`, `"i":0`)
	for _, test := range []struct{ original, live, want string }{
		{legacy, legacy, legacy},
		{ordered, ordered, ordered},
		{legacy, ordered, ordered},
		{reversed, ordered, ordered},
		{reversed, legacy, legacy},
	} {
		saved, err := parseSavedLayout(test.original)
		if err != nil {
			t.Fatal(err)
		}
		plan := restoreWindow{
			window: SnapshotWindow{Layout: test.original},
			tiled:  saved.tiled, creationOrdered: saved.creationOrdered,
		}
		if output, err := plan.layoutForServer(test.live); err != nil || output != test.want {
			t.Fatalf("native conversion = %q, %v; want %q", output, err, test.want)
		}
	}
	float, err := parseSavedLayout(tmux38twofloats)
	if err != nil {
		t.Fatal(err)
	}
	plan := restoreWindow{
		window: SnapshotWindow{Layout: tmux38twofloats},
		tiled:  float.tiled, floating: []SnapshotPane{{ID: "%3"}, {ID: "%2"}}, creationOrdered: float.creationOrdered,
	}
	if _, err := plan.layoutForServer(tmux38twofloats); err == nil {
		t.Fatal("accepted a floating layout from a newly created window")
	}
	output, err := plan.layoutForServer(ordered)
	converted, parseErr := parseSavedLayout(output)
	if err != nil || parseErr != nil || len(converted.floating) != 0 || !reflect.DeepEqual(float.tiled, converted.tiled) {
		t.Fatalf("float projection changed tiled geometry: %q, %v, %v", output, err, parseErr)
	}
}
