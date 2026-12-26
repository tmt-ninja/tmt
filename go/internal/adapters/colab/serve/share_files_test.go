package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const guestFiles = "/api/guest/"

// upload sends one file as a visitor's tab does.
func (s *sharer) upload(link, file int, name string, data []byte) (int, string) {
	s.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile(id(file), name)
	must(s.t, err)
	_, err = part.Write(data)
	must(s.t, err)
	must(s.t, form.Close())
	code, raw := s.ask("POST", guestFiles+id(sharedPageID)+"/files", linkSecret(link), &body, http.Header{"Content-Type": {form.FormDataContentType()}})
	return code, string(raw)
}

func (s *sharer) fileCode(link, file int) (int, []byte) {
	s.t.Helper()
	return s.ask("GET", guestFiles+id(sharedPageID)+"/files/"+id(file), linkSecret(link), nil, nil)
}

func TestAVisitorAddsAFile(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	kill := s.killedShare()
	s.sharePlan()
	notes := []byte("Notes of a visitor")
	first, second := s.tabJoined(editLink, sam, 81), s.tabJoined(editLink, kim, 82)
	block := func(file int) object {
		return object{"id": id(31), "type": "image", "props": fileProps(id(file))}
	}

	// Without its file the block is refused, and nothing changes.
	first.send(insert(block(41)))
	var refused object
	if first.next("page-refused", &refused); refused["code"] == nil {
		t.Fatal(refused)
	}
	if code, raw := s.upload(editLink, 41, "notes.txt", notes); code != 200 || raw != fmt.Sprintf(`{"bytes":%d,"id":%q,"name":"notes.txt"}`, len(notes), id(41)) {
		t.Fatal(code, raw)
	}
	if code, _ := s.fileCode(editLink, 41); code != 404 {
		t.Fatal("a file on no block was read", code)
	}
	for range 2 { // after a lost answer it comes again
		if code, raw := s.upload(editLink, 41, "notes.txt", notes); code != 200 {
			t.Fatal(code, raw)
		}
	}
	if code, raw := s.upload(editLink, 41, "notes.txt", []byte("Others")); code != 409 || raw != `{"code":"SHARE_EXISTS"}` {
		t.Fatal(code, raw)
	}

	first.send(insert(block(41))) // the tab was open before the file came
	for second.changed().Writer != id(81) {
	}
	kill()
	s.killedShare()
	for _, link := range []int{editLink, viewLink} {
		if code, raw := s.fileCode(link, 41); code != 200 || !bytes.Equal(raw, notes) {
			t.Fatal(link, code, string(raw))
		}
	}
	if raw := s.owner("GET", "pages/"+id(sharedPageID), nil, 200); !strings.Contains(string(raw), id(41)) || !strings.Contains(string(raw), id(pictureID)) {
		t.Fatal(string(raw))
	}
}

func TestAnUploadThatDoesNotFitIsRefused(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	for _, c := range []struct {
		link       int
		name, code string
		bytes      int
		status     int
	}{
		{viewLink, "a.txt", "SHARE_VIEW_ONLY", 1, 403},
		{mcpLink, "a.txt", shareEnded, 1, 401},
		{9, "a.txt", shareEnded, 1, 401},
		{editLink, "a.txt", "INVALID", 0, 400},
		{editLink, "", "INVALID", 1, 400},
		{editLink, "a.txt", "CAPACITY", colabmodel.AttachmentPlaintextBytes + 1, 413},
		{editLink, "a.txt", "CAPACITY", colabmodel.AttachmentPlaintextBytes + 1<<20, 413},
	} {
		if status, raw := s.upload(c.link, 41, c.name, make([]byte, c.bytes)); status != c.status || raw != `{"code":"`+c.code+`"}` {
			t.Errorf("%+v: %d %s", c, status, raw)
		}
	}
	folder := s.files
	s.files = fullDisk{folder}
	if status, raw := s.upload(editLink, 41, "a.txt", []byte("a")); status != 507 || raw != `{"code":"SHARE_DISK"}` {
		t.Fatal(status, raw)
	}
	s.files = folder

	// A tab cannot put a file into the list by itself.
	tab := s.tabJoined(editLink, sam, 81)
	op := insert(object{"id": id(31), "type": "paragraph", "text": "x"})
	op.Edit["body"].(object)["attachments"] = object{"set": []any{}, "remove": []any{id(pictureID)}}
	tab.send(op)
	var refused object
	if tab.next("page-refused", &refused); refused["code"] == nil {
		t.Fatal(refused)
	}
	if status, raw := s.upload(editLink, 41, "a.txt", make([]byte, colabmodel.AttachmentPlaintextBytes)); status != 200 {
		t.Fatal(status, raw)
	}
}

type withoutList struct {
	nativePage
	err error
}

func (w withoutList) PublishList(context.Context, string, string, [32]byte, colabmodel.DocumentAttachmentChange) error {
	return w.err
}

func TestAFileWhoseUploadWasKilledTakesANewID(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	killed := errors.New("killed")
	err := objectchannel.List(t.Context(), withoutList{nativePage{s.Server}, killed}, id(sharedPageID), []objectchannel.File{{ID: id(41), Name: "a.txt", Data: []byte("a")}}, func(objectchannel.Upload, []byte) error { return nil })
	if !errors.Is(err, killed) {
		t.Fatal(err)
	}
	if code, raw := s.upload(editLink, 41, "a.txt", []byte("a")); code != 409 || raw != `{"code":"SHARE_EXISTS"}` {
		t.Fatal(code, raw)
	}
	if code, raw := s.upload(editLink, 42, "a.txt", []byte("a")); code != 200 {
		t.Fatal(code, raw)
	}
}

func TestAnAddressThatEndsDuringAnUploadAddsNothing(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	body, out := io.Pipe()
	form := multipart.NewWriter(out)
	sent := make(chan error, 1)
	begun, ended := make(chan struct{}), make(chan struct{})
	go func() {
		part, err := form.CreateFormFile(id(41), "a.txt")
		if err == nil {
			_, err = part.Write([]byte("begun"))
		}
		close(begun)
		<-ended
		if err == nil {
			err = form.Close()
		}
		out.CloseWithError(err)
		sent <- err
	}()
	go func() {
		<-begun
		s.owner("DELETE", "addresses/"+id(editLink), nil, 204)
		close(ended)
	}()
	if code, raw := s.ask("POST", guestFiles+id(sharedPageID)+"/files", linkSecret(editLink), body, http.Header{"Content-Type": {form.FormDataContentType()}}); code != 401 {
		t.Fatal(code, string(raw))
	}
	must(t, <-sent)
	v, err := s.Server.owner.Read(t.Context(), id(sharedPageID))
	must(t, err)
	if n := len(v.AttachmentCandidates()); n != 1 {
		t.Fatal(n)
	}
}

func TestAPageTakesNoMoreFilesThanFitAtHome(t *testing.T) {
	if home := objects.ContractQuotas().NamespaceBytes; home != objectchannel.PageBytes {
		t.Fatal("the store at home has another limit:", home)
	}
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	large := make([]byte, colabmodel.AttachmentPlaintextBytes)
	for n := range 6 {
		if code, raw := s.upload(editLink, 41+n, "a.bin", large); code != 200 {
			t.Fatal(n, code, raw)
		}
	}
	if code, raw := s.upload(editLink, 47, "a.bin", large); code != 409 || raw != `{"code":"FILES_FULL"}` {
		t.Fatal(code, raw)
	}
	if code, raw := s.upload(editLink, 48, "a.txt", []byte("a small one")); code != 200 {
		t.Fatal(code, raw)
	}
}

func TestSlowUploadsKeepNoPlaceOfOtherRequests(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	codes := make(chan int, uploads)
	arrived := func(most int) {
		t.Helper()
		for deadline := time.Now().Add(requestWait); len(s.uploads) < most; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(len(s.uploads))
			}
		}
	}
	var bodies []*io.PipeWriter
	for n := range uploads {
		if n == 4 { // a few slow senders keep nobody waiting
			arrived(n)
			if code, raw := s.upload(editLink, 43, "a.txt", []byte("a")); code != 200 {
				t.Error(code, raw)
			}
			for deadline := time.Now().Add(requestWait); len(s.uploads) > n; time.Sleep(time.Millisecond) { // its place comes back after its answer
				if time.Now().After(deadline) {
					t.Fatal(len(s.uploads))
				}
			}
		}
		body, out := io.Pipe()
		bodies = append(bodies, out)
		go func() {
			code, _ := s.ask("POST", guestFiles+id(sharedPageID)+"/files", linkSecret(editLink), body, http.Header{"Content-Type": {"multipart/form-data; boundary=b"}})
			codes <- code
		}()
	}
	arrived(uploads)
	if n := len(s.requests); n != 0 {
		t.Error("places taken:", n)
	}
	if code, raw := s.upload(editLink, 41, "a.txt", []byte("a")); code != 503 || raw != `{"code":"UNAVAILABLE"}` {
		t.Error(code, raw)
	}
	s.owner("DELETE", "addresses/"+id(editLink), nil, 204)
	for _, out := range bodies {
		must(t, out.Close())
	}
	for range uploads {
		if code := <-codes; code != 400 {
			t.Error(code)
		}
	}
}

func TestFilesCommentsAndTypingShareAPage(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	const added = 12
	files, blocks := map[string][]byte{}, blocksOf(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})
	for n := range colabmodel.DocumentAttachments - added {
		files[id(3000+n)] = []byte(fmt.Sprint("old ", n))
		blocks[id(4000+n)] = object{"type": "image", "parent": "root", "pos": fmt.Sprintf("b%05d5", n), "props": fileProps(id(3000 + n))}
	}
	if code, raw := s.post(sharedPageID, object{"title": "Plan", "blocks": blocks, "addresses": []givenAddress{givenLink(editLink, true, "browser", ""), givenLink(viewLink, false, "browser", "")}}, files); code != 204 {
		t.Fatal(code, string(raw))
	}
	browser := must2(s.addresses().OpenAddress(t.Context(), id(editLink)))(t)
	tab := s.tabJoined(editLink, sam, 81)
	typedAll := make(chan int)
	stop := make(chan struct{})
	go func() {
		defer close(typedAll)
		n := 0
		for ; ; n++ {
			select {
			case <-stop:
				typedAll <- n
				return
			default:
				tab.send(typed("x"))
				for tab.changed().Writer != id(81) { // an upload changes the page too
				}
			}
		}
	}()
	for n := range added {
		if n == 4 { // the next ones pass the 100 changes that make a page crowded
			s.fillTo(95, s.visitorOf(browser, id(3000)))
		}
		if code, raw := s.upload(editLink, 1000+n, "a.txt", []byte(fmt.Sprint(n))); code != 200 {
			t.Fatal(n, code, raw)
		}
		must(t, s.guestComment(t.Context(), s.visitorOf(browser, id(3000)), "Visitor", id(2000+n), page.GuestComment{Block: id(typedBlock), Body: fmt.Sprint("Person ", n)}))
	}
	if code, raw := s.upload(editLink, 1000+added, "a.txt", []byte("one more")); code != 409 || raw != `{"code":"FILES_FULL"}` {
		t.Fatal(code, raw)
	}
	close(stop)
	letters := <-typedAll
	if u := s.usage(); u.Updates >= 95 {
		t.Fatal("nothing was combined", u)
	}
	after := s.read(200)
	if got := strings.Count(blockText(after.Blocks, typedBlock), "x"); got != letters || letters == 0 || len(after.Threads) != added {
		t.Fatal(got, letters, len(after.Threads))
	}
	// Every file is on the page, and a block can show the last one.
	last := s.tabJoined(editLink, kim, 82)
	last.send(insert(object{"id": id(31), "type": "image", "props": fileProps(id(1000 + added - 1))}))
	for last.changed().Writer != id(82) {
	}
	if code, raw := s.fileCode(viewLink, 1000+added-1); code != 200 || string(raw) != fmt.Sprint(added-1) {
		t.Fatal(code, string(raw))
	}
	var listed struct{ Files []json.RawMessage }
	must(t, json.Unmarshal(s.owner("GET", "pages/"+id(sharedPageID), nil, 200), &listed))
	if len(listed.Files) != len(files)+1 { // what no block shows does not go home
		t.Fatal(len(listed.Files))
	}
}
