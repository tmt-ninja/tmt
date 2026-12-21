#!/bin/sh
# Downloads one release asset to a file with bounded retries. It decides only whether to try
# again; the caller's digest check runs on whatever this writes.
#
# Release-asset downloads have timed out for hours while githubstatus stayed green (#6212), so
# each attempt is cut at 60 s. After a failed attempt the next starts 5 s later, at most three
# times, and never after 150 s, so such a download fails within 210 s.
#
# GitHub also refuses release-asset downloads for a short while (#8554). From a github.com
# release download, a 429, or a 403 whose response shows a rate limit (Retry-After,
# x-ratelimit-remaining: 0, or a body that says so), is a refusal: the next attempt waits for its
# Retry-After seconds, else 15 s, then 30 s, then 60 s. Refusals do not use up the three retries
# above; at most five are retried and no attempt starts after 180 s. Any other 403 is an access
# failure and fails at once. A download therefore makes at most nine attempts and fails within
# 4 minutes (a start by 180 s plus its 60 s cut): the publication gates job fills Node.js and Go
# within its 10 minutes, so two refused fills take at most 8 of them and the step's own error,
# not the job limit, ends the job.
#
# usage: download.sh <url> <file>
set -eu

[ "$#" -eq 2 ] || {
  printf '%s\n' 'usage: download.sh <url> <file>' >&2
  exit 2
}
url=$1
file=$2
headers="$file.headers"
trap 'rm -f "$headers"' EXIT

release=false
case $url in https://github.com/*/releases/download/*) release=true ;; esac

# The response's own word that it is a rate limit: its headers or the start of its body.
limited() {
  grep -qiE '^(retry-after:|x-ratelimit-remaining: *0[[:space:]]*$)' "$headers" ||
    head -c 4096 "$file" | grep -qiE 'rate limit|too many requests'
}

start=$(date +%s)
retries=0
refusals=0
while :; do
  status=0
  : > "$headers"
  code=$(curl --fail-with-body --location --silent --show-error --connect-timeout 10 \
    --max-time 60 --dump-header "$headers" --write-out '%{http_code}' --output "$file" "$url") ||
    status=$?
  [ "$status" -ne 0 ] || exit 0
  touch "$file"
  kind=other
  if [ "$release" = true ]; then
    case $code in
      429) kind=refused ;;
      403) if limited; then kind=refused; else kind=denied; fi ;;
    esac
  fi
  # An error body is not the archive.
  rm -f "$file"
  case $kind in
    denied)
      printf 'download: HTTP 403 from %s shows no rate limit; not retried.\n' "$url" >&2
      exit "$status"
      ;;
    refused)
      refusals=$((refusals + 1))
      if [ "$refusals" -gt 5 ]; then
        printf 'download: HTTP %s from %s after five retried refusals.\n' "$code" "$url" >&2
        exit "$status"
      fi
      case $refusals in 1) delay=15 ;; 2) delay=30 ;; *) delay=60 ;; esac
      # Only the delta-seconds form; an HTTP date keeps the backoff.
      after=$(tr -d '\r' < "$headers" |
        sed -n 's/^[Rr][Ee][Tt][Rr][Yy]-[Aa][Ff][Tt][Ee][Rr]: *\([0-9][0-9]*\) *$/\1/p' | tail -n 1)
      if [ -n "$after" ]; then delay=$((after > 0 ? after : 1)); fi
      limit=180
      ;;
    *)
      retries=$((retries + 1))
      if [ "$retries" -gt 3 ]; then
        printf 'download: HTTP %s from %s after four attempts.\n' "$code" "$url" >&2
        exit "$status"
      fi
      delay=5
      limit=150
      ;;
  esac
  next=$(($(date +%s) - start + delay))
  if [ "$next" -gt "$limit" ]; then
    printf 'download: HTTP %s from %s; no attempt starts after %s s.\n' "$code" "$url" "$limit" >&2
    exit "$status"
  fi
  printf 'download: HTTP %s from %s; retrying in %s s.\n' "$code" "$url" "$delay" >&2
  sleep "$delay"
done
