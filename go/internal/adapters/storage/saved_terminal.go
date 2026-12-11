package storage

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.SavedTerminalReader = (*Storage)(nil)
var _ ports.SavedTerminalKeeper = (*Storage)(nil)

const savedTerminalLimit = 64

// Same placement fallbacks as native storage/saved_terminal.rs::METADATA.
const savedTerminalMetadata = `
	terminal_id,revision,command,cwd,started_ms,ended_ms,exit_code,signal,timed_out,truncated,
	CASE WHEN EXISTS (SELECT 1 FROM office_meeting_rooms r WHERE r.room_id=s.room_id AND r.retired=0)
	  THEN s.room_id END,
	CASE WHEN EXISTS (SELECT 1 FROM identities i WHERE i.id=s.member_id AND i.retired_at_ms IS NULL)
	  AND (s.room_id IS NULL OR EXISTS (
	    SELECT 1 FROM office_meeting_rooms r WHERE r.room_id=s.room_id AND r.retired=0))
	  THEN s.member_id END`

func (s *Storage) ListSavedTerminals(ctx context.Context) ([]core.SavedTerminal, error) {
	var result []core.SavedTerminal
	err := s.transact(ctx, true, func(r records) error {
		var err error
		result, err = scanRows(r, `SELECT `+savedTerminalMetadata+`
			FROM saved_terminals s ORDER BY ended_ms DESC,terminal_id LIMIT ?`, func(row scanner) (core.SavedTerminal, error) {
			var item core.SavedTerminal
			err := scanSavedTerminal(row, &item)
			return item, err
		}, savedTerminalLimit)
		return err
	})
	return result, err
}

func (s *Storage) ReadSavedTerminalOutput(ctx context.Context, id string) (*core.SavedTerminalOutput, error) {
	var result *core.SavedTerminalOutput
	err := s.transact(ctx, true, func(r records) error {
		var item core.SavedTerminalOutput
		row := r.one(`SELECT `+savedTerminalMetadata+`,stdout,stderr FROM saved_terminals s WHERE terminal_id=?`, id)
		var err error
		result, err = optional(&item, scanSavedTerminal(row, &item.SavedTerminal, &item.Stdout, &item.Stderr))
		return err
	})
	return result, err
}

func (s *Storage) ReadSavedTerminal(ctx context.Context, id string) (*core.SavedTerminal, error) {
	var terminal *core.SavedTerminal
	err := s.transact(ctx, true, func(r records) error {
		var err error
		terminal, err = readSavedTerminal(r, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return terminal, nil
}

func readSavedTerminal(r records, id string) (*core.SavedTerminal, error) {
	var item core.SavedTerminal
	row := r.one(`SELECT `+savedTerminalMetadata+` FROM saved_terminals s WHERE terminal_id=?`, id)
	return optional(&item, scanSavedTerminal(row, &item))
}

func (s *Storage) KeepSavedCommand(ctx context.Context, input core.KeepSavedCommand) (*core.SavedTerminal, error) {
	if !core.ValidUUID(input.ID) || !core.ValidUUID(input.RunID) {
		return nil, errors.New("invalid saved terminal or run ID")
	}

	var terminal *core.SavedTerminal
	err := s.transact(ctx, false, func(r records) error {
		// Native keep checks replay before the stale revision or full-store
		// checks. The latest committed run returns the current metadata.
		var kept bool
		err := r.one(`SELECT EXISTS(SELECT 1 FROM saved_terminals WHERE terminal_id=? AND last_run_id=?)`,
			input.ID, input.RunID).Scan(&kept)
		if err != nil {
			return err
		}
		if !kept {
			if input.ExpectedRevision == nil {
				err = insertSavedCommand(r, input)
			} else {
				err = rerunSavedCommand(r, input)
			}
			if err != nil {
				return err
			}
		}
		terminal, err = readSavedTerminal(r, input.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return terminal, nil
}

// ErrSavedTerminalParentUnavailable covers a missing or inactive display parent.
var ErrSavedTerminalParentUnavailable = errors.New("saved terminal display parent is unavailable")

// MoveSavedTerminal checks the exact revision and changes only the placement.
func (s *Storage) MoveSavedTerminal(ctx context.Context, id string, expected uint64, placement core.SavedTerminalPlacement) (*core.SavedTerminal, error) {
	var terminal *core.SavedTerminal
	err := s.transact(ctx, false, func(r records) error {
		if _, err := requireSavedTerminalRevision(r, id, expected); err != nil {
			return err
		}
		available, err := savedPlacementAvailable(r, placement)
		if err != nil {
			return err
		}
		if !available {
			return ErrSavedTerminalParentUnavailable
		}
		_, err = r.exec(`UPDATE saved_terminals SET revision=revision+1, room_id=?2, member_id=?3
			WHERE terminal_id=?1 AND (room_id IS NOT ?2 OR member_id IS NOT ?3)`, id, placement.RoomID, placement.IdentityID)
		if err != nil {
			return err
		}
		terminal, err = readSavedTerminal(r, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return terminal, nil
}

func requireSavedTerminalRevision(r records, id string, expected uint64) (*core.SavedTerminal, error) {
	terminal, err := readSavedTerminal(r, id)
	if err != nil {
		return nil, err
	}
	if terminal == nil {
		return nil, &core.SavedTerminalFailure{Code: core.SavedTerminalNotFound}
	}
	if terminal.Revision != expected {
		return nil, &core.SavedTerminalFailure{Code: core.SavedTerminalRevisionConflict}
	}
	return terminal, nil
}

func insertSavedCommand(r records, input core.KeepSavedCommand) error {
	var count int
	if err := r.one("SELECT count(*) FROM saved_terminals").Scan(&count); err != nil {
		return err
	}
	if count >= savedTerminalLimit {
		return &core.SavedTerminalFailure{Code: core.SavedTerminalLimit}
	}
	placement, err := initialSavedPlacement(r, input.Placement)
	if err != nil {
		return err
	}
	o := input.Output
	_, err = r.exec(`INSERT INTO saved_terminals (terminal_id,last_run_id,command,cwd,started_ms,
		ended_ms,exit_code,signal,timed_out,truncated,stdout,stderr,room_id,member_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,COALESCE(?,x''),COALESCE(?,x''),?,?)`, input.ID, input.RunID,
		o.Command, o.Cwd, o.StartedMs, o.EndedMs, o.ExitCode, o.Signal, o.TimedOut, o.Truncated,
		o.Stdout, o.Stderr, placement.RoomID, placement.IdentityID)
	return err
}

func rerunSavedCommand(r records, input core.KeepSavedCommand) error {
	_, err := requireSavedTerminalRevision(r, input.ID, *input.ExpectedRevision)
	if err != nil {
		return err
	}
	o := input.Output
	_, err = r.exec(`UPDATE saved_terminals SET revision=revision+1,last_run_id=?2,started_ms=?3,
		ended_ms=?4,exit_code=?5,signal=?6,timed_out=?7,truncated=?8,
		stdout=COALESCE(?9,x''),stderr=COALESCE(?10,x'') WHERE terminal_id=?1`, input.ID,
		input.RunID, o.StartedMs, o.EndedMs, o.ExitCode, o.Signal, o.TimedOut, o.Truncated, o.Stdout, o.Stderr)
	return err
}

// Native keeps the requested parent if available, then its room if available,
// then local. A member without a room must belong to no active room.
func initialSavedPlacement(r records, placement core.SavedTerminalPlacement) (core.SavedTerminalPlacement, error) {
	available, err := savedPlacementAvailable(r, placement)
	if err != nil || available {
		return placement, err
	}
	if placement.RoomID != nil && placement.IdentityID != nil {
		room := core.SavedTerminalPlacement{RoomID: placement.RoomID}
		available, err := savedPlacementAvailable(r, room)
		if err != nil || available {
			return room, err
		}
	}
	return core.SavedTerminalPlacement{}, nil
}

func savedPlacementAvailable(r records, placement core.SavedTerminalPlacement) (bool, error) {
	var available bool
	err := r.one(`SELECT
		(?1 IS NULL OR EXISTS (SELECT 1 FROM office_meeting_rooms WHERE room_id=?1 AND retired=0))
		AND (?2 IS NULL OR EXISTS (SELECT 1 FROM identities WHERE id=?2 AND retired_at_ms IS NULL))
		AND (?2 IS NULL OR CASE WHEN ?1 IS NULL THEN NOT EXISTS (
			SELECT 1 FROM office_meeting_members m
			JOIN office_meeting_rooms room ON room.room_id=m.room_id AND room.retired=0
			WHERE m.identity_id=?2)
		ELSE EXISTS (SELECT 1 FROM office_meeting_members WHERE room_id=?1 AND identity_id=?2) END)`,
		placement.RoomID, placement.IdentityID).Scan(&available)
	return available, err
}

func scanSavedTerminal(row scanner, item *core.SavedTerminal, output ...any) error {
	return row.Scan(append([]any{&item.ID, &item.Revision, &item.Command, &item.Cwd,
		&item.StartedMs, &item.EndedMs, &item.ExitCode, &item.Signal, &item.TimedOut,
		&item.Truncated, &item.RoomID, &item.IdentityID}, output...)...)
}

// SavedShellLease is the exact persisted shell reservation. A zero PID and
// empty start token name a reservation whose supervisor is still unconfirmed.
type SavedShellLease struct {
	ID    string
	PID   uint64
	Start string
}

type SavedTerminalState struct {
	core.SavedTerminal
	Shell *SavedShellLease
}

var ErrSavedTerminalShellOccupied = errors.New("saved terminal has a live or unconfirmed shell")

func (s *Storage) ReadSavedTerminalState(ctx context.Context, id string, revision uint64) (*SavedTerminalState, error) {
	var result *SavedTerminalState
	err := s.transact(ctx, true, func(r records) error {
		var err error
		result, err = requireSavedTerminalState(r, id, &revision)
		return err
	})
	return result, err
}

func requireSavedTerminalState(r records, id string, revision *uint64) (*SavedTerminalState, error) {
	var state SavedTerminalState
	var shellID, start *string
	var pid *uint64
	row := r.one(`SELECT `+savedTerminalMetadata+`,shell_id,shell_pid,shell_start FROM saved_terminals s WHERE terminal_id=?`, id)
	found, err := optional(&state, scanSavedTerminal(row, &state.SavedTerminal, &shellID, &pid, &start))
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, &core.SavedTerminalFailure{Code: core.SavedTerminalNotFound}
	}
	if revision != nil && state.Revision != *revision {
		return nil, &core.SavedTerminalFailure{Code: core.SavedTerminalRevisionConflict}
	}
	if shellID != nil {
		state.Shell = &SavedShellLease{ID: *shellID}
		if pid != nil && start != nil {
			state.Shell.PID, state.Shell.Start = *pid, *start
		}
	}
	return &state, nil
}

func (s *Storage) ReserveSavedShell(ctx context.Context, id string, revision uint64, shellID string) (*SavedTerminalState, error) {
	return s.writeSavedTerminalState(ctx, id, func(r records) error {
		state, err := requireSavedTerminalState(r, id, &revision)
		if err != nil {
			return err
		}
		if state.Shell != nil {
			return ErrSavedTerminalShellOccupied
		}
		_, err = r.exec(`UPDATE saved_terminals SET shell_id=?,revision=revision+1 WHERE terminal_id=?`, shellID, id)
		return err
	})
}

func (s *Storage) FinishSavedShell(ctx context.Context, id string, expected SavedShellLease, process *core.ProcessIncarnation) (*SavedTerminalState, error) {
	return s.writeSavedTerminalState(ctx, id, func(r records) error {
		state, err := requireSavedTerminalState(r, id, nil)
		if err != nil {
			return err
		}
		if state.Shell == nil || *state.Shell != expected {
			return &core.SavedTerminalFailure{Code: core.SavedTerminalRevisionConflict}
		}
		var shellID *string
		var pid *uint64
		var start *string
		if process != nil {
			shellID, pid, start = &expected.ID, &process.PID, &process.StartIdentity
		}
		_, err = r.exec(`UPDATE saved_terminals SET shell_id=?,shell_pid=?,shell_start=?,revision=revision+1 WHERE terminal_id=?`,
			shellID, pid, start, id)
		return err
	})
}

func (s *Storage) writeSavedTerminalState(ctx context.Context, id string, update func(records) error) (*SavedTerminalState, error) {
	var result *SavedTerminalState
	err := s.transact(ctx, false, func(r records) error {
		if err := update(r); err != nil {
			return err
		}
		var err error
		result, err = requireSavedTerminalState(r, id, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Storage) RemoveSavedTerminal(ctx context.Context, id string, revision uint64, closed *SavedShellLease) error {
	return s.transact(ctx, false, func(r records) error {
		state, err := requireSavedTerminalState(r, id, &revision)
		if err != nil {
			return err
		}
		if (state.Shell == nil) != (closed == nil) || state.Shell != nil && *state.Shell != *closed {
			return ErrSavedTerminalShellOccupied
		}
		_, err = r.exec(`DELETE FROM saved_terminals WHERE terminal_id=?`, id)
		return err
	})
}
