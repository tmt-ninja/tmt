package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func (tab *openTab) sendsPart(board string, value []byte, index int) object {
	count := parts(len(value))
	return object{"board": board, "file": boardowner.FileID(value), "index": index, "count": count,
		"bytes": encode(value[index*chunkSize : min(len(value), (index+1)*chunkSize)])}
}

func TestAPictureCrossesInPartsAndAStrokeGoesBetweenThem(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	ann, bob := f.boardTab(t, 4), f.boardTab(t, 5)
	ann.joinBoard("chat", id(41), "0")
	bob.joinBoard("chat", id(51), "0")
	value := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("picture "), 10_000)...)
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

// drawnBoard stores a board with one picture on it.
func (w *switchSpace) drawnBoard(t *testing.T) string {
	t.Helper()
	set, err := w.s.openBoards(t.Context())
	must(t, err)
	board, sub, _, err := set.Join(t.Context(), id(1), boardowner.Chat, boardowner.Sub{Device: id(4), Writer: id(41)}, true, 0)
	must(t, err)
	file, err := board.AddFile(t.Context(), sub, []byte("GIF89a, a picture"), 1)
	must(t, err)
	var c colabschema.BoardChange
	d := json.NewDecoder(bytes.NewReader(wire(t, object{"number": 1, "ops": []any{boxNamed("a")}})))
	d.UseNumber()
	must(t, d.Decode(&c))
	must(t, board.Change(t.Context(), sub, c, 1))
	return file
}

func TestTheSwitchsBackupHoldsTheBoards(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	file := w.drawnBoard(t)
	space := w.s.Space()
	folder, _ := w.switchTo("on").Backup(w.root)
	key, err := findPageKey(w.root, space)
	must(t, err)
	store, err := pagestore.OpenBoards(t.Context(), folder, space, key)
	must(t, err)
	set := boardowner.NewSet(store)
	defer set.Close()
	names, err := set.Check(t.Context())
	must(t, err)
	if !slices.Equal(names, []string{id(1) + "/chat"}) {
		t.Fatal(names)
	}
	board, _, joined, err := set.Join(t.Context(), id(1), boardowner.Chat, boardowner.Sub{Device: id(4), Writer: id(42)}, true, 0)
	must(t, err)
	if _, value, err := board.File(t.Context(), file); err != nil || string(value) != "GIF89a, a picture" || len(joined.Items) != 1 {
		t.Fatal(string(value), len(joined.Items), err)
	}
}

func TestABackupThatWouldLackTheBoardsIsRefused(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.drawnBoard(t)
	w.stop()
	path := filepath.Join(w.root, "colab", pagestore.BoardsName)
	raw, err := os.ReadFile(path)
	must(t, err)
	must(t, os.WriteFile(path, []byte("not a store"), 0o600))
	to := filepath.Join(t.TempDir(), "backup")
	if _, err = backupOf(t, w.root, to); err == nil || !strings.Contains(err.Error(), pagestore.BoardsName) {
		t.Fatal(err)
	}
	if _, err = os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a refused backup stays:", err)
	}
	must(t, os.WriteFile(path, raw, 0o600))
	report, err := backupOf(t, w.root, to)
	must(t, err)
	if len(report.Boards) != 1 {
		t.Fatal(report.Boards)
	}
}

// A file that is there and cannot be opened is not "no boards", whatever the
// reason: here its key is missing.
func TestBoardsWithoutTheirKeyAreNotTakenForNone(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.drawnBoard(t)
	key, err := findPageKey(w.root, w.s.Space())
	must(t, err)
	w.stop()
	must(t, os.Rename(key.Path, key.Path+".away"))
	if _, err = backupOf(t, w.root, filepath.Join(t.TempDir(), "backup")); err == nil {
		t.Fatal("a backup without the boards")
	}
	must(t, os.Rename(key.Path+".away", key.Path))
}

// While either file is there, a key that is away for a moment is not replaced.
func TestNeitherStoreMakesAKeyWhileTheOtherIsThere(t *testing.T) {
	for _, there := range []string{pagestore.BoardsName, pagestore.DatabaseName} {
		t.Run(there, func(t *testing.T) {
			w := newSwitchSpace(t)
			space := w.s.Space()
			w.stop()
			key, err := PreparePageStore(w.root)
			must(t, err)
			open, other := pagestore.OpenBoards, pagestore.Open
			if there == pagestore.DatabaseName {
				open, other = other, open
			}
			for _, name := range []string{pagestore.BoardsName, pagestore.DatabaseName} {
				if err = os.Remove(filepath.Join(w.root, "colab", name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
			}
			store, err := open(t.Context(), w.root, space, key)
			must(t, err)
			must(t, store.Close())
			must(t, os.Rename(key.Path, key.Path+".away"))
			var missing *pagestore.KeyError
			if _, err = PreparePageStore(w.root); !errors.As(err, &missing) {
				t.Errorf("turning the page store on: %v", err)
			}
			if _, err = other(t.Context(), w.root, space, key); !errors.As(err, &missing) {
				t.Errorf("opening the other store: %v", err)
			}
			if _, err = os.Lstat(key.Path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("there is a new key:", err)
			}
			must(t, os.Rename(key.Path+".away", key.Path))
			store, err = open(t.Context(), w.root, space, key)
			must(t, err)
			must(t, store.Close())
		})
	}
}
