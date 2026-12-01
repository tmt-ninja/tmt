package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestExtensionProgressFlushesThrottleAndHonorsBounds(t *testing.T) {
	// Native child::tests::a_throttled_unknown_length_transfer_flushes_actual_final_bytes_before_downloaded.
	var out bytes.Buffer
	sender := extensionProgressSender{output: &out, product: "ops"}
	now := time.Unix(100, 0)
	sender.observeAt(release.NativeProgress{Kind: "selected", Version: "1.2.3", ArchiveBytes: 4}, now)
	sender.observeAt(release.NativeProgress{Kind: "download", ReceivedBytes: 2}, now)
	sender.observeAt(release.NativeProgress{Kind: "download", ReceivedBytes: 3}, now)
	sender.observeAt(release.NativeProgress{Kind: "download", ReceivedBytes: 4}, now)
	sender.observeAt(release.NativeProgress{Kind: "downloaded"}, now)
	const want = `{"version":1,"product":"ops","event":{"kind":"selected","version":"1.2.3","archive_bytes":4}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":2,"total_bytes":null}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":4,"total_bytes":null}}
{"version":1,"product":"ops","event":{"kind":"downloaded"}}
`
	if out.String() != want {
		t.Fatalf("coalesced progress = %q, want %q", &out, want)
	}

	const failed = "{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"failed\"}}\n"
	out.Reset()
	sender = extensionProgressSender{output: &out, product: "ops", written: extensionProgressLimit - len(failed)}
	sender.settle(true)
	sender.settle(true)
	if out.String() != failed || !sender.disabled {
		t.Fatalf("over-cap progress = %q, disabled=%v", &out, sender.disabled)
	}
	out.Reset()
	sender = extensionProgressSender{output: &out, product: "ops"}
	sender.observeAt(release.NativeProgress{Kind: "selected", Version: strings.Repeat("x", extensionProgressLineLimit)}, now)
	sender.settle(true)
	if out.Len() != 0 || !sender.disabled {
		t.Fatalf("over-bound frame did not disable progress: %d bytes, disabled=%v", out.Len(), sender.disabled)
	}
}
