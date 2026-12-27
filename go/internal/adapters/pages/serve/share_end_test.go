package serve

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// stuckWrite follows the connection that first writes the mark. It holds that
// write if it has a release, as a client that does not read does. The answer to
// an end goes through the same listener, so it sees which of the two is last.
type stuckWrite struct {
	net.Listener
	mark    []byte
	release chan struct{}
	taken   atomic.Bool
	begun   chan struct{}
	over    chan struct{} // the held write has returned
	cutting chan struct{} // the held write was cut off, and is slow to stop
	// resume lets a write that was cut off return. Without it, that takes 200 ms.
	resume chan struct{}
	// answered is set as the service begins to write the answer to an end, and
	// wroteAfter if the followed connection writes, or still writes, after that.
	answered   atomic.Bool
	wroteAfter atomic.Bool
}

func (l *stuckWrite) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &stuckConn{Conn: c, l: l, cut: make(chan struct{})}, nil
}

type stuckConn struct {
	net.Conn
	l    *stuckWrite
	held atomic.Bool
	cut  chan struct{}
	once sync.Once
}

func (c *stuckConn) Write(b []byte) (int, error) {
	if bytes.Contains(b, c.l.mark) && c.l.taken.CompareAndSwap(false, true) {
		c.held.Store(true)
		close(c.l.begun)
		if c.l.release != nil {
			defer close(c.l.over)
			select {
			case <-c.cut:
				// A write that is slow to stop shows an end that does not wait for it.
				close(c.l.cutting)
				select {
				case <-c.l.resume:
				case <-c.l.slow():
				}
				if c.l.answered.Load() {
					c.l.wroteAfter.Store(true)
				}
				return 0, os.ErrDeadlineExceeded
			case <-c.l.release:
			}
		}
	}
	if !c.held.Load() {
		if c.l.taken.Load() && bytes.HasPrefix(b, []byte("HTTP/1.1 204 ")) {
			c.l.answered.Store(true)
		}
		return c.Conn.Write(b)
	}
	n, err := c.Conn.Write(b)
	if n > 0 && c.l.answered.Load() {
		c.l.wroteAfter.Store(true)
	}
	return n, err
}

func (l *stuckWrite) slow() <-chan time.Time {
	if l.resume != nil {
		return nil
	}
	return time.After(200 * time.Millisecond)
}

func (c *stuckConn) SetWriteDeadline(at time.Time) error {
	if c.held.Load() && !at.IsZero() && at.Before(time.Now()) {
		c.once.Do(func() { close(c.cut) })
	}
	return c.Conn.SetWriteDeadline(at)
}

func (c *stuckConn) Close() error {
	c.once.Do(func() { close(c.cut) })
	return c.Conn.Close()
}

func startStuck(t *testing.T, mark string) (*runningShare, *stuckWrite) {
	t.Helper()
	l := &stuckWrite{mark: []byte(mark), begun: make(chan struct{}), release: make(chan struct{}), over: make(chan struct{}), cutting: make(chan struct{})}
	s := startShareOn(t, newShareFolder(t), func(in net.Listener) net.Listener { l.Listener = in; return l })
	s.sharePlan()
	return s, l
}

func (l *stuckWrite) wait(t *testing.T, until chan struct{}) {
	t.Helper()
	soon(t, until)
}

// soon receives what has to come, and does not wait for ever.
func soon[T any](t *testing.T, from <-chan T) (v T) {
	t.Helper()
	select {
	case v = <-from:
	case <-time.After(receiveWait):
		t.Fatal("it did not come in time")
	}
	return v
}

// startEnd asks for an end, and gives the status of its answer, or 0 without one.
func (s *sharer) startEnd(t *testing.T, path string) <-chan int {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "DELETE", s.base+"/owner/"+path, nil)
	must(t, err)
	r.Header.Set("Authorization", "Bearer "+s.ownerKey)
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			status <- 0
			return
		}
		resp.Body.Close()
		status <- resp.StatusCode
	}()
	return status
}

func (s *sharer) askFile(t *testing.T) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "GET", s.base+guestFiles+id(sharedPageID)+"/files/"+id(pictureID), nil)
	must(t, err)
	r.Header.Set("Authorization", "Bearer "+linkSecret(editLink))
	return r
}

// Once an end is answered, the service writes nothing more of what came through
// the address, also not the rest of an answer that was on its way.
func TestAnEndLeavesNoAnswerOnItsWay(t *testing.T) {
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_page","arguments":{}}}`
	for _, c := range []struct {
		name, mark string
		link       int
		ask        func(*runningShare) *http.Request
	}{
		{"a download", "find this picture", editLink, func(s *runningShare) *http.Request { return s.askFile(t) }},
		{"an MCP answer", "structuredContent", mcpLink, func(s *runningShare) *http.Request {
			r, err := http.NewRequestWithContext(t.Context(), "POST", s.base+mcpAddress(sharedPageID, mcpLink), bytes.NewReader([]byte(call)))
			must(t, err)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			return r
		}},
	} {
		for _, ended := range []bool{true, false} {
			name := c.name + " of another address goes on"
			if ended {
				name = c.name + " is cut off"
			}
			t.Run(name, func(t *testing.T) {
				s, l := startStuck(t, c.mark)
				r := c.ask(s)
				whole := make(chan bool, 1)
				instead := make(chan string, 1)
				go func() {
					resp, err := http.DefaultClient.Do(r)
					if err != nil {
						instead <- err.Error()
						whole <- false
						return
					}
					defer resp.Body.Close()
					var got bytes.Buffer
					_, err = got.ReadFrom(resp.Body)
					instead <- fmt.Sprint(resp.Status, " ", err, " ", got.String())
					whole <- err == nil && resp.StatusCode == 200 && bytes.Contains(got.Bytes(), l.mark)
				}()
				select {
				case <-l.begun:
				case said := <-instead:
					t.Fatal("the answer was not held, but came as: ", said)
				case <-time.After(receiveWait):
					all := make([]byte, 1<<20)
					t.Fatalf("no answer began; what runs:\n%s", all[:runtime.Stack(all, true)])
				}
				end := viewLink
				if ended {
					end = c.link
				}
				s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(end), nil, 204)
				if !l.answered.Load() {
					t.Fatal("the answer to the end was not seen")
				}
				close(l.release)
				if got := soon(t, whole); got == ended {
					t.Error("the whole answer arrived:", got)
				}
				l.wait(t, l.over)
				// The other address shows that a write after the answer is seen.
				if l.wroteAfter.Load() == ended {
					t.Error("written after the end was answered:", ended)
				}
			})
		}
	}
}

// The client has a part of a download and reads no further, so the service is in
// the middle of a write. What the network has by then may still arrive.
func TestAnEndLeavesNoRestOfADownload(t *testing.T) {
	l := &stuckWrite{mark: []byte("a large file"), begun: make(chan struct{})}
	s := startShareOn(t, newShareFolder(t), func(in net.Listener) net.Listener { l.Listener = in; return l })
	large := bytes.Repeat([]byte("a large file"), colabmodel.AttachmentPlaintextBytes/len("a large file"))
	code, raw := s.post(sharedPageID, object{"title": "Plan", "blocks": planBlocks(t),
		"addresses": []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}}, map[string][]byte{id(pictureID): large})
	if code != 204 {
		t.Fatal(code, string(raw))
	}
	c, err := net.Dial("tcp", strings.TrimPrefix(s.base, "http://"))
	must(t, err)
	defer c.Close()
	must(t, c.(*net.TCPConn).SetReadBuffer(4096))
	must(t, c.SetDeadline(time.Now().Add(receiveWait)))
	r := s.askFile(t)
	must(t, r.Write(c))
	resp, err := http.ReadResponse(bufio.NewReader(c), r)
	must(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != int64(len(large)) {
		t.Fatal(resp.StatusCode, resp.ContentLength)
	}
	if _, err = io.CopyN(io.Discard, resp.Body, 1000); err != nil {
		t.Fatal(err)
	}
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(editLink), nil, 204)
	if !l.answered.Load() {
		t.Fatal("the answer to the end was not seen")
	}
	rest, err := io.Copy(io.Discard, resp.Body)
	if err == nil || 1000+rest >= int64(len(large)) {
		t.Error("the whole file arrived:", rest, err)
	}
	if l.wroteAfter.Load() {
		t.Error("the service wrote after it had answered the end")
	}
}

// heldFrame gives a reader's tab a change whose frame is held.
func (l *stuckWrite) heldFrame(t *testing.T, s *runningShare) *guestTab {
	t.Helper()
	viewer := s.tab(viewLink, kim)
	viewer.joinAs("")
	visit := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
	read, err := visit.Read(t.Context())
	must(t, err)
	_, _, err = visit.Edit(t.Context(), read.Revision, insert(object{"id": id(34), "type": "paragraph", "text": "More."}).Edit)
	must(t, err)
	l.wait(t, l.begun)
	return viewer
}

func TestAnEndLeavesNoFrameOnItsWay(t *testing.T) {
	s, l := startStuck(t, `"page-changed"`)
	viewer := l.heldFrame(t, s)
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(viewLink), nil, 204)
	if !l.answered.Load() {
		t.Fatal("the answer to the end was not seen")
	}
	close(l.release)
	viewer.closed()
	l.wait(t, l.over)
	if l.wroteAfter.Load() {
		t.Error("the service wrote after it had answered the end")
	}
}

// Two ends that meet are both answered after the last write, whichever of them
// ended the address.
func TestEndsThatMeetWaitForTheSameWrite(t *testing.T) {
	for _, held := range []string{"a download", "a frame"} {
		for _, first := range []bool{false, true} {
			for _, second := range []bool{false, true} {
				t.Run(fmt.Sprint(held, ", the whole page: ", first, ", then ", second), func(t *testing.T) {
					link, mark := editLink, "find this picture"
					if held == "a frame" {
						link, mark = viewLink, `"page-changed"`
					}
					s, l := startStuck(t, mark)
					l.resume = make(chan struct{})
					resume := sync.OnceFunc(func() { close(l.resume) })
					// Stopping waits 5 s for a connection that asked nothing yet.
					defer http.DefaultClient.CloseIdleConnections()
					if held == "a frame" {
						l.heldFrame(t, s)
					} else {
						r := s.askFile(t)
						got := make(chan int, 1)
						go func() {
							resp, err := http.DefaultClient.Do(r)
							if err != nil {
								got <- 0
								return
							}
							defer resp.Body.Close()
							if _, err = io.Copy(io.Discard, resp.Body); err != nil {
								got <- 0
								return
							}
							got <- resp.StatusCode
						}()
						l.wait(t, l.begun)
						defer func() {
							// A client that has nothing of the answer yet asks again.
							if code := soon(t, got); code != 0 && code != 401 {
								t.Error("the file arrived:", code)
							}
						}()
					}
					defer resume()
					ask := func(whole bool) <-chan int {
						if whole {
							return s.startEnd(t, "pages/"+id(sharedPageID)+"/addresses")
						}
						return s.startEnd(t, "pages/"+id(sharedPageID)+"/addresses/"+id(link))
					}
					answers := []<-chan int{ask(first)}
					l.wait(t, l.cutting) // the first is stored, and waits
					answers = append(answers, ask(second))
					// The same two ends once more, here, where it can be seen what each
					// waits for while the write is held.
					waited := make(chan struct{}, 2)
					for _, whole := range []bool{first, second} {
						address, page := id(link), ""
						if whole {
							address, page = "", id(sharedPageID)
						}
						last, err := s.closeAddresses(t.Context(), address, page)
						must(t, err)
						if len(last) != 1 {
							t.Fatal("an end waits for so many writes:", len(last))
						}
						go func() { last[0](); waited <- struct{}{} }()
					}
					select {
					case <-waited:
						t.Error("an end did not wait for the write")
					case <-time.After(50 * time.Millisecond):
					}
					resume()
					soon(t, waited)
					soon(t, waited)
					for _, answer := range answers {
						if code := soon(t, answer); code != 204 {
							t.Error(code)
						}
					}
					l.wait(t, l.over)
					if l.wroteAfter.Load() {
						t.Error("one of them was answered before the last write")
					}
				})
			}
		}
	}
}

// unanswered holds each answer 204 but the first, which is that of publishing,
// and says so.
type unanswered struct {
	net.Listener
	answers atomic.Int32
}

func (l *unanswered) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &unansweredConn{c, l}, nil
}

type unansweredConn struct {
	net.Conn
	l *unanswered
}

func (c *unansweredConn) Write(b []byte) (int, error) {
	if bytes.HasPrefix(b, []byte("HTTP/1.1 204 ")) && c.l.answers.Add(1) > 1 {
		fmt.Println("held")
		select {} // until the kill
	}
	return c.Conn.Write(b)
}

func TestAnEndThatWasStoredLastsWithoutItsAnswer(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	kill, said := s.startKilled("__share-end-unanswered")
	s.sharePlan()
	answer := s.startEnd(t, "pages/"+id(sharedPageID)+"/addresses/"+id(editLink))
	marker := make(chan string, 1)
	go func() {
		line, _ := said.ReadString('\n')
		marker <- line
	}()
	if line := soon(t, marker); line != "held\n" {
		t.Fatal(line)
	}
	kill()
	if code := soon(t, answer); code != 0 {
		t.Fatal("the end was answered:", code)
	}
	defer s.killedShare()()
	for link, want := range map[int]int{editLink: 401, viewLink: 200} {
		if code, _ := s.ask("GET", "/api/guest/"+id(sharedPageID), linkSecret(link), nil, nil); code != want {
			t.Error(link, code)
		}
	}
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(editLink), nil, 204)
}
