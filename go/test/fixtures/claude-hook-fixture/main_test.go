package main

import (
	"slices"
	"strings"
	"testing"
)

func TestScriptedFixtureKeepsScenarioArguments(t *testing.T) {
	want := []string{"/cli", "/scenario", "/report", "--listen"}
	args := []string{"--no-daemon", "--add-dir", "/private-state"}
	args = append(args, want...)
	args = append(args, "-c", "hooks={Stop=[]}")
	got, err := scriptedLaunchOptions(args, new(map[string]any))
	if err != nil || !slices.Equal(want, got) {
		t.Fatalf("scripted options = %q, %v", got, err)
	}
	if _, err := scriptedLaunchOptions([]string{"--no-daemon", "--add-dir", "relative"}, new(map[string]any)); err == nil {
		t.Fatal("accepted a relative managed state root")
	}
}

func TestDeliveryReceiptEndsOnTheClosingLine(t *testing.T) {
	input := strings.NewReader("first\r\nAnswer each request with its own reply command above (add --quiet if you only confirm); chat output does not answer it.\nignored\n")
	lines, err := receiveDelivery(input)
	if err != nil || len(lines) != 2 || lines[0] != "first" {
		t.Fatalf("delivery lines = %q, %v", lines, err)
	}
}
