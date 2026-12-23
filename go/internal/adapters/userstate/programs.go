package userstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const programsName = "programs"

type ProgramKind string

const (
	Driver ProgramKind = "drivers"
	Hooks  ProgramKind = "hooks"
)

// Program is one entry of a registry in the data folder that lets TMT start a
// program. Digest covers all of the entry that decides what is started.
type Program struct {
	Kind         ProgramKind
	Name, Digest string
}

func NewProgram(kind ProgramKind, name string, entry []byte) Program {
	sum := sha256.Sum256(entry)
	return Program{kind, name, hex.EncodeToString(sum[:])}
}

// Programs are the entries that the user approved, or that TMT found to be
// its own.
type Programs struct {
	entries map[ProgramKind]map[string]string
}

func (p Programs) Approved(program Program) bool {
	return program.Digest != "" && p.entries[program.Kind][program.Name] == program.Digest
}

// ReadPrograms approves nothing when the record cannot be read.
func ReadPrograms(root home.Root) Programs {
	var programs Programs
	if _, err := Read(root, programsName, &programs.entries); err != nil {
		return Programs{}
	}
	return programs
}

// ApprovePrograms records the entries. A damaged record is replaced: it
// approved nothing.
func ApprovePrograms(ctx context.Context, root home.Root, approved ...Program) error {
	if err := approvePrograms(ctx, root, approved); err != nil {
		return fmt.Errorf("TMT keeps your approvals in your private state folder and cannot use it: %w", err)
	}
	return nil
}

// ForgetProgram withdraws an approval, so that the same entry needs a new one
// when it appears in the registry again.
func ForgetProgram(ctx context.Context, root home.Root, kind ProgramKind, name string) error {
	var programs Programs
	found, err := Read(root, programsName, &programs.entries)
	if errors.Is(err, errInside) || err == nil && (!found || programs.entries[kind][name] == "") {
		return nil // nothing was approved
	}
	return ApprovePrograms(ctx, root, Program{Kind: kind, Name: name})
}

// approvePrograms takes an entry without a digest as withdrawn.
func approvePrograms(ctx context.Context, root home.Root, approved []Program) error {
	at, err := locate(root)
	if err != nil {
		return err
	}
	dir, err := at.create()
	if err != nil {
		return err
	}
	defer dir.Close()
	ctx, cancel := context.WithTimeout(ctx, recordTurn)
	defer cancel()
	release, err := process.WaitTurn(ctx, filepath.Join(at.parent, at.name, programsName+".lock"), 10*time.Millisecond)
	if err != nil {
		return err
	}
	defer release()
	entries := map[ProgramKind]map[string]string{}
	if _, err := at.read(dir, programsName, &entries); errors.Is(err, ErrRecord) || entries == nil {
		entries = map[ProgramKind]map[string]string{}
	} else if err != nil {
		return err
	}
	for _, program := range approved {
		if entries[program.Kind] == nil {
			entries[program.Kind] = map[string]string{}
		}
		if entries[program.Kind][program.Name] = program.Digest; program.Digest == "" {
			delete(entries[program.Kind], program.Name)
		}
	}
	return at.write(dir, programsName, entries)
}
