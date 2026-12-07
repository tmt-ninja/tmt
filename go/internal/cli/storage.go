package cli

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const finishStorageCompaction = "tmt upgrade"

type storageReport struct{ footprint storage.Footprint }

func (r storageReport) compaction() (pending *bool, command *string) {
	db := r.footprint.Database
	if db == nil {
		absent := false
		return &absent, nil
	}
	if db.Pages == nil {
		return nil, nil
	}
	needsCompaction := db.Pages.AutoVacuum != storage.AutoVacuumIncremental
	if needsCompaction && flavor.NativeCompatible {
		nativeCommand := finishStorageCompaction
		command = &nativeCommand
	}
	return &needsCompaction, command
}

func (r storageReport) HumanStream() output.Stream { return output.Stdout }
func (r storageReport) ExitStatus() int            { return 0 }

func (r storageReport) JSON() any {
	f := r.footprint
	type pathDocument struct {
		Path    string `json:"path"`
		Present bool   `json:"present"`
	}
	var database any = pathDocument{Path: f.DatabasePath}
	var notes any = pathDocument{Path: f.NotesPath}
	var colab any = pathDocument{Path: f.ColabPath}
	if f.Database != nil {
		db := f.Database
		// Native storage_command.rs document (:40-90), in its written order.
		var pageSize, pageCount, freePages, freeBytes, autoVacuum any
		if pages := db.Pages; pages != nil {
			pageSize, pageCount = pages.PageSize, pages.PageCount
			freePages, freeBytes, autoVacuum = pages.FreePages, pages.FreeBytes(), pages.AutoVacuum
		}
		database = (&orderedDocument{}).set("path", f.DatabasePath).set("present", true).set("bytes", db.Bytes).
			set("walBytes", db.WALBytes).set("pageSize", pageSize).set("pageCount", pageCount).set("freePages", freePages).
			set("freeBytes", freeBytes).set("autoVacuum", autoVacuum).set("error", db.PageError).value()
	}
	if n := f.Notes; n != nil {
		notes = (&orderedDocument{}).set("path", f.NotesPath).set("present", true).set("bytes", n.Bytes).
			set("files", n.Files).set("complete", n.Complete).value()
	}
	if c := f.Colab; c != nil {
		backups := make([]jsontext.Value, 0, len(c.Backups))
		for _, backup := range c.Backups {
			backups = append(backups, (&orderedDocument{}).set("path", backup.Path).set("bytes", backup.Bytes).value())
		}
		colab = (&orderedDocument{}).set("path", f.ColabPath).set("present", true).set("bytes", c.Bytes).
			set("walBytes", c.WALBytes).set("backups", backups).value()
	}
	pending, command := r.compaction()
	return (&orderedDocument{}).set("dataRoot", f.DataRoot).set("database", database).set("notes", notes).set("colab", colab).
		set("compaction", (&orderedDocument{}).set("pending", pending).set("command", command)).value()
}

func (r storageReport) Human(w io.Writer) error {
	f := r.footprint
	term := outputTerminal(w)
	userHome, _ := invoke.UserHomeDir()
	shown := func(path string) string { return clistyle.HomePath(path, userHome) }
	if err := clistyle.WriteDetail(w, term, "Local storage", []clistyle.DetailField{{Label: "data root", Value: shown(f.DataRoot)}}); err != nil {
		return err
	}
	if err := storageSection(w, term, "Core database", shown(f.DatabasePath), r.databaseFields()); err != nil {
		return err
	}

	var notes []clistyle.DetailField
	if n := f.Notes; n != nil {
		prefix := ""
		if !n.Complete {
			prefix = "at least "
		}
		notes = []clistyle.DetailField{{Label: "size", Value: fmt.Sprintf("%s%s in %d files", prefix, clistyle.FormatBytes(n.Bytes), n.Files)}}
	}
	if err := storageSection(w, term, "Notes", shown(f.NotesPath), notes); err != nil {
		return err
	}

	var colab []clistyle.DetailField
	if c := f.Colab; c != nil {
		backups := make([]string, 0, len(c.Backups))
		for _, backup := range c.Backups {
			backups = append(backups, filepath.Base(backup.Path)+" "+clistyle.FormatBytes(backup.Bytes))
		}
		display := "none"
		if len(backups) > 0 {
			display = strings.Join(backups, " · ")
		}
		colab = []clistyle.DetailField{
			{Label: "size", Value: storageSize(c.Bytes, c.WALBytes)},
			{Label: "backups", Value: display},
		}
	}
	if err := storageSection(w, term, "Colab", shown(f.ColabPath), colab); err != nil {
		return err
	}
	if _, command := r.compaction(); command != nil {
		return clistyle.WriteHint(w, term, "finish the one-time compaction of tmt.db with: "+*command)
	}
	return nil
}

func (r storageReport) databaseFields() []clistyle.DetailField {
	db := r.footprint.Database
	if db == nil {
		return nil
	}
	fields := []clistyle.DetailField{{Label: "size", Value: storageSize(db.Bytes, db.WALBytes)}}
	if pages := db.Pages; pages != nil {
		compaction := "pending"
		if pages.AutoVacuum == storage.AutoVacuumIncremental {
			compaction = "done"
		}
		return append(fields,
			clistyle.DetailField{Label: "free", Value: fmt.Sprintf("%s in %d pages", clistyle.FormatBytes(pages.FreeBytes()), pages.FreePages)},
			clistyle.DetailField{Label: "auto-vacuum", Value: string(pages.AutoVacuum)},
			clistyle.DetailField{Label: "compaction", Value: compaction},
		)
	}
	if db.PageError != nil {
		fields = append(fields, clistyle.DetailField{Label: "pages", Value: "unreadable: " + *db.PageError})
	}
	return fields
}

func storageSection(w io.Writer, term clistyle.Terminal, title, path string, fields []clistyle.DetailField) error {
	if len(fields) == 0 {
		fields = []clistyle.DetailField{{Label: "state", Value: "absent"}}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	return clistyle.WriteDetail(w, term, title, append([]clistyle.DetailField{{Label: "path", Value: path}}, fields...))
}

func storageSize(bytes, walBytes uint64) string {
	size := clistyle.FormatBytes(bytes)
	if walBytes == 0 {
		return size
	}
	return size + " and a " + clistyle.FormatBytes(walBytes) + " log"
}

// storageReportFailure is native storage_command.rs run's failure.
func storageReportFailure(err error) *output.Failure {
	return bindingFailure("STORAGE_REPORT_FAILED", fmt.Sprintf("Could not read the local stores: %v.", err), 1)
}

func runStorage(ctx context.Context, root home.Root) output.Report {
	f, err := storage.InspectFootprint(ctx, root)
	if err != nil {
		return storageReportFailure(err)
	}
	return storageReport{footprint: f}
}

type storageCompactionReport struct{ storage.Compaction }

func (r storageCompactionReport) HumanStream() output.Stream { return output.Stdout }
func (r storageCompactionReport) ExitStatus() int            { return 0 }

func (r storageCompactionReport) JSON() any {
	// Native database_compaction_command.rs (:16-28).
	document := (&orderedDocument{}).set("status", r.Status)
	switch r.Status {
	case storage.CompactionCompacted:
		document.set("bytesBefore", r.BytesBefore).set("bytesAfter", r.BytesAfter)
	case storage.CompactionRefused:
		document.set("reason", r.Reason)
	}
	return document.value()
}

func (r storageCompactionReport) Human(w io.Writer) error {
	var summary string
	switch r.Status {
	case storage.CompactionAbsent:
		summary = "No Core database to compact."
	case storage.CompactionCurrent:
		summary = "The Core database already reclaims free space."
	case storage.CompactionCompacted:
		summary = fmt.Sprintf("Compacted the Core database from %s to %s.",
			clistyle.FormatBytes(r.BytesBefore), clistyle.FormatBytes(r.BytesAfter))
	case storage.CompactionInUse:
		summary = "The Core database was not compacted: " + home.DatabaseName + " is in use by another writer; nothing changed."
	case storage.CompactionRefused:
		summary = fmt.Sprintf("The Core database was not compacted: %s; nothing changed.", r.Reason)
	}
	_, err := fmt.Fprintln(w, summary)
	return err
}

func runStorageCompaction(ctx context.Context, root home.Root) output.Report {
	result, err := storage.CompactDatabase(ctx, root)
	if err != nil {
		return bindingFailure("DATABASE_COMPACTION_FAILED", err.Error(), 1)
	}
	return storageCompactionReport{Compaction: result}
}

type storageRenameReport struct{ storage.DatabaseRename }

func (r storageRenameReport) HumanStream() output.Stream { return output.Stdout }
func (r storageRenameReport) ExitStatus() int            { return 0 }
func (r storageRenameReport) JSON() any                  { return r.DatabaseRename }

func (r storageRenameReport) Human(w io.Writer) error {
	var summary string
	switch r.Status {
	case storage.DatabaseRenameAbsent:
		summary = "No Core database to rename."
	case storage.DatabaseRenameCurrent:
		summary = "The Core database already has its current name."
	case storage.DatabaseRenamed:
		summary = "Renamed the Core database to tmt.db."
	case storage.DatabaseRenameInUse:
		summary = "The Core database keeps its former name while another process holds it."
	case storage.DatabaseRenameRefused:
		summary = "The Core database keeps its former name: " + r.Reason + "."
	}
	_, err := fmt.Fprintln(w, summary)
	return err
}

func runStorageRename(ctx context.Context, root home.Root) output.Report {
	result, err := storage.RenameDatabase(ctx, root)
	if err != nil {
		return bindingFailure("DATABASE_RENAME_FAILED", err.Error(), 1)
	}
	return storageRenameReport{DatabaseRename: result}
}
