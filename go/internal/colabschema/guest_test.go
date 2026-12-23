package colabschema

import (
	"errors"
	"maps"
	"testing"
)

const (
	shownFile = "50000000-0000-4000-8000-000000000001"
	goneFile  = "50000000-0000-4000-8000-000000000002"
	otherFile = "50000000-0000-4000-8000-000000000003" // on another page
)

func guestImage(token string) map[string]any {
	return map[string]any{"type": "image", "parent": "root", "pos": "m", "props": map[string]any{"images": []any{map[string]any{"src": "colab-attachment:" + token}}}}
}

func TestAGuestAddsNoFile(t *testing.T) {
	before := PageState{Meta: map[string]any{}, Blocks: map[string]any{"a": guestImage(shownFile)}}
	trash := map[string]any{"b": guestImage(goneFile)}
	may := func(id string, block map[string]any) error {
		after := PageState{Meta: before.Meta, Blocks: maps.Clone(before.Blocks)}
		after.Blocks[id] = block
		return GuestMay(before, trash, PageResult{Page: after}, func(id string) bool { return id == "b" })
	}
	files := map[string]any{"type": "image", "parent": "root", "pos": "n", "props": map[string]any{"files": []any{map[string]any{"name": "x", "href": "colab-attachment:" + otherFile}}}}
	for name, block := range map[string]map[string]any{
		"from another page": guestImage(otherFile), "by its short name": guestImage(otherFile[:8]),
		"that the owner took off": guestImage(goneFile), "in a list of files": files,
	} {
		for _, id := range []string{"new", "a"} {
			var refused *BlockRefused
			if err := may(id, block); !errors.As(err, &refused) {
				t.Errorf("a file %s in block %s: %v", name, id, err)
			}
		}
	}
	for id, block := range map[string]map[string]any{"copy": guestImage(shownFile), "b": guestImage(goneFile)} {
		if err := may(id, block); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	for file, want := range map[string]bool{shownFile: true, goneFile: false, otherFile: false, "": false} {
		if GuestFile(before.Blocks, file) != want {
			t.Errorf("file %q: want %v", file, want)
		}
	}
}

func TestAGuestGetsTheMetadataThatThePageShows(t *testing.T) {
	file := func(id string) any { return map[string]any{"attachmentId": id} }
	meta := map[string]any{"title": "T", "pageType": "blocks", "attachments": []any{file(shownFile), file(goneFile)}}
	for _, hidden := range []string{"owner", "work", "questions", "creator", "publisherAgent", "resources", "agent", "pageState", "template"} {
		meta[hidden] = "secret"
	}
	got := asJSON(t, GuestMeta(meta, map[string]any{"a": guestImage(shownFile)}))
	if want := `{"attachments":[{"attachmentId":"` + shownFile + `"}],"pageType":"blocks","title":"T"}`; got != want {
		t.Fatal(got)
	}
}
