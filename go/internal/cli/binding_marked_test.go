package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TMT lost the record of a member whose pane goes on with its mark (#9319). A
// listing names that pane, and the command it names binds the member again.
func TestAListingNamesThePaneThatStillHasTheMark(t *testing.T) {
	server := tmuxtest.Start(t)
	caller := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	copied := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	root, store := bindingCommandWorld(t)
	cli := newBindingCLI(store, func(key string) (string, bool) {
		value, present := map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": caller}[key]
		return value, present
	})
	cli.root = root
	run := func(args ...string) (map[string]any, string) {
		t.Helper()
		inv, failure := parse(append(args, "--json"))
		if failure != nil {
			t.Fatalf("parse %v: %+v", args, failure)
		}
		report := cli.run(t.Context(), inv)
		if report.ExitStatus() != 0 {
			t.Fatalf("%v: %+v", args, report.JSON())
		}
		var text bytes.Buffer
		if err := report.Human(&text); err != nil {
			t.Fatal(err)
		}
		return bindingTestJSON(t, report), text.String()
	}
	listed := func() (map[string]any, string) {
		t.Helper()
		all, text := run("ls")
		return all["identities"].([]any)[0].(map[string]any), text
	}
	run("add", "--save", pane, "Worker One")
	if row, _ := listed(); row["presence"] != "active" || row["marked"] != nil {
		t.Fatalf("a bound member = %+v", row)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		bindings, err := tx.Bindings().List()
		if err != nil {
			return err
		}
		_, err = tx.Bindings().Detach(bindings[0], cli.now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A mark that was copied to another pane proves nothing there.
	mark := strings.TrimSuffix(server.Run("show-options", "-pqv", "-t", pane, tmux.AgentOption), "\n")
	server.Run("set-option", "-p", "-t", copied, tmux.AgentOption, mark)

	row, text := listed()
	want := flavor.Binary + " add --save " + pane + " 'Worker One'"
	if marked, _ := row["marked"].(map[string]any); row["presence"] != "offline" || marked["pane"] != pane || marked["nextStep"] != want {
		t.Fatalf("a lost member = %+v, want pane %s and %q", row, pane, want)
	}
	if !strings.Contains(text, want) {
		t.Errorf("tmt ls does not say %q:\n%s", want, text)
	}
	if one, text := run("ls", "Worker One"); one["marked"] == nil || !strings.Contains(text, want) {
		t.Errorf("one member = %+v\n%s", one, text)
	}
	run("add", "--save", pane, "Worker One") // The command it names.
	if row, _ := listed(); row["presence"] != "active" || row["marked"] != nil {
		t.Fatalf("bound again = %+v", row)
	}
}
