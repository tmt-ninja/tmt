package pty

import (
	"reflect"
	"testing"
)

// Native host/pty.rs capture tails text.lines(); Rust's own documented
// examples pin the splitting.
func TestRustLinesMatchesStrLines(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"", nil},
		{"\n", []string{""}},
		{"foo\nbar\n\nbaz\n", []string{"foo", "bar", "", "baz"}},
		{"foo\nbar\n\r\nbaz", []string{"foo", "bar", "", "baz"}},
		{"foo\r\nbar\n\nbaz\r", []string{"foo", "bar", "", "baz\r"}},
		{"a\rb\n", []string{"a\rb"}},
	} {
		if got := rustLines(tc.text); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("rustLines(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}
