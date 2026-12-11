package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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

func TestNeutralPathPreservesAccessAndMissingErrors(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+t.TempDir())
	const name = "scenario-command"
	path := filepath.Join(bin, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err := replaceNeutral([]string{name}, nil)
	if _, code, _ := process.ErrorNumber(err); code != "EACCES" {
		t.Errorf("denied command = %v (%s), want EACCES", err, code)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	err = replaceNeutral([]string{name}, nil)
	if _, code, _ := process.ErrorNumber(err); code != "ENOENT" {
		t.Errorf("missing command = %v (%s), want ENOENT", err, code)
	}
}
