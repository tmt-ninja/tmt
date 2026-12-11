package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const herdrKeyScope = "every client attached to that Herdr server returns to the board"

type herdrKeysInstallReport struct {
	Keys install.HerdrKeysReport `json:"herdrKeys"`
}

func (r herdrKeysInstallReport) JSON() any                  { return r }
func (r herdrKeysInstallReport) HumanStream() output.Stream { return output.Stdout }
func (r herdrKeysInstallReport) ExitStatus() int            { return 0 }

func (r herdrKeysInstallReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	switch r.Keys.Status {
	case "installed", "refreshed":
		verb := "Added"
		if r.Keys.Status == "refreshed" {
			verb = "Refreshed"
		}
		if err := clistyle.WriteSuccess(w, terminal, verb+" the Herdr back key (prefix+G) in "+r.Keys.Path); err != nil {
			return err
		}
	case "current":
		if _, err := fmt.Fprintln(w, "The Herdr back key is current in "+r.Keys.Path); err != nil {
			return err
		}
	case "printed":
		if _, err := fmt.Fprintf(w, "Not written (%s). To add the back key, put this block in %s:\n\n%s\n",
			*r.Keys.Reason, r.Keys.Path, r.Keys.Block); err != nil {
			return err
		}
	}
	if err := clistyle.WriteHint(w, terminal, herdrKeyScope); err != nil {
		return err
	}
	if r.Keys.Status != "current" {
		return clistyle.WriteHint(w, terminal, "run herdr server reload-config to load it")
	}
	return nil
}

func (app application) runHerdrKeysInstall(ctx context.Context, inv invocation, stderr io.Writer) output.Report {
	report, err := install.InstallHerdrKeys(ctx, func(path, block string) (bool, error) {
		if inv.has("yes") {
			return true, nil
		}
		diagnostics, _ := stderr.(*os.File)
		if clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostics).Prompt() != clistyle.Interactive {
			return false, nil
		}
		question := "Herdr back key preview:\n  path: " + path +
			"\n  scope: prefix+G returns to the board after a jump; " + herdrKeyScope + "\n" +
			block + "Add this block to your Herdr configuration"
		return askOrchWriteConsent(app.stdin, stderr, question, "The Herdr configuration was not changed.")
	})
	if err != nil {
		var failure *install.HerdrKeysError
		if errors.As(err, &failure) {
			return bindingFailure(failure.Code, failure.Message, 1)
		}
		return bindingFailure("ERROR", err.Error(), 1)
	}
	return herdrKeysInstallReport{Keys: report}
}
