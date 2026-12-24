package cli

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Only an answer that is typed after the question makes a member's pane the
// active one for everybody.
func TestTypingBeforeTheQuestionDoesNotAnswerIt(t *testing.T) {
	for answer, want := range map[string]bool{"n\n": false, "\n": false, ptyprotocol.ActivateYes: true} {
		master, slave, err := sys.OpenPTY(80, 24)
		if err != nil {
			t.Fatal(err)
		}
		defer master.Close()
		defer slave.Close()
		if _, err := io.WriteString(master, ptyprotocol.ActivateYes); err != nil {
			t.Fatal(err)
		}
		// The terminal echoes the early words once it has them.
		if _, err := io.ReadFull(master, make([]byte, len("y\r\n"))); err != nil {
			t.Fatal(err)
		}
		agreed := make(chan bool, 1)
		go func() {
			yes, failure := application{stdin: slave}.askToActivate("worker", slave)
			if failure != nil {
				t.Error(failure)
			}
			agreed <- yes
		}()
		var said strings.Builder
		for chunk := make([]byte, 4096); !strings.HasSuffix(said.String(), ptyprotocol.ActivateQuestion); {
			n, err := master.Read(chunk)
			if err != nil {
				t.Fatal(err)
			}
			said.Write(chunk[:n])
		}
		if _, err := io.WriteString(master, answer); err != nil {
			t.Fatal(err)
		}
		select {
		case yes := <-agreed:
			if yes != want {
				t.Errorf("%q after an early yes: agreed %v", answer, yes)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the question was not answered")
		}
	}
}
