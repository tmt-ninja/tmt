package door

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type permissive struct {
	*Site
	entered chan struct{}
	release chan struct{}
}

func (h permissive) Admit(*http.Request) (int, *Reply) { return BodyBytes + 1, nil }
func (h permissive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.entered != nil {
		h.entered <- struct{}{}
		select {
		case <-h.release:
		case <-r.Context().Done():
			return
		}
	}
	n, err := io.Copy(io.Discard, r.Body)
	if err != nil || n != r.ContentLength {
		w.WriteHeader(400)
		return
	}
	fmt.Fprint(w, n)
}
func TestDrainLateInputAfterFIN(t *testing.T) {
	d, _ := fixture(t)
	c := connect(t, d)
	server, err := d.listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		write(server, Empty(429), time.Now().Add(Response))
		_, err := server.Read(make([]byte, 1))
		done <- err
	}()
	b, err := io.ReadAll(c)
	if err != nil || !bytes.HasPrefix(b, []byte("HTTP/1.1 429")) || !bytes.HasSuffix(b, []byte("\r\n\r\n{}")) {
		t.Fatal(err, string(b))
	}
	if _, err := c.Write(bytes.Repeat([]byte("x"), DrainBytes)); err != nil {
		t.Fatal(err)
	}
	c.CloseWrite()
	if err := <-done; err != io.EOF {
		t.Error(err)
	}
}
func TestBodyClampReservationAndExactAcquisition(t *testing.T) {
	d, s := fixture(t)
	start(t, d, permissive{Site: s})
	head := func(n int) string {
		return fmt.Sprintf("POST / HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", d.host, n)
	}
	exchange(t, d, head(BodyBytes+1), 413)
	exchange(t, d, head(2)+"{", 400)
	exchange(t, d, head(2)+"{}x", 400)
	_, b := split(t, exchange(t, d, head(200000)+strings.Repeat("x", 200000), 200))
	if b != "200000" {
		t.Fatal(b)
	}

}
func TestInFlightReservationReleasedOnShutdown(t *testing.T) {
	d, s := fixture(t)
	h := permissive{s, make(chan struct{}, 1), make(chan struct{})}
	t.Cleanup(func() {
		if d.budget.used.Load() != 0 {
			t.Error("reservation leak")
		}
	})
	stop := start(t, d, h)
	c := connect(t, d)
	if _, err := io.WriteString(c, request(d, "POST", "/", "", "x")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.entered:
	case <-time.After(time.Second * 3):
		t.Fatal("body not acquired")
	}
	if !d.budget.reserve(InFlightBodyBytes-1) || d.budget.used.Load() != InFlightBodyBytes {
		t.Fatal("wrong reservation")
	}
	exchange(t, d, request(d, "POST", "/", "", "x"), 429)
	d.budget.release(InFlightBodyBytes - 1)
	stop()
}
func TestFullRefusalQueueClosesOverflowAndStopsBeforeResponseDeadline(t *testing.T) {
	for range 2 {
		d, s := fixture(t)
		h := permissive{s, make(chan struct{}, Sockets), make(chan struct{})}
		stop, done := startWithShutdown(t, d, h)
		var held []*net.TCPConn
		for range Sockets {
			c := connect(t, d)
			if _, err := io.WriteString(c, request(d, "GET", "/", "", "")); err != nil {
				t.Fatal(err)
			}
			held = append(held, c)
			select {
			case <-h.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("missing handler")
			}
		}
		// Keep every write half open. Each response FIN proves admission to
		// the refusal drain without waiting for any earlier peer to finish.
		for range 2 * QueuedRefusals {
			c := connect(t, d)
			b, err := io.ReadAll(c)
			if err != nil || !bytes.HasPrefix(b, []byte("HTTP/1.1 429")) {
				t.Fatal(err, string(b))
			}
		}
		overflowDeadline := time.Now().Add(Response / 2)
		next := connect(t, d)
		if err := next.SetReadDeadline(overflowDeadline); err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(next); err != nil || len(b) != 0 {
			t.Fatal(err, string(b))
		}
		if !time.Now().Before(overflowDeadline) {
			t.Fatal("overflow socket was not closed within half the response budget")
		}
		// Wait for Run to join the refusal workers while every client still
		// holds its write half open. Cleanup must not release them for us.
		deadline := time.After(Response)
		stop()
		select {
		case <-done:
		case <-deadline:
			t.Fatal("stop did not join the full refusal queue within the response budget")
		}
		for _, c := range held {
			if b, err := io.ReadAll(c); err != nil || len(b) > 0 {
				t.Error(err, string(b))
			}
		}
	}
}
func TestCompletedWorkersReleaseSlotsBeforeFurtherAdmission(t *testing.T) {
	d, s := fixture(t)
	start(t, d, permissive{Site: s})
	for range Sockets * 2 {
		exchange(t, d, request(d, "GET", "/", "", ""), 200)
	}
}
func TestBindBusyAndStopDuringAcquisition(t *testing.T) {
	d, s := fixture(t)
	if other, err := bindLoopback(d.Addr().Port); err == nil {
		other.listener.Close()
		t.Fatal("double bind")
	} else if !strings.Contains(err.Error(), "REMOTE_PORT_BUSY") {
		t.Fatal(err)
	}
	stop := start(t, d, s)
	c := connect(t, d)
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\n"); err != nil {
		t.Fatal(err)
	}
	exchange(t, d, request(d, "GET", "/", "", ""), 200)
	stop()
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Error(err)
	}
}

func TestPartialAcquisitionsFillCapacityAndCloseOnStop(t *testing.T) {
	for range 2 {
		d, s := fixture(t)
		stop := start(t, d, s)
		var peers []*net.TCPConn
		for range Sockets {
			c := connect(t, d)
			if _, err := io.WriteString(c, "POST /r/"); err != nil {
				t.Fatal(err)
			}
			peers = append(peers, c)
		}
		exchange(t, d, request(d, "POST", prefix+"/ack", jsonType, "{}"), 429)
		deadline := time.Now().Add(time.Second)
		stop()
		for _, peer := range peers {
			if err := peer.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			n, err := peer.Read(make([]byte, 1))
			if n != 0 || err == nil || os.IsTimeout(err) {
				t.Fatal(n, err)
			}
		}
	}
}
