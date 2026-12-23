#!/bin/sh
# Build the shipped Colab executable from the supplied browser output.
# Separate staging directories keep simultaneous builds and source trees apart.
# With --unpackaged-page-store-on it builds an executable for browser tests whose page
# store is on (#8101) and which may serve a hub (#8764). Its name and version say so, and no release step may name it.
set -eu
pages=
if [ "${1:-}" = --unpackaged-page-store-on ]; then
  pages=1
  shift
fi
if [ "$#" != 2 ] && [ "$#" != 3 ]; then
  echo 'Usage: go/scripts/build-colab.sh [--unpackaged-page-store-on] APP_DIST OUTPUT [VERSION]' >&2
  exit 2
fi
app=$(CDPATH='' cd -- "$1" && pwd -P)
if [ -n "$pages" ] && [ "$(basename -- "$2")" != tmt-colab-unpackaged-page-store-on ]; then
  echo 'The test executable has to be named tmt-colab-unpackaged-page-store-on.' >&2
  exit 2
fi
parent=$(dirname -- "$2")
mkdir -p -- "$parent"
parent=$(CDPATH='' cd -- "$parent" && pwd -P)
out="$parent/$(basename -- "$2")"
cd "$(dirname -- "$0")/.."
version=${3:-$(cat VERSION)}
printf '%s' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$' || {
  echo "Invalid version: $version" >&2
  exit 2
}
stage=$(mktemp -d ./cmd/.colab-build.XXXXXX)
trap 'rm -rf "$stage"' EXIT
cp cmd/tmt-colab/main.go "$stage/"
cp -R "$app" "$stage/app"
# The skill and its references print from the executable, as the archive installs them.
cp -R ../extensions/tmt-colab/skills "$stage/skills"
cp ../design/systems/tmt-gui/generated/bundle.json "$stage/design.json"
ui=../design/browser-ui/generated
src=../extensions/tmt-colab/typescript/app/src
cp "$ui/brand-mark-static.svg" "$stage/brand.svg"
{
  cat "$ui/static.css"
  for file in colab-header reader-style notice-card; do
    printf '\n'
    cat "$src/$file.css"
  done
} > "$stage/chrome.css"
cat > "$stage/embedded.go" <<'GO'
package main

import "embed"

//go:embed all:app chrome.css brand.svg skills design.json
var files embed.FS

func init() { app = files }

GO
tags=nativecompat
if [ -n "$pages" ]; then
  tags="$tags,networkcolab"
  version="$version+unpackaged-page-store-on"
  cat > "$stage/pages.go" <<'GO'
package main

import "github.com/tmt-ninja/tmt/go/test/colabpages"

func init() { colabpages.On() }
GO
fi
CGO_ENABLED=0 go build -trimpath -tags "$tags" \
  -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/colabcmd.Version=$version" -o "$out" "$stage"
if [ -z "${GOOS:-}${GOARCH:-}" ]; then
  reported=$("$out" --version)
  if [ "$reported" != "colab $version" ]; then
    echo "Built tmt-colab reports $reported, expected colab $version." >&2
    exit 1
  fi
fi
