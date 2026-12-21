#!/bin/sh
# Downloads one release asset to a file with bounded retries. It decides only whether to try
# again; the caller's digest check runs on whatever this writes.
#
# Release-asset downloads have timed out for hours while githubstatus stayed green (#6212), so
# each attempt is cut at 60 s. After a failed attempt the next starts 5 s later, at most three
# times, and never after 150 s, so such a download fails within 210 s.
#
# GitHub also refuses release-asset downloads for a short while with 403 or 429 (#8554). Such a
# refusal from a github.com release download waits 15 s, then 30 s, then 60 s between attempts,
# spends none of the three retries above, and no attempt starts after 180 s. A refused download
# therefore fails within 4 minutes (a start by 180 s plus its 60 s cut): the publication gates
# job fills Node.js and Go within its 10 minutes, so two refused fills take at most 8 of them
# and the step's own error, not the job limit, ends the job.
#
# usage: download.sh <url> <file>
set -eu

[ "$#" -eq 2 ] || {
  printf '%s\n' 'usage: download.sh <url> <file>' >&2
  exit 2
}
url=$1
file=$2

release=false
case $url in https://github.com/*/releases/download/*) release=true ;; esac

start=$(date +%s)
retries=0
refusals=0
while :; do
  status=0
  code=$(curl --fail --location --silent --show-error --connect-timeout 10 --max-time 60 \
    --write-out '%{http_code}' --output "$file" "$url") || status=$?
  [ "$status" -ne 0 ] || exit 0
  if [ "$release" = true ] && { [ "$code" = 403 ] || [ "$code" = 429 ]; }; then
    refusals=$((refusals + 1))
    case $refusals in 1) delay=15 ;; 2) delay=30 ;; *) delay=60 ;; esac
    limit=180
  else
    retries=$((retries + 1))
    delay=5
    limit=150
    if [ "$retries" -gt 3 ]; then
      printf 'download: HTTP %s from %s after four attempts.\n' "$code" "$url" >&2
      exit "$status"
    fi
  fi
  next=$(($(date +%s) - start + delay))
  if [ "$next" -gt "$limit" ]; then
    printf 'download: HTTP %s from %s; no attempt starts after %s s.\n' "$code" "$url" "$limit" >&2
    exit "$status"
  fi
  printf 'download: HTTP %s from %s; retrying in %s s.\n' "$code" "$url" "$delay" >&2
  sleep "$delay"
done
