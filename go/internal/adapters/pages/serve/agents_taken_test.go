package serve

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// room gives a squad's room these members.
func (a *agentSpace) room(t *testing.T, team string, members ...int) {
	t.Helper()
	rows := []object{}
	for _, n := range members {
		rows = append(rows, object{"id": id(n)})
	}
	must(t, os.WriteFile(a.dir+"/room-"+team, wire(t, object{"members": rows}), 0600))
}

// blank makes a page that a person could have made.
func (a *agentSpace) blank(t *testing.T, on string, meta object) {
	t.Helper()
	all := object{"title": "Plan", "pageType": "blocks"}
	for k, v := range meta {
		all[k] = v
	}
	must(t, a.owner.Create(t.Context(), on, a.local, object{"html": "", "blocks": object{}, "meta": all}))
}

func (a *agentSpace) attach(t *testing.T, parent, child string) {
	t.Helper()
	a.change(t, parent, a.local, "work", "subpage.attach", object{"pageId": child})
}

func (a *agentSpace) detach(t *testing.T, parent, child string) {
	t.Helper()
	a.change(t, parent, a.local, "work", "subpage.detach", object{"pageId": child})
}

// sets does the first half of what the command line does for page.set, and
// says which team the page has for the first time.
func (a *agentSpace) sets(t *testing.T, on string, body object) (team string) {
	t.Helper()
	_, err := Edit(t.Context(), a.root, a.fixture.exe, on, pagemodel.NewGeneratedID(), func(v *page.View) (pagedecoder.ContentEdit, error) {
		edit := object{"kind": "workfields", "action": "page.set", "body": body}
		team = GivesTeam(v, edit)
		return pagedecoder.ContentEdit{Structured: edit}, nil
	})
	must(t, err)
	return team
}

func (a *agentSpace) take(t *testing.T, on, team string) (TakenAgents, error) {
	return TakeAgentPages(t.Context(), a.root, a.fixture.exe, a.dir+"/core", on, team)
}

// names is all that the command line does to make a page a squad's.
func (a *agentSpace) names(t *testing.T, on, team string) (TakenAgents, error) {
	t.Helper()
	if a.sets(t, on, object{"team": team}) != team {
		t.Fatal("the page had a team")
	}
	return a.take(t, on, team)
}

// meanwhile makes a page a squad's, and a change after the pages were read.
func (a *agentSpace) meanwhile(t *testing.T, on, team string, change func()) (TakenAgents, error) {
	t.Helper()
	a.sets(t, on, object{"team": team})
	must(t, os.WriteFile(a.dir+"/slow", nil, 0600))
	var taken TakenAgents
	var err error
	done := make(chan struct{})
	time.AfterFunc(0, func() {
		defer close(done)
		taken, err = a.take(t, on, team)
	})
	appears(t, a.dir+"/asked")
	change()
	must(t, os.WriteFile(a.dir+"/go", nil, 0600))
	<-done
	for _, name := range []string{"/slow", "/asked", "/go"} {
		must(t, os.Remove(a.dir+name))
	}
	return taken, err
}

func appears(t *testing.T, path string) {
	t.Helper()
	settle(func() error { _, err := os.Stat(path); return err }, func(err error) bool { return err == nil })
	_, err := os.Stat(path)
	must(t, err)
}

// under reads the store itself, so it needs no serve.
func (a *agentSpace) under(t *testing.T, parent string) (children []string) {
	t.Helper()
	must(t, ReadLocal(t.Context(), a.root, a.fixture.exe, func(o *page.Owner) error {
		v, err := o.Read(t.Context(), parent)
		if err != nil {
			return err
		}
		links, err := linksOf(v.Content["meta"].(object))
		for _, child := range links.children {
			children = append(children, child.(string))
		}
		return err
	}))
	return children
}

func (a *agentSpace) teamOf(t *testing.T, on string) (team string) {
	t.Helper()
	must(t, ReadLocal(t.Context(), a.root, a.fixture.exe, func(o *page.Owner) error {
		v, err := o.Read(t.Context(), on)
		if err == nil {
			team = str(v.Content["meta"].(object)["team"])
		}
		return err
	}))
	return team
}

// holds checks which pages a page lists, in their order.
func (a *agentSpace) holds(t *testing.T, parent string, want ...string) {
	t.Helper()
	if got := a.under(t, parent); !slices.Equal(got, want) {
		t.Fatalf("%s lists %v, not %v", parent, got, want)
	}
}

func (a *agentSpace) pagesOf(agents ...int) (pages []string) {
	for _, n := range agents {
		pages = append(pages, a.pageOf(n))
	}
	return pages
}

// atTop gives these agents pages at the top, and the squad tmt-gui a room with
// all of them. The page id(1) is no squad's page yet.
func (a *agentSpace) atTop(t *testing.T, agents ...int) {
	t.Helper()
	a.blank(t, id(1), nil)
	var rows []object
	for _, n := range agents {
		rows = append(rows, saved(n, fmt.Sprint("agent ", n)))
	}
	a.list(t, rows...)
	if made := rowsOf(t, a.sync(t), "created"); !slices.Equal(made, a.pagesOf(agents...)) {
		t.Fatal(made)
	}
	a.room(t, "tmt-gui", agents...)
}

// tookIn checks one answer, with its rows in their order.
func (a *agentSpace) tookIn(t *testing.T, taken TakenAgents, err error, agents ...int) {
	t.Helper()
	must(t, err)
	a.tookOnly(t, taken, agents...)
}

func (a *agentSpace) tookOnly(t *testing.T, taken TakenAgents, agents ...int) {
	t.Helper()
	var want []object
	for _, n := range agents {
		want = append(want, object{"agentId": id(n), "name": fmt.Sprint("agent ", n), "pageId": a.pageOf(n)})
	}
	if string(wire(t, taken.Pages)) != string(wire(t, want)) || (taken.Revision == "") != (len(agents) == 0) {
		t.Fatal(taken)
	}
}

// tabSets makes one page.set as a browser does.
func (a *agentSpace) tabSets(t *testing.T, on, operation, revision string, body object) object {
	t.Helper()
	c := a.dial(t, 4)
	defer c.CloseNow()
	a.sendPage(t, c, on, "metadata", object{"operationId": operation, "expectedRevision": revision, "action": "page.set", "body": body})
	reply := receive(t, c, "metadataresult")
	if reply["state"] != "committed" {
		t.Fatal(reply)
	}
	return reply
}

// servedWithCore has a serve that asks this Core. The sync that it starts with
// finds no list, and the next is minutes away.
func servedWithCore(t *testing.T) *agentSpace {
	t.Helper()
	dir := coreDir(t)
	a := &agentSpace{startWithCore(t, dir+"/core"), dir}
	a.register(t, 4)
	appears(t, dir+"/unlisted")
	return a
}

// comesTo waits for the serve, which does this after its answer to a tab.
func (a *agentSpace) comesTo(t *testing.T, parent string, want ...string) {
	t.Helper()
	settle(func() []string { return a.under(t, parent) }, func(got []string) bool { return slices.Equal(got, want) })
	a.holds(t, parent, want...)
}

func TestASquadsNewPageTakesInThePagesOfItsAgents(t *testing.T) {
	for _, way := range []string{"a command beside a serve", "a command without a serve", "a tab"} {
		t.Run(way, func(t *testing.T) {
			var a *agentSpace
			if way == "a tab" {
				a = servedWithCore(t)
			} else {
				a = agentsBeside(t, start(t))
			}
			a.atTop(t, 88, 82, 86, 84)
			a.room(t, "tmt-gui", 84, 86, 88) // in another order, and without 82
			a.blank(t, id(2), nil)
			a.blank(t, id(3), nil)
			a.attach(t, id(1), id(3))
			a.attach(t, id(1), id(2))
			want := append([]string{id(3), id(2)}, a.pagesOf(88, 86, 84)...)
			switch way {
			case "a tab":
				a.tabSets(t, id(1), id(70), a.read(t, id(1)).Revision, object{"team": "tmt-gui"})
				a.comesTo(t, id(1), want...)
				return
			case "a command without a serve":
				a.Stop()
				<-a.done
			}
			taken, err := a.names(t, id(1), "tmt-gui")
			a.tookIn(t, taken, err, 88, 86, 84)
			a.holds(t, id(1), want...)
			must(t, ReadLocal(t.Context(), a.root, a.fixture.exe, func(o *page.Owner) error {
				v, err := o.Read(t.Context(), id(1))
				if err == nil && v.Revision != taken.Revision {
					t.Error("not the page's revision", taken.Revision, v.Revision)
				}
				return err
			}))
		})
	}
}

func TestAPageThatAPersonTookOutStaysOut(t *testing.T) {
	a := servedWithCore(t)
	a.atTop(t, 82, 84)
	revision := a.read(t, id(1)).Revision
	a.tabSets(t, id(1), id(70), revision, object{"team": "tmt-gui"})
	a.comesTo(t, id(1), a.pagesOf(82, 84)...)
	a.detach(t, id(1), a.pageOf(82))
	stays := func() {
		t.Helper()
		a.holds(t, id(1), a.pageOf(84))
	}
	for range 3 {
		a.sync(t)
		stays()
	}
	// The same edit again, other edits of the page, and another name for it.
	a.tabSets(t, id(1), id(70), revision, object{"team": "tmt-gui"})
	a.tabSets(t, id(1), id(71), a.read(t, id(1)).Revision, object{"priority": "high"})
	a.tabSets(t, id(1), id(72), a.read(t, id(1)).Revision, object{"team": "tmt-gui", "next": "Ship"})
	a.room(t, "tmt-web", 82, 84)
	a.tabSets(t, id(1), id(73), a.read(t, id(1)).Revision, object{"team": "tmt-web"})
	// The serve goes through the tabs' edits in turn, so this one comes last.
	a.blank(t, id(2), nil)
	a.list(t, saved(82, "agent 82"), saved(84, "agent 84"), saved(86, "agent 86"))
	a.sync(t)
	a.room(t, "tmt-docs", 86)
	a.tabSets(t, id(2), id(74), a.read(t, id(2)).Revision, object{"team": "tmt-docs"})
	a.comesTo(t, id(2), a.pageOf(86))
	stays()

	a.Stop()
	<-a.done
	again := &agentSpace{serveAt(t, a.root, a.fixture.exe, a.dir+"/core"), a.dir}
	again.sync(t)
	again.sync(t)
	again.holds(t, id(1), again.pageOf(84))
}

func TestAPageUnderAnotherStaysThere(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84, 86)
	a.blank(t, id(2), nil)
	a.blank(t, id(3), nil)
	a.attach(t, id(2), a.pageOf(82))
	a.attach(t, id(3), a.pageOf(84))
	a.managePage(t, id(3), "page.archive", object{"pageId": id(3)})
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, 86)
	a.holds(t, id(1), a.pageOf(86))
	a.holds(t, id(2), a.pageOf(82))
	a.holds(t, id(3), a.pageOf(84))
}

func TestTheSyncTakesNothingIn(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.blank(t, id(1), object{"team": "tmt-gui"})
	a.list(t, saved(82, "agent 82"), saved(84, "agent 84"))
	a.sync(t)
	a.room(t, "tmt-gui", 82, 84, 86)
	for range 3 {
		a.sync(t)
		a.holds(t, id(1))
	}
	// An agent that comes later has its place from the start.
	a.list(t, saved(82, "agent 82"), saved(84, "agent 84"), saved(86, "agent 86"))
	if made := a.sync(t)["created"].([]object); len(made) != 1 || made[0]["parentPageId"] != id(1) {
		t.Fatal(made)
	}
	a.holds(t, id(1), a.pageOf(86))
}

func TestAnotherNameForASquadsPageTakesNothingIn(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82)
	a.change(t, id(1), a.local, "workfields", "page.set", object{"team": "tmt-old"})
	for _, body := range []object{{"team": "tmt-gui"}, {"team": "tmt-gui"}, {"priority": "high"}, {"team": nil}, {"next": "Ship"}} {
		if team := a.sets(t, id(1), body); team != "" {
			t.Fatal(body, team)
		}
	}
	a.holds(t, id(1))
	if team := a.sets(t, id(1), object{"team": "tmt-gui"}); team != "tmt-gui" {
		t.Fatal(team)
	}
}

// Of these only the page of agent 82 is the sync's own page of a saved agent in
// this squad alone.
func TestOnlyTheSyncsPagesOfTheSquadsOwnAgentsGo(t *testing.T) {
	a := agentsBeside(t, start(t))
	const plain, both, none, archived, bound, unbound, person, temporary, retired = 82, 84, 85, 86, 87, 88, 83, 90, 91
	a.atTop(t, plain, both, none, archived, unbound)
	a.managePage(t, a.pageOf(archived), "page.archive", object{"pageId": a.pageOf(archived)})
	a.change(t, a.pageOf(unbound), a.local, "workfields", "page.set", object{"agent": nil})
	must(t, a.owner.Create(t.Context(), id(5), a.local, pageContent(bound, "agent 87")))
	for _, n := range []int{person, temporary, retired} { // from when they were saved agents
		must(t, a.owner.Create(t.Context(), a.pageOf(n), a.local, pageContent(n, "earlier")))
	}
	a.blank(t, id(2), object{"team": "tmt-web"})
	a.room(t, "tmt-web", both)
	a.room(t, "tmt-gui", plain, both, archived, bound, unbound, person, temporary, retired)
	a.list(t, saved(plain, "agent 82"), saved(both, "agent 84"), saved(none, "agent 85"), saved(archived, "agent 86"), saved(bound, "agent 87"), saved(unbound, "agent 88"), saved(person, "person"),
		object{"id": id(temporary), "name": "t", "lifetime": "temporary"}, object{"id": id(retired), "name": "r", "lifetime": "saved", "retired": true})
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, plain)
	a.holds(t, id(1), a.pageOf(plain))
	a.holds(t, id(2))
}

func TestAnArchivedPageOfTheTeamIsNoOtherSquad(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82)
	a.blank(t, id(2), object{"team": "tmt-gui"})
	a.managePage(t, id(2), "page.archive", object{"pageId": id(2)})
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, 82)
	a.holds(t, id(1), a.pageOf(82))
}

func TestWhatAPersonDoesMeanwhileCounts(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84, 86, 88)
	a.blank(t, id(2), nil)
	taken, err := a.meanwhile(t, id(1), "tmt-gui", func() {
		a.attach(t, id(2), a.pageOf(82))
		a.managePage(t, a.pageOf(84), "page.archive", object{"pageId": a.pageOf(84)})
		a.attach(t, id(1), a.pageOf(88))
	})
	a.tookIn(t, taken, err, 86)
	a.holds(t, id(1), a.pagesOf(88, 86)...)
	a.holds(t, id(2), a.pageOf(82))
}

func TestAPageThatAPersonPutsAtTheTopMeanwhileStaysThere(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84)
	a.blank(t, id(2), nil)
	a.attach(t, id(2), a.pageOf(84))
	taken, err := a.meanwhile(t, id(1), "tmt-gui", func() { a.detach(t, id(2), a.pageOf(84)) })
	a.tookIn(t, taken, err, 82)
	a.holds(t, id(1), a.pageOf(82))
	a.holds(t, id(2))
}

// An agent in two squads with a page stays where it is, also when the second
// page got its team after the rooms were asked.
func TestAnotherSquadsPageMeanwhileCounts(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84)
	a.blank(t, id(2), nil)
	a.room(t, "tmt-web", 84)
	taken, err := a.meanwhile(t, id(1), "tmt-gui", func() { a.sets(t, id(2), object{"team": "tmt-web"}) })
	a.tookIn(t, taken, err, 82)
	a.holds(t, id(1), a.pageOf(82))
	a.holds(t, id(2))
}

func TestAPageThatIsNoLongerTheSquadsTakesNothingIn(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *agentSpace){
		"no team":      func(t *testing.T, a *agentSpace) { a.sets(t, id(1), object{"team": nil}) },
		"another team": func(t *testing.T, a *agentSpace) { a.sets(t, id(1), object{"team": "tmt-web"}) },
		"archived": func(t *testing.T, a *agentSpace) {
			a.managePage(t, id(1), "page.archive", object{"pageId": id(1)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := agentsBeside(t, start(t))
			a.atTop(t, 82)
			taken, err := a.meanwhile(t, id(1), "tmt-gui", func() { change(t, a) })
			a.tookIn(t, taken, err)
			a.holds(t, id(1))
		})
	}
}

// The edit of the team stands, and nothing is forced.
func TestAPageThatCannotTakeThemSaysSo(t *testing.T) {
	for name, one := range map[string]struct {
		change func(*testing.T, *agentSpace)
		taken  []int
	}{
		"shared": {change: func(_ *testing.T, a *agentSpace) { a.owner.Away.Set(id(1), true) }},
		"full":   {change: func(t *testing.T, a *agentSpace) { a.listsPages(t, 256) }},
		"nearly full": {taken: []int{82}, change: func(t *testing.T, a *agentSpace) {
			a.listsPages(t, 255)
		}},
		"below one of them": {taken: []int{84, 86}, change: func(t *testing.T, a *agentSpace) {
			a.blank(t, id(2), nil)
			a.attach(t, a.pageOf(82), id(2))
			a.attach(t, id(2), id(1))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			a := agentsBeside(t, start(t))
			a.atTop(t, 82, 84, 86)
			var before []string
			taken, err := a.meanwhile(t, id(1), "tmt-gui", func() {
				one.change(t, a)
				before = a.under(t, id(1))
			})
			if err == nil || (name != "shared") != errors.Is(err, ErrAgentPagesLeft) || name == "shared" && !errors.Is(err, pageowner.ErrShared) {
				t.Error(err)
			}
			a.tookOnly(t, taken, one.taken...)
			a.holds(t, id(1), append(before, a.pagesOf(one.taken...)...)...)
			if team := a.teamOf(t, id(1)); team != "tmt-gui" {
				t.Error("the team", team)
			}
		})
	}
}

// As with any attach: an agent often holds one on its page when it sets the team.
func TestAnEditLockDoesNotKeepThemOut(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84)
	a.lock(t, id(1), false)
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, 82, 84)
	a.holds(t, id(1), a.pagesOf(82, 84)...)
}

// listsPages has id(1) list so many pages that are gone.
func (a *agentSpace) listsPages(t *testing.T, count int) {
	t.Helper()
	ids := []any{}
	for n := range count {
		ids = append(ids, id(5000+n))
	}
	a.change(t, id(1), a.local, "work", "subpage.attachAll", object{"pageIds": ids})
}

// Somebody else writes to the squad's page just before the commit.
func TestAnotherEditMeanwhileOnlyDelaysIt(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84, 86)
	a.blank(t, id(2), nil)
	a.room(t, "tmt-web", 86)
	a.sets(t, id(1), object{"team": "tmt-gui"})
	decoder := filepath.Join(a.dir, "decoder")
	must(t, os.WriteFile(decoder, fmt.Appendf(nil, `#!/bin/sh
if test -e '%[1]s/hold'; then
	rm '%[1]s/hold'
	: > '%[1]s/held'
	while test ! -e '%[1]s/on'; do sleep 0.05; done
fi
exec '%[2]s' "$@"
`, a.dir, a.fixture.exe), 0700))
	must(t, os.WriteFile(a.dir+"/slow", nil, 0600))
	var taken TakenAgents
	var err error
	done := make(chan struct{})
	time.AfterFunc(0, func() {
		defer close(done)
		taken, err = TakeAgentPages(WithDecodeTime(t.Context(), time.Minute), a.root, decoder, a.dir+"/core", id(1), "tmt-gui")
	})
	appears(t, a.dir+"/asked")
	must(t, os.WriteFile(a.dir+"/hold", nil, 0600))
	must(t, os.WriteFile(a.dir+"/go", nil, 0600))
	appears(t, a.dir+"/held")
	a.change(t, id(1), a.local, "title", "page.title", object{"title": "Mine"})
	a.managePage(t, a.pageOf(82), "page.archive", object{"pageId": a.pageOf(82)})
	a.sets(t, id(2), object{"team": "tmt-web"})
	must(t, os.WriteFile(a.dir+"/on", nil, 0600))
	<-done
	a.tookIn(t, taken, err, 84)
	a.holds(t, id(1), a.pageOf(84))
}

func TestWithoutACompleteAnswerNothingIsTakenIn(t *testing.T) {
	write := func(name, text string) func(*testing.T, *agentSpace) {
		return func(t *testing.T, a *agentSpace) {
			must(t, os.WriteFile(a.dir+"/"+name, []byte(text), 0600))
		}
	}
	good := string(wire(t, object{"members": []object{{"id": id(82)}}}))
	for name, spoil := range map[string]func(*testing.T, *agentSpace){
		"a failed list":        write("code", "1"),
		"a list that is cut":   write("list", `{"identities":[`),
		"a list without rows":  write("list", `{}`),
		"a slow list":          write("stuck-list", ""),
		"a failed room":        write("room-tmt-gui", `{"error":{"code":"STORAGE"}}`),
		"a room that is cut":   write("room-tmt-gui", good[:len(good)-3]),
		"a room without rows":  write("room-tmt-gui", `{}`),
		"a room with a bad ID": write("room-tmt-gui", `{"members":[{"id":"`+id(82)+`"},{"id":"x"}]}`),
		"a slow room":          write("stuck-room", ""),
		"another room failed":  write("room-tmt-web", `{}`),
	} {
		t.Run(name, func(t *testing.T) {
			a := agentsBeside(t, start(t))
			a.atTop(t, 82)
			a.blank(t, id(2), object{"team": "tmt-web"})
			spoil(t, a)
			taken, err := a.names(t, id(1), "tmt-gui")
			if !errors.Is(err, errIdentities) {
				t.Error(err)
			}
			a.tookOnly(t, taken)
			a.holds(t, id(1))
			if team := a.teamOf(t, id(1)); team != "tmt-gui" {
				t.Error("the team", team)
			}
		})
	}
	t.Run("no room", func(t *testing.T) { // it lists nobody, and that is an answer
		a := agentsBeside(t, start(t))
		a.atTop(t, 82)
		write("room-tmt-gui", `{"error":{"code":"ROOM_NOT_FOUND"}}`)(t, a)
		taken, err := a.names(t, id(1), "tmt-gui")
		a.tookIn(t, taken, err)
		a.holds(t, id(1))
	})
}

// syncedText is a log that a test reads while others write to it.
type syncedText struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *syncedText) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *syncedText) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

// The tab has its answer, and the serve says it once.
func TestTheServeWarnsOfPagesItDidNotTakeIn(t *testing.T) {
	a := servedWithCore(t)
	a.atTop(t, 82)
	a.blank(t, id(2), nil)
	a.room(t, "tmt-docs")
	must(t, os.WriteFile(a.dir+"/room-tmt-gui", []byte("{}"), 0600))
	var logged syncedText
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a.tabSets(t, id(1), id(70), a.read(t, id(1)).Revision, object{"team": "tmt-gui"})
	got := settle(logged.String, func(s string) bool { return strings.Contains(s, "agent pages of page "+id(1)) })
	if strings.Count(got, "agent pages of page "+id(1)) != 1 {
		t.Fatal(got)
	}
	a.holds(t, id(1))
	if team := a.teamOf(t, id(1)); team != "tmt-gui" {
		t.Fatal(team)
	}
}

func TestWithAgentPagesOffNothingIsTakenIn(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82)
	must(t, os.WriteFile(a.root+"/colab/settings.json", []byte(`{"agentPages":false}`), 0600))
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err)
	a.holds(t, id(1))
}

// An agent that is made again under an old name is another agent.
func TestTheOldPageOfANameStaysAtTheTop(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84)
	a.change(t, a.pageOf(82), a.local, "blocks", "block.batch", oneBlock("paragraph"))
	a.list(t, saved(84, "agent 84"))
	a.sync(t)
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, 84)
	a.list(t, saved(84, "agent 84"), saved(92, "agent 82"))
	a.room(t, "tmt-gui", 84, 92)
	a.sync(t)
	a.sync(t)
	a.holds(t, id(1), a.pagesOf(84, 92)...)
	if archived, there := a.archived(t)[a.pageOf(82)]; archived || !there {
		t.Fatal("the old page went")
	}
}

func TestAnEmptyPageThatWasTakenInStillGoesWithItsAgent(t *testing.T) {
	a := agentsBeside(t, start(t))
	a.atTop(t, 82, 84)
	taken, err := a.names(t, id(1), "tmt-gui")
	a.tookIn(t, taken, err, 82, 84)
	a.list(t, saved(84, "agent 84"))
	if out := a.sync(t); !slices.Equal(rowsOf(t, out, "archived"), a.pagesOf(82)) {
		t.Fatal(out)
	}
	a.holds(t, id(1), a.pagesOf(82, 84)...)
}
