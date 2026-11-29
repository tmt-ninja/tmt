package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.SavedTerminalReader = (*Storage)(nil)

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

func scanSavedTerminal(row scanner, item *core.SavedTerminal, output ...any) error {
	return row.Scan(append([]any{&item.ID, &item.Revision, &item.Command, &item.Cwd,
		&item.StartedMs, &item.EndedMs, &item.ExitCode, &item.Signal, &item.TimedOut,
		&item.Truncated, &item.RoomID, &item.IdentityID}, output...)...)
}
