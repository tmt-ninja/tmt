package carrier

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func testBudgets() Budgets {
	return Budgets{Head: time.Second, Reply: time.Second, Frame: 300 * time.Millisecond, Write: 300 * time.Millisecond}
}

// linkPair is an opened channel without a handshake: the extension end and
// the raw peer stream.
func linkPair(role Role, version uint8) (*Link, net.Conn) {
	local, peer := net.Pipe()
	return &Link{generation: gen, role: role, version: version, reader: newReader(local, nil),
		writer: &writer{conn: local}}, peer
}

// socketPair is a connected Unix stream pair in a private directory, the
// production transport, for rows about how a stream ends.
func socketPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmt-oc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, _ := listener.Accept()
		accepted <- conn
	}()
	local, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	peer := <-accepted
	t.Cleanup(func() { local.Close(); peer.Close() })
	return local, peer
}

func busPair(t *testing.T, version uint8, budget *Budget) (extension, remote *Bus) {
	t.Helper()
	a, b := net.Pipe()
	ext := &Link{generation: gen, role: RoleExtension, version: version, reader: newReader(a, nil), writer: &writer{conn: a}}
	rem := &Link{generation: gen, role: RoleRemote, version: version, reader: newReader(b, nil), writer: &writer{conn: b}}
	extension = StartBus(ext, testBudgets(), ContractCaps(), budget)
	remote = StartBus(rem, testBudgets(), ContractCaps(), nil)
	t.Cleanup(func() { extension.Close(); remote.Close() })
	return extension, remote
}

func faultKind(err error) FaultKind {
	var f *Fault
	if errors.As(err, &f) {
		return f.Kind
	}
	return 0
}

func TestConversationRunsEndToEndInOrder(t *testing.T) {
	extension, remote := busPair(t, 2, nil)
	if err := extension.Send(request(1, beginCall())); err != nil {
		t.Fatal(err)
	}
	if err := extension.Send(request(2, configCall())); err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint64{1, 2} {
		frame, first, err := remote.Recv(time.Now().Add(time.Second))
		if err != nil || uint64(frame.(*extobjects.Request).RequestID) != want || first.IsZero() {
			t.Fatalf("remote received %v %v, want request %d", frame, err, want)
		}
	}
	if err := remote.Send(admit(1, 1, beginCall().(extobjects.AdmitInput))); err != nil {
		t.Fatal(err)
	}
	if frame, _, err := extension.Recv(time.Now().Add(time.Second)); err != nil || frame.(*extobjects.Admit).CallbackID != 1 {
		t.Fatalf("extension received %v %v", frame, err)
	}
	if err := extension.Send(admission(1, 1)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := remote.Recv(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := remote.Send(result(1, extobjects.MethodBegin, &transfer)); err != nil {
		t.Fatal(err)
	}
	if frame, _, err := extension.Recv(time.Now().Add(time.Second)); err != nil || frame.(*extobjects.ResultFrame).RequestID != 1 {
		t.Fatalf("extension received %v %v", frame, err)
	}
}

func TestFrameThisEndMayNotSendIsReturnedAndNothingWritten(t *testing.T) {
	extension, remote := busPair(t, 1, nil)
	for _, frame := range []extobjects.Frame{
		result(1, extobjects.MethodConfig, nil), // direction
		request(1, extobjects.UsageScope{}),     // usage needs version 2
	} {
		if err := extension.Send(frame); err == nil {
			t.Fatalf("sent %T", frame)
		}
	}
	other := *request(1, configCall())
	other.Generation = transfer
	if err := extension.Send(&other); faultKind(err) != FaultGeneration {
		t.Fatalf("wrong generation = %v", err)
	}
	if _, _, err := remote.Recv(time.Now().Add(100 * time.Millisecond)); faultKind(err) != FaultTimeout {
		t.Fatalf("remote received %v", err)
	}
	if extension.Fault() != nil {
		t.Fatalf("a refused send ended the channel: %v", extension.Fault())
	}
	if err := extension.Send(request(1, configCall())); err != nil {
		t.Fatalf("channel not usable after refusals: %v", err)
	}
}

func TestReceivedFrameBreakingCorrelationEndsTheChannelForGood(t *testing.T) {
	link, peer := linkPair(RoleExtension, 2)
	bus := StartBus(link, testBudgets(), ContractCaps(), nil)
	defer bus.Close()
	bytes, _ := extobjects.Encode(result(7, extobjects.MethodConfig, nil))
	go peer.Write(bytes)
	_, _, err := bus.Recv(time.Now().Add(time.Second))
	var f *Fault
	if !errors.As(err, &f) || f.Kind != FaultCorrelation || f.Reason != ReasonUnknown {
		t.Fatalf("recv = %v", err)
	}
	if err := bus.Send(request(1, configCall())); faultKind(err) != FaultCorrelation {
		t.Fatalf("later send = %v, want the kept fault", err)
	}
}

func TestBadBytesEndTheChannelWithTheExactFault(t *testing.T) {
	cases := map[string]struct {
		bytes []byte
		want  FaultKind
		class extobjects.ErrorClass
	}{
		"announced too long": {[]byte{0, 1, 0, 1}, FaultFrame, extobjects.ErrLength},
		"not json":           {append([]byte{0, 0, 0, 2}, "{x"...), FaultFrame, extobjects.ErrSyntax},
		"truncated":          {[]byte{0, 0, 0, 9, '{'}, FaultTruncated, 0},
	}
	for name, c := range cases {
		local, peer := socketPair(t)
		link := &Link{generation: gen, role: RoleExtension, version: 2, reader: newReader(local, nil), writer: &writer{conn: local}}
		bus := StartBus(link, testBudgets(), ContractCaps(), nil)
		go func() { peer.Write(c.bytes); peer.Close() }()
		_, _, err := bus.Recv(time.Now().Add(time.Second))
		var f *Fault
		if !errors.As(err, &f) || f.Kind != c.want || f.Class != c.class {
			t.Errorf("%s: %v", name, err)
		}
		bus.Close()
	}
}

func TestPartialFrameEndsAtTheBoundEvenWhenBytesKeepArriving(t *testing.T) {
	link, peer := linkPair(RoleExtension, 2)
	bus := StartBus(link, testBudgets(), ContractCaps(), nil)
	defer bus.Close()
	go func() {
		peer.Write([]byte{0, 0, 1, 0})
		for range 20 {
			if _, err := peer.Write([]byte{' '}); err != nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, _, err := bus.Recv(time.Now().Add(2 * time.Second))
	var f *Fault
	if !errors.As(err, &f) || f.Kind != FaultTimeout || f.Stage != StageFrame {
		t.Fatalf("recv = %v", err)
	}
	if elapsed := time.Since(start); elapsed > testBudgets().Frame+250*time.Millisecond {
		t.Fatalf("partial progress renewed the bound: %v", elapsed)
	}
}

func TestStalledWriteEndsTheChannelAtTheWriteBound(t *testing.T) {
	link, _ := linkPair(RoleExtension, 2) // the peer never reads
	bus := StartBus(link, testBudgets(), ContractCaps(), nil)
	defer bus.Close()
	start := time.Now()
	err := bus.Send(request(1, configCall()))
	var f *Fault
	if !errors.As(err, &f) || f.Kind != FaultTimeout || f.Stage != StageWrite {
		t.Fatalf("send = %v", err)
	}
	if elapsed := time.Since(start); elapsed > testBudgets().Write+250*time.Millisecond {
		t.Fatalf("write outlived its bound: %v", elapsed)
	}
	if bus.Fault() == nil {
		t.Fatal("a stalled write left the channel open")
	}
}

func TestInboundQueueHoldsEightFramesAndReadingPauses(t *testing.T) {
	link, peer := linkPair(RoleRemote, 2)
	bus := StartBus(link, testBudgets(), Caps{Requests: 16, Callbacks: 8}, nil)
	defer bus.Close()
	written := make(chan int, 16)
	go func() {
		for id := uint64(1); id <= 10; id++ {
			bytes, _ := extobjects.Encode(request(id, configCall()))
			if _, err := peer.Write(bytes); err != nil {
				return
			}
			written <- int(id)
		}
	}()
	// The reader queues eight and holds the ninth, so the tenth write blocks.
	deadline := time.Now().Add(time.Second)
	count := 0
	for time.Now().Before(deadline) && count < 9 {
		select {
		case <-written:
			count++
		case <-time.After(50 * time.Millisecond):
		}
	}
	select {
	case id := <-written:
		t.Fatalf("write %d went through a full queue", id)
	case <-time.After(150 * time.Millisecond):
	}
	if count != 9 {
		t.Fatalf("%d writes before the queue filled", count)
	}
	for want := uint64(1); want <= 10; want++ {
		frame, _, err := bus.Recv(time.Now().Add(time.Second))
		if err != nil || uint64(frame.(*extobjects.Request).RequestID) != want {
			t.Fatalf("frame %d: %v %v", want, frame, err)
		}
	}
}

func TestClosingWakesEveryWaiterAndReturnsTheBudget(t *testing.T) {
	budget := ContractBudget()
	extension, _ := busPair(t, 2, budget)
	if err := extension.Send(request(1, configCall())); err != nil {
		t.Fatal(err)
	}
	woken := make(chan error)
	go func() {
		_, _, err := extension.Recv(time.Time{})
		woken <- err
	}()
	time.Sleep(50 * time.Millisecond)
	extension.Close()
	select {
	case err := <-woken:
		if faultKind(err) != FaultClosed {
			t.Fatalf("waiter woke with %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("close left a waiter blocked")
	}
	if !budget.IsIdle() {
		t.Fatal("closed bus kept installation slots")
	}
}

func TestSpentSendBudgetWritesNothingAndDoesNotSpendCorrelation(t *testing.T) {
	extension, remote := busPair(t, 2, nil)
	if err := extension.SendUntil(request(1, configCall()), time.Now().Add(-time.Millisecond)); faultKind(err) != FaultTimeout {
		t.Fatalf("spent send = %v", err)
	}
	if err := extension.Send(request(1, configCall())); err != nil {
		t.Fatalf("request id 1 was spent: %v", err)
	}
	if _, _, err := remote.Recv(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestV3BusCarriesSyncAndObjectsWithSharedRequestOrder(t *testing.T) {
	extension, remote := busPair(t, 3, nil)
	bind := syncRequest(1, extobjects.SyncCall{Method: extobjects.SyncBind, Project: "proj", Extension: "tmt-colab",
		DeclarationDigest: digest.String(), Space: "space_1"})
	if err := extension.SendChannel(bind); err != nil {
		t.Fatal(err)
	}
	if err := extension.Send(request(1, configCall())); faultKind(err) != FaultCorrelation {
		t.Fatalf("object request reused a sync id: %v", err)
	}
	if err := extension.Send(request(2, configCall())); err != nil {
		t.Fatal(err)
	}
	got, err := remote.RecvChannel(time.Now().Add(time.Second))
	if err != nil || got.Frame.Sync == nil {
		t.Fatalf("first frame %v %v", got, err)
	}
	got, err = remote.RecvChannel(time.Now().Add(time.Second))
	if err != nil || got.Frame.Object == nil {
		t.Fatalf("second frame %v %v", got, err)
	}
	v2, _ := busPair(t, 2, nil)
	if err := v2.SendChannel(bind); faultKind(err) != FaultUnsupportedSync {
		t.Fatalf("sync on v2 = %v", err)
	}
}
