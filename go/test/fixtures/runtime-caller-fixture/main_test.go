package main

import (
	"io"
	"strings"
	"testing"
)

func TestAcknowledgementLeavesBufferedInput(t *testing.T) {
	const input = "input\x00bytes"
	reader := strings.NewReader("ready\n" + input)
	if err := acknowledge(reader); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != input {
		t.Fatalf("input = %q, %v", got, err)
	}
}

func TestAcknowledgementRefusesInvalidAndIncompleteInput(t *testing.T) {
	for _, input := range []string{"wrong\n", "ready"} {
		if err := acknowledge(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
