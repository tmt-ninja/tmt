package storage

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestStartOptionsAreKeptForEachTool(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	read := func(driver core.DriverName) (record core.StartOptionsRecord) {
		t.Helper()
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			record, err = tx.Bindings().ReadStartOptions(bindingOwnerID, driver)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return record
	}
	write := func(change func(ports.BindingRepo) error) error {
		return store.Write(t.Context(), func(tx ports.StoreTx) error { return change(tx.Bindings()) })
	}
	record := func(driver core.DriverName, options core.StartOptions) error {
		return write(func(rows ports.BindingRepo) error { return rows.RecordStartOptions(bindingOwnerID, driver, options) })
	}
	agree := func(driver core.DriverName, missing string) error {
		return write(func(rows ports.BindingRepo) error { return rows.AgreeStartOptions(bindingOwnerID, driver, missing) })
	}

	if got := read(core.DriverClaude); got.Options != nil || got.Agreed != "" {
		t.Fatalf("a member without a record = %+v", got)
	}
	// An agreement alone does not make the options known.
	if err := agree(core.DriverClaude, "not known"); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverClaude); got.Options != nil || got.Agreed != "not known" {
		t.Fatalf("agreed only = %+v", got)
	}
	options := core.StartOptions{Kept: []string{"--allowedTools", "Bash(git *)", "Edit"}, Names: []string{"--settings"}, Unknown: 1, Folder: "/p"}
	if err := record(core.DriverClaude, options); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverClaude); got.Options == nil || !reflect.DeepEqual(*got.Options, options) || got.Agreed != "" {
		t.Fatalf("record = %+v", got)
	}
	// An agreement stays with this record, and ends with the next one.
	if err := agree(core.DriverClaude, "--settings"); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverClaude); got.Agreed != "--settings" || got.Options == nil {
		t.Fatalf("agreed = %+v", got)
	}
	if err := record(core.DriverClaude, options); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverClaude); got.Agreed != "" {
		t.Fatalf("a new record kept the agreement: %+v", got)
	}
	// No options at all is known too, and each tool has its own record.
	if err := record(core.DriverCodex, core.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverCodex); got.Options == nil || !reflect.DeepEqual(*got.Options, core.StartOptions{}) {
		t.Fatalf("no options = %+v", got)
	}

	// What does not fit is refused, and the record stays.
	if err := record(core.DriverClaude, core.StartOptions{Kept: []string{strings.Repeat("x", core.MaxStartOptionsBytes)}}); !errors.Is(err, core.ErrStartOptionsTooLong) {
		t.Fatalf("too long: %v", err)
	}
	for _, wrong := range []core.StartOptions{{Names: []string{"--key=secret"}}, {Names: []string{"secret"}}, {Folder: "relative"}, {Kept: []string{"a\x00b"}}} {
		if err := record(core.DriverClaude, wrong); err == nil {
			t.Fatalf("stored %+v", wrong)
		}
	}
	if got := read(core.DriverClaude); got.Options == nil || !reflect.DeepEqual(*got.Options, options) {
		t.Fatalf("a refused record changed the stored one: %+v", got)
	}

	// A damaged record is not known, never "no options".
	for _, damaged := range []string{"null", "[]", "{]", `{"kept":"x"}`, `{"later":1}`, `{"names":["a b"]}`, `{"unknown":-1}`} {
		if _, err := store.db.ExecContext(t.Context(), "UPDATE identity_start_options SET options=? WHERE driver='claude'", damaged); err != nil {
			t.Fatal(err)
		}
		if got := read(core.DriverClaude); got.Options != nil {
			t.Errorf("%s = %+v", damaged, *got.Options)
		}
	}
	if _, err := store.db.ExecContext(t.Context(), "DELETE FROM identities WHERE id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	if got := read(core.DriverCodex); got.Options != nil {
		t.Fatalf("the record outlived its member: %+v", got)
	}
}
