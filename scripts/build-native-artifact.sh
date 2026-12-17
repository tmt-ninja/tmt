#!/bin/sh
set -eu

notices_only=false
frontend_notices=true
case "${1:-}" in
  --notices-only) notices_only=true; shift ;;
  --rust-notices-only) notices_only=true; frontend_notices=false; shift ;;
esac
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  printf '%s\n' 'Usage: scripts/build-native-artifact.sh [--notices-only|--rust-notices-only] <cargo-dist target> [cli|ops|driver-herdr|remote|colab|digest]' >&2
  exit 2
fi
target=$1
product=${2:-cli}
case "$product" in cli|ops|driver-herdr|remote|colab|digest) ;; *) printf '%s\n' 'Unknown native product.' >&2; exit 2 ;; esac
repo=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd -P)
case "$product" in
  cli|ops|remote|digest|driver-herdr)
    case "$product" in
      cli) version_file=go/VERSION; set -- ;;
      ops) version_file=go/internal/ops/VERSION; set -- --ops ;;
      remote|digest) version_file=go/internal/${product}cmd/VERSION; set -- "--$product" ;;
      driver-herdr) version_file=go/cmd/tmt-driver-herdr/VERSION; set -- --driver-herdr ;;
    esac
    if [ "$notices_only" = false ]; then
      echo "Build $product with go/scripts/go-native-artifact.sh $*." >&2
      exit 2
    fi
    exec "$repo/go/scripts/go-native-artifact.sh" "$@" --notices-only "$target" \
      "$(cat "$repo/$version_file")" "$repo/rust/target/native-notices"
    ;;
esac
if [ "$product" = colab ] && [ "$frontend_notices" = true ]; then
  cd "$repo/typescript"
  corepack pnpm@10.33.0 install --frozen-lockfile --ignore-scripts 1>&2
  corepack pnpm@10.33.0 --filter @tmt/colab-app --fail-if-no-match build 1>&2
  TMT_COLAB_APP_DIR="$repo/extensions/tmt-colab/typescript/app/dist"
  export TMT_COLAB_APP_DIR
  # Require the complete app and its browser attribution.
  test -s "$TMT_COLAB_APP_DIR/index.html"
  test -d "$TMT_COLAB_APP_DIR/assets"
  test -s "$TMT_COLAB_APP_DIR/THIRD-PARTY-NOTICES.txt"
fi
if [ "$product" = colab ]; then
  if [ "$notices_only" = false ]; then
    echo 'Build colab with go/scripts/go-native-artifact.sh --colab.' >&2
    exit 2
  fi
  test -s "$repo/go/internal/colabcmd/VERSION"
  "$repo/go/scripts/go-native-artifact.sh" --colab --notices-only "$target" \
    "$(cat "$repo/go/internal/colabcmd/VERSION")" "$repo/rust/target/native-notices"
  if [ "$frontend_notices" = true ]; then
    cat "$TMT_COLAB_APP_DIR/THIRD-PARTY-NOTICES.txt" >> "$repo/rust/target/native-notices/THIRD-PARTY-NOTICES.txt"
  fi
  exit 0
fi
