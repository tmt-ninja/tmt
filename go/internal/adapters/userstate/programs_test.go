package userstate

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestProgramsAreApprovedOneByOneAndWithdrawn(t *testing.T) {
	root, dir := world(t)
	want := func(of home.Root, program Program, approved bool) {
		t.Helper()
		if ReadPrograms(of).Approved(program) != approved {
			t.Errorf("%s %s in %s: approved = %t, want %t", program.Kind, program.Name, of.Dir, !approved, approved)
		}
	}
	driver, hooks := NewProgram(Driver, "same", []byte("entry")), NewProgram(Hooks, "same", []byte("entry"))
	want(root, driver, false)
	if err := ForgetProgram(t.Context(), root, Driver, "same"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".local")); !os.IsNotExist(err) {
		t.Fatal("withdrawing nothing created the state folder")
	}
	if err := ApprovePrograms(t.Context(), root, driver); err != nil {
		t.Fatal(err)
	}
	want(root, driver, true)
	want(root, hooks, false)
	want(root, NewProgram(Driver, "same", []byte("changed entry")), false)
	want(root, Program{Kind: Driver, Name: "other"}, false)
	want(home.Root{Dir: filepath.Join(dir, "other")}, driver, false)
	if err := ApprovePrograms(t.Context(), root, hooks); err != nil {
		t.Fatal(err)
	}
	if err := ForgetProgram(t.Context(), root, Driver, "same"); err != nil {
		t.Fatal(err)
	}
	want(root, driver, false)
	want(root, hooks, true)

	// A damaged record approves nothing, and a new approval replaces it.
	at, err := locate(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at.parent, at.name, programsName+".json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	want(root, hooks, false)
	if err := ApprovePrograms(t.Context(), root, driver); err != nil {
		t.Fatal(err)
	}
	want(root, driver, true)
}

func TestApprovalsAtTheSameTimeAreAllKept(t *testing.T) {
	root, _ := world(t)
	var programs []Program
	var group sync.WaitGroup
	for i := range 12 {
		program := NewProgram(Driver, fmt.Sprintf("d%d", i), []byte("entry"))
		programs = append(programs, program)
		group.Go(func() {
			if err := ApprovePrograms(t.Context(), root, program); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	for _, program := range programs {
		if !ReadPrograms(root).Approved(program) {
			t.Errorf("%s was lost", program.Name)
		}
	}
}
