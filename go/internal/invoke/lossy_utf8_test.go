package invoke

import "testing"

func TestLossyUTF8MatchesNativeMalformedUTF8(t *testing.T) {
	input := "a\xff\xff\xe2\x82b\xef\xbf\xbd\xf0\x9f"
	want := "a\uFFFD\uFFFD\uFFFDb\uFFFD\uFFFD"
	if got := LossyUTF8(input); got != want {
		t.Fatalf("decoded screen = %q, want %q", got, want)
	}
}
