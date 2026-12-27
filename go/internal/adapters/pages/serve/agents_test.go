package serve

import (
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
)

func TestSavedAgentPagesOnMountedOwner(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	dir := t.TempDir()
	core := dir + "/core"
	script := fmt.Sprintf(`#!/bin/sh
set -eu
cd "$(dirname "$0")"
if test "$*" = "ls --json"; then cat list; exit; fi
test "$*" = api
case "$(cat)" in
*user.person*) echo '{"person":{"identityId":"%s"}}' ;;
*rooms.roster*squad-tmt-gui*|*squad-tmt-gui*rooms.roster*) echo '{"members":[{"id":"%s"}]}' ;;
*) exit 1 ;;
esac
`, id(83), id(81))
	must(t, os.WriteFile(core, []byte(script), 0700))
	roster := func(name string) {
		rows := []object{{"id": id(81), "name": name, "lifetime": "saved"}, {"id": id(82), "name": "loose", "lifetime": "saved"}, {"id": id(83), "name": "person", "lifetime": "saved"}, {"id": id(84), "name": "temporary", "lifetime": "temporary"}, {"id": id(85), "name": "retired", "lifetime": "saved", "retired": true}}
		must(t, os.WriteFile(dir+"/list", wire(t, object{"identities": rows}), 0600))
	}
	roster("builder")
	f.writer.Lock()
	err := f.owner.Create(ctx, id(1), f.local, object{"html": "plan", "meta": object{"title": "Plan", "team": "tmt-gui"}})
	f.writer.Unlock()
	must(t, err)
	sync := func() object {
		t.Helper()
		out, err := SyncAgents(ctx, f.root, f.exe, core)
		must(t, err)
		return out
	}
	if !agentPagesEnabled(f.root) {
		t.Fatal("disabled by default")
	}
	must(t, os.WriteFile(f.root+"/colab/settings.json", []byte(`{"agentPages":false}`), 0600))
	if agentPagesEnabled(f.root) {
		t.Fatal("ignored opt-out")
	}
	report := sync()
	created := report["created"].([]object)
	if len(created) != 2 || created[0]["parentPageId"] != id(1) || created[1]["parentPageId"] != nil {
		t.Fatal(report)
	}
	builder := newPageID(f.Space(), workID("agent-page", f.Space(), id(81)))
	read := func(id string) *page.View {
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(ctx, id)
		must(t, err)
		return v
	}
	v := read(builder)
	m := v.Content["meta"].(object)
	if m["owner"].(object)["id"] != id(81) || boundAgent(v) != (savedAgent{id(81), "builder"}) || m["title"] != "builder" {
		t.Fatal(m)
	}
	graph, err := f.workGraph(ctx)
	must(t, err)
	if children := graph[id(1)].children; len(children) != 1 || children[0] != builder {
		t.Fatal(children)
	}
	if got := string(wire(t, sync())); got != `{"created":[],"renamed":[],"skipped":[]}` {
		t.Fatal(got)
	}
	roster("renamed")
	if out := sync(); len(out["renamed"].([]object)) != 1 || read(builder).Content["meta"].(object)["title"] != "renamed" {
		t.Fatal(out)
	}
	_, err = Edit(ctx, f.root, f.exe, builder, colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "title", "action": "page.title", "body": object{"title": "My page"}}}, nil
	})
	must(t, err)
	roster("changed")
	if out := sync(); len(out["renamed"].([]object)) != 1 || read(builder).Content["meta"].(object)["title"] != "My page" || boundAgent(read(builder)).Name != "changed" {
		t.Fatal(out)
	}
	f.managePage(t, builder, "page.archive", object{"pageId": builder})
	if out := sync(); len(out["skipped"].([]object)) != 1 || out["skipped"].([]object)[0]["reason"] != "archived" || len(out["created"].([]object)) != 0 {
		t.Fatal(out)
	}
	roster("")
	if _, err := SyncAgents(ctx, f.root, f.exe, core); err != errIdentities {
		t.Fatal("malformed observation", err)
	}
}

func TestAgentMarkerDoesNotCreateSpace(t *testing.T) {
	root := t.TempDir()
	must(t, MarkAgents(t.Context(), root))
	if _, err := os.Stat(root + "/colab"); !os.IsNotExist(err) {
		t.Fatal("created absent space", err)
	}
	f := start(t)
	must(t, MarkAgents(t.Context(), f.root))
	first := markerValue(f.root)
	must(t, MarkAgents(t.Context(), f.root))
	if second := markerValue(f.root); first == "" || second == "" || first == second {
		t.Fatal("marker did not change")
	}
}
