package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Talk and reply each build the public grammar once in a fresh process.
// The in-process exchange benchmark amortizes this startup cost away.
func BenchmarkHelpTopicPaths(b *testing.B) {
	want := slices.Sorted(maps.Keys(helpPages()))
	b.ReportAllocs()
	var got []string
	for b.Loop() {
		got = helpTopicPaths()
	}
	if !slices.Equal(got, want) {
		b.Fatal("grammar paths differ from rendered help topics")
	}
}

func benchCLI(b *testing.B, args ...string) []byte {
	b.Helper()
	var out, errOut bytes.Buffer
	if code := Main(args, &out, &errOut); code != 0 {
		b.Fatalf("%v: %d %s %s", args, code, out.String(), errOut.String())
	}
	return out.Bytes()
}

// One offline talk, its incoming x show and the reply, in process against a
// private home with two saved identities (#7907). PATH holds no tmux.
func BenchmarkOfflineTalkReply(b *testing.B) {
	for _, key := range []string{"TMUX", "TMUX_PANE", "TMT_IDENTITY"} {
		if value, ok := os.LookupEnv(key); ok {
			os.Unsetenv(key)
			b.Cleanup(func() { os.Setenv(key, value) })
		}
	}
	b.Setenv(flavor.EnvHome, filepath.Join(b.TempDir(), "home"))
	b.Setenv("PATH", "/nonexistent")
	benchCLI(b, "identity", "create", "alice", "--json")
	benchCLI(b, "identity", "create", "bob", "--json")
	b.ReportAllocs()
	for b.Loop() {
		var talk struct{ RequestID string }
		if err := json.Unmarshal(benchCLI(b, "talk", "bob", "hello", "--identity", "alice", "--detach", "--json"), &talk); err != nil {
			b.Fatal(err)
		}
		var show struct {
			Exchange struct{ Reply struct{ Receipt string } }
		}
		if err := json.Unmarshal(benchCLI(b, "x", "show", talk.RequestID, "--incoming", "--identity", "bob", "--json"), &show); err != nil {
			b.Fatal(err)
		}
		benchCLI(b, "reply", talk.RequestID, "--receipt", show.Exchange.Reply.Receipt, "--message", "done", "--json")
	}
}
