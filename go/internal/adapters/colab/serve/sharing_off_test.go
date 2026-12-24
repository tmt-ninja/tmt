//go:build !colabshare

package serve

import (
	"strings"
	"testing"
)

func TestAReleasedBuildDoesNotNameSharing(t *testing.T) {
	f := typedFixture(t)
	if raw := f.request(t, "GET", "/api/serve-release", nil, device(t, 4), 200); strings.Contains(string(raw), "sharing") {
		t.Fatal(string(raw))
	}
}
