package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type notesPathReport struct {
	IdentityID core.IdentityID `json:"identityId"`
	Path       string          `json:"path"`
	Created    bool            `json:"created"`
}

func (r notesPathReport) JSON() any                  { return r }
func (r notesPathReport) HumanStream() output.Stream { return output.Stdout }
func (r notesPathReport) ExitStatus() int            { return 0 }
func (r notesPathReport) Human(w io.Writer) error {
	_, err := fmt.Fprintln(w, r.Path)
	return err
}

func (app application) runNotes(ctx context.Context, source commandRoot, inv invocation) output.Report {
	// The parser refuses a missing subcommand (clap MissingSubcommand).
	// Native notes_command.rs:34-36 requires the identity, then discovers.
	selected, failure := app.caller.selectIdentity(ctx, inv)
	if failure != nil {
		return failure
	}
	root, failure := source.discover()
	if failure != nil {
		return failure
	}
	unavailable := notesUnavailable()
	return withIdentityStoreError(ctx, root, app.store, func(err error) *output.Failure {
		return storageAccessFailure(root, err, "No notes file was initialized.", unavailable)
	}, func(store ports.Store) output.Report {
		app.store = store
		identity, _, failure := app.requestIdentities(ctx, selected, nil)
		if failure != nil {
			return failure
		}
		if identity.Lifetime != core.LifetimeSaved {
			return bindingFailure("NOTES_SAVED_IDENTITY_REQUIRED", "Notes require a saved identity; save this identity or select one with --identity.", 1)
		}
		if !core.IsCanonicalIdentityID(string(identity.ID)) {
			return unavailable
		}
		created, err := initializeNotes(root, identity.ID)
		if err != nil {
			return unavailable
		}
		return notesPathReport{identity.ID, filepath.Join(root.Dir, "notes", string(identity.ID), "notes.md"), created}
	})
}

func initializeNotes(root home.Root, id core.IdentityID) (bool, error) {
	info, err := os.Lstat(root.Dir)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, errors.New("notes data root must be a directory")
	}
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return false, err
	}
	defer base.Close()
	if err := sameDirectory(base, info); err != nil {
		return false, err
	}
	notes, err := privateNotesDir(base, "notes")
	if err != nil {
		return false, err
	}
	defer notes.Close()
	member, err := privateNotesDir(notes, string(id))
	if err != nil {
		return false, err
	}
	defer member.Close()

	file, err := member.OpenFile("notes.md", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		info, err := member.Lstat("notes.md")
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() {
			return false, errors.New("notes path must be a regular file")
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	if err := file.Chmod(0600); err != nil {
		return false, err
	}
	if err := file.Sync(); err != nil {
		return false, err
	}
	return true, nil
}

func privateNotesDir(root *os.Root, name string) (*os.Root, error) {
	created := false
	if err := root.Mkdir(name, 0700); err == nil {
		created = true
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	dir, err := checkedNotesDir(root, name)
	if err != nil {
		return nil, err
	}
	if created {
		if err := dir.Chmod(".", 0700); err != nil {
			dir.Close()
			return nil, err
		}
	}
	return dir, nil
}

func checkedNotesDir(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("notes path must be a directory")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := sameDirectory(dir, info); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func sameDirectory(dir *os.Root, expected os.FileInfo) error {
	found, err := dir.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(found, expected) {
		return errors.New("notes directory changed during initialization")
	}
	return nil
}

// handoffNotesLimit is native notes::handoff_prefix LIMIT.
const handoffNotesLimit = 16 * 1024

// handoffPrefix is native notes::handoff_prefix: the first 16 KiB of an
// existing regular notebook, opened without following any link and never
// created, decoded lossily with NUL replaced, and a truncation note when
// longer.
func handoffPrefix(root home.Root, id core.IdentityID) (string, error) {
	file, err := api.OpenNotebook(root.Dir, id)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("notes path is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, handoffNotesLimit+1))
	if err != nil {
		return "", err
	}
	truncated := len(data) > handoffNotesLimit
	if truncated {
		data = data[:handoffNotesLimit]
	}
	text := strings.ReplaceAll(lossyUTF8(data), "\x00", "�")
	if truncated {
		text += "\n[Notes truncated at 16 KiB; read the identity notebook for the rest.]\n"
	}
	return text, nil
}

// lossyUTF8 is Rust's String::from_utf8_lossy: each maximal invalid
// subpart becomes one U+FFFD (an incomplete sequence, such as one cut by
// the 16 KiB bound, is a single replacement).
func lossyUTF8(data []byte) string {
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r != utf8.RuneError || size > 1 {
			out.Write(data[:size])
			data = data[size:]
			continue
		}
		out.WriteRune(utf8.RuneError)
		data = data[invalidUTF8Subpart(data):]
	}
	return out.String()
}

// invalidUTF8Subpart is the length of the maximal prefix of data that could
// start a valid sequence (at least one byte), per the Unicode substitution
// practice Rust follows.
func invalidUTF8Subpart(data []byte) int {
	lead := data[0]
	var need int
	low, high := byte(0x80), byte(0xBF)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		need = 1
	case lead == 0xE0:
		need, low = 2, 0xA0
	case lead >= 0xE1 && lead <= 0xEC, lead == 0xEE, lead == 0xEF:
		need = 2
	case lead == 0xED:
		need, high = 2, 0x9F
	case lead == 0xF0:
		need, low = 3, 0x90
	case lead >= 0xF1 && lead <= 0xF3:
		need = 3
	case lead == 0xF4:
		need, high = 3, 0x8F
	default:
		return 1
	}
	size := 1
	for size <= need && size < len(data) {
		b := data[size]
		if size == 1 && (b < low || b > high) || size > 1 && (b < 0x80 || b > 0xBF) {
			break
		}
		size++
	}
	return size
}

// notesUnavailable is native notes_command.rs notes_failure.
func notesUnavailable() *output.Failure {
	return bindingFailure("NOTES_IO_ERROR", "Could not initialize the saved identity notes file.", 1)
}
