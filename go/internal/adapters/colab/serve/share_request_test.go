//go:build colabshare

package serve

import (
	"strings"
	"testing"
	"time"
)

// slowly holds each request of this kind to the service until the test lets it
// go on, with the status that it is given then: 0 is the service's own answer.
// Of the POST ones it is only what makes a page.
func (h *fakeShare) slowly(t *testing.T, method, prefix string) (goOn chan int) {
	goOn = make(chan int)
	h.Lock()
	defer h.Unlock()
	h.fail = func(m, path string) int {
		if m != method || !strings.HasPrefix(path, prefix) || m == "POST" && !makesAPage(m, path) {
			return 0
		}
		h.Unlock()
		defer h.Lock()
		select {
		case status := <-goOn:
			return status
		case <-t.Context().Done(): // the test has failed
			return 503
		}
	}
	return goOn
}

func (h *fakeShare) count(asked string) (n int) {
	h.Lock()
	defer h.Unlock()
	for _, a := range h.asked {
		if strings.HasPrefix(a, asked) {
			n++
		}
	}
	return n
}

// settled is the page's sharing when the serve is no longer at it.
func (f *fixture) settled(t *testing.T) object {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if view := f.guestAction(t, 900, "share.read", object{}, 200)["share"].(object); view["working"] == nil {
			return view
		}
	}
	t.Fatal("the work does not end")
	return nil
}

func (f *fixture) unfinished(t *testing.T, n int, operation string, payload object) {
	t.Helper()
	if got := f.guestAction(t, n, operation, payload, 503); got["code"] != "COLAB_SHARE_UNFINISHED" {
		t.Fatal(got)
	}
}

func TestASlowStartGoesOnAndIsAskedForAgain(t *testing.T) {
	f := typedFixture(t)
	h := sharesWith(t, f)
	f.shareAnswer = 20 * time.Millisecond
	home := object{"workspace": "home"}
	goOn := h.slowly(t, "POST", "pages/")

	f.unfinished(t, 100, "share.start", home)
	f.unfinished(t, 101, "share.start", home)
	if got := f.guestAction(t, 102, "share.stop", object{}, 409); got["code"] != "COLAB_SHARE_REFUSED" { // not while it starts
		t.Fatal(got)
	}
	if view := f.guestAction(t, 103, "share.read", object{}, 200)["share"].(object); view["working"] != "start" {
		t.Fatal(view)
	}
	goOn <- 0
	f.shareAnswer = 5 * time.Second
	view := f.guestAction(t, 104, "share.start", home, 200)["share"].(object)
	if view["working"] != nil || len(view["shared"].(object)["addresses"].([]any)) != 1 {
		t.Fatal(view)
	}
	if n := h.count("POST pages/"); n != 2 { // it is noted first
		t.Error("the page went out", n-1, "times")
	}
	// Its end is told once: this is a new start.
	f.guestAction(t, 105, "share.start", home, 409)
}

func TestTheServeEndsWhatNobodyAsksForAgain(t *testing.T) {
	f := typedFixture(t)
	h := sharesWith(t, f)
	f.shareAnswer = 20 * time.Millisecond
	home := object{"workspace": "home"}

	goOn := h.slowly(t, "POST", "pages/")
	f.unfinished(t, 100, "share.start", home)
	goOn <- 500
	if view := f.settled(t); view["shared"] != nil {
		t.Fatal("a start that failed is not undone:", view)
	}
	f.command(t, object{"op": "insert", "id": id(12), "type": "paragraph", "text": "The page is open here."})

	goOn = h.slowly(t, "POST", "pages/")
	// The failure above was told to nobody, so it is told now.
	f.shareAnswer = 5 * time.Second
	f.guestAction(t, 101, "share.start", home, 409)
	f.shareAnswer = 20 * time.Millisecond
	f.unfinished(t, 102, "share.start", home)
	goOn <- 0
	if view := f.settled(t); view["shared"] == nil {
		t.Fatal("the start did not go on:", view)
	}

	goOn = h.slowly(t, "DELETE", "pages/")
	f.unfinished(t, 103, "share.stop", object{})
	if view := f.guestAction(t, 104, "share.read", object{}, 200)["share"].(object); view["working"] != "stop" {
		t.Fatal(view)
	}
	goOn <- 0 // its addresses
	goOn <- 0 // the page
	if view := f.settled(t); view["shared"] != nil {
		t.Fatal("the stop did not go on:", view)
	}
}

func TestTheServeEndsWithoutWaitingForAShareToGoOut(t *testing.T) {
	f := typedFixture(t)
	h := sharesWith(t, f)
	f.shareAnswer = 20 * time.Millisecond
	h.slowly(t, "POST", "pages/")
	f.unfinished(t, 100, "share.start", object{"workspace": "home"})
	h.Lock()
	h.fail = nil // the held request stays held, and taking the page back works
	h.Unlock()
	began := time.Now()
	f.shareWork.end()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatal(took)
	}
	if view := f.settled(t); view["shared"] != nil {
		t.Fatal("not undone:", view)
	}
}
