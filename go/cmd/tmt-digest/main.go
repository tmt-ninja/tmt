package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/digestcmd"
)

func main() {
	os.Exit(digestcmd.Run(os.Args[1:], os.Stdout, os.Stderr))
}
