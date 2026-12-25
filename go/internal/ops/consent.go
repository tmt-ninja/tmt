package ops

import (
	"bufio"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Consent to a planned change (consent.rs): --yes, a person to ask, or neither.
type Consent uint8

const (
	ConsentGiven Consent = iota
	ConsentAsk
	ConsentUnavailable
)

// NewConsent decides from --yes and whether a person can answer.
func NewConsent(yes bool, prompt clistyle.Mode) Consent {
	switch {
	case yes:
		return ConsentGiven
	case prompt == clistyle.Interactive:
		return ConsentAsk
	}
	return ConsentUnavailable
}

// asker reads one answer; the prompt stays on standard error.
type asker struct {
	stdin  io.Reader
	stderr io.Writer
}

func (a asker) ask(consent Consent, plan, question string) *SquadError {
	switch consent {
	case ConsentGiven:
		return nil
	case ConsentUnavailable:
		return hintedError("SQUAD_CONSENT_REQUIRED", "Nothing was changed.", " ", "Nobody can answer the question here. Look at the plan with --print, then run it again with --yes.")
	}
	if err := sys.WriteQuestion(a.stdin, a.stderr, plan+"\n"+question+" [y/N] "); err != nil {
		return newError("SQUAD_CONSENT_REQUIRED", "Nothing was changed: the question could not be shown. Run it again, or add --yes.")
	}
	answer, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return newError("SQUAD_CONSENT_REQUIRED", "Nothing was changed: no answer came. Run it again and answer, or add --yes.")
	}
	switch strings.TrimSpace(answer) {
	case "y", "Y", "yes":
		return nil
	}
	return newError("SQUAD_CONSENT_REQUIRED", "Nothing was changed: you said no.")
}
