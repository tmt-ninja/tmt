package tmux

import (
	"context"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestVisibleScreenReadsAttributesWithoutHistoryAndRejectsPartial(t *testing.T) {
	ref := ports.PaneRef{Server: "/tmp/unit-only-socket", PaneID: "%42"}
	const visible = "\x1b[31mred\x1b[0m\n"
	calls := 0
	client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		want := []string{"-u", "-S", ref.Server, "capture-pane", "-t", ref.PaneID, "-p", "-e"}
		if !slices.Equal(spec.Args, want) || spec.MaxOut != 1<<20 || spec.Timeout != operationTimeout {
			t.Fatalf("capture spec = %+v, want exact %v", spec, want)
		}
		return ports.Bounded{Stdout: []byte(visible), Truncated: calls == 2}, nil
	})}
	if got, err := client.VisibleScreen(t.Context(), ref); got != visible || err != nil {
		t.Fatalf("screen = %q, %v", got, err)
	}
	if got, err := client.VisibleScreen(t.Context(), ref); got != "" || err == nil {
		t.Fatalf("partial capture = %q, %v", got, err)
	}
	for _, invalid := range []ports.PaneRef{{Server: "", PaneID: ref.PaneID}, {Server: ref.Server, PaneID: "named"}} {
		if got, err := client.VisibleScreen(t.Context(), invalid); got != "" || err == nil {
			t.Fatalf("invalid endpoint = %q, %v", got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("invalid endpoint invoked the process: %d calls", calls)
	}
}

func TestVisibleScreenMatchesNativeMalformedUTF8(t *testing.T) {
	input := "a\xff\xff\xe2\x82b\xef\xbf\xbd\xf0\x9f"
	want := "a\uFFFD\uFFFD\uFFFDb\uFFFD\uFFFD"
	if got := lossyScreenUTF8(input); got != want {
		t.Fatalf("decoded screen = %q, want %q", got, want)
	}
}
