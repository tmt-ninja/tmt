#!/bin/sh
# Build a candidate from the same browser output supplied to the Rust archive.
# Separate staging directories keep simultaneous builds and source trees apart.
set -eu
if [ "$#" != 2 ]; then
  echo 'Usage: go/scripts/build-colab.sh APP_DIST OUTPUT' >&2
  exit 2
fi
app=$(CDPATH='' cd -- "$1" && pwd -P)
out=$(CDPATH='' cd -- "$(dirname -- "$2")" && pwd -P)/$(basename -- "$2")
cd "$(dirname -- "$0")/.."
stage=$(mktemp -d ./cmd/.colab-build.XXXXXX)
trap 'rm -rf "$stage"' EXIT
cp cmd/tmt-colab/main.go "$stage/"
cp -R "$app" "$stage/app"
cat > "$stage/embedded.go" <<'GO'
package main

import (
    "embed"
    "io/fs"
)

//go:embed all:app
var files embed.FS

func init() {
    var err error
    app, err = fs.Sub(files, "app")
    if err != nil {
        panic(err)
    }
}
GO
CGO_ENABLED=0 go build -trimpath -o "$out" "$stage"
