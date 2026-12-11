//go:build darwin || linux

package process

import (
	"context"
	"errors"
	"io"
	"strconv"

	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestLineSessionReusesOneChildUntilEOF(t *testing.T) {
	session, err := StartLineSession(t.Context(), "/bin/sh", []string{"-c", `
		while IFS= read -r request; do
			printf '%s:%s\n' "$$" "$request"
		done
	`}, nil, 256)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	pid := session.child.Pid
	for _, request := range []string{"one", "two"} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		response, err := session.Exchange(ctx, []byte(request))
		cancel()
		if err != nil || string(response) != strconv.Itoa(pid)+":"+request {
			t.Fatalf("exchange %q: %q, %v", request, response, err)
		}
	}
	if err := session.Close(); err != nil || !sys.ChildGroupGone(pid) {
		t.Fatalf("EOF did not close and reap child %d: %v", pid, err)
	}
}

func TestLineSessionClosesAfterStartedTransportFailure(t *testing.T) {
	for _, row := range []struct {
		name, body string
		want       error
	}{
		{"stdout bound", `printf 'a much larger frame\n'`, ErrOutputLimit},
		{"stderr bound", `printf 'a much larger stderr record\n' >&2; while IFS= read -r next; do :; done`, ErrOutputLimit},
		{"missing newline", `printf 'tiny'`, io.ErrUnexpectedEOF},
		{"deadline", `while IFS= read -r next; do :; done`, context.DeadlineExceeded},
	} {
		t.Run(row.name, func(t *testing.T) {
			session, err := StartLineSession(t.Context(), "/bin/sh", []string{"-c", "IFS= read -r request; " + row.body}, nil, 8)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			pid := session.child.Pid
			timeout := 2 * time.Second
			if row.name == "deadline" {
				timeout = 200 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			data, err := session.Exchange(ctx, []byte("request"))
			if len(data) != 0 || !errors.Is(err, row.want) || !sys.ChildGroupGone(pid) {
				t.Fatalf("exchange = %q, %v; child gone = %t; want %v", data, err, sys.ChildGroupGone(pid), row.want)
			}
			if _, err := session.Exchange(t.Context(), []byte("again")); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("second exchange reached the child: %v", err)
			}
		})
	}
}
