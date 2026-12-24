package cli

import (
	"context"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

type personAnswer int

const (
	notAsked personAnswer = iota
	saidNo
	saidYes
)

// askPerson asks on the caller's own terminal. An agent, a script and --json
// are not asked, and nothing says yes for them.
func (app application) askPerson(ctx context.Context, json bool, stderr io.Writer) func(string) personAnswer {
	return func(question string) personAnswer {
		diagnostics, ok := stderr.(*os.File)
		if json || !ok || app.stdin == nil || clistyle.DetectInteraction(false, app.stdin, nil, diagnostics).Prompt() != clistyle.Interactive ||
			!app.caller.isPerson(ctx) {
			return notAsked
		}
		if _, err := io.WriteString(stderr, clistyle.Escape(question)+" [y/N] "); err != nil {
			return notAsked
		}
		if yes, err := readConsentAnswer(app.stdin, false); err != nil || !yes {
			return saidNo
		}
		return saidYes
	}
}
