#!/bin/sh
# Build one Go archive. Extensions ship their own binary and TMT-USES.json,
# plus skills for Ops. The default product uses the native
# CLI archive's inventory: tmt-cli-<target>.tar.gz holding the top directory
# tmt-cli-<target>/ with tmt (go build -tags nativecompat ./cmd/tmt), LICENSE,
# NATIVE-INSTALL.md, THIRD-PARTY-NOTICES.txt and the Go tmt-driver-herdr.
# Non-publishing: it writes only under <out-dir>. The isolated tmt-go build is
# for development only and has no archive (Ben, 2026-12-11, #6938).
#
# Usage: go/scripts/go-native-artifact.sh [--ops|--remote] [--notices-only] <target> <version> <out-dir>
#
# Needs the pinned Go toolchain. Notices cover the target-specific Go
# modules linked into both executables and the Go distribution license.
# A linked module without a license stops the build.
set -eu

product=cli
if [ "${1:-}" = --ops ]; then
  product=ops
  shift
elif [ "${1:-}" = --remote ]; then
  product=remote
  shift
fi
notices_only=false
if [ "${1:-}" = --notices-only ]; then
  notices_only=true
  shift
fi
if [ "$#" -ne 3 ]; then
  echo 'Usage: go/scripts/go-native-artifact.sh [--ops|--remote] [--notices-only] <target> <version> <out-dir>' >&2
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
name="tmt-cli-$target" binary=tmt tags=nativecompat doc=NATIVE-INSTALL.md
if [ "$product" = ops ]; then
  name="tmt-ops-$target" binary=tmt-ops
  set -- ./cmd/tmt-ops
elif [ "$product" = remote ]; then
  name="tmt-remote-$target" binary=tmt-remote
  set -- ./cmd/tmt-remote
else
  set -- ./cmd/tmt ./cmd/tmt-driver-herdr
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/go-native-artifact.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
stage="$work/$name"
mkdir "$stage"

notices="$work/THIRD-PARTY-NOTICES.txt"
{
  if [ "$product" != cli ]; then
    printf '%s\n\n' "Third-party notices for $binary (Go)."
  else
    printf '%s\n\n' 'Third-party notices for tmt (Go) and its companion tmt-driver-herdr.'
  fi
  printf '%s\n' '==== Go standard library and runtime ===='
  goroot=$(go env GOROOT)
  # Homebrew installs the distribution license beside libexec.
  if [ ! -f "$goroot/LICENSE" ] && [ "${goroot##*/}" = libexec ]; then
    goroot=${goroot%/libexec}
  fi
  cat "$goroot/LICENSE"
  printf '\n'
} > "$notices"
modules=$(
  cd "$repo/go" &&
    CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go list -deps -tags "$tags" \
      -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}{{end}}{{end}}' "$@"
)
modules=$(printf '%s\n' "$modules" | sort -u)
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

if [ "$notices_only" = true ]; then
  cp "$notices" "$out/THIRD-PARTY-NOTICES.txt"
  exit 0
fi

if [ "$product" != cli ]; then
  : "${TMT_RELEASE_VERSION_STATE:?Extension requires the captured extension declaration.}"
  node "${TMT_RELEASE_TOOLING_ROOT:-$repo}/typescript/scripts/release-declaration.mjs" verify "$repo" "$TMT_RELEASE_VERSION_STATE" "$product"
  if [ "$product" = ops ]; then
    test "$(cat "$repo/go/internal/ops/VERSION")" = "$version"
  else
    grep -Fxq "version = \"$version\"" "$repo/extensions/tmt-remote/rust/tmt-remote/Cargo.toml"
  fi
fi
# Every product uses the native-compatible Go build.
(
  cd "$repo/go"
  export CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch
  if [ "$product" = ops ]; then
    go build -trimpath -tags "$tags" -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/ops.Version=$version" -o "$stage/$binary" ./cmd/tmt-ops
  elif [ "$product" = remote ]; then
    go build -trimpath -tags "$tags" -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/remotecmd.Version=$version" -o "$stage/$binary" ./cmd/tmt-remote
  else
    go build -trimpath -tags "$tags" \
      -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/cli.Version=$version" \
      -o "$stage/$binary" ./cmd/tmt
    go build -trimpath -tags "$tags" -ldflags '-s -w' \
      -o "$stage/tmt-driver-herdr" ./cmd/tmt-driver-herdr
  fi
)

cp "$notices" "$stage/THIRD-PARTY-NOTICES.txt"
cp "$notices" "$out/$target-notices.txt"
cp "$repo/LICENSE" "$stage/LICENSE"
cp "$repo/rust/archive/NATIVE-INSTALL.md" "$stage/$doc"
chmod 0755 "$stage" "$stage/$binary"
chmod 0644 "$stage/LICENSE" "$stage/$doc" "$stage/THIRD-PARTY-NOTICES.txt"

# The archive: the same names and order as the native CLI archive.
archive="$out/$name.tar.gz"
set -- "$name" "$name/LICENSE" "$name/$binary" "$name/$doc" "$name/THIRD-PARTY-NOTICES.txt"
if [ "$product" != cli ]; then
  cp "$repo/rust/target/native-declaration/TMT-USES.json" "$stage/TMT-USES.json"
  if [ "$product" = ops ]; then
    cp -R "$repo/extensions/tmt-ops/skills" "$stage/skills"
  fi
  chmod 0644 "$stage/TMT-USES.json"
  set -- "$name"
else
  chmod 0755 "$stage/tmt-driver-herdr"
  set -- "$@" "$name/tmt-driver-herdr"
fi
mac_flags=''
if [ "$(uname -s)" = Darwin ]; then
  mac_flags='--no-xattrs --no-mac-metadata'
fi
(
  cd "$work"
  if [ "$product" = cli ]; then mac_flags="$mac_flags --no-recursion"; fi
  # shellcheck disable=SC2086 # fixed flags only.
  COPYFILE_DISABLE=1 tar $mac_flags -czf "$archive" "$@"
)
if command -v sha256sum >/dev/null 2>&1; then
  sum=$(sha256sum < "$archive")
else
  sum=$(shasum -a 256 < "$archive")
fi
# cargo-dist ends the checksum file with one empty line.
printf '%s *%s\n\n' "${sum%% *}" "$name.tar.gz" > "$archive.sha256"
echo "Built $archive" >&2
