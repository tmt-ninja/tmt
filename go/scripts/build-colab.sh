#!/bin/sh
# Build the shipped Colab executable from the supplied browser output.
# Separate staging directories keep simultaneous builds and source trees apart.
set -eu
if [ "$#" != 2 ] && [ "$#" != 3 ]; then
  echo 'Usage: go/scripts/build-colab.sh APP_DIST OUTPUT [VERSION]' >&2
  exit 2
fi
app=$(CDPATH='' cd -- "$1" && pwd -P)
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
cp -R ../extensions/tmt-colab/rust/tmt-colab/templates "$stage/templates"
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

//go:embed all:app chrome.css brand.svg skills templates/*.html design.json
var files embed.FS

func init() { app = files }

GO
CGO_ENABLED=0 go build -trimpath -tags nativecompat \
  -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/colabcmd.Version=$version" -o "$out" "$stage"
if [ -z "${GOOS:-}${GOARCH:-}" ]; then
  reported=$("$out" --version)
  if [ "$reported" != "colab $version" ]; then
    echo "Built tmt-colab reports $reported, expected colab $version." >&2
    exit 1
  fi
fi
