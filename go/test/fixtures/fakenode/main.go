// Command fakenode stands in for Node.js under the name node, so a private
// npm Codex package layout runs like native's codex_launcher.rs fixture
// (`#!/usr/bin/env node` codex.js spawning the native provider) without a
// real Node.js. It runs `node <script> <args...>` by spawning the private
// provider named by TMT_GO_FAKE_NODE_TARGET with the arguments after the
// script, and ends with the child's exit code. Like Node.js, it keeps the
// default Ctrl-C behavior itself, so the terminal's interrupt ends it by
// signal with its provider; a provider ended by any other signal alone is
// reported as status 1 (fixtures may not import syscall or internal/sys).
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func main() {
	target := os.Getenv("TMT_GO_FAKE_NODE_TARGET")
	// The kernel passes the script as invoked, so a bin/codex symlink arrives
	// unresolved; Node.js follows it to the package's codex.js.
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "fake node requires a script")
		os.Exit(1)
	}
	script, err := filepath.EvalSymlinks(os.Args[1])
	if !filepath.IsAbs(target) || err != nil || filepath.Base(script) != "codex.js" {
		fmt.Fprintln(os.Stderr, "fake node requires a private codex.js script and an explicit target")
		os.Exit(1)
	}
	child := exec.Command(target, os.Args[2:]...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = child.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		os.Exit(0)
	case errors.As(err, &exit):
		if code := exit.ExitCode(); code >= 0 {
			os.Exit(code)
		}
		fmt.Fprintln(os.Stderr, exit)
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
