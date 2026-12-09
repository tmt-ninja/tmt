#!/bin/sh
# Build the Go CLI's native release archive for one target, with the native
# CLI archive's inventory: tmt-cli-<target>.tar.gz holding the top directory
# tmt-cli-<target>/ with tmt, LICENSE, NATIVE-INSTALL.md,
# THIRD-PARTY-NOTICES.txt and the Rust companion tmt-driver-herdr, built as
# scripts/build-native-artifact.sh builds it. Non-publishing: it writes only
# under <out-dir>.
#
# Usage: go/scripts/go-native-artifact.sh [--isolated] <target> <version> <out-dir>
#
# --isolated builds the default (isolated) flavor for the tmt-go prerelease
# channel instead: tmt-go-<target>.tar.gz holding tmt-go-<target>/ with
# LICENSE, tmt-go, TMT-GO-INSTALL.md and THIRD-PARTY-NOTICES.txt; no Herdr
# companion (the herdr driver ships only with a managed native install).
# Needs Go, Rust 1.97.0 with <target>, cargo-about 0.9.2 on PATH (the Herdr
# companion's notices) and, for the musl targets, musl-tools.
#
# Notices: the Go modules linked into tmt (go list -deps for the target and
# the nativecompat build), each with the license files its module ships,
# plus the Go distribution's own LICENSE for the standard library and
# runtime; then the Herdr companion's notices from cargo-about, as today. A
# linked module without a license file stops the build.
set -eu

isolated=false
if [ "${1:-}" = --isolated ]; then
  isolated=true
  shift
fi
if [ "$#" -ne 3 ]; then
  echo 'Usage: go/scripts/go-native-artifact.sh [--isolated] <target> <version> <out-dir>' >&2
  exit 2
fi
target=$1
version=$2
out=$3
case "$target" in
  aarch64-apple-darwin) goos=darwin goarch=arm64 ;;
  aarch64-unknown-linux-musl) goos=linux goarch=arm64 ;;
  x86_64-unknown-linux-musl) goos=linux goarch=amd64 ;;
  *) echo "Unsupported native target: $target" >&2; exit 2 ;;
esac
printf '%s' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || {
  echo "Invalid version: $version" >&2
  exit 2
}
repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
mkdir -p "$out"
out=$(CDPATH='' cd -- "$out" && pwd -P)
if [ "$isolated" = true ]; then
  name="tmt-go-$target" binary=tmt-go tags='' doc=TMT-GO-INSTALL.md
else
  name="tmt-cli-$target" binary=tmt tags=nativecompat doc=NATIVE-INSTALL.md
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/go-native-artifact.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
stage="$work/$name"
mkdir "$stage"

# The Go executable: the native-compatible or the isolated flavor, statically linked.
(
  cd "$repo/go"
  CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -tags "$tags" \
    -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/cli.Version=$version" \
    -o "$stage/$binary" ./cmd/tmt-go
)

if [ "$isolated" = false ]; then
  # The companion, from its Rust package exactly as build-native-artifact.sh :61-65.
  (
    cd "$repo/rust"
    cargo build --locked -p tmt-driver-herdr --bin tmt-driver-herdr \
      --profile dist --target "$target" --target-dir "$repo/rust/target" 1>&2
  )
  cp "$repo/rust/target/$target/dist/tmt-driver-herdr" "$stage/tmt-driver-herdr"
fi

# Notices, Go part.
notices="$work/THIRD-PARTY-NOTICES.txt"
{
  if [ "$isolated" = true ]; then
    printf '%s\n\n' 'Third-party notices for tmt-go.'
  else
    printf '%s\n\n' 'Third-party notices for tmt (Go) and its companion tmt-driver-herdr.'
  fi
  printf '%s\n' '==== Go standard library and runtime ===='
  cat "$(go env GOROOT)/LICENSE"
  printf '\n'
} > "$notices"
modules=$(
  cd "$repo/go" &&
    CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go list -deps -tags "$tags" \
      -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}{{end}}{{end}}' ./cmd/tmt-go |
    sort -u
)
for module in $modules; do
  dir=$(cd "$repo/go" && go mod download -json "$module" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)",*$/\1/p')
  test -n "$dir" && test -d "$dir" || { echo "No module directory for $module" >&2; exit 1; }
  found=false
  for file in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
    [ -f "$file" ] || continue
    if [ "$found" = false ]; then
      printf '==== %s ====\n' "$module" >> "$notices"
      found=true
    fi
    {
      printf -- '---- %s ----\n' "${file##*/}"
      cat "$file"
      printf '\n'
    } >> "$notices"
  done
  [ "$found" = true ] || { echo "Go module $module ships no license file." >&2; exit 1; }
done

if [ "$isolated" = false ]; then
  # Notices, the Rust companion's part, from cargo-about as today.
  "$repo/scripts/build-native-artifact.sh" --rust-notices-only "$target" driver-herdr
  {
    printf '%s\n' '==== tmt-driver-herdr (Rust) ===='
    cat "$repo/rust/target/native-notices/THIRD-PARTY-NOTICES.txt"
  } >> "$notices"
fi

cp "$notices" "$stage/THIRD-PARTY-NOTICES.txt"
cp "$notices" "$out/$target-notices.txt"
cp "$repo/LICENSE" "$stage/LICENSE"
if [ "$isolated" = true ]; then
  cp "$repo/go/scripts/TMT-GO-INSTALL.md" "$stage/$doc"
else
  cp "$repo/rust/archive/NATIVE-INSTALL.md" "$stage/$doc"
fi
chmod 0755 "$stage" "$stage/$binary"
chmod 0644 "$stage/LICENSE" "$stage/$doc" "$stage/THIRD-PARTY-NOTICES.txt"

# The archive: the same names and order as the native CLI archive.
archive="$out/$name.tar.gz"
set -- "$name" "$name/LICENSE" "$name/$binary" "$name/$doc" "$name/THIRD-PARTY-NOTICES.txt"
if [ "$isolated" = false ]; then
  chmod 0755 "$stage/tmt-driver-herdr"
  set -- "$@" "$name/tmt-driver-herdr"
fi
mac_flags=''
if [ "$(uname -s)" = Darwin ]; then
  mac_flags='--no-xattrs --no-mac-metadata'
fi
(
  cd "$work"
  # shellcheck disable=SC2086 # mac_flags is two fixed words or empty.
  COPYFILE_DISABLE=1 tar $mac_flags --no-recursion -czf "$archive" "$@"
)
if command -v sha256sum >/dev/null 2>&1; then
  sum=$(sha256sum < "$archive")
else
  sum=$(shasum -a 256 < "$archive")
fi
# cargo-dist ends the checksum file with one empty line.
printf '%s *%s\n\n' "${sum%% *}" "$name.tar.gz" > "$archive.sha256"
echo "Built $archive" >&2
