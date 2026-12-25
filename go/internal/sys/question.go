//go:build darwin || linux

package sys

import (
	"io"
	"os"
)

// WriteQuestion shows a question whose answer comes from input. Every question
// goes through it: what was typed or pasted before a question is not its
// answer, so a terminal's waiting input is discarded. That happens right before
// the text appears, as a program may answer as soon as it sees the text. A pipe
// or a file keeps its input.
func WriteQuestion(input io.Reader, out io.Writer, question string) error {
	if terminal, ok := input.(*os.File); ok && terminal != nil && StdioIsTerminal(terminal) {
		if err := DropTerminalInput(terminal); err != nil {
			return err
		}
	}
	_, err := io.WriteString(out, question)
	return err
}
