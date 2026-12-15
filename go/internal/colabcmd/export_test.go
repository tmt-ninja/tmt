package colabcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportWritesBlocksSourceRenderingAndManifest(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Board", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "paragraph", "--text", "Ship <Friday>")
	parent := t.TempDir()
	out := run("export", id, "--dir", parent)
	dir, _ := out["directory"].(string)
	if filepath.Dir(dir) != parent || out["pageId"] != id || out["disclosure"] != exportDisclosure {
		t.Fatal("export reply", out)
	}
	// Nothing included, so no attachments folder.
	if _, err := os.Stat(filepath.Join(dir, "attachments")); !os.IsNotExist(err) {
		t.Fatal("an export with no files made an attachments folder", err)
	}
	html, err := os.ReadFile(filepath.Join(dir, "page.html"))
	if err != nil || !strings.Contains(string(html), "<p>Ship &lt;Friday&gt;</p>") {
		t.Fatalf("page.html %v %q", err, html)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Format, PageID, PageType string
		Files                    []struct{ Name, DerivedFrom string }
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Format != "tmt-colab-page-export" || manifest.PageID != id || manifest.PageType != "blocks" {
		t.Fatalf("manifest %s", raw)
	}
	names := map[string]string{}
	for _, f := range manifest.Files {
		names[f.Name] = f.DerivedFrom
	}
	if _, ok := names["blocks.json"]; !ok || names["page.html"] != "blocks.json" || len(names) != 4 {
		t.Fatal("manifest files", names)
	}
	listed := out["files"].([]any)
	if len(listed) != 5 || listed[len(listed)-1].(object)["name"] != "manifest.json" {
		t.Fatal("reply files", listed)
	}
	if err := c.local(t.Context(), []string{"export", id, "--dir"}); err == nil {
		t.Fatal("accepted a missing directory")
	}
}
