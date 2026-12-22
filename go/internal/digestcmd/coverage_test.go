package digestcmd

import "testing"

func TestCoverageSinceSaysWhenAWindowIsPartial(t *testing.T) {
	if got := coverageSince(nil, 100); got != nil {
		t.Fatalf("empty history = %+v", got)
	}
	if got := coverageSince(new(uint64(50)), 100); *got != (windowCoverage{100, true}) {
		t.Fatalf("covered = %+v", got)
	}
	if got := coverageSince(new(uint64(150)), 100); *got != (windowCoverage{150, false}) {
		t.Fatalf("partial = %+v", got)
	}
}
