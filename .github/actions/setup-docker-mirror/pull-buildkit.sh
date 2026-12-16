#!/usr/bin/env bash
# A bare moby/buildkit or docker.io name can reach the same throttled daemon mirror.
set -euo pipefail
image=registry-1.docker.io/moby/buildkit@sha256:cec9f139f45e93c5c69c60f8b07cfad9f43f4ef6b6a6cd917527fea5ff2e3dea
for delay in 0 5 15; do
  if (( delay )); then
    echo "::warning::BuildKit registry quota reached. Retrying in ${delay}s."
    sleep "$delay"
  fi
  if log=$(timeout --kill-after=5s 60s docker pull "$image" 2>&1); then
    printf 'image=%s\n' "$image" >> "$GITHUB_OUTPUT"
    exit 0
  fi
  printf '%s\n' "$log" >&2
  grep -Eiq 'quota exceeded|too many requests|toomanyrequests|(^|[^[:alnum:]])429([^[:alnum:]]|$)' <<< "$log" || exit 1
done
echo "::error::Direct BuildKit pull still rate limited after three attempts." >&2
exit 1
