#!/bin/sh
# Install a pinned published release (go/test/parity/native-release.pins) of
# <product> (default tmt) for this runner's target into <out-dir>: download
# the archive, check its pinned sha256, extract it, and print the path of its
# <product> executable. The archive's other files (for tmt, tmt-driver-herdr)
# stay beside it. No Rust toolchain, no source build; writes only under
# <out-dir>.
#
# Usage: go/scripts/native-release-oracle.sh <out-dir> [tmt|tmt-colab|tmt-remote]
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo 'Usage: go/scripts/native-release-oracle.sh <out-dir> [tmt|tmt-colab|tmt-remote]' >&2
  exit 2
fi
product=${2:-tmt}
pins=$(CDPATH='' cd -- "$(dirname -- "$0")/../test/parity" && pwd -P)/native-release.pins
case $(uname -s)/$(uname -m) in
  Darwin/arm64) key=darwin/arm64 ;;
  Linux/aarch64 | Linux/arm64) key=linux/arm64 ;;
  Linux/x86_64) key=linux/amd64 ;;
  *) echo "No pinned native release for $(uname -s)/$(uname -m)" >&2; exit 2 ;;
esac
line=$(grep "^$product [^ ]* $key " "$pins") || { echo "No $product pin for $key" >&2; exit 2; }
release=$(printf '%s\n' "$line" | cut -d' ' -f2)
archive=$(printf '%s\n' "$line" | cut -d' ' -f4)
digest=$(printf '%s\n' "$line" | cut -d' ' -f5)
[ -n "$release" ] && [ -n "$archive" ] && [ "${#digest}" -eq 64 ] || { echo "Malformed pins: $pins" >&2; exit 2; }

mkdir -p "$1"
out=$(CDPATH='' cd -- "$1" && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/native-release-oracle.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
url="https://github.com/tmt-ninja/tmt/releases/download/$release/$archive"
tries=0
until curl --proto '=https' --tlsv1.2 -fsSL -o "$work/$archive" "$url"; do
  tries=$((tries + 1))
  [ "$tries" -lt 3 ] || { echo "Could not download $url" >&2; exit 1; }
  sleep $((tries * 5))
done
if command -v sha256sum >/dev/null 2>&1; then
  sum=$(sha256sum < "$work/$archive")
else
  sum=$(shasum -a 256 < "$work/$archive")
fi
[ "${sum%% *}" = "$digest" ] || { echo "$archive does not match its pinned sha256" >&2; exit 1; }
root=${archive%.tar.gz}
tar -xzf "$work/$archive" -C "$work"
[ -f "$work/$root/$product" ] && [ ! -L "$work/$root/$product" ] || { echo "$archive holds no $product" >&2; exit 1; }
rm -rf "${out:?}/$root"
mv "$work/$root" "$out/$root"
printf '%s\n' "$out/$root/$product"
