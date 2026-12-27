package main

import (
	"github.com/tmt-ninja/tmt/go/internal/pagecmd"
	"io/fs"
	"os"
)

// The candidate package build supplies the frozen browser tree.
var app fs.FS

func main() { os.Exit(pagecmd.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, app)) }
