package remotecmd

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func hostedService(name, address string) shares.Workspace {
	return shares.Workspace{
		Name: name, Address: address, Key: "key-" + name, Hosted: true, Registration: 7,
		Access: &shares.Access{Client: "client", Secret: "secret", Proven: true},
	}
}

func store(t *testing.T, root string, list shares.Workspaces) {
	t.Helper()
	if _, err := shares.Change(t.Context(), root, func(w *shares.Workspaces) error { *w = list; return nil }); err != nil {
		t.Fatal(err)
	}
}

// lineWorld is a home with 32 shared pages of one proven hosted service, and the
// connections that this service took. It never answers them.
type lineWorld struct {
	accessWorld
	opened, open atomic.Int32
	came         chan struct{}
}

func newLineWorld(t *testing.T, ctx context.Context, tags string) *lineWorld {
	t.Helper()
	root, err := os.MkdirTemp("", "line-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(coreFixture), 0700); err != nil {
		t.Fatal(err)
	}
	service, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	w := &lineWorld{came: make(chan struct{}, 16)}
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			w.opened.Add(1)
			w.open.Add(1)
			w.came <- struct{}{}
			go func() {
				defer c.Close()
				for buffer := make([]byte, 4096); ; {
					if _, err := c.Read(buffer); err != nil {
						w.open.Add(-1)
						return
					}
				}
			}()
		}
	}()
	list := shares.Workspaces{List: []shares.Workspace{hostedService("a", "https://"+service.Addr().String())}, Default: "a"}
	for range 32 {
		list.Pages = append(list.Pages, shares.Page{ID: "page", Workspace: "a"})
	}
	store(t, filepath.Join(root, "state"), list)
	w.accessWorld = accessWorld{t: t, ctx: ctx, exe: buildRemote(t, ctx, "-tags", tags), root: root}
	t.Cleanup(func() {
		c := exec.CommandContext(context.WithoutCancel(ctx), w.exe, "stop", "--json")
		w.configure(c)
		if err := clitest.Run(c); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return w
}

// A released build has the tag nativecompat alone. It holds no line, also with a
// proven service in the list, and does not speak of one.
func TestAReleasedBuildOpensNoLine(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	w := newLineWorld(t, ctx, "nativecompat")
	w.run(true, "serve", "--background", "--json")
	if status := checkDocument(t, w.run(true, "status", "--json")); status["sharing"] != nil {
		t.Errorf("status = %v", status)
	}
	if got := w.run(true, "status"); strings.Contains(got, "Online sharing") {
		t.Errorf("status = %s", got)
	}
	w.run(true, "off", "--json")
	if n := w.opened.Load(); n != 0 {
		t.Errorf("%d connections", n)
	}
}
