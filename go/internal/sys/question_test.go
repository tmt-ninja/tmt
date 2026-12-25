//go:build darwin || linux

package sys

import (
	"bufio"
	"io"
	"os"
	"strings"
	"testing"
)

// A question takes only what comes after it, also of a paste of several lines.
func TestAQuestionTakesOnlyALaterAnswer(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	for _, early := range []string{"y\n", "y", "one\ny\ny\n"} {
		if _, err := master.WriteString(early); err != nil {
			t.Fatal(err)
		}
		var shown strings.Builder
		if err := WriteQuestion(slave, &shown, "Go on? [y/N] "); err != nil || shown.String() != "Go on? [y/N] " {
			t.Fatalf("shown %q: %v", &shown, err)
		}
		if _, err := master.WriteString("n\n"); err != nil {
			t.Fatal(err)
		}
		if answer, err := bufio.NewReader(slave).ReadString('\n'); err != nil || answer != "n\n" {
			t.Errorf("after %q the answer is %q: %v", early, answer, err)
		}
	}

	// What a script pipes in is there before the question, and counts.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := writer.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if err := WriteQuestion(reader, io.Discard, "Go on? [y/N] "); err != nil {
		t.Fatal(err)
	}
	if answer, err := io.ReadAll(reader); err != nil || string(answer) != "y\n" {
		t.Fatalf("the pipe's answer is %q: %v", answer, err)
	}
}
