package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Several members can move into a host that TMT has not used yet. The first
// one to bind gives the server its ID while the others are being checked.
func TestMoveServerMayGainItsFirstID(t *testing.T) {
	unused := core.ServerEvidence{Host: "rex", Socket: "/private/r.sock", PID: 40, StartTime: "a"}
	with := func(change func(*core.ServerEvidence)) core.ServerEvidence {
		server := unused
		server.ID = "server-1"
		if change != nil {
			change(&server)
		}
		return server
	}
	for _, test := range []struct {
		name       string
		first, now core.ServerEvidence
		same       bool
	}{
		{"still unused", unused, unused, true},
		{"first ID", unused, with(nil), true},
		{"same ID", with(nil), with(nil), true},
		{"another ID", with(nil), with(func(s *core.ServerEvidence) { s.ID = "server-2" }), false},
		{"ID lost", with(nil), unused, false},
		{"first ID of a restarted server", unused, with(func(s *core.ServerEvidence) { s.PID = 41 }), false},
		{"first ID of a reused PID", unused, with(func(s *core.ServerEvidence) { s.StartTime = "b" }), false},
		{"first ID of another socket", unused, with(func(s *core.ServerEvidence) { s.Socket = "/private/s.sock" }), false},
	} {
		if got := sameMoveServer(test.first, test.now); got != test.same {
			t.Errorf("%s: same = %t, want %t", test.name, got, test.same)
		}
	}
}
