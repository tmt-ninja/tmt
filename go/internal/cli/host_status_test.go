package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

func TestHostStatusQueriesAreIndependent(t *testing.T) {
	answered := make(chan struct{})
	rows := queryHosts(t.Context(), []statusQuery{
		{"slow", "Slow", func(ctx context.Context) (string, driverprotocol.HostStatusResponse, error) {
			select {
			case <-answered:
				return "ok", driverprotocol.HostStatusResponse{}, errors.New("late")
			case <-ctx.Done():
				return "ok", driverprotocol.HostStatusResponse{}, ctx.Err()
			}
		}},
		{"fast", "Fast", func(context.Context) (string, driverprotocol.HostStatusResponse, error) {
			close(answered)
			return "ok", driverprotocol.HostStatusResponse{Installed: true, Running: true}, nil
		}},
	}).Hosts
	if rows[0].Status != nil || rows[0].Error == nil || *rows[0].Error != "late" || rows[1].Status == nil || !rows[1].Status.Running {
		t.Fatalf("host answers: %+v", rows)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	row := queryHosts(ctx, []statusQuery{{"late", "Late", func(context.Context) (string, driverprotocol.HostStatusResponse, error) {
		return "ok", driverprotocol.HostStatusResponse{}, nil
	}}}).Hosts[0]
	if row.Status != nil || row.Error == nil {
		t.Fatal("cancelled query reported stopped")
	}
}
