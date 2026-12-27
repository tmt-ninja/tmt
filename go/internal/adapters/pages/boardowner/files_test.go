package boardowner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func picture(size int) []byte {
	raw := make([]byte, size)
	rand.Read(raw)
	copy(raw, "\x89PNG\r\n\x1a\n")
	return raw
}

func (w *tab) adds(value []byte, at uint64) (string, error) {
	return w.board.AddFile(context.Background(), w.sub, value, at)
}

func (w *tab) has(id string) bool {
	w.t.Helper()
	there, err := w.board.Takes(context.Background(), id, 1)
	must(w.t, err)
	return there
}

func withPicture(item, file string) string {
	return fmt.Sprintf(`[{"id":%q,"put":{"id":%q,"kind":"picture","at":[0,0,9,9],"order":"a1","file":%q,"name":"Shot"}}]`, item, item, file)
}

func TestAPictureIsKeptWithItsBoard(t *testing.T) {
	root, ctx := filepath.Join(t.TempDir(), "data"), context.Background()
	set := openSet(t, root)
	ann, _ := set.tab(t, "ann", 0)
	value := append(picture(200_000), "PLAINPICTURE"...)
	id, err := ann.adds(value, start)
	must(t, err)
	again, err := ann.adds(value, start)
	must(t, err)
	if again != id || !ann.has(id) {
		t.Fatal("the same picture has two names")
	}
	must(t, ann.do(withPicture("p", id)))
	must(t, set.Close())
	raw, err := os.ReadFile(filepath.Join(root, "colab", pagestore.BoardsName))
	must(t, err)
	if bytes.Contains(raw, []byte("PLAINPICTURE")) {
		t.Fatal("the picture is stored open")
	}

	set = openSet(t, root)
	defer set.Close()
	bob, _ := set.tab(t, "bob", 0)
	if kind, got, err := bob.board.File(ctx, id); err != nil || kind != "image/png" || !bytes.Equal(got, value) {
		t.Fatal(kind, len(got), err)
	}
	if _, _, err := bob.board.File(ctx, FileID([]byte("other"))); !errors.Is(err, ErrNoFile) {
		t.Fatal(err)
	}
}

func TestAPictureGoesOnceNothingNamesIt(t *testing.T) {
	root, ctx := filepath.Join(t.TempDir(), "data"), context.Background()
	set := openSet(t, root)
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	id, err := ann.adds(picture(900_000), start)
	must(t, err)
	unused, err := ann.adds(picture(900_000), start)
	must(t, err)
	must(t, ann.do(withPicture("p", id)))
	must(t, ann.do(`[{"id":"p","delete":true}]`))
	tend := func(at uint64) {
		t.Helper()
		must(t, set.Tend(ctx, time.UnixMilli(int64(at)), func() ([]string, error) { return []string{pageID}, nil }, func(_, _ string) bool { return false }))
	}
	size := func() int64 {
		t.Helper()
		info, err := os.Stat(filepath.Join(root, "colab", pagestore.BoardsName))
		must(t, err)
		return info.Size()
	}
	tend(start + looseFor + 1)
	full := size()
	if ann.has(unused) || !ann.has(id) {
		t.Fatal("a deleted thing lost its picture, or an unused one stays")
	}
	tend(start + colabpage.KeptFor + 1)
	if ann.has(id) {
		t.Fatal("the picture outlived what it was on")
	}
	if now := size(); now > full-800_000 {
		t.Fatalf("the file kept the room: %d of %d", now, full)
	}
}

func TestAFullBoardKeepsThePicturesItShows(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	var refused *colabschema.BlockRefused
	if _, err := ann.adds(picture(FileBytes+1), start); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" {
		t.Fatal(err)
	}
	var ids []string
	for n := range 20 {
		id, err := ann.adds(picture(FileBytes), start+uint64(n))
		must(t, err)
		must(t, ann.do(withPicture(fmt.Sprint("p", n), id)))
		ids = append(ids, id)
	}
	if _, err := ann.adds(picture(FileBytes), start); !errors.As(err, &refused) {
		t.Fatal("a picture on the board made room for another:", err)
	}
	must(t, ann.do(`[{"id":"p7","delete":true}]`))
	_, err := ann.adds(picture(FileBytes), start+100)
	must(t, err)
	if ann.has(ids[7]) || !ann.has(ids[0]) {
		t.Fatal("the wrong picture went")
	}
}

func missing(t *testing.T, err error) {
	t.Helper()
	var refused *colabschema.BlockRefused
	if !errors.As(err, &refused) || refused.Code != "COLAB_STATE_MISSING" {
		t.Fatal(err)
	}
}

// Between an upload and the change that shows it, or between a delete and its
// Undo, the room can go to somebody else's picture.
func TestNoChangeShowsAPictureThatIsNotThere(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	missing(t, ann.do(withPicture("p", FileID([]byte("never sent")))))
	for n := range 19 {
		id, err := ann.adds(picture(FileBytes), start)
		must(t, err)
		must(t, ann.do(withPicture(fmt.Sprint("p", n), id)))
	}
	bob, _ := set.tab(t, "bob", 0)
	late := picture(FileBytes)
	hers, err := ann.adds(late, start+1)
	must(t, err)
	his, err := bob.adds(picture(FileBytes), start+2)
	must(t, err)
	missing(t, ann.do(withPicture("hers", hers)))
	must(t, ann.do(`[{"id":"p0","delete":true}]`))
	must(t, bob.do(withPicture("his", his)))
	_, err = ann.adds(late, start+3)
	must(t, err)
	must(t, ann.do(withPicture("hers", hers)))
	missing(t, ann.do(`[{"id":"p0","restore":true}]`))
	if ann.board.now.items["p0"] != nil {
		t.Fatal("the refused Undo is on the board")
	}
	_, err = set.Check(context.Background())
	must(t, err)
	must(t, ann.board.store.DropFiles(context.Background(), ann.board.page, his))
	if err = ann.board.checkFiles(context.Background()); err == nil {
		t.Fatal("a backup without a picture that the board shows")
	}
}

func TestAPictureHasTheTypeOfItsBytes(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	dot := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	made := func(encode func(io.Writer) error) []byte {
		var out bytes.Buffer
		must(t, encode(&out))
		return out.Bytes()
	}
	// The standard library writes no WebP: one white pixel, from cwebp.
	webp, err := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAgA0JaQAA3AA/vuUAAA=")
	must(t, err)
	for kind, value := range map[string][]byte{
		"image/png":  made(func(w io.Writer) error { return png.Encode(w, dot) }),
		"image/jpeg": made(func(w io.Writer) error { return jpeg.Encode(w, dot, nil) }),
		"image/gif":  made(func(w io.Writer) error { return gif.Encode(w, dot, nil) }),
		"image/webp": webp,
	} {
		id, err := ann.adds(value, start)
		must(t, err)
		if got, back, err := ann.board.File(context.Background(), id); err != nil || got != kind || !bytes.Equal(back, value) {
			t.Fatal(kind, got, err)
		}
	}
	if _, err := ann.adds([]byte("<svg onload='x'/>"), start); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
