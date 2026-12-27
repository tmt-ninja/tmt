//go:build colabshare

package serve

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

func pngOf(t *testing.T, side int) []byte {
	t.Helper()
	dots := image.NewRGBA(image.Rect(0, 0, side, side))
	_, err := rand.Read(dots.Pix) // so that it takes more than one part
	must(t, err)
	var out bytes.Buffer
	must(t, png.Encode(&out, dots))
	return out.Bytes()
}

func (f *fixture) sendsPicture(t *testing.T, ask string, n int, picture []byte, want int) {
	t.Helper()
	count := parts(len(picture))
	for index := range max(count, 1) {
		part := picturePart{Version: 1, Ask: ask, Index: index, Count: count}
		status := 200
		if count > 0 {
			part.Bytes = encode(picture[index*chunkSize : min((index+1)*chunkSize, len(picture))])
		}
		if index >= count-1 {
			status = want
		}
		f.request(t, "POST", boardPicturePath, wire(t, part), device(t, n), status)
	}
}

func TestATabDrawsThePictureThatACommandAsksFor(t *testing.T) {
	f := boardFixture(t)
	show := func() *BoardShown {
		t.Helper()
		shown, err := AskBoard(t.Context(), f.root, BoardCommand{Page: id(1), Board: "chat", Picture: true})
		must(t, err)
		return shown
	}
	tab := f.boardTab(t, 4)
	if got := show(); got.Picture != nil || !strings.Contains(got.NoPicture, "empty") {
		t.Fatal(got)
	}
	tab.joinBoard("chat", id(41), "0")
	tab.draws("chat", 1, boxNamed("a"))
	tab.sees()
	answers := make(chan *BoardShown, 1)
	asked := func() string {
		t.Helper()
		go func() {
			shown, err := AskBoard(t.Context(), f.root, BoardCommand{Page: id(1), Board: "chat", Picture: true})
			if err != nil {
				t.Error(err)
			}
			answers <- shown
		}()
		return tab.next("board-picture")["ask"].(string)
	}
	ask := asked()
	var things boardExported
	must(t, json.Unmarshal(f.request(t, "GET", boardPictureRead+ask, nil, device(t, 4), 200), &things))
	if !strings.Contains(string(things.Items), `"a"`) || len(things.Files) != 0 {
		t.Fatal(string(things.Items), things.Files)
	}
	// Another device neither reads it nor answers.
	f.register(t, 5)
	f.request(t, "GET", boardPictureRead+ask, nil, device(t, 5), 404)
	picture := pngOf(t, 200)
	f.sendsPicture(t, ask, 5, picture[:10], 404)
	f.sendsPicture(t, ask, 4, picture, 200)
	if got := <-answers; !bytes.Equal(got.Picture, picture) || got.NoPicture != "" || len(got.Items) != 1 {
		t.Fatal(got.NoPicture, len(got.Picture), got.Items)
	}
	// It is over then.
	f.request(t, "GET", boardPictureRead+ask, nil, device(t, 4), 404)

	// What is no picture, or too wide, is not handed on, and a tab can say that it cannot.
	for _, wrong := range [][]byte{[]byte("<html>"), pngOf(t, pictureSide+1), nil} {
		want := 400
		if wrong == nil {
			want = 200
		}
		if len(wrong) > BoardPictureBytes {
			wrong = wrong[:BoardPictureBytes]
		}
		f.sendsPicture(t, asked(), 4, wrong, want)
		if got := <-answers; got.Picture != nil || !strings.Contains(got.NoPicture, "sent no picture") || len(got.Items) != 1 {
			t.Fatal(got)
		}
	}

	was := pictureTab
	pictureTab = 50 * time.Millisecond
	defer func() { pictureTab = was }()
	asked() // it never answers
	if got := <-answers; got.Picture != nil || got.NoPicture == "" {
		t.Fatal(got)
	}
	f.request(t, "POST", boardPicturePath, wire(t, picturePart{Version: 1, Ask: id(3), Count: pictureParts + 1}), device(t, 4), 400)
}

func TestWithoutATabThereAreWordsAndNoPicture(t *testing.T) {
	f := boardFixture(t)
	tab := f.boardTab(t, 4)
	tab.joinBoard("chat", id(41), "0")
	tab.draws("chat", 1, boxNamed("a"))
	tab.sees()
	tab.c.CloseNow()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := AskBoard(t.Context(), f.root, BoardCommand{Page: id(1), Board: "chat", Picture: true})
		must(t, err)
		if len(got.Items) == 1 && got.Picture == nil && strings.Contains(got.NoPicture, "No browser has the page open") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
}
