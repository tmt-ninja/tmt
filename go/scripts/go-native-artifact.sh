#!/bin/sh
# Build the Go CLI, Ops, Digest, Remote, Pages or Herdr release archive for one target. The native
# CLI archive contains tmt-cli-<target>.tar.gz holding the top directory
# tmt-cli-<target>/ with tmt (go build -tags nativecompat ./cmd/tmt), LICENSE,
# NATIVE-INSTALL.md, THIRD-PARTY-NOTICES.txt and the Go tmt-driver-herdr.
# Non-publishing: it writes only under <out-dir>. The isolated tmt-go build is
# for development only and has no archive (Ben, 2026-12-11, #6938).
#
# Usage: go/scripts/go-native-artifact.sh [--ops|--digest|--remote|--page|--driver-herdr] [--notices-only] [--rehearsal-index-key <key>] <target> <version> <out-dir>
#
# --rehearsal-index-key builds the CLI as a rehearsal build (#8127): the one
# release-index public key (base64url) it pins is the throwaway key of a
# rehearsal job, never the release key, and every refusal and --version say
# "rehearsal build". No script or workflow step that makes a published asset
# passes it (go/internal/archtest checks); the CLI product alone accepts it.
#
# Needs the pinned Go toolchain. Notices cover the target-specific Go
# modules linked into both executables and the Go distribution license.
# A linked module without a license stops the build.
set -eu

product=cli
case "${1:-}" in
  --page) product=page; package=colabcmd; shift ;;
  --remote) product=remote; package=remotecmd; shift ;;
  --ops) product=ops; package=ops; shift ;;
  --digest) product=digest; package=digestcmd; shift ;;
  --driver-herdr) product=driver-herdr; shift ;;
esac
notices_only=false
if [ "${1:-}" = --notices-only ]; then
  notices_only=true
  shift
fi
rehearsal_key=
if [ "${1:-}" = --rehearsal-index-key ]; then
  [ "$#" -ge 2 ] || { echo '--rehearsal-index-key needs a public key.' >&2; exit 2; }
  [ "$product" = cli ] || { echo 'Only the CLI is built as a rehearsal build.' >&2; exit 2; }
  rehearsal_key=$2
  printf '%s' "$rehearsal_key" | grep -Eq '^[A-Za-z0-9_-]{43}$' || {
    echo 'A rehearsal index key is 32 bytes, base64url without padding.' >&2
    exit 2
  }
  shift 2
fi
if [ "$#" -ne 3 ]; then
  echo 'Usage: go/scripts/go-native-artifact.sh [--ops|--digest|--remote|--page|--driver-herdr] [--notices-only] [--rehearsal-index-key <key>] <target> <version> <out-dir>' >&2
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
rehearsal_flags=
if [ -n "$rehearsal_key" ]; then
  tags="$tags,releaserehearsal"
  rehearsal_flags=" -X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalIndexKey=$rehearsal_key"
fi
if [ "$product" != cli ]; then
  name="tmt-$product-$target" binary="tmt-$product"
  set -- "./cmd/$binary"
  if [ "$product" = page ]; then set -- ./cmd/tmt-colab; fi
  if [ "$product" = driver-herdr ]; then
    test "$(cat "$repo/go/cmd/tmt-driver-herdr/VERSION")" = "$version" || {
      echo "Herdr VERSION differs from the requested driver version." >&2
      exit 1
    }
  fi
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

if [ "$product" != cli ] && [ "$product" != driver-herdr ]; then
  : "${TMT_RELEASE_VERSION_STATE:?Go extension requires the captured extension declaration.}"
  node "${TMT_RELEASE_TOOLING_ROOT:-$repo}/typescript/scripts/release-declaration.mjs" verify "$repo" "$TMT_RELEASE_VERSION_STATE" "$product"
  test "$(cat "$repo/go/internal/$package/VERSION")" = "$version"
fi
# Every product uses the native-compatible Go build.
(
  cd "$repo/go"
  export CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch
  if [ "$product" = driver-herdr ]; then
    go build -trimpath -tags "$tags" -ldflags '-s -w' -o "$stage/$binary" ./cmd/tmt-driver-herdr
  elif [ "$product" = page ]; then
    app="$repo/extensions/tmt-colab/typescript/app/dist"
    test -s "$app/index.html" && test -d "$app/assets" && test -s "$app/THIRD-PARTY-NOTICES.txt" || {
      echo "Pages needs the complete app build and its notices." >&2
      exit 1
    }
    cat "$app/THIRD-PARTY-NOTICES.txt" >> "$notices"
    sh scripts/build-colab.sh "$app" "$stage/$binary" "$version"
  elif [ "$product" != cli ]; then
    go build -trimpath -tags "$tags" -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/$package.Version=$version" -o "$stage/$binary" "./cmd/$binary"
  else
    go build -trimpath -tags "$tags" \
      -ldflags "-s -w -X github.com/tmt-ninja/tmt/go/internal/cli.Version=$version$rehearsal_flags" \
      -o "$stage/$binary" ./cmd/tmt
    go build -trimpath -tags "$tags" -ldflags '-s -w' \
      -o "$stage/tmt-driver-herdr" ./cmd/tmt-driver-herdr
  fi
)

cp "$notices" "$stage/THIRD-PARTY-NOTICES.txt"
cp "$notices" "$out/$target-notices.txt"
cp "$repo/LICENSE" "$stage/LICENSE"
cp "$repo/go/scripts/archive/NATIVE-INSTALL.md" "$stage/$doc"
chmod 0755 "$stage" "$stage/$binary"
chmod 0644 "$stage/LICENSE" "$stage/$doc" "$stage/THIRD-PARTY-NOTICES.txt"

# The archive: the same names and order as the native CLI archive.
archive="$out/$name.tar.gz"
set -- "$name" "$name/LICENSE" "$name/$binary" "$name/$doc" "$name/THIRD-PARTY-NOTICES.txt"
if [ "$product" != cli ] && [ "$product" != driver-herdr ]; then
  cp "$repo/rust/target/native-declaration/TMT-USES.json" "$stage/TMT-USES.json"
  if [ "$product" = ops ] || [ "$product" = digest ] || [ "$product" = page ]; then
    source_dir=$binary
    if [ "$product" = page ]; then source_dir=tmt-colab; fi
    cp -R "$repo/extensions/$source_dir/skills" "$stage/skills"
  fi
  chmod 0644 "$stage/TMT-USES.json"
  set -- "$name"
elif [ "$product" = cli ]; then
  chmod 0755 "$stage/tmt-driver-herdr"
  set -- "$@" "$name/tmt-driver-herdr"
fi
mac_flags=''
if [ "$(uname -s)" = Darwin ]; then
  mac_flags='--no-xattrs --no-mac-metadata'
fi
(
  cd "$work"
  if [ "$product" = cli ] || [ "$product" = driver-herdr ]; then mac_flags="$mac_flags --no-recursion"; fi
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
