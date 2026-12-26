package serve

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (tab *openTab) sendsPart(board string, value []byte, index int) object {
	count := parts(len(value))
	return object{"board": board, "file": boardowner.FileID(value), "kind": "image/png", "index": index, "count": count,
		"bytes": encode(value[index*chunkSize : min(len(value), (index+1)*chunkSize)])}
}

func TestAPictureCrossesInPartsAndAStrokeGoesBetweenThem(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	ann, bob := f.boardTab(t, 4), f.boardTab(t, 5)
	ann.joinBoard("chat", id(41), "0")
	bob.joinBoard("chat", id(51), "0")
	value := bytes.Repeat([]byte("picture "), 10_000)
	count := parts(len(value))
	for i := range count {
		ann.put("board-file-add", ann.sendsPart("chat", value, i))
		if i == 1 {
			ann.draws("chat", 1, boxNamed("a"))
		}
		if got := ann.next("board-file-added"); got["next"] != float64(i+1) {
			t.Fatal(got)
		}
		if i == 1 {
			ann.sees()
		}
	}
	// Whoever adds the same one again is told so after its first part.
	bob.put("board-file-add", bob.sendsPart("chat", value, 0))
	bob.sees()
	if got := bob.next("board-file-added"); got["next"] != float64(count) {
		t.Fatal(got)
	}
	var whole []byte
	for i := range count {
		bob.put("board-file-read", object{"board": "chat", "file": boardowner.FileID(value), "index": i})
		got := bob.next("board-file")
		part, ok := colabmodel.Binary(got["bytes"].(string), chunkSize)
		if !ok || got["kind"] != "image/png" {
			t.Fatal(got["kind"])
		}
		whole = append(whole, part...)
	}
	if !bytes.Equal(whole, value) {
		t.Fatal("another picture came back")
	}
	bob.put("board-file-read", object{"board": "chat", "file": boardowner.FileID([]byte("none")), "index": 0})
	if got := bob.next("board-file-refused"); got["code"] != "COLAB_STATE_MISSING" {
		t.Fatal(got)
	}
	// Another conversation's board does not have it.
	f.startThread(t, otherDevice, id(77))
	bob.joinBoard(id(77), id(52), "0")
	bob.put("board-file-read", object{"board": id(77), "file": boardowner.FileID(value), "index": 0})
	if got := bob.next("board-file-refused"); got["code"] != "COLAB_STATE_MISSING" {
		t.Fatal(got)
	}
}

func TestATooLargePictureIsRefusedAtItsFirstPart(t *testing.T) {
	f := boardFixture(t)
	tab := f.boardTab(t, 4)
	tab.joinBoard("chat", id(41), "0")
	tab.put("board-file-add", tab.sendsPart("chat", make([]byte, boardowner.FileBytes+1), 0))
	if got := tab.next("board-file-refused"); got["code"] != "COLAB_CAPACITY" || got["message"] == nil {
		t.Fatal(got)
	}
	tab.draws("chat", 1, boxNamed("a")) // the board goes on
	tab.sees()
}
