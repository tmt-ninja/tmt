package colabcmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A read command reports one state of the space while other commands change it
// (#8753). All of them are processes of their own, with a serve between them.
func TestReadCommandsWhileOthersWrite(t *testing.T) {
	t.Parallel()
	w := newInstallation(t)
	w.install("1.0.0")
	w.start()
	create := func(title string) string {
		out, _ := w.command("page", "create", "--title", title, "--no-open", "--json")
		var page struct{ PageID string }
		if err := json.Unmarshal([]byte(out), &page); err != nil || page.PageID == "" {
			t.Fatal(out, err)
		}
		return page.PageID
	}
	parent, first, second := create("Parent"), create("0"), create("0")
	w.command("subpage", "attach", parent, first, "--json")
	w.command("subpage", "attach", parent, second, "--json")

	// Each round titles the first page, then the second. So the second is never
	// ahead, and the first at most one round, in any one state of the space.
	var commits atomic.Int64
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for round := 1; ; round++ {
			for _, id := range []string{first, second} {
				select {
				case <-stop:
					return
				default:
				}
				if _, stderr, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), "page", "title", id, strconv.Itoa(round), "--json"); err != nil {
					t.Errorf("a write failed: %v %s", err, stderr)
					return
				}
				commits.Add(1)
			}
		}
	}()
	defer func() { close(stop); <-stopped }()

	type row struct{ PageID, Title string }
	deadline := time.Now().Add(2 * time.Minute)
	for _, args := range [][]string{
		{"show", parent}, {"show", first}, {"subpage", "ls", parent}, {"ls", "--work"}, {"ls", "--state", "todo"},
		{"page", "read", first}, {"question", "ls", first}, {"page", "reclaim", first, "--dry-run"}, {"storage"}, {"storage", "reclaim", "--dry-run"},
		{"settings", "page-store", "dry-run"},
	} {
		for beside := 0; beside < 3; {
			if time.Now().After(deadline) {
				t.Fatalf("%v: no write was committed beside it", args)
			}
			before := commits.Load()
			out, stderr, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), append(args, "--json")...)
			if err != nil {
				t.Fatalf("%v: %v %s", args, err, stderr)
			}
			if commits.Load() > before {
				beside++
			}
			var got struct{ Pages, Subpages []row }
			if args[0] == "settings" {
				continue // its pages are a count
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(args, err)
			}
			rounds := map[string]int{}
			for _, r := range append(got.Pages, got.Subpages...) {
				if r.PageID != parent && r.Title != "" {
					if rounds[r.PageID], err = strconv.Atoi(r.Title); err != nil {
						t.Fatal(args, err)
					}
				}
			}
			if ahead := rounds[first] - rounds[second]; len(rounds) == 2 && (ahead < 0 || ahead > 1) {
				t.Fatalf("%v mixed two states: %v", args, rounds)
			}
		}
	}
}

type writeFunc func([]byte) (int, error)

func (f writeFunc) Write(b []byte) (int, error) { return f(b) }

// Without a serve a reader holds up the writers, so a read is over before its
// output goes to someone who may take their time.
func TestOutputHoldsUpNoWriter(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Before", "--no-open")["pageId"].(string)
	var printed bytes.Buffer
	reader := command{root: c.root, exe: c.exe, core: c.core, json: true, out: writeFunc(func(b []byte) (int, error) {
		run("page", "title", id, "After")
		return printed.Write(b)
	})}
	if err := reader.local(t.Context(), []string{"show", id}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed.String(), `"title":"Before"`) || run("show", id)["page"].(object)["title"] != "After" {
		t.Fatal(printed.String())
	}
}
