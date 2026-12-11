#!/bin/sh
# Build the shipped Go tmt (-tags nativecompat) for tests and CI, at the
# version the workspace declares, statically linked.
#
# Usage: go/scripts/build-cli.sh <out-file> [<goos>/<goarch>] [<version>]
#
# The target defaults to the host. The version defaults to the workspace
# version in rust/Cargo.toml, which the release injection also edits, so an
# injected checkout builds the injected version. A host build is checked
# with tmt --version before it is accepted.
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 3 ]; then
  echo 'Usage: go/scripts/build-cli.sh <out-file> [<goos>/<goarch>] [<version>]' >&2
  exit 2
fi
out=$1
target=${2:-}
repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
version=${3:-$(sed -n '/^\[workspace\.package\]/,/^\[/s/^version = "\(.*\)"$/\1/p' "$repo/rust/Cargo.toml")}
printf '%s' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$' || {
  echo "Invalid version: $version" >&2
  exit 2
}
mkdir -p "$(dirname -- "$out")"
out=$(CDPATH='' cd -- "$(dirname -- "$out")" && pwd -P)/$(basename -- "$out")
host=$(cd "$repo/go" && go env GOOS)/$(cd "$repo/go" && go env GOARCH)
target=${target:-$host}
(
  cd "$repo/go"
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -trimpath -tags nativecompat \
    -ldflags "-X github.com/tmt-ninja/tmt/go/internal/cli.Version=$version" -o "$out" ./cmd/tmt
)
if [ "$target" = "$host" ]; then
  reported=$("$out" --version)
  if [ "$reported" != "$version" ]; then
    echo "Built tmt reports $reported, expected $version." >&2
    exit 1
  fi
fi
echo "Built Go tmt $version for $target at $out" >&2
