#!/usr/bin/env python3
"""Write the tmt-go prerelease installer for one release.

Usage: go-prerelease-installer.py <version> <tag> <distrib-dir> > tmt-go-install.sh

The installer carries each target archive's size and SHA-256, read here from
the built archives, so the bytes it installs are fixed by the installer
itself; TMT_GO_INSTALL_BASE may only change where the same bytes come from.
It installs only <prefix>/lib/tmt-go/<version>/ and the link
<prefix>/bin/tmt-go, beside a native tmt and apart from it.
"""

import hashlib
import re
import sys
from pathlib import Path

TARGETS = (
    "aarch64-apple-darwin",
    "aarch64-unknown-linux-musl",
    "x86_64-unknown-linux-musl",
)

TEMPLATE = r"""#!/bin/sh
# tmt-go @VERSION@ prerelease installer (tag @TAG@). Installs only
# <prefix>/lib/tmt-go/@VERSION@/ and the link <prefix>/bin/tmt-go; never bin/tmt,
# lib/tmt, ~/.config/tmt, provider directories, shell startup files or PATH.
# The prefix is $TMT_GO_PREFIX, else ~/.local.
set -eu

version='@VERSION@'
tag='@TAG@'

fail() {
  printf 'tmt-go install: %s\n' "$1" >&2
  exit 1
}

case "$(uname -s) $(uname -m)" in
  'Darwin arm64') target=aarch64-apple-darwin ;;
  'Darwin x86_64') fail 'Intel macOS is not supported.' ;;
  'Linux aarch64' | 'Linux arm64') target=aarch64-unknown-linux-musl ;;
  'Linux x86_64') target=x86_64-unknown-linux-musl ;;
  *) fail "Unsupported platform: $(uname -s) $(uname -m)." ;;
esac
case "$target" in
@CASES@
esac

prefix=${TMT_GO_PREFIX:-${HOME:?HOME must be set}/.local}
case "$prefix" in
  /*) ;;
  *) fail "The prefix must be an absolute path: $prefix" ;;
esac
base=${TMT_GO_INSTALL_BASE:-https://github.com/tmt-ninja/tmt/releases/download/$tag}
bin="$prefix/bin"
lib="$prefix/lib/tmt-go"
dest="$lib/$version"
link="$bin/tmt-go"
name="tmt-go-$target"

# Only an earlier link of this installer may be replaced.
if [ -L "$link" ]; then
  case "$(readlink "$link")" in
    ../lib/tmt-go/*/tmt-go) ;;
    *) fail "$link exists and is not a tmt-go install link; nothing was changed." ;;
  esac
elif [ -e "$link" ]; then
  fail "$link exists and is not a tmt-go install link; nothing was changed."
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/tmt-go-install.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
archive="$work/$name.tar.gz"
case "$base" in
  file://*) cp "${base#file://}/$name.tar.gz" "$archive" ;;
  https://*) curl --proto '=https' --tlsv1.2 -fsSL -o "$archive" "$base/$name.tar.gz" ;;
  *) fail "Unsupported download base: $base" ;;
esac
[ "$(wc -c < "$archive" | tr -d ' ')" = "$size" ] || fail 'The downloaded archive has the wrong size.'
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum < "$archive")
else
  actual=$(shasum -a 256 < "$archive")
fi
[ "${actual%% *}" = "$sha256" ] || fail 'The downloaded archive has the wrong SHA-256.'
listing=$(tar -tzf "$archive" | tr '\n' ' ')
expected="$name/ $name/LICENSE $name/tmt-go $name/TMT-GO-INSTALL.md $name/THIRD-PARTY-NOTICES.txt "
[ "$listing" = "$expected" ] || fail "Unexpected archive contents: $listing"
tar -xzf "$archive" -C "$work"
if [ -L "$work/$name/tmt-go" ] || [ ! -f "$work/$name/tmt-go" ]; then
  fail 'The archive holds no tmt-go executable.'
fi

mkdir -p "$bin" "$lib"
if [ -e "$dest" ] || [ -L "$dest" ]; then
  if [ -L "$dest" ] || [ ! -d "$dest" ] || ! cmp -s "$dest/tmt-go" "$work/$name/tmt-go"; then
    fail "$dest exists with other contents; nothing was changed."
  fi
  changed=false
else
  stage=$(mktemp -d "$lib/.$version.XXXXXXXX")
  for file in tmt-go LICENSE TMT-GO-INSTALL.md THIRD-PARTY-NOTICES.txt; do
    cp "$work/$name/$file" "$stage/$file"
  done
  chmod 0755 "$stage" "$stage/tmt-go"
  chmod 0644 "$stage/LICENSE" "$stage/TMT-GO-INSTALL.md" "$stage/THIRD-PARTY-NOTICES.txt"
  mv "$stage" "$dest"
  changed=true
fi
# Switch the link atomically on the destination filesystem.
next="$bin/.tmt-go.$$"
ln -s "../lib/tmt-go/$version/tmt-go" "$next"
case "$(uname -s)" in
  Darwin) mv -fh "$next" "$link" ;;
  *) mv -fT "$next" "$link" ;;
esac
if [ "$changed" = true ]; then
  printf 'Installed tmt-go %s at %s\n' "$version" "$link"
else
  printf 'Current tmt-go %s at %s\n' "$version" "$link"
fi
case ":${PATH:-}:" in
  *":$bin:"*) ;;
  *) printf 'Add %s to PATH to run tmt-go.\n' "$bin" ;;
esac
"""


def main(argv):
    if len(argv) != 4:
        raise SystemExit(__doc__)
    version, tag, distrib = argv[1], argv[2], Path(argv[3])
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+-alpha\.[0-9]+", version):
        raise SystemExit(f"Invalid tmt-go prerelease version: {version!r}")
    if tag != f"go-v{version}":
        raise SystemExit(f"Tag {tag!r} is not go-v{version}")
    cases = []
    for target in TARGETS:
        data = (distrib / f"tmt-go-{target}.tar.gz").read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        cases.append(f"  {target}) size={len(data)} sha256={digest} ;;")
    text = (
        TEMPLATE.replace("@VERSION@", version)
        .replace("@TAG@", tag)
        .replace("@CASES@", "\n".join(cases))
    )
    sys.stdout.write(text)


if __name__ == "__main__":
    main(sys.argv)
