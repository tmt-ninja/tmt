package pageowner

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

func textsOf(t *testing.T, list []EarlierText) (out string) {
	t.Helper()
	for _, e := range list {
		out += fmt.Sprintf("%s by %s; ", e.Text.(object)["s"], e.Who.Name)
	}
	return out
}

func TestAnEditorSeesTheTextsABlockHad(t *testing.T) {
	blocks := fourBlocks()
	blocks[blockID(0)] = paragraph("V", "One")
	_, page := newPage(t, blocks, "a")
	sub, _, err := page.Join(t.Context(), "a", "Ann", "a", true, 0, start)
	must(t, err)
	say := func(at uint64, find, with string) {
		t.Helper()
		_, err := change(t, page, sub, at, edit(object{"op": "text", "id": blockID(0), "replace": object{"find": find, "with": with}}))
		must(t, err)
	}
	say(start, "One", "Two")
	// Only its type changes, which makes no text of its own.
	_, err = change(t, page, sub, start+1, edit(object{"op": "retype", "id": blockID(0), "type": "quote"}))
	must(t, err)
	say(start+2, "Two", "Three")
	list, err := page.EarlierTexts(t.Context(), sub, blockID(0), start+3)
	must(t, err)
	if got := textsOf(t, list); got != "Two by Ann; One by Ann; " || list[0].At != start+2 {
		t.Fatal(got)
	}
	if list, err = page.EarlierTexts(t.Context(), sub, blockID(0), start+7*day+1); err != nil || textsOf(t, list) != "Two by Ann; " {
		t.Fatal("a text was shown after its time", list, err)
	}
	if list, err = page.EarlierTexts(t.Context(), sub, blockID(1), start+3); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}

	// Nobody else gets them: not a reader, and not a device that was removed.
	reader, _ := page.Watch(0)
	if _, err = page.EarlierTexts(t.Context(), reader, blockID(0), start+3); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err = page.RemovedBlocks(t.Context(), reader, start+3); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	must(t, page.Remove(t.Context(), "a"))
	if _, err = page.EarlierTexts(t.Context(), sub, blockID(0), start+3); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestEarlierTextsHaveALimit(t *testing.T) {
	earlierBytes = 3000
	t.Cleanup(func() { earlierBytes = 2 << 20 })
	_, page := newPage(t, fourBlocks(), "a")
	sub, _, err := page.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	was := "Start."
	for n := range 5 {
		next := strings.Repeat(fmt.Sprint(n), 1000)
		_, err = change(t, page, sub, start+uint64(n), edit(object{"op": "text", "id": blockID(0), "replace": object{"find": was, "with": next}}))
		must(t, err)
		was = next
	}
	list, err := page.EarlierTexts(t.Context(), sub, blockID(0), start+9)
	must(t, err)
	if len(list) != 2 || list[0].Text.(object)["s"].(string)[0] != '3' {
		t.Fatal("not the newest ones", len(list))
	}
}

func TestAnEditorSeesWhatWasRemoved(t *testing.T) {
	blocks := fourBlocks()
	card := paragraph("K", "")
	card["type"] = "card"
	delete(card, "text")
	blocks[blockID(10)] = card
	for n := 11; n < 13; n++ {
		blocks[blockID(n)] = paragraph(fmt.Sprint("V", n), fmt.Sprint("Inside ", n))
		blocks[blockID(n)].(object)["parent"] = blockID(10)
	}
	store, page := newPage(t, blocks, "a", "b")
	join := func(device, name string) *Sub {
		sub, _, err := page.Join(t.Context(), device, name, device, true, 0, start)
		must(t, err)
		return sub
	}
	ann, bob := join("a", "Ann"), join("b", "Bob")
	remove := func(sub *Sub, at uint64, id int) {
		t.Helper()
		_, err := change(t, page, sub, at, edit(object{"op": "delete", "id": blockID(id)}))
		must(t, err)
	}
	removed := func(at uint64) (out string) {
		t.Helper()
		list, err := page.RemovedBlocks(t.Context(), ann, at)
		must(t, err)
		for _, r := range list {
			out += fmt.Sprintf("%s +%d by %s at %d; ", r.ID[34:], r.Under, r.Who.Name, r.At-start)
		}
		return out
	}
	remove(ann, start, 11)
	remove(bob, start+1, 10)
	remove(ann, start+2, 0)
	// The block that went before its card is not offered until the card is back.
	if got := removed(start + 3); got != "00 +0 by Ann at 2; 10 +1 by Bob at 1; " {
		t.Fatal(got)
	}
	_, err := change(t, page, ann, start+3, edit(object{"op": "restore", "id": blockID(10)}))
	must(t, err)
	if got := removed(start + 4); got != "00 +0 by Ann at 2; 11 +0 by Ann at 0; " {
		t.Fatal(got)
	}
	page = reopen(t, store)
	ann, _, err = page.Join(t.Context(), "a", "Ann", "a", false, 0, start)
	must(t, err)
	if got := removed(start + 7*day + 1); got != "00 +0 by Ann at 2; " {
		t.Fatal("a block was offered after its time", got)
	}
}

func TestACommandsEditHasItsAgentsName(t *testing.T) {
	f := newFollower(t)
	follow := func(revision, text string) {
		f.Follow(t.Context(), pageID, Content{Page: content(object{blockID(0): paragraph("V", text)}), Revision: revision, Newest: func() (bool, error) { return true, nil }}, f.at)
	}
	builder := pagestore.Who{Name: "builder", Agent: true}
	follow("1", "One")
	f.Edited(pageID, "0", "2", builder) // not the step from 1 to 2
	follow("2", "Two")
	f.Edited(pageID, "2", "3", builder)
	follow("3", "Three")
	follow("4", "Four")
	p, err := f.Open(t.Context(), pageID, f.at)
	must(t, err)
	must(t, p.Admit(t.Context(), "a"))
	sub, _, err := p.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	list, err := p.EarlierTexts(t.Context(), sub, blockID(0), start)
	must(t, err)
	if got := textsOf(t, list); got != "Three by ; Two by builder; One by ; " || !list[1].Who.Agent {
		t.Fatal(got)
	}
}
