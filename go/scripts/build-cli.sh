#!/bin/sh
# Build the shipped Go tmt (-tags nativecompat) for tests and CI, at the
# version the workspace declares, statically linked.
#
# Usage: go/scripts/build-cli.sh [--rehearsal <path>.test-only-seed] <out-file> [<goos>/<goarch>] [<version>]
#
# --rehearsal builds a test-only rehearsal CLI (#8127): it also trusts the
# throwaway key of the named seed file, which go/test/rehearsalkey creates
# fresh when missing (mode 0600, never printed). The test fixtures read that
# seed to sign the records of the archives they install. Its refusals say
# "(rehearsal build)"; --version stays plain because fixtures read it. It is
# never shipped (go/internal/archtest).
#
# The target defaults to the host. The version defaults to go/VERSION, the
# CLI's version source, which the release injection also edits, so an
# injected checkout builds the injected version. A host build is checked
# with tmt --version before it is accepted.
set -eu

rehearsal_seed=
if [ "${1:-}" = --rehearsal ]; then
  [ "$#" -ge 2 ] || { echo '--rehearsal needs a <path>.test-only-seed file.' >&2; exit 2; }
  rehearsal_seed=$2
  shift 2
fi
if [ "$#" -lt 1 ] || [ "$#" -gt 3 ]; then
  echo 'Usage: go/scripts/build-cli.sh [--rehearsal <path>.test-only-seed] <out-file> [<goos>/<goarch>] [<version>]' >&2
  exit 2
fi
out=$1
target=${2:-}
repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
version=${3:-$(cat "$repo/go/VERSION")}
printf '%s' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$' || {
  echo "Invalid version: $version" >&2
  exit 2
}
mkdir -p "$(dirname -- "$out")"
out=$(CDPATH='' cd -- "$(dirname -- "$out")" && pwd -P)/$(basename -- "$out")
host=$(cd "$repo/go" && go env GOOS)/$(cd "$repo/go" && go env GOARCH)
target=${target:-$host}
tags=nativecompat
flags="-X github.com/tmt-ninja/tmt/go/internal/cli.Version=$version"
if [ -n "$rehearsal_seed" ]; then
  # An absolute path, because the key tool runs from go/.
  case "$rehearsal_seed" in /*) ;; *) rehearsal_seed=$PWD/$rehearsal_seed ;; esac
  public=$(cd "$repo/go" && go run -trimpath ./test/rehearsalkey "$rehearsal_seed")
  tags=nativecompat,releaserehearsal
  flags="$flags -X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalIndexKey=$public"
  # Fixtures read --version as the version; refusals still say "(rehearsal build)".
  flags="$flags -X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalPlainVersion=1"
fi
(
  cd "$repo/go"
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -trimpath -tags "$tags" \
    -ldflags "$flags" -o "$out" ./cmd/tmt
)
if [ "$target" = "$host" ]; then
  reported=$("$out" --version)
  if [ "$reported" != "$version" ]; then
    echo "Built tmt reports $reported, expected $version." >&2
    exit 1
  fi
fi
echo "Built Go tmt $version for $target at $out" >&2
