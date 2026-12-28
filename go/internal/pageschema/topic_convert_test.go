package pageschema

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

func convertID(n int) string {
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", n*2654435761%(1<<32), n)
}

// anyPage is a page of up to 40 blocks: marked and plain headings, cards with
// blocks and marked headings in them, and some that are deleted.
func anyPage(roll *rand.Rand) map[string]any {
	blocks, cards := fieldsMap{}, []string{}
	for n := range 1 + roll.IntN(40) {
		id, parent := convertID(n+1), blockRoot
		kind, props := "paragraph", fieldsMap{}
		switch roll.IntN(6) {
		case 0, 1:
			kind, props = "heading", fieldsMap{"level": json.Number("2"), "topic": true}
			if roll.IntN(3) == 0 {
				props["progress"] = "off"
			}
		case 2:
			kind, props = "heading", fieldsMap{"level": json.Number([]string{"2", "3"}[roll.IntN(2)])}
		case 3:
			kind = "card"
		}
		if kind != "card" && len(cards) > 0 && roll.IntN(3) == 0 {
			parent = cards[roll.IntN(len(cards))]
		}
		b := fieldsMap{"type": kind, "props": props, "parent": parent, "pos": fmt.Sprintf("%c%cn", 'b'+n/20, 'b'+n%20)}
		if kind == "card" {
			cards = append(cards, id)
		} else {
			b["text"] = fieldsMap{"s": fmt.Sprint("words ", n), "marks": []any{}}
		}
		if roll.IntN(5) == 0 {
			b["deleted"] = json.Number("7")
		}
		blocks[id] = b
	}
	persistTopicCodes(blocks)
	return blocks
}

func TestConvertingAPagesTopicsAndBackChangesNothingElse(t *testing.T) {
	turned, cards := 0, 0
	for seed := range uint64(3000) {
		blocks := anyPage(rand.New(rand.NewPCG(seed, 1)))
		before := maps.Clone(blocks)
		ops, inCards := TopicsToConvert(blocks)
		cards += len(inCards)
		if len(ops) == 0 {
			continue
		}
		turned += len(ops)
		topics, err := TopicsApplied(blocks, ops)
		if err != nil {
			t.Fatal(seed, err)
		}
		if !reflect.DeepEqual(AsideFromTopics(topics), AsideFromTopics(blocks)) || !reflect.DeepEqual(blocks, before) {
			t.Fatal(seed, "the conversion changed something else")
		}
		if again, still := TopicsToConvert(topics); len(again) != 0 || !slices.Equal(still, inCards) {
			t.Fatal(seed, again, still, inCards)
		}
		ops, owned, stay := TopicsToRevert(topics)
		back, err := TopicsApplied(topics, ops)
		if err != nil || owned != 0 || stay != 0 {
			t.Fatal(seed, err, owned, stay)
		}
		if !reflect.DeepEqual(back, before) {
			t.Fatal(seed, "the way back does not give the first page")
		}
	}
	if turned < 5000 || cards < 500 {
		t.Fatal(turned, cards)
	}
}

func TestWhatAConversionMustNotChangeIsSeen(t *testing.T) {
	blocks := anyPage(rand.New(rand.NewPCG(4, 1)))
	same := AsideFromTopics(blocks)
	for id := range blocks {
		for _, change := range []func(fieldsMap){
			func(b fieldsMap) { b["text"] = fieldsMap{"s": "other", "marks": []any{}} },
			func(b fieldsMap) { b["type"] = "quote" },
			func(b fieldsMap) { b["parent"] = "elsewhere" },
			func(b fieldsMap) { b["props"] = fieldsMap{"tone": "blue"} },
			func(b fieldsMap) {
				if b["deleted"] == nil {
					b["deleted"] = json.Number("9")
				} else {
					delete(b, "deleted")
				}
			},
		} {
			other := maps.Clone(blocks)
			b := maps.Clone(obj(blocks[id]))
			change(b)
			other[id] = b
			if reflect.DeepEqual(AsideFromTopics(other), same) {
				t.Fatal(id, b)
			}
		}
		without := maps.Clone(blocks)
		delete(without, id)
		if reflect.DeepEqual(AsideFromTopics(without), same) {
			t.Fatal(id)
		}
	}
}
