//go:build darwin || linux

package headless

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A runner that says nothing hides no question of another member, and it is
// not taken for one that has none.
func TestASilentRunnerHidesNoOtherForm(t *testing.T) {
	root := home.Root{Dir: shortDir(t)}
	listen := func(pane, answer string) {
		path := SocketPath(root, pane)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		go func() {
			for {
				client, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer client.Close()
					_, _ = bufio.NewReader(client).ReadString('\n')
					if answer == "" {
						_, _ = io.Copy(io.Discard, client) // Until the reader gives up.
						return
					}
					_, _ = io.WriteString(client, answer+"\n")
				}()
			}
		}()
	}
	listen("silent", "")
	listen("asks", `{"stream":{"questions":[{"id":"q","form":{"kind":"question"}}]}}`)
	asked := QuestionsOf(t.Context(), root, []string{"silent", "asks", "ended"})
	if !asked[0].Silent || asked[1].Silent || len(asked[1].Questions) != 1 || asked[2].Silent || asked[2].Questions != nil {
		t.Fatalf("%+v", asked)
	}
}
