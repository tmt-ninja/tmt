package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

const extensionProgressThrottleFrames = `{"version":1,"product":"ops","event":{"kind":"selected","version":"1.2.3","archive_bytes":4}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":2,"total_bytes":null}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":4,"total_bytes":null}}
{"version":1,"product":"ops","event":{"kind":"downloaded"}}
`

const extensionProgressSuccessFrames = `{"version":1,"product":"ops","event":{"kind":"selected","version":"%s","archive_bytes":%d}}
{"version":1,"product":"ops","event":{"kind":"download","received_bytes":%d,"total_bytes":%d}}
{"version":1,"product":"ops","event":{"kind":"downloaded"}}
{"version":1,"product":"ops","event":{"kind":"verifying"}}
{"version":1,"product":"ops","event":{"kind":"verified"}}
{"version":1,"product":"ops","event":{"kind":"activating"}}
{"version":1,"product":"ops","event":{"kind":"activated"}}
{"version":1,"product":"ops","event":{"kind":"settled","warning":false}}
`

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

	if out.String() != extensionProgressThrottleFrames {
		t.Fatalf("coalesced progress = %q, want %q", &out, extensionProgressThrottleFrames)
	}

	const failed = "{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"failed\"}}\n"
	out.Reset()
	sender = extensionProgressSender{output: &out, product: "ops", written: extensionProgressLimit - len(failed)}
	sender.settle(true, false)
	sender.settle(true, false)
	if out.String() != failed || !sender.disabled {
		t.Fatalf("over-cap progress = %q, disabled=%v", &out, sender.disabled)
	}
	out.Reset()
	sender = extensionProgressSender{output: &out, product: "ops"}
	sender.observeAt(release.NativeProgress{Kind: "selected", Version: strings.Repeat("x", extensionProgressLineLimit)}, now)
	sender.settle(true, false)
	if out.Len() != 0 || !sender.disabled {
		t.Fatalf("over-bound frame did not disable progress: %d bytes, disabled=%v", out.Len(), sender.disabled)
	}
}

func TestExtensionProgressDecoderKeepsNativeShapes(t *testing.T) {
	success := fmt.Sprintf(extensionProgressSuccessFrames, "1.2.3-alpha.11", 4, 4, 4)
	for _, frames := range []string{success, extensionProgressThrottleFrames} {
		for _, widths := range [][]byte{nil, {0}, {2}, {16}} {
			decoder, got := decodeExtensionProgressChunks(t, []byte(frames), widths)
			if !decoder.complete() || got != frames {
				t.Fatalf("chunk schedule %v: complete=%v, frames=%q", widths, decoder.complete(), got)
			}
		}
	}
	validFrame := func(event string) string {
		return `{"version":1,"product":"remote","event":` + event + "}\n"
	}
	for _, record := range []string{
		`{"version":2,"product":"remote","event":{"kind":"failed"}}` + "\n",
		`{"version":1.0,"product":"remote","event":{"kind":"failed"}}` + "\n",
		`{"version":1,"product":"cli","event":{"kind":"failed"}}` + "\n",
		`{"version":1,"product":"remote","event":{"kind":"failed"},"extra":null}` + "\n",
		validFrame(`{"kind":"failed","warning":false}`),
		validFrame(`{"kind":"settled","warning":null}`),
		validFrame(`{"kind":"settled","warning":1}`),
		validFrame(`{"kind":"download","received_bytes":2,"unused":null}`),
		validFrame(`{"kind":"download","received_bytes":-1,"total_bytes":null}`),
		validFrame(`{"kind":"download","received_bytes":2,"total_bytes":1.5}`),
		validFrame(`{"kind":"selected","version":"","archive_bytes":0}`),
		validFrame(`{"kind":"selected","version":"` + strings.Repeat("é", 65) + `","archive_bytes":0}`),
		validFrame(`{"kind":"selected","version":"1","archive_bytes":18446744073709551616}`),
		validFrame(`{"kind":"future"}`),
		"\n",
	} {
		decoder, got := decodeExtensionProgressChunks(t, []byte(record+success), []byte{2})
		if decoder.complete() || !decoder.invalid || got != "" {
			t.Fatalf("invalid record %q resynchronized: complete=%v, frames=%q", record, decoder.complete(), got)
		}
	}
	decoder, got := decodeExtensionProgressChunks(t, []byte(strings.TrimSuffix(success, "\n")), []byte{4})
	if decoder.complete() || decoder.invalid || strings.Count(got, "\n") != 7 {
		t.Fatalf("incomplete last record = complete=%v invalid=%v, frames=%q", decoder.complete(), decoder.invalid, got)
	}
	decoder, got = decodeExtensionProgressChunks(t, []byte(
		`{"version":0,"version":1,"product":"remote","event":{"kind":"settled","warning":true}}`+"\n"+
			validFrame(`{"kind":"download","received_bytes":18446744073709551615,"total_bytes":0}`)), []byte{1})
	want := validFrame(`{"kind":"settled","warning":true}`) +
		validFrame(`{"kind":"download","received_bytes":18446744073709551615,"total_bytes":0}`)
	if !decoder.complete() || got != want {
		t.Fatalf("native JSON scalar boundary = %q, complete=%v", got, decoder.complete())
	}
}

func TestExtensionProgressDecoderBoundsIncludeNewlines(t *testing.T) {
	const frame = `{"version":1,"product":"digest","event":{"kind":"failed"}}`
	padded := frame + strings.Repeat(" ", extensionProgressLineLimit-1-len(frame)) + "\n"
	var decoder extensionProgressDecoder
	seen := 0
	observe := func(extensionProgressRecord) { seen++ }
	decoder.feed([]byte(padded[:len(padded)-1]), observe)
	if decoder.complete() || decoder.invalid || seen != 0 {
		t.Fatal("record without its delimiter was delivered")
	}
	decoder.feed([]byte("\n"), observe)
	if !decoder.complete() || seen != 1 {
		t.Fatal("exactly 1024 bytes must complete one record")
	}
	lines := extensionProgressLimit / extensionProgressLineLimit
	decoder.feed([]byte(strings.Repeat(padded, lines-1)), observe)
	if !decoder.complete() || seen != lines {
		t.Fatalf("exact stream bound lost records: %d, complete=%v", seen, decoder.complete())
	}
	decoder.feed([]byte(frame+"\n"), observe)
	decoder.feed(nil, observe)
	if decoder.complete() || !decoder.invalid || seen != lines {
		t.Fatalf("over-bound stream delivered records: %d, complete=%v", seen, decoder.complete())
	}
	decoder = extensionProgressDecoder{}
	decoder.feed([]byte(strings.TrimSuffix(padded, "\n")+" "), observe)
	decoder.feed([]byte("\n"+frame+"\n"), observe)
	if decoder.complete() || !decoder.invalid || seen != lines {
		t.Fatalf("over-bound line delivered records: %d, complete=%v", seen, decoder.complete())
	}
}

func FuzzExtensionProgressChunkBoundaries(f *testing.F) {
	f.Add([]byte{0}, uint8(0))
	f.Add([]byte{1, 4, 14, 255}, uint8(1))
	f.Add([]byte{}, uint8(2))
	f.Add([]byte{255}, uint8(3))
	success := fmt.Sprintf(extensionProgressSuccessFrames, "1.2.3-alpha.11", 4, 4, 4)
	f.Fuzz(func(t *testing.T, widths []byte, variant uint8) {
		input, expected := success, success
		complete, invalid := true, false
		switch variant % 4 {
		case 1:
			input, expected = extensionProgressThrottleFrames, extensionProgressThrottleFrames
		case 2:
			input = success + "{}\n" + extensionProgressThrottleFrames
			complete, invalid = false, true
		case 3:
			input = success + `{"version":1`
			complete = false
		}
		got, output := decodeExtensionProgressChunks(t, []byte(input), widths)
		if got.complete() != complete || got.invalid != invalid || output != expected {
			t.Fatalf("variant %d: complete=%v invalid=%v, frames=%q", variant%4, got.complete(), got.invalid, output)
		}
	})
}

func decodeExtensionProgressChunks(t *testing.T, input, widths []byte) (extensionProgressDecoder, string) {
	t.Helper()
	var decoder extensionProgressDecoder
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	observe := func(frame extensionProgressRecord) {
		if err := encoder.Encode(frame); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; len(input) > 0; i++ {
		width := len(input)
		if len(widths) != 0 {
			width = min(width, 1+int(widths[i%len(widths)]))
		}
		decoder.feed(input[:width], observe)
		input = input[width:]
	}
	return decoder, output.String()
}
