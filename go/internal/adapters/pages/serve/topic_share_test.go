//go:build colabshare

package serve

import (
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
)

// withTopic adds a topic that holds a card with text, and an archived one.
func withTopic(blocks object) object {
	all := maps.Clone(blocks)
	said := func(s string) object { return object{"s": s, "marks": []any{}} }
	maps.Copy(all, object{
		id(71): object{"type": "topic", "parent": "root", "pos": "m1", "props": object{"owner": object{"id": id(9), "name": "Robin"}}, "text": said("Launch")},
		id(72): object{"type": "card", "parent": id(71), "pos": "m1", "props": object{}},
		id(73): object{"type": "paragraph", "parent": id(72), "pos": "m1", "props": object{}, "text": said("Two levels down.")},
		id(74): object{"type": "topic", "parent": "root", "pos": "m2", "props": object{"archived": object{"at": 1, "by": "Ben"}}, "text": said("Earlier")},
	})
	return all
}

func holdsTopic(t *testing.T, blocks object, title string) {
	t.Helper()
	if text(blocks[id(71)]) != title || text(blocks[id(73)]) != "Two levels down." || text(blocks[id(74)]) != "Earlier" ||
		blocks[id(72)].(object)["parent"] != id(71) || str(blocks[id(71)].(object)["props"].(object)["owner"].(object)["name"]) != "Robin" {
		t.Fatal(blocks)
	}
}

func TestAPageWithATopicIsSharedAndComesHome(t *testing.T) {
	f, h := sharingFixture(t)
	must(t, f.Server.fill(t.Context(), id(1), withTopic(f.blocks(t))))
	holdsTopic(t, f.blocks(t), "Launch")

	// A service from before topics refuses the page. It says what to do, and the page stays here.
	h.Lock()
	h.fail = func(method, path string) int {
		if method == http.MethodPost && strings.Count(path, "/") == 1 { // the page itself, after it was staged
			return http.StatusBadRequest
		}
		return 0
	}
	h.Unlock()
	_, err := f.applySharing(t.Context(), "share.start", id(1), []byte(`{"workspace":"home"}`))
	if refused := (codedError{}); !errors.As(err, &refused) || refused.code != "COLAB_SHARE_SERVICE_OLD" {
		t.Fatal(err)
	}
	must(t, f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "Still here."}))
	h.Lock()
	h.fail = nil
	h.Unlock()

	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.Lock()
	for _, p := range h.pages {
		p["blocks"].(object)[id(71)].(object)["text"] = object{"s": "Launch week", "marks": []any{}}
	}
	h.Unlock()
	f.guestAction(t, 101, "share.stop", object{}, 200)
	holdsTopic(t, f.blocks(t), "Launch week")
}

func TestAServiceKeepsATopicAlsoInItsBackup(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	s.killedShare()
	if code, raw := s.post(sharedPageID, object{"title": "Plan", "blocks": withTopic(blocksOf(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})),
		"addresses": []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}}, nil); code != 204 {
		t.Fatal(code, string(raw))
	}
	holdsTopic(t, s.read(200).Blocks, "Launch")
	to := newShareFolder(t)
	if report, err := BackupShare(t.Context(), s.dir, to); err != nil || report.Pages != 1 {
		t.Fatal(report, err)
	}
	holdsTopic(t, startShare(t, to).read(200).Blocks, "Launch")
}
