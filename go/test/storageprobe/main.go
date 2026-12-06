//go:build nativecompat && storageprobe && !trial

// Command storageprobe is a development-only lifecycle probe for cross-runtime fixtures.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type probeError struct {
	Code             string `json:"code"`
	Message          string `json:"message"`
	MigrationVersion *int   `json:"migrationVersion"`
	Retryable        bool   `json:"retryable"`
}

func run(ctx context.Context, path string) (storage.ProbeHealth, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return storage.ProbeHealth{}, err
	}
	store, err := storage.Open(ctx, home.Root{Dir: filepath.Dir(absolute), Database: absolute})
	if err != nil {
		return storage.ProbeHealth{}, err
	}
	health, observed := store.ObserveProbe(ctx)
	cleanup := store.Close()
	if observed != nil {
		return storage.ProbeHealth{}, observed
	}
	health.Path = path
	return health, cleanup
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Usage: storage-probe <isolated-database-path>")
		os.Exit(1)
	}
	health, err := run(context.Background(), os.Args[1])
	status := 0
	var document any = health
	if err != nil {
		status = 1
		failure := probeError{Code: "unknown", Message: err.Error()}
		var migration *storage.MigrationError
		switch {
		case errors.As(err, &migration):
			failure.Code = "migration"
			failure.Message = fmt.Sprintf("Migration %d failed", migration.Version)
			failure.MigrationVersion = &migration.Version
			failure.Retryable = migration.Retryable()
		case storage.IsIncompatibleSchema(err):
			failure.Code = "incompatible-schema"
		case storage.IsBusy(err):
			failure.Code = "busy"
			failure.Retryable = true
		}
		document = struct {
			Error probeError `json:"error"`
		}{Error: failure}
	}
	if err := json.NewEncoder(os.Stdout).Encode(document); err != nil {
		os.Exit(1)
	}
	os.Exit(status)
}
