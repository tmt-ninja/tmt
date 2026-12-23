package storage

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ClockProbe proves that this process can write the store, and returns the
// external host servers that recorded members live on.
func (s *Storage) ClockProbe(ctx context.Context) ([]core.ServerEvidence, error) {
	var servers []core.ServerEvidence
	// A write transaction takes the write lock even when it changes nothing.
	err := s.transact(ctx, false, func(r records) error {
		bindings, err := r.Bindings().List()
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if server := binding.Server; server.Host != "pty" && filepath.IsAbs(server.Socket) && !slices.Contains(servers, server) {
				servers = append(servers, server)
			}
		}
		return nil
	})
	return servers, err
}
