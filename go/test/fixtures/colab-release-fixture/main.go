// Command colab-release-fixture is tmt-colab with a minimal browser app. It
// takes its version from the receipt of the release folder it runs from, so one
// build stands for every release of an upgrade test.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/colabcmd"
)

func main() {
	if err := release(); err != nil {
		fmt.Fprintln(os.Stderr, "colab-release-fixture:", err)
		os.Exit(2)
	}
	file := func(text string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(text)} }
	os.Exit(colabcmd.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, fstest.MapFS{
		"app/index.html": file("<head></head>"), "app/reader.html": file("<head></head>"),
		"app/renderer.html": file("opaque"), "app/mockup-renderer.html": file("opaque"),
		"app/assets/owner.js": file("owner"), "app/assets/app.css": file("body{}"),
		"chrome.css": file("body{}"), "brand.svg": file("<svg/>"),
	}))
}

// release reads the version, and records each start of a serve in the install's
// "served" file: the process keeps its PID when it moves to another release.
func release() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	raw, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err != nil {
		return err
	}
	var receipt struct{ Version string }
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return err
	}
	colabcmd.Version = receipt.Version
	if !slices.Contains(os.Args, "--foreground") {
		return nil
	}
	log, err := os.OpenFile(filepath.Join(dir, "../../served"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(log, receipt.Version); err != nil {
		log.Close()
		return err
	}
	return log.Close()
}
