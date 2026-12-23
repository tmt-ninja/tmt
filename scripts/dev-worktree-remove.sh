#!/bin/sh
# Removes a finished linked worktree only when nothing can be lost: it must be
# clean, and the remote must still hold its HEAD, proven by a fresh fetch of
#   - origin/main, or
#   - the branch's upstream on a remote, or
#   - the head of the named PR, which must be merged. A PR branch rebased on the
#     server leaves the local commits "unpushed"; they still count when the PR
#     head has the same patch for every one of them and merging HEAD into it
#     changes nothing. Local merge commits never count this way.
# A refusal is final: stop and ask the maintainer; never remove it by hand or
# with --force.
# Usage: scripts/dev-worktree-remove.sh <worktree-path> [<pr-number>]
set -eu

usage() {
  printf '%s\n' 'Usage: scripts/dev-worktree-remove.sh <worktree-path> [<pr-number>]' >&2
  exit 2
}

[ "$#" -eq 1 ] || [ "$#" -eq 2 ] || usage
path=$1
pr=${2-}
if [ "$#" -eq 2 ]; then
  case $pr in
    '' | *[!0-9]*)
      printf '%s\n' 'The PR number must be digits only.' >&2
      exit 2
      ;;
  esac
fi

refuse() {
  printf 'Not removing %s: %s\nStop and ask the maintainer.\n' "$path" "$1" >&2
  exit 1
}

# Absolute, because the removal below runs from another directory.
path=$(cd "$path" 2> /dev/null && pwd -P) || refuse 'it is not a directory.'
git -C "$path" rev-parse --git-dir > /dev/null 2>&1 || refuse 'it is not a git worktree.'
git_dir=$(git -C "$path" rev-parse --path-format=absolute --git-dir)
common_dir=$(git -C "$path" rev-parse --path-format=absolute --git-common-dir)
[ "$git_dir" != "$common_dir" ] || refuse 'it is the main checkout, not a linked worktree.'

# A stopped rebase can hold commits that HEAD does not reach.
[ ! -e "$git_dir/rebase-merge" ] && [ ! -e "$git_dir/rebase-apply" ] \
  || refuse 'a rebase is in progress.'

changes=$(git -C "$path" status --short --untracked-files=normal) \
  || refuse 'its status cannot be read.'
[ -z "$changes" ] || refuse 'it has uncommitted or untracked changes.'

# Fetches one ref, so a stale remote-tracking ref proves nothing.
fetch() {
  git -C "$path" fetch -q --no-tags "$1" "$2" 2> /dev/null
}

head_is_on() {
  fetch "$1" "$2" && git -C "$path" merge-base --is-ancestor HEAD FETCH_HEAD
}

head_is_on_upstream() {
  branch=$(git -C "$path" symbolic-ref -q --short HEAD) || return 1
  remote=$(git -C "$path" config "branch.$branch.remote") || return 1
  merge=$(git -C "$path" config "branch.$branch.merge") || return 1
  # "." is an upstream in this repository: it exists only on this machine.
  [ "$remote" != . ] && head_is_on "$remote" "$merge"
}

require_merged_pr_holds_head() {
  state=$(cd "$path" && gh api "repos/{owner}/{repo}/pulls/$pr" \
    --jq 'if .merged_at then "MERGED" else (.state | ascii_upcase) end' 2> /dev/null) \
    || state=
  [ "$state" = MERGED ] || refuse "PR $pr is not merged (state: ${state:-unknown})."
  fetch origin "refs/pull/$pr/head" || refuse "the head of PR $pr cannot be fetched."
  git -C "$path" merge-base --is-ancestor HEAD FETCH_HEAD && return

  lacks="PR $pr does not contain all of its commits."
  merges=$(git -C "$path" rev-list --merges FETCH_HEAD..HEAD) || refuse "$lacks"
  [ -z "$merges" ] || refuse "$lacks"
  patches=$(git -C "$path" cherry FETCH_HEAD HEAD) || refuse "$lacks"
  case $patches in
    '+'* | *'
+'*) refuse "$lacks" ;;
  esac
  # A patch id ignores whitespace, so the content must agree as well.
  merged_tree=$(git -C "$path" merge-tree --write-tree FETCH_HEAD HEAD) || refuse "$lacks"
  pr_tree=$(git -C "$path" rev-parse --verify 'FETCH_HEAD^{tree}') || refuse "$lacks"
  [ "$merged_tree" = "$pr_tree" ] || refuse "$lacks"
}

if ! head_is_on origin refs/heads/main && ! head_is_on_upstream; then
  [ -n "$pr" ] \
    || refuse 'its HEAD is on neither origin/main nor its pushed upstream, and no PR was named.'
  require_merged_pr_holds_head
fi

git -C "$common_dir/.." worktree remove "$path"
git -C "$common_dir/.." worktree prune
printf 'Removed %s\n' "$path"
