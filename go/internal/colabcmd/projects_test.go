package colabcmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestProjectSettings(t *testing.T) {
	for _, mode := range []string{"offline", "served"} {
		t.Run(mode, func(t *testing.T) {
			c, run := testLocalCommand(t)
			id := run("page", "create", "--title", "Plan", "--project", "Launch", "--no-open")["pageId"].(string)
			if mode == "served" {
				serveLocalCommand(t, c)
			}
			if got := run("project", "create", "Empty"); got["changed"] != true {
				t.Fatal(got)
			}
			if got := run("project", "create", "Empty"); got["changed"] != false {
				t.Fatal(got)
			}
			run("project", "set", "Empty", "--prefix", "REL")
			run("project", "set", "Launch", "--repo", "team/app")
			run("project", "set", "Launch", "--release-tag-prefix=app/v")
			report := run("project", "list")
			rows := report["projects"].([]any)
			empty, launch := rows[0].(object), rows[1].(object)
			if len(rows) != 2 || report["pinsAutomatic"] != true || empty["name"] != "Empty" || empty["pages"] != float64(0) || empty["pinned"] != nil || launch["name"] != "Launch" || launch["pages"] != float64(1) || launch["pinned"] != float64(1) || launch["repo"] != "team/app" || launch["releaseTagPrefix"] != "app/v" {
				t.Fatal(report)
			}
			if _, ok := empty["repo"]; ok {
				t.Fatal(empty)
			}
			refuse := func(code string, args ...string) {
				t.Helper()
				if err := c.local(t.Context(), append([]string{"project"}, args...)); err == nil || err.Error() != code {
					t.Fatal(args, err)
				}
			}
			refuse("COLAB_PROJECT_NOT_FOUND", "set", "Missing", "--prefix", "REL")
			refuse("COLAB_PROJECT_PREFIX_ISSUED", "set", "Launch", "--prefix", "REL")
			run("project", "create", "Other")
			refuse("COLAB_CONFLICT", "set", "Other", "--prefix", "REL")
			for _, args := range [][]string{{"create", " Bad"}, {"set", "Empty", "--prefix", "W"}, {"set", "Empty", "--prefix", "abc"}, {"set", "Empty", "--prefix", "TOOLONG"}, {"set", "Launch", "--release-tag-prefix", "../bad"}, {"set", "Launch", "--release-tag-prefix", strings.Repeat("x", 129)}, {"set", "Launch", "--repo", "team/app", "--clear-repo"}} {
				if err := c.local(t.Context(), append([]string{"project"}, args...)); !errors.Is(err, errInputInvalid) {
					t.Fatal(args, err)
				}
			}
			run("archive", id)
			run("project", "set", "Launch", "--clear-repo")
			run("project", "set", "Launch", "--clear-release-tag-prefix")
			row := run("project", "ls")["projects"].([]any)[1].(object)
			if row["pages"] != float64(1) || row["repo"] != nil || row["releaseTagPrefix"] != nil || row["pinned"] != nil {
				t.Fatal(row)
			}
			var buf bytes.Buffer
			c.json = false
			c.out = &buf
			if err := c.local(t.Context(), []string{"project", "ls"}); err != nil || !strings.Contains(buf.String(), "Launch · 1 page") || !strings.Contains(buf.String(), "Empty · 0 pages") {
				t.Fatal(err, buf.String())
			}
		})
	}
}
