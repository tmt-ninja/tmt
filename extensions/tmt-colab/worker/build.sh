#!/bin/sh
# Build the local share Worker. Its host supplies the browser assets separately.
set -eu
if [ "$#" != 1 ] || [ -z "$1" ]; then
  echo 'Usage: sh extensions/tmt-colab/worker/build.sh OUTPUT' >&2
  exit 2
fi
mkdir -p -- "$1"
out=$(CDPATH='' cd -- "$1" && pwd -P)
cd "$(dirname -- "$0")"
if [ "$out" = "$(pwd -P)" ]; then
  echo 'Use a separate output directory.' >&2
  exit 2
fi
# Keep the document and sandbox policies under their existing owner.
policies=../../../go/internal/adapters/colab/serve/assets.go
for name in policy rendererPolicy; do
  grep "^const $name = " "$policies"
done > "$out/worker.mjs"
cat worker.mjs >> "$out/worker.mjs"
# The Go runtime and compiled module exist only in the output directory.
# Import them there so the source tree needs no generated files.
{
  echo "import './wasm_exec.js';"
  echo "import module from './page.wasm';"
  echo
  cat bridge.mjs
} > "$out/bridge.mjs"
cp access.mjs door.mjs limits.mjs mac.mjs tabs.mjs files.mjs "$out/"
cd ../../../go
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/"
GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o "$out/page.wasm" ./cmd/tmt-colab/worker
