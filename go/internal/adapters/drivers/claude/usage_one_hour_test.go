package claude

import (
	"fmt"
	"testing"
)

// Native claude message parse (runtime/consumption.rs:428-435): the
// one-hour split is optional evidence. It counts only inside a known write
// count; a malformed or oversized one counts no one-hour writes.
func TestClaudeUsageMessageReadsOneHourCacheWrites(t *testing.T) {
	line := func(usage string) []byte {
		return fmt.Appendf(nil, `{"type":"assistant","requestId":"r","message":{"id":"m","model":"model-a","usage":{%s}}}`+"\n", usage)
	}
	const base = `"input_tokens":5,"output_tokens":1,"cache_read_input_tokens":0`
	for _, test := range []struct {
		name, usage string
		write       *uint64
		long        uint64
	}{
		{"a split inside the writes", base + `,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":8}`, ptr(10), 8},
		{"no split", base + `,"cache_creation_input_tokens":4`, ptr(4), 0},
		{"more one-hour writes than writes", base + `,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_1h_input_tokens":99}`, ptr(6), 0},
		{"a split that is not a count", base + `,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_1h_input_tokens":"many"}`, ptr(6), 0},
		{"a split that is not an object", base + `,"cache_creation_input_tokens":6,"cache_creation":7`, ptr(6), 0},
		{"a split without a write count", base + `,"cache_creation":{"ephemeral_1h_input_tokens":3}`, nil, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			message, ok := claudeUsageMessage(line(test.usage))
			if !ok || message == nil {
				t.Fatalf("message = %+v, %t", message, ok)
			}
			if (message.CacheWrite == nil) != (test.write == nil) || test.write != nil && *message.CacheWrite != *test.write ||
				uint64(message.CacheWrite1h) != test.long {
				t.Fatalf("writes = %v, one hour = %d; want %v and %d", message.CacheWrite, message.CacheWrite1h, test.write, test.long)
			}
		})
	}
}

func ptr(n uint64) *uint64 { return &n }
