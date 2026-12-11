#!/bin/sh
# Install the pinned published Rust CLI (go/test/parity/native-release.pins)
# for this runner's target into <out-dir>: download the release archive,
# check its pinned sha256, extract it, and print the path of its tmt. The
# archive's other files (tmt-driver-herdr, notices) stay beside it. No Rust
# toolchain, no source build; writes only under <out-dir>.
#
# Usage: go/scripts/native-release-oracle.sh <out-dir>
set -eu

if [ "$#" -ne 1 ]; then
  echo 'Usage: go/scripts/native-release-oracle.sh <out-dir>' >&2
  exit 2
fi
pins=$(CDPATH='' cd -- "$(dirname -- "$0")/../test/parity" && pwd -P)/native-release.pins
release=$(sed -n 's/^# release \(v[0-9][0-9A-Za-z.-]*\)$/\1/p' "$pins")
case $(uname -s)/$(uname -m) in
  Darwin/arm64) key=darwin/arm64 ;;
  Linux/aarch64 | Linux/arm64) key=linux/arm64 ;;
  Linux/x86_64) key=linux/amd64 ;;
  *) echo "No pinned native release for $(uname -s)/$(uname -m)" >&2; exit 2 ;;
esac
line=$(grep "^$key " "$pins") || { echo "No pin for $key" >&2; exit 2; }
archive=$(printf '%s\n' "$line" | cut -d' ' -f2)
digest=$(printf '%s\n' "$line" | cut -d' ' -f3)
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
[ -f "$work/$root/tmt" ] && [ ! -L "$work/$root/tmt" ] || { echo "$archive holds no tmt" >&2; exit 1; }
rm -rf "${out:?}/$root"
mv "$work/$root" "$out/$root"
printf '%s\n' "$out/$root/tmt"
