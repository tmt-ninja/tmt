// Command release-index-keys prints the pinned release-index key set as one
// JSON document for the release workflow's signing self-check. It is a
// private repository helper; no archive or installer ships it.
package main

import (
	"fmt"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func main() {
	document, err := release.IndexKeysDocument()
	if err == nil {
		_, err = fmt.Fprintln(os.Stdout, string(document))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
