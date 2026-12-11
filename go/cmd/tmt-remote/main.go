package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/remotecmd"
)

func main() {
	os.Exit(remotecmd.Run(os.Args[1:], os.Stdout, os.Stderr))
}
