package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type failingServerRecorder struct{ err error }

func (r failingServerRecorder) HostServerID(context.Context, storage.HostServerIncarnation, uint64) (string, error) {
	return "", r.err
}

// Native external/session.rs resolve_server maps a failed host_servers
// record to HostError::ServerIds; endpoint_failure shows its Display with no
// suggestion for a target. The inner text is Go storage's error (a recorded
// gap-review divergence from native StorageError Display).
func TestRecordExternalServerFailureIsNativeServerIdsDisplay(t *testing.T) {
	seen := host.ExternalDiscovery{Socket: "/fixture.sock", Server: core.ProcessIncarnation{PID: 7, StartIdentity: "ps-v1:x"}}
	_, failure := recordExternalServer(t.Context(), failingServerRecorder{errors.New("storage busy")}, "fixture", seen)
	if failure == nil || failure.Code != "RECONCILIATION_FAILED" || failure.Status != 1 ||
		failure.Message != "Could not record the host server: storage busy" || failure.Suggestion != "" {
		t.Fatalf("server record failure = %+v", failure)
	}
}
