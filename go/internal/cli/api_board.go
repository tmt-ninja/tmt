package cli

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) boardReads(root home.Root) api.BoardReads {
	return api.BoardReads{
		HeadlessCheck: func(ctx context.Context, store *storage.Storage, id core.IdentityID) (string, *api.HeadlessRefusal, error) {
			app := app
			app.store = store
			reviewer, failure, err := app.headlessCheck(ctx, root, id)
			if failure == nil {
				return reviewer, nil, err
			}
			return "", &api.HeadlessRefusal{Code: failure.Code, Reason: failure.Message, NextStep: failure.Suggestion}, nil
		},
		Members: func(ctx context.Context, store *storage.Storage) (any, error) {
			b := newBindingCLI(store, app.caller.lookup)
			b.root = root
			return b.boardMembers(ctx)
		},
		Rooms: func(ctx context.Context, store *storage.Storage) (any, error) {
			var report roomReport
			err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				report.rooms, err = tx.Rooms().ListActive()
				return err
			})
			return report.JSON(), err
		},
		Inbox: func(ctx context.Context, store *storage.Storage, recipient *core.Identity, originator *core.IdentityID, limit uint64) (any, error) {
			reader := application{store: store, requests: storage.NewRequestService(store, wallClock{})}
			var from *core.Identity
			if originator != nil {
				from = &core.Identity{ID: *originator}
			}
			return reader.readInbox(ctx, recipient, from, limit)
		},
		Config: func(ctx context.Context) (any, error) {
			files, err := configFiles(root)
			if err != nil {
				return nil, err
			}
			show, err := readConfigShow(files)
			if err != nil {
				return nil, err
			}
			return show.boardConfig(), nil
		},
	}
}

func (b bindingCLI) boardMembers(ctx context.Context) (any, error) {
	_, entries, err := b.readListEntries(ctx, invocation{})
	if err != nil {
		return nil, err
	}
	rows, err := b.listRows(ctx, invocation{}, nil, entries, listBoardSnapshot)
	if err != nil {
		return nil, err
	}
	return bindingListReport{rows: rows}.JSON(), nil
}

// boardConfig exposes only the settings used by Ops. Keep theme keys in
// the same order as config show so the board can apply the same overrides.
func (r configShow) boardConfig() any {
	var theme orderedDocument
	for _, key := range r.themeOrder {
		theme.put(key, r.theme[key])
	}
	name := r.settings["user.name"]
	var problem any
	if r.problem != nil {
		problem = map[string]string{"key": r.problem.Key, "message": r.problem.Message}
	}
	return map[string]any{
		"paths":      map[string]string{"global": r.paths["global"]},
		"resolved":   map[string]any{"user": map[string]any{"name": name.value}, "theme": theme.value()},
		"sources":    map[string]any{"user": map[string]any{"name": name.source}},
		"themeError": problem,
	}
}
