#!/bin/sh
# Build a single-platform image with the same CLI, browser bundle and decoder
# as the native build. Only the finished executables go to the Docker daemon.
set -eu
if [ "$#" != 1 ] || [ -z "$1" ]; then
  echo 'Usage: sh extensions/tmt-colab/scripts/build-container.sh IMAGE' >&2
  exit 2
fi
cd "$(dirname "$0")/../../.."
arch=$(cd go && go env GOARCH)
case "$arch" in
  amd64|arm64) ;;
  *) echo "Unsupported Linux architecture: $arch" >&2; exit 2 ;;
esac

bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
(cd typescript && pnpm --filter @tmt/colab-app --fail-if-no-match build)
sh go/scripts/build-cli.sh "$bin/tmt" "linux/$arch"
export GOOS=linux GOARCH="$arch" CGO_ENABLED=0
(cd go && go build -trimpath -tags nativecompat -o "$bin/tmt-remote" ./cmd/tmt-remote)
sh go/scripts/build-colab.sh extensions/tmt-colab/typescript/app/dist "$bin/tmt-colab" \
  "$(cat go/internal/colabcmd/VERSION)"
docker build --network none --platform "linux/$arch" -t "$1" -f extensions/tmt-colab/Dockerfile "$bin"
