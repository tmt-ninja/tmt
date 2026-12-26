//go:build !colabshare

package serve

import (
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestAReleasedBuildDoesNotNameSharing(t *testing.T) {
	f := typedFixture(t)
	if raw := f.request(t, "GET", "/api/serve-release", nil, device(t, 4), 200); strings.Contains(string(raw), "sharing") {
		t.Fatal(string(raw))
	}
}

func TestAReleasedBuildRefusesToSharePages(t *testing.T) {
	f := typedFixture(t)
	for i, operation := range []string{"share.read", "share.start", "share.address", "share.copy", "share.end", "share.stop"} {
		payload := object{"workspace": "home"}
		if out, err := f.sharingRequest(t.Context(), operation, id(1), wire(t, payload)); out != nil || !errors.Is(err, colabstore.ErrInvalid) {
			t.Error(operation, out, err)
		}
		f.guestAction(t, 900+i, operation, payload, 400)
		command := wire(t, object{"version": 1, "page": id(1), "operation": operation, "payload": payload})
		if out, err := f.sharingCommand(t.Context(), command); out != nil || !errors.Is(err, colabstore.ErrInvalid) {
			t.Error(operation, out, err)
		}
	}
}
