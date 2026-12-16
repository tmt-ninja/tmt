package colabcmd

import (
	"bytes"
	"errors"
	"reflect"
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

func TestProjectLifecycle(t *testing.T) {
	for _, mode := range []string{"offline", "served"} {
		t.Run(mode, func(t *testing.T) {
			c, run := testLocalCommand(t)
			id := run("page", "create", "--title", "Ship", "--project", "Atlas", "--no-open")["pageId"].(string)
			before := run("page", "read", id)
			if mode == "served" {
				serveLocalCommand(t, c)
			}
			if got := run("project", "pin", "Atlas"); got["changed"] != true || got["position"] != float64(1) {
				t.Fatal(got)
			}
			if run("project", "ls")["pinsAutomatic"] != false {
				t.Fatal("automatic pins still active")
			}
			p := run("project", "add", id[:8], "Nova", "Atlas", "Nova")
			if p["pageId"] != id || p["changed"] != true || !reflect.DeepEqual(p["projects"], []any{"Atlas", "Nova"}) {
				t.Fatal(p)
			}
			if got := run("project", "add", id, "Nova"); got["changed"] != false {
				t.Fatal(got)
			}
			run("project", "set", "Atlas", "--repo", "team/atlas")
			run("project", "set", "Nova", "--repo", "team/nova")
			run("project", "pin", "Nova", "--position", "1")
			run("project", "create", "Delta")
			run("project", "pin", "Delta", "--position=2")
			if got := run("project", "pin", "Delta", "--position", "2"); got["changed"] != false {
				t.Fatal(got)
			}
			rows := func() map[string]object {
				result := map[string]object{}
				for _, v := range run("project", "list")["projects"].([]any) {
					r := v.(object)
					result[r["name"].(string)] = r
				}
				return result
			}
			run("archive", id)
			if got := run("project", "rename", "Nova", "Zen"); got["pages"] != float64(1) || got["to"] != "Zen" {
				t.Fatal(got)
			}
			r := rows()
			if r["Nova"] != nil || r["Zen"]["repo"] != "team/nova" || r["Zen"]["pinned"] != float64(1) {
				t.Fatal(r)
			}
			run("project", "rename", "Zen", "Atlas")
			r = rows()
			if len(r) != 2 || r["Atlas"]["repo"] != "team/atlas" || r["Atlas"]["pages"] != float64(1) || r["Atlas"]["pinned"] != float64(1) || r["Delta"]["pinned"] != float64(2) {
				t.Fatal(r)
			}
			if got := run("project", "delete", "Atlas"); got["pages"] != float64(1) {
				t.Fatal(got)
			}
			if got := run("project", "unpin", "Delta"); got["changed"] != true || got["position"] != nil {
				t.Fatal(got)
			}
			if got := run("project", "unpin", "Delta"); got["changed"] != false {
				t.Fatal(got)
			}
			run("unarchive", id, "--yes")
			run("project", "add", id, "Delta")
			if got := run("project", "rm", id, "Delta"); got["changed"] != true || !reflect.DeepEqual(got["projects"], []any{}) {
				t.Fatal(got)
			}
			if got := run("project", "remove", id, "Delta"); got["changed"] != false {
				t.Fatal(got)
			}
			r = rows()
			if len(r) != 1 || r["Delta"]["pages"] != float64(0) || r["Delta"]["pinned"] != nil {
				t.Fatal(r)
			}
			if got := run("page", "read", id); got["title"] != before["title"] || got["source"] != before["source"] {
				t.Fatal(got)
			}
		})
	}
}

func TestProjectRefusalsLeaveCatalogUntouched(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--project", "Launch", "--no-open")["pageId"].(string)
	initial := run("project", "ls")
	for _, args := range [][]string{{"add", id, "a", "b", "c", "d", "e", "f", "g", "h"}, {"pin", "Launch", "--position", "0"}, {"pin", "Launch", "--position=2"}, {"unpin", "Launch", "--position", "1"}, {"rename", "Launch", "Launch"}, {"rename", "Launch", "bad  name"}, {"delete", "missing"}} {
		if err := c.local(t.Context(), append([]string{"project"}, args...)); err == nil {
			t.Fatal(args)
		}
		if after := run("project", "ls"); !reflect.DeepEqual(initial, after) {
			t.Fatal(args, after)
		}
	}
}
