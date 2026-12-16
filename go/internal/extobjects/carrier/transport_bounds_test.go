package carrier

import (
	"bytes"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Fill both queues with eight simultaneous reads. While one side sends
// admissions the other sends full chunks. net.Pipe has no kernel buffer.
func TestDuplexLargeResultsWithOutstandingCallbacks(t *testing.T) {
	extension, remote := busPair(t, 2, nil)
	const count = 8
	body := bytes.Repeat([]byte{42}, 32*1024)
	chunk, err := extobjects.NewChunk(body)
	if err != nil {
		t.Fatal(err)
	}
	read := extobjects.ReadInput{Namespace: ones, OpaqueKey: ones, PayloadSHA256: digest, PayloadBytes: uint64(len(body)), Count: uint32(len(body))}
	deadline := time.Now().Add(5 * time.Second)
	for id := uint64(1); id <= count; id++ {
		if err := extension.Send(request(id, read)); err != nil {
			t.Fatal(err)
		}
		got, _, err := remote.Recv(deadline)
		if err != nil || got.(*extobjects.Request).RequestID != extobjects.Counter(id) {
			t.Fatal(got, err)
		}
		if err := remote.Send(admit(id, id, read)); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 1)
	go func() {
		for id := extobjects.Counter(1); id <= count; id++ {
			got, _, err := remote.Recv(deadline)
			if err != nil {
				results <- err
				return
			}
			reply, ok := got.(*extobjects.Admission)
			if !ok || reply.RequestID != id {
				results <- errors.New("wrong admission")
				return
			}
			err = remote.Send(&extobjects.ResultFrame{Generation: gen, RequestID: id, Method: extobjects.MethodRead, Success: extobjects.ReadResult{TotalBytes: uint64(len(body)), Bytes: chunk}})
			if err != nil {
				results <- err
				return
			}
		}
		results <- nil
	}()
	for id := uint64(1); id <= count; id++ {
		got, _, err := extension.Recv(deadline)
		if err != nil || got.(*extobjects.Admit).CallbackID != extobjects.Counter(id) {
			t.Fatal(got, err)
		}
		if err := extension.Send(admission(id, id)); err != nil {
			t.Fatal(err)
		}
	}
	for id := extobjects.Counter(1); id <= count; id++ {
		got, _, err := extension.Recv(deadline)
		if err != nil {
			t.Fatal(err)
		}
		reply := got.(*extobjects.ResultFrame)
		if reply.RequestID != id || !bytes.Equal(reply.Success.(extobjects.ReadResult).Bytes.Bytes(), body) {
			t.Fatal("bad result", id)
		}
	}
	if err := <-results; err != nil || remote.Fault() != nil || extension.Fault() != nil {
		t.Fatal(err, remote.Fault(), extension.Fault())
	}
}

func requireTimeout(t *testing.T, err error, stage Stage) {
	t.Helper()
	var f *Fault
	if !errors.As(err, &f) || f.Kind != FaultTimeout || f.Stage != stage {
		t.Fatalf("want timeout at %v, got %v", stage, err)
	}
}

func TestHandshakeHeadReplyAndSetupBounds(t *testing.T) {
	row := readHandshakeVectors(t).Accept[0]
	expect := Expect{Host: "localhost:7", Mount: "colab"}
	for _, stage := range []Stage{StageHead, StageReply} {
		local, peer := net.Pipe()
		b := testBudgets()
		b.Head, b.Reply = 50*time.Millisecond, 50*time.Millisecond
		setup := time.Now().Add(2 * time.Second)
		var err error
		if stage == StageHead {
			_, err = Accept(local, expect, b, setup)
		} else {
			_, err = AcceptHead(local, []byte(row.Head), nil, expect, b, setup)
		}
		local.Close()
		peer.Close()
		requireTimeout(t, err, stage)
		if !time.Now().Before(setup) {
			t.Fatal("ignored shorter handshake budget")
		}
	}
	_, err := Negotiate(time.Now().Add(-time.Second), func() (net.Conn, Offer, error) { t.Fatal("opened after setup expired"); return nil, Offer{}, nil })
	requireTimeout(t, err, StageHead)
}

func TestUnixHandshakePreservesFrameSentWithReply(t *testing.T) {
	local, peer := socketPair(t)
	row := readHandshakeVectors(t).Accept[0]
	frame, err := extobjects.Encode(request(1, configCall()))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	sent := make(chan error, 1)
	go func() {
		head, _, _, err := newReader(peer, nil).head(8192, deadline)
		if err == nil && string(head) != row.Head {
			err = errors.New("noncanonical upgrade request")
		}
		if err == nil {
			err = (&writer{conn: peer}).sendBy(append([]byte(row.Reply), frame...), deadline, StageReply)
		}
		sent <- err
	}()
	link, _, err := initiate(local, Offer{Host: "localhost:7", Mount: "colab", Generation: gen}, deadline, 1)
	if e := <-sent; e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	bus := StartBus(link, testBudgets(), ContractCaps(), nil)
	defer bus.Close()
	got, _, err := bus.Recv(deadline)
	if err != nil || got.(*extobjects.Request).RequestID != 1 {
		t.Fatal(got, err)
	}
}

func TestIdleStopAndFirstByteStamp(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	r := newReader(local, nil)
	var stop atomic.Bool
	stop.Store(true)
	if _, _, err := r.frame(Idle{Stop: &stop}, time.Second); faultKind(err) != FaultClosed {
		t.Fatal(err)
	}
	if _, _, err := r.frame(Idle{Until: time.Now()}, time.Second); err != nil {
		requireTimeout(t, err, StageIdle)
	} else {
		t.Fatal("expired idle succeeded")
	}
	// A second Read means the first byte has been stamped. Gate the rest of
	// the frame on that observation, independently of scheduler latency.
	observed := make(chan time.Time, 1)
	r.conn = &prefixProbe{Conn: local, observed: observed}
	deadline := time.Now().Add(2 * time.Second)
	if err := peer.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	result := make(chan time.Time, 1)
	go func() {
		if _, err := peer.Write([]byte{0}); err != nil {
			result <- time.Time{}
			return
		}
		select {
		case at := <-observed:
			_, err := peer.Write([]byte{0, 0, 2, '{', '}'})
			if err != nil {
				at = time.Time{}
			}
			result <- at
		case <-time.After(time.Until(deadline)):
			result <- time.Time{}
		}
	}()
	before := time.Now()
	body, stamp, err := r.frame(Idle{Until: deadline}, time.Second)
	cutoff := <-result
	if err != nil || string(body) != "{}" || stamp.Before(before) || stamp.After(cutoff) {
		t.Fatal(body, stamp, cutoff, err)
	}
}

type prefixProbe struct {
	net.Conn
	reads    int
	observed chan time.Time
}

func (p *prefixProbe) Read(b []byte) (int, error) {
	p.reads++
	if p.reads == 2 {
		p.observed <- time.Now()
	}
	return p.Conn.Read(b)
}

func TestCloseInterruptsBlockedSendAndDeadlineClipsWrite(t *testing.T) {
	for _, closeBus := range []bool{true, false} {
		link, peer := linkPair(RoleExtension, 2)
		b := testBudgets()
		b.Write = 5 * time.Second
		bus := StartBus(link, b, ContractCaps(), nil)
		defer bus.Close()
		defer peer.Close()
		if !closeBus {
			until := time.Now().Add(50 * time.Millisecond)
			requireTimeout(t, bus.SendUntil(request(1, configCall()), until), StageWrite)
			if time.Since(until) > time.Second {
				t.Fatal("writer ignored absolute deadline")
			}
			continue
		}
		done := make(chan error, 1)
		go func() { done <- bus.Send(request(1, configCall())) }()
		if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		// Reading only one byte proves that net.Pipe has a pending write.
		if _, err := peer.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		bus.Close()
		if err := <-done; err == nil || time.Since(start) > 2*time.Second {
			t.Fatalf("blocked writer after close: %v", err)
		}
	}
}

func TestSuccessorRejectsLateReplyAndWrongTransferInBothRoles(t *testing.T) {
	for _, extension := range []bool{true, false} {
		role := RoleRemote
		if extension {
			role = RoleExtension
		}
		l := newLedger(role, ContractCaps(), nil)
		applied(t, l, request(1, beginCall()), extension, 0)
		applied(t, l, result(1, extobjects.MethodBegin, &transfer), !extension, 0)
		applied(t, l, request(2, beginCall()), extension, 0)
		applied(t, l, result(1, extobjects.MethodBegin, &transfer), !extension, ReasonUnknown)
		applied(t, l, result(2, extobjects.MethodBegin, &gen), !extension, ReasonMismatch)
		applied(t, l, result(2, extobjects.MethodBegin, &transfer), !extension, 0)
	}
}
