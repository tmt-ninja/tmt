package storage

import (
	"context"
	"path/filepath"
	"slices"
)

// ClockProbe proves that this process can write the store, and returns the
// sockets of the external hosts that recorded members live on.
func (s *Storage) ClockProbe(ctx context.Context) ([]string, error) {
	var sockets []string
	// A write transaction takes the write lock even when it changes nothing.
	err := s.transact(ctx, false, func(r records) error {
		bindings, err := r.Bindings().List()
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if server := binding.Server; server.Host != "pty" && filepath.IsAbs(server.Socket) {
				sockets = append(sockets, server.Socket)
			}
		}
		return nil
	})
	slices.Sort(sockets)
	return slices.Compact(sockets), err
}
