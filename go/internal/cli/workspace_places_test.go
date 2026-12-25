package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// savedPlaces is a saved workspace with one window for each word: "a+b" are two
// panes side by side, "-a" is the pane that a left, and "." is a plain one.
// "=%1" is a plain one that stands for that pane of the other host.
func savedPlaces(host, socket, other string, windows ...string) workspace.Source {
	id := host + "-server"
	saved := workspace.Snapshot{Server: workspace.SnapshotServer{Host: host, Socket: socket, ID: &id, Process: core.ProcessIncarnation{PID: 70, StartIdentity: "then"}}}
	session := workspace.SnapshotSession{ID: "$1", Name: "team"}
	for i, words := range windows {
		window := fmt.Sprintf("@%d", i)
		session.Windows = append(session.Windows, workspace.SnapshotLink{Index: uint64(i), Window: window, Active: i == 0})
		saved.Windows = append(saved.Windows, workspace.SnapshotWindow{ID: window})
		for _, word := range strings.Split(words, "+") {
			pane := workspace.SnapshotPane{ID: fmt.Sprintf("%%%d", len(saved.Panes)), Window: window, Cwd: "/from/" + host}
			if mark, stands := strings.CutPrefix(word, "="); stands {
				pane.StandsFor = other + "-server/" + mark
			} else if name, left := strings.CutPrefix(word, "-"); left {
				pane.LeftBy = name
			} else if word != "." {
				pane.Identity = &workspace.SnapshotIdentity{ID: word, Name: word, Binding: host}
			}
			saved.Panes = append(saved.Panes, pane)
		}
	}
	saved.Sessions = []workspace.SnapshotSession{session}
	return workspace.Source{Host: host, Socket: socket, Document: workspace.Document{Snapshot: saved}}
}

func placesOf(source workspace.Source) string {
	var windows []string
	last := ""
	for _, pane := range source.Document.Snapshot.Panes {
		word := "."
		if pane.Identity != nil {
			word = pane.Identity.Name + "@" + pane.Identity.Binding + strings.TrimPrefix(pane.Cwd, "/from")
		} else if pane.LeftBy != "" {
			word = "-" + pane.LeftBy
		}
		if pane.Window == last {
			windows[len(windows)-1] += "+" + word
		} else {
			windows = append(windows, word)
		}
		last = pane.Window
	}
	return strings.Join(windows, " ")
}

func TestARestoreIntoOneHostLeavesNoEmptyPanes(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	socket := filepath.Join(t.TempDir(), "socket") // No server runs there.
	part := func(source workspace.Source) restorePart {
		return restorePart{source: source, elsewhere: source, members: source.Members()}
	}
	tmux := func(windows ...string) restorePart { return part(savedPlaces("tmux", socket, "rex", windows...)) }
	rex := func(windows ...string) restorePart {
		return part(savedPlaces("rex", "/rex/socket", "tmux", windows...))
	}
	smaller := tmux("-a+-b")
	smaller.source.Document.RequiresConfirmation = true
	for _, test := range []struct {
		name        string
		found       everybody
		target      string
		opens, tabs string // the tmux layout, and the tabs of the Rex snapshot
	}{
		{
			"the way back to tmux", everybody{parts: []restorePart{rex("a", "b", "c", "=%4", "."), tmux("-a+-b", "-c+e", ".")}}, "tmux",
			"a@rex/rex+b@rex/rex c@rex/rex+e@tmux/tmux .", ".",
		},
		{
			"everybody had left tmux", everybody{parts: []restorePart{rex("a", "new")}, left: []restorePart{tmux("-a+.")}}, "tmux",
			"a@rex/rex+.", "new@rex/rex",
		},
		{
			"a smaller snapshot that nobody agreed to", everybody{parts: []restorePart{rex("a", "b")}, left: []restorePart{smaller}}, "tmux",
			"", "a@rex/rex b@rex/rex",
		},
		{
			"each where they were", everybody{parts: []restorePart{rex("a", "b"), tmux("-a", "-b+e", "-gone")}}, "",
			"-b+e@tmux/tmux -gone", "a@rex/rex b@rex/rex",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := fmt.Sprint(test.found)
			found := test.found
			var target *templateHost
			if test.target != "" {
				target = &templateHost{name: test.target, socket: socket}
			}
			found.arrange(t.Context(), target)
			opens, tabs := "", ""
			for _, part := range found.parts {
				if part.source.Host == "tmux" {
					opens = placesOf(part.source)
				} else if tabs = placesOf(part.elsewhere); len(part.members) != len(part.elsewhere.Members()) {
					t.Errorf("the members %v are not those of the tabs %q", part.members, tabs)
				}
			}
			if opens != test.opens || tabs != test.tabs {
				t.Fatalf("tmux opens %q and tabs %q, want %q and %q", opens, tabs, test.opens, test.tabs)
			}
			if after := fmt.Sprint(test.found); after != before {
				t.Fatal("the snapshots of the caller changed")
			}
		})
	}
}
