package core

import "strconv"

// OrchInputProblem locates a refused plan input. It is an ErrOrchInput, and
// also travels on the RequestFailure of a plan collision; nothing changed.
type OrchInputProblem struct {
	// Field is a path such as schedule.start or members[0].fields; empty for
	// the whole document.
	Field string
	// Reason is empty, unreadable, invalid_json, missing, unknown_field,
	// wrong_type, duplicate or invalid.
	Reason string
	// Line and Column locate a JSON syntax problem, counted from 1 in bytes.
	Line, Column int
	// Expected says what a valid value is, for the message only.
	Expected string
}

func (p *OrchInputProblem) Error() string {
	text := "Invalid plan input"
	switch {
	case p.Field != "":
		text += " at " + p.Field
	case p.Line > 0:
		text += " at line " + strconv.Itoa(p.Line) + ", column " + strconv.Itoa(p.Column)
	}
	text += ": " + map[string]string{
		"empty": "the file is empty", "unreadable": "the file could not be read", "invalid_json": "not valid JSON",
		"missing": "the field is missing", "unknown_field": "unknown field", "wrong_type": "wrong type",
		"duplicate": "duplicate", "invalid": "invalid value",
	}[p.Reason]
	if p.Expected != "" {
		text += "; expected " + p.Expected
	}
	return text + "."
}

// Is keeps every located problem an ErrOrchInput.
func (p *OrchInputProblem) Is(target error) bool { return target == ErrOrchInput }
