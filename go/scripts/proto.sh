#!/bin/sh
# Run the pinned buf over contracts/proto, the browser<->tmt wire (#6938).
#
# Usage: go/scripts/proto.sh lint | breaking <against-git-ref> | generate | check
#
# buf and the Go code generators are pinned as tools in go/tools/proto/go.mod,
# a module of their own so their dependencies never enter the shipped tmt. They
# are built into a private temporary directory per run. protoc-gen-es is
# @tmt/wire's locked devDependency. check regenerates and fails when the
# committed generated Go or TypeScript differs.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
bin=$(mktemp -d "${TMPDIR:-/tmp}/tmt-proto.XXXXXX")
trap 'rm -rf -- "$bin"' EXIT
for tool in github.com/bufbuild/buf/cmd/buf google.golang.org/protobuf/cmd/protoc-gen-go connectrpc.com/connect/cmd/protoc-gen-connect-go; do
  go -C "$repo/go/tools/proto" build -trimpath -o "$bin/" "$tool"
done
PATH=$bin:$repo/typescript/packages/wire/node_modules/.bin:$PATH
cd "$repo/contracts/proto"
case ${1:-} in
  lint)
    buf lint
    ;;
  breaking)
    [ "$#" -eq 2 ] || { echo 'Usage: go/scripts/proto.sh breaking <against-git-ref>' >&2; exit 2; }
    buf breaking --against "$repo/.git#ref=$2,subdir=contracts/proto"
    ;;
  generate)
    buf generate
    ;;
  check)
    buf generate
    changes=$(git -C "$repo" status --porcelain -- go/internal/wire/gen typescript/packages/wire/src/gen)
    if [ -n "$changes" ]; then
      printf '%s\n' "$changes" >&2
      echo 'Generated wire code differs from contracts/proto; run go/scripts/proto.sh generate.' >&2
      exit 1
    fi
    ;;
  *)
    echo 'Usage: go/scripts/proto.sh lint | breaking <against-git-ref> | generate | check' >&2
    exit 2
    ;;
esac
