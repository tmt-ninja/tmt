//go:build darwin || linux

package pty

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestListAuxiliarySharesOneDeadlineAcrossUnresponsiveSockets(t *testing.T) {
	root := shortMemberRoot(t)
	dir, err := openMemberDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	// Three privately owned listeners accept connections in the kernel but
	// never answer Hello. Waiting one budget per socket would take 1.5 s.
	for i := range 3 {
		socket := filepath.Join(root.Dir, "pty", fmt.Sprintf("term_%032x.sock", i+1))
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: socket})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		if err := os.Chmod(socket, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const owner = core.IdentityID("c6fe6ab1-dd9a-4f4c-8910-f8a03277413a")
	start := time.Now()
	list := ListAuxiliary(t.Context(), root, []core.IdentityID{owner})
	if elapsed := time.Since(start); elapsed < auxiliaryListBudget || elapsed >= 2*auxiliaryListBudget {
		t.Fatalf("shared deadline not used: %s", elapsed)
	}
	if list[owner] == nil || len(list[owner]) != 0 {
		t.Fatalf("unresponsive sockets changed roster: %+v", list)
	}
}
