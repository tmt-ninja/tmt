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
cp bridge.mjs limits.mjs tabs.mjs files.mjs "$out/"
cd ../../../go
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/"
GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o "$out/page.wasm" ./cmd/tmt-colab/worker
