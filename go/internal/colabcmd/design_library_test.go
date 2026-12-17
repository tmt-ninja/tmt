package colabcmd

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

// The CLI checks names with the rules compiler.mjs and the intake use.
func TestLibraryNamesMatchTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../extensions/tmt-colab/contracts/vectors/design-library-names-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Packages []struct {
			Package, Version string
			Valid            bool
		}
		Aliases []struct {
			Alias string
			Valid bool
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Packages) == 0 || len(v.Aliases) == 0 {
		t.Fatal(err)
	}
	for _, c := range v.Packages {
		if serve.ValidLibraryPackage(c.Package, c.Version) != c.Valid {
			t.Error(c)
		}
	}
	for _, c := range v.Aliases {
		if validLibraryAlias(c.Alias) != c.Valid {
			t.Error(c)
		}
	}
}

// #8034: an agent records a pending proposal and nothing else; it cannot add,
// approve or decline, and decided entries keep their state.
func TestLibraryProposeRecordsOnlyAPendingProposal(t *testing.T) {
	c, run := testLocalCommand(t)
	gui, err := os.ReadFile("../../../design/systems/tmt-gui/generated/bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	c.app = fstest.MapFS{"design.json": {Data: gui}}
	config := `{"schema":1,"kind":"design-system","name":"Studio","prefix":"studio","runtime":"5","note":"\u003c/script\u003e","components":[],"releases":[],` +
		`"userLibraries":[{"name":"chart","package":"recharts","version":"3.2.1","sourceUrl":"x","sha256":"y","attachment":"z"}],` +
		`"libraryProposals":[{"id":"d1","package":"dayjs","version":"1.0.0","proposer":"gui-1","proposedAt":"2026-12-01T00:00:00Z","state":"declined"}]}`
	source := "<p>Design</p>\n" + designBlockOpen + config + "</script>\n<p>after</p>"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--title", "Studio", "--project", "tmt:design-system", "--file", "-", "--html", "--layout", "column", "--reason", "Design system", "--no-open")["pageId"].(string)
	read := func() string {
		var html string
		if err := serve.ReadLocal(t.Context(), c.root, c.exe, func(o *page.Owner) error {
			v, err := o.Read(t.Context(), id)
			if err == nil {
				html, _ = v.Content["html"].(string)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return html
	}

	got := run("design", "library", "propose", "Studio", "@mui/material@7.3.4", "--alias", "mui")
	proposal := got["proposal"].(object)
	if got["system"] != id || got["changed"] != true || proposal["state"] != "pending" || proposal["package"] != "@mui/material" || proposal["version"] != "7.3.4" || proposal["alias"] != "mui" || proposal["proposer"] == "" {
		t.Fatal(got)
	}
	html := read()
	if !strings.HasPrefix(html, "<p>Design</p>\n"+designBlockOpen) || !strings.HasSuffix(html, "</script>\n<p>after</p>") {
		t.Fatal(html)
	}
	block, _, _ := designBlock(html)
	if strings.ContainsAny(block, "<>") || !strings.Contains(block, `"note":"\u003c/script\u003e"`) ||
		!strings.Contains(block, `"userLibraries":[{"name":"chart","package":"recharts","version":"3.2.1","sourceUrl":"x","sha256":"y","attachment":"z"}]`) {
		t.Fatal(block)
	}
	list := run("design", "library", "proposals", id[:8])["proposals"].([]any)
	if len(list) != 2 || list[0].(object)["state"] != "declined" || list[1].(object)["state"] != "pending" {
		t.Fatal(list)
	}

	refused := func(args ...string) {
		t.Helper()
		before := read()
		if err := c.local(t.Context(), append([]string{"design", "library"}, args...)); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
		if read() != before {
			t.Fatal(args, "changed the page")
		}
	}
	// No verb adds, approves or declines: that is the owner's click.
	for _, verb := range []string{"add", "approve", "accept", "decline", "confirm"} {
		refused(verb, "Studio", "@mui/material@7.3.4")
	}
	refused("propose", "Studio", "@mui/material@7.3.4")            // already pending
	refused("propose", "Studio", "recharts@3.2.1")                 // already added
	refused("propose", "Studio", "clsx@2.1.1", "--alias", "mui")   // alias pending
	refused("propose", "Studio", "clsx@2.1.1", "--alias", "chart") // alias in use
	refused("propose", "Studio", "clsx@2.1.1", "--alias", "icons") // built-in name
	refused("propose", "Studio", "clsx@^2.1.1")
	refused("propose", "Studio", "clsx")
	refused("propose", "tmt-gui", "clsx@2.1.1") // the built-in system
	for i := range 7 {
		run("design", "library", "propose", "Studio", "pkg-"+string(rune('a'+i))+"@1.0.0")
	}
	refused("propose", "Studio", "clsx@2.1.1") // eight pending
	list = run("design", "library", "proposals", "Studio")["proposals"].([]any)
	if len(list) != 9 || list[0].(object)["state"] != "declined" {
		t.Fatal(list)
	}
	// The command runs here with no door socket, network transport or
	// attachment store in reach: recording a proposal downloads nothing.
}
