package pagecmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
)

const (
	firstAgent  = "00000000-0000-4000-8000-000000000092"
	secondAgent = "00000000-0000-4000-8000-000000000081"
)

// squadCore is a Core with two saved agents, both in the room of tmt-gui.
func squadCore(t *testing.T) string {
	t.Helper()
	core := filepath.Join(t.TempDir(), "core")
	script := fmt.Sprintf(`#!/bin/sh
if test "$*" = "ls --json"; then
	echo '{"identities":[{"id":"%[1]s","name":"builder","lifetime":"saved"},{"id":"%[2]s","name":"writer","lifetime":"saved"}]}'
	exit
fi
case "$(cat)" in
*user.person*) echo '{"person":null}' ;;
*squad-tmt-gui*) echo '{"members":[{"id":"%[2]s"},{"id":"%[1]s"}]}' ;;
*) echo '{"members":[]}' ;;
esac
`, firstAgent, secondAgent)
	if err := os.WriteFile(core, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return core
}

func TestSetTeamTakesInTheAgentPages(t *testing.T) {
	for _, serving := range []bool{false, true} {
		t.Run(fmt.Sprint("serving ", serving), func(t *testing.T) {
			c, run := testLocalCommand(t)
			c.core = squadCore(t)
			var stderr bytes.Buffer
			c.stderr = &stderr
			plan := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
			report, err := serve.SyncAgents(t.Context(), c.root, c.exe, c.core)
			if err != nil {
				t.Fatal(err)
			}
			var pages []string
			for _, row := range report["created"].([]object) {
				pages = append(pages, row["pageId"].(string))
			}
			if len(pages) != 2 {
				t.Fatal(report)
			}
			if serving {
				s, err := serve.Bind(t.Context(), c.root, c.exe, nil)
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- s.Run(t.Context(), "attached") }()
				defer func() {
					s.Stop()
					if err := <-done; err != nil {
						t.Error(err)
					}
				}()
			}
			// set checks the pages below the plan, and what the command says.
			text := false
			set := func(says string, taken []string, under []string, args ...string) {
				t.Helper()
				stderr.Reset()
				c.json = !text
				out := run(append([]string{"set", plan}, args...)...)
				c.json = true
				rows, told := out["agentPages"].([]any)
				var got []string
				for _, row := range rows {
					if r := row.(object); len(r) != 3 || r["agentId"] == "" || r["name"] == "" {
						t.Error(r)
					}
					got = append(got, row.(object)["pageId"].(string))
				}
				if !slices.Equal(got, taken) || told != (len(taken) > 0) || out["changed"] != true {
					t.Fatal(args, out)
				}
				if stderr.String() != says {
					t.Fatalf("%v says %q", args, stderr.String())
				}
				now := run("subpage", "ls", plan)
				if now["revision"] != out["revision"] {
					t.Error("not the page's revision", out["revision"], now["revision"])
				}
				var children []string
				for _, row := range now["subpages"].([]any) {
					children = append(children, row.(object)["pageId"].(string))
				}
				if !slices.Equal(children, under) {
					t.Fatal(args, children)
				}
			}
			set("", nil, nil, "--priority", "high")
			set("", pages, pages, "--team", "tmt-gui")
			set("", nil, pages, "--team", "tmt-web")
			run("subpage", "detach", plan, pages[0])
			set("", nil, pages[1:], "--clear-team")
			back := []string{pages[1], pages[0]}
			text = true
			set("Agent pages put under this page: 1.\n", pages[:1], back, "--team", "tmt-gui")

			run("subpage", "detach", plan, pages[0])
			set("", nil, pages[1:], "--clear-team")
			c.core = "/nonexistent/tmt"
			left := "The pages of this squad's agents were not all put under this page. Put them there by hand with tmt page subpage attach " + plan + " CHILD.\n"
			set(left, nil, pages[1:], "--team", "tmt-gui")
			set("", nil, pages[1:], "--clear-team")
			text = false
			set(left, nil, pages[1:], "--team", "tmt-gui")
		})
	}
}
