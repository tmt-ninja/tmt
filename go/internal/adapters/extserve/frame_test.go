package extserve

import (
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func pair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	a, b, err := sys.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	left, err := unixConn(a)
	if err != nil {
		t.Fatal(err)
	}
	right, err := unixConn(b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = left.Close(); _ = right.Close() })
	return left, right
}

func TestFrameLengthAndPartialFrameObeyOneAbsoluteDeadline(t *testing.T) {
	parent, worker := pair(t)
	var stop atomic.Bool
	if _, err := parent.Write([]byte{Ready, 0, 0, 16, 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadFrame(worker, time.Now().Add(time.Second), &stop, 4096); err == nil {
		t.Fatal("a length past the limit was read")
	}
	if _, err := parent.Write([]byte{Ready, 0}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, _, err := ReadFrame(worker, start.Add(30*time.Millisecond), &stop, 4096); err == nil {
		t.Fatal("a partial header was read")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("the partial header held the reader %s", elapsed)
	}
}

func TestAnOversizedOrUnknownRecordIsRefused(t *testing.T) {
	parent, worker := pair(t)
	var stop atomic.Bool
	if WriteFrame(parent, Ready, map[string]string{"text": strings.Repeat("x", 5000)}, 4096) == nil {
		t.Fatal("an oversized record was written")
	}
	if err := WriteFrame(parent, Ready, map[string]int{"a": 1}, 4096); err != nil {
		t.Fatal(err)
	}
	tag, value, err := ReadFrame(worker, time.Now().Add(time.Second), &stop, 4096)
	if err != nil || tag != Ready || string(value) != `{"a":1}` {
		t.Fatalf("read %d %s %v", tag, value, err)
	}
	if _, err := parent.Write([]byte{9, 0, 0, 0, 1, '1'}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadFrame(worker, time.Now().Add(time.Second), &stop, 4096); err == nil {
		t.Fatal("only Ready and Failed are records")
	}
	parent, worker = pair(t)
	if _, err := parent.Write([]byte{Ready, 0, 0, 0, 3, '"', 0xff, '"'}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadFrame(worker, time.Now().Add(time.Second), &stop, 4096); err == nil {
		t.Fatal("invalid UTF-8 admitted as readiness")
	}
}

func TestAFailedRecordIsAdmittedOnlyWithItsFourTypedPlainFields(t *testing.T) {
	for _, row := range []struct {
		payload string
		ok      bool
	}{
		{`{"code":"X_1","message":"m","hint":null,"cleanupConfirmed":true}`, true},
		{`{"code":"X","message":"m","hint":"h","cleanupConfirmed":false}`, true},
		{`{"code":"X","message":"m","cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"m","hint":null,"cleanupConfirmed":true,"extra":1}`, false},
		{`{"code":"x","message":"m","hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"","message":"m","hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"` + strings.Repeat("X", 65) + `","message":"m","hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"a\nb","hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"` + strings.Repeat("m", 1025) + `","hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"m","hint":"` + strings.Repeat("h", 513) + `","cleanupConfirmed":true}`, false},
		{`{"code":"X","message":null,"hint":null,"cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"m","hint":1,"cleanupConfirmed":true}`, false},
		{`{"code":"X","message":"m","hint":null,"cleanupConfirmed":"true"}`, false},
		{`[1]`, false},
	} {
		if _, ok := validateFailed(json.RawMessage(row.payload)); ok != row.ok {
			t.Errorf("%s: admitted=%v, want %v", row.payload, ok, row.ok)
		}
	}
}
