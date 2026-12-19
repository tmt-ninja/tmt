#!/bin/sh
# Wakes a seat once when a pull request's CI (or merge) reaches a final state,
# so the seat can end its turn instead of polling (#5897). It starts one
# detached, finite process per wait and returns at once. That process polls
# GitHub's REST API (never GraphQL) every <interval> seconds plus jitter, stops
# at the first final state, and requests exactly one urgent
# `tmt talk <self> --no-reply` with the outcome: one line that asks for no reply.
# A failed send is logged and never retried.
# Foreground mode also prints the outcome on stdout. In a Claude Code call that
# is the whole wake: the finished background task starts a turn and carries the
# output, so nothing is sent. A finished task starts no Codex or agy turn.
#
# usage: ci-wake.sh <pr> --identity <self> [--until checks|merged]
#                   [--interval <seconds>] [--cap <seconds>] [--foreground]
# --interval is at least and by default 180 s (plus 0-30 s jitter); --cap is
# at most and by default 7200 s.
#
# Final states, the first one wins:
# - Checks mode wakes on a failure, cancelled, timed_out or action_required check
#   conclusion, or a failure/error commit status. While work is pending, failures
#   must appear in two consecutive polls before `failed so far` is reported.
#   The early wake names the confirmed failures and counts pending checks.
#   Green requires at least one workflow and one check or commit status, all
#   workflows and checks completed, and no pending commit status.
# - `--until merged`: the PR merged.
# - Either mode: the PR merged or closed, its head changed, or the cap.
# The log (under ${TMPDIR:-/tmp}/ci-wake, owner-only) is removed after a
# successful handoff and kept on failure, policy hold or blocked delivery.
# Exit codes: 0 started (detached) or completed (foreground); 2 usage;
# 3 unsafe detached context, unresolved identity, or failed wake delivery.
# Codex and agy tool calls must use --foreground in a provider-native background task;
# detached children of a fast-completing tool call may be killed before startup.
# Foreground mode does not return until the wait ends. Other shells keep the
# detached default. Launch, waiter startup, exit and caught signals are logged.
# GH, TMT, CI_WAKE_SLEEP and CI_WAKE_CLOCK override the executables, for isolated tests.
set -eu

GH=${GH:-gh}
TMT=${TMT:-tmt}
SLEEP=${CI_WAKE_SLEEP:-sleep}
CLOCK=${CI_WAKE_CLOCK:-date}
MIN_INTERVAL=180
MAX_CAP=7200

usage() {
  printf '%s\n' 'usage: ci-wake.sh <pr> --identity <self> [--until checks|merged] [--interval <seconds>] [--cap <seconds>] [--foreground]' >&2
  exit 2
}
number() {
  case $1 in '' | *[!0-9]*) usage ;; esac
}

run=
foreground=
if [ "${1:-}" = __run ]; then
  run=1
  shift
fi
[ "$#" -ge 1 ] || usage
pr=$1
shift
number "$pr"
self=
until=checks
interval=$MIN_INTERVAL
cap=$MAX_CAP
while [ "$#" -gt 0 ]; do
  if [ "$1" = --foreground ]; then
    foreground=1
    shift
    continue
  fi
  [ "$#" -ge 2 ] || usage
  case $1 in
    --identity) self=$2 ;;
    --until) until=$2 ;;
    --interval) interval=$2 ;;
    --cap) cap=$2 ;;
    *) usage ;;
  esac
  shift 2
done
[ -n "$self" ] || usage
case $until in checks | merged) ;; *) usage ;; esac
number "$interval"
number "$cap"
if [ "$interval" -lt "$MIN_INTERVAL" ] || [ "$cap" -gt "$MAX_CAP" ] || [ "$cap" -lt 1 ]; then
  printf 'ci-wake: the interval is at least %s s and the cap at most %s s.\n' "$MIN_INTERVAL" "$MAX_CAP" >&2
  exit 2
fi

# Clear inherited pane hints. Core still resolves the caller and applies policy.
anonymous() {
  env -i PATH="$PATH" HOME="$HOME" ${TMT_HOME:+TMT_HOME="$TMT_HOME"} \
    ${XDG_CONFIG_HOME:+XDG_CONFIG_HOME="$XDG_CONFIG_HOME"} "$@"
}

uuid_identity() {
  [ "$self" != 00000000-0000-0000-0000-000000000000 ] &&
    printf '%s\n' "$self" | LC_ALL=C grep -Eq '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
}

uuid_name() {
  prefix='{"identity":{"id":"'"$self"'","name":"'
  case $1 in
    "$prefix"*)
      printf '%s\n' "${1#"$prefix"}" | LC_ALL=C sed -n \
        '1s/^\([A-Za-z0-9][A-Za-z0-9._-]\{0,63\}\)"[,}].*$/\1/p'
      ;;
  esac
}

# Only Claude Code starts a turn when its own background task ends.
output_wakes() {
  [ -n "$foreground" ] && [ -n "${CLAUDECODE:-}" ] &&
    [ -z "${CODEX_TOOL_CALL_ID:-}" ] && [ -z "${ANTIGRAVITY_AGENT:-}" ]
}

if [ -z "$run" ]; then
  if [ -z "$foreground" ]; then
    seat=
    [ -n "${CODEX_TOOL_CALL_ID:-}" ] && seat=Codex
    [ -z "$seat" ] && [ -n "${ANTIGRAVITY_AGENT:-}" ] && seat=agy
    if [ -n "$seat" ]; then
      printf 'ci-wake: detached launch is unsafe in %s tool calls; start with --foreground in a provider-native retained background task.\n' "$seat" >&2
      exit 3
    fi
  fi
  # Refuse at once, in the seat's own turn, when there is nobody to wake.
  if ! identity=$(anonymous "$TMT" identity show "$self" --json 2>/dev/null); then
    printf 'ci-wake: identity %s cannot be resolved; nothing started.\n' "$self" >&2
    exit 3
  fi
  if uuid_identity && [ -z "$(uuid_name "$identity")" ]; then
    printf 'ci-wake: identity %s has no usable local name; nothing started.\n' "$self" >&2
    exit 3
  fi
  umask 077
  logs=${TMPDIR:-/tmp}
  logs=${logs%/}/ci-wake
  mkdir -p "$logs"
  chmod 700 "$logs"
  log=$logs/$pr-$$.log
  launch_mode=detached
  [ -z "$foreground" ] || launch_mode=foreground
  printf '%s launcher pid=%s requested %s mode\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$$" "$launch_mode" >"$log"
  # Give the seat a warning while its turn is still active. Receiving can
  # change before CI finishes, so this snapshot never decides the send.
  if ! output_wakes && command -v jq >/dev/null 2>&1 &&
    anonymous "$TMT" orch --json 2>/dev/null |
    jq -e --argjson seat "$identity" 'any(.members[]; .identityId == $seat.identity.id and .effective.receiving.value.mode == "hold")' >/dev/null 2>&1; then
    warning="ci-wake: $self currently holds even urgent messages. The wait will run, but a held wake cannot start a turn. Tell your lead."
    printf '%s\n' "$warning" >&2
    printf '%s\n' "$warning" >>"$log"
  fi
  if [ -n "$foreground" ]; then
    printf 'ci-wake: foreground pid %s waiting on #%s (%s); log %s\n' "$$" "$pr" "$until" "$log"
    # The log takes the waiter's output. Descriptor 3 stays the caller's stdout.
    CI_WAKE_LOG=$log exec /bin/sh "$0" __run "$pr" --identity "$self" --foreground \
      --until "$until" --interval "$interval" --cap "$cap" 3>&1 >>"$log" 2>&1
  fi
  # A new session, so the seat's process group ending does not end the wait.
  # macOS has no setsid(1); perl's POSIX module is on both hosts.
  if command -v setsid >/dev/null 2>&1; then
    set -- setsid
  else
    set -- perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV or die "exec: $!\n"'
  fi
  CI_WAKE_LOG=$log nohup "$@" /bin/sh "$0" __run "$pr" --identity "$self" \
    --until "$until" --interval "$interval" --cap "$cap" </dev/null >>"$log" 2>&1 &
  printf 'ci-wake: pid %s waiting on #%s (%s); log %s\n' "$!" "$pr" "$until" "$log"
  exit 0
fi

log=${CI_WAKE_LOG:-}
note() {
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"
}

# Tells the caller of a foreground wait.
report() {
  [ -z "$foreground" ] || printf '%s\n' "$1" >&3
}

phase=starting
exit_reason=exit
trap 'exit_code=$?; trap - 0; note "waiter exit status=$exit_code phase=$phase reason=$exit_reason"' 0
trap 'exit_reason=signal:HUP; exit 129' HUP
trap 'exit_reason=signal:INT; exit 130' INT
trap 'exit_reason=signal:TERM; exit 143' TERM
note "waiter started pid=$$"

receipt_has() {
  case $receipt in
    *"$1"*) return 0 ;;
    *) return 1 ;;
  esac
}

wake() {
  phase=notification
  text="ci-wake #$pr ${head%"${head#????????????}"}: $1"
  note "$text"
  report "$text"
  if output_wakes; then
    exit_reason=reported
    [ -z "$log" ] || rm -f "$log"
    exit 0
  fi
  target=$self
  if uuid_identity; then
    # Local talk accepts only names. Re-resolve before sending so a rename
    # during the wait does not send to the previous holder of that name.
    identity=$(anonymous "$TMT" identity show "$self" --json 2>/dev/null) || identity=
    target=$(uuid_name "$identity")
    if [ -z "$target" ]; then
      note "wake could not resolve $self to a safe local name; not sent"
      exit 3
    fi
  fi
  if receipt=$(anonymous "$TMT" talk "$target" "$text" --no-reply --urgent --kind fyi --json 2>&1); then
    # Core also labels a normal direct checklist handoff "held". Only a
    # policy hold adds digest=true. Match the compact CLI wire without jq.
    case $receipt in
      *'Could not wake '*) reason='blocked during checklist handoff' ;;
      *'"digest":true'*) reason='held by Digest' ;;
      *'"waitingFor":"person"'*) reason='held for a person' ;;
      *'"notification":"not_attempted"'* | *'"offline":true'*) reason='blocked (inbox only)' ;;
      *'"deliveryState":"uncertain"'*) reason='uncertain delivery' ;;
      *'"notification":"held"'*)
        reason='held'
        if receipt_has '"status":"queued"' && receipt_has '"waitingFor":"digest_checklist"'; then
          reason=
        fi
        ;;
      *'"status":"held"'*) reason='held' ;;
      *'"status":"sent"'*) reason= ;;
      *) reason='unconfirmed delivery' ;;
    esac
    if [ -n "$reason" ]; then
      exit_reason=blocked
      request=$(printf '%s\n' "$receipt" | sed -n 's/.*[,{]"requestId":"\([a-zA-Z0-9_-]*\)".*/\1/p')
      message="ci-wake: wake for $target $reason (request ${request:-unknown}); not retried"
      note "$message"
      report "$message"
      exit 3
    fi
    exit_reason=handed-off
    [ -z "$log" ] || rm -f "$log"
    exit 0
  fi
  if [ -n "$receipt" ]; then
    first_line=$(printf '%s\n' "$receipt" | awk 'NR == 1 { print substr($0, 1, 500); exit }')
    note "wake delivery error: $first_line"
  fi
  report "ci-wake: wake could not be sent to $self; see $log"
  note "wake could not be sent to $self; not retried"
  exit 3
}

# One REST read of the PR: state, merged and head SHA.
pull() {
  "$GH" api "repos/{owner}/{repo}/pulls/$pr" \
    --jq '[.state, (.merged | tostring), .head.sha] | join(" ")'
}

phase=initial-read
read -r state merged head <<EOF
$(pull)
EOF
[ -n "${head:-}" ] || {
  note "cannot read #$pr"
  report "ci-wake #$pr: cannot read the pull request; nothing was waited for"
  exit 3
}
start_head=$head
started=$("$CLOCK" +%s)
previous_failures=
while :; do
  phase=read-state
  read -r state merged now_head <<EOF
$(pull || echo "unknown unknown $head")
EOF
  if [ "$merged" = true ]; then
    wake merged
  fi
  if [ "$state" = closed ]; then
    wake "closed without merging"
  fi
  if [ "$now_head" != "$start_head" ]; then
    wake "head changed to ${now_head%"${now_head#????????????}"}; this wait ended"
  fi
  if [ "$until" = checks ]; then
    # A rerun or a re-triggered workflow adds a newer run under the same name;
    # only the newest (highest ID) run of each name counts.
    runs=$("$GH" api --paginate "repos/{owner}/{repo}/commits/$head/check-runs?per_page=100" \
      --jq '.check_runs[] | [.name, .id, .status, (.conclusion // "")] | @tsv' |
      sort -t "$(printf '\t')" -k1,1 -k2,2nr | awk -F '\t' '$1 != seen { seen = $1; print $3 "\t" $4 "\t" $1 "\t" $2 }' || true)
    statuses=$("$GH" api "repos/{owner}/{repo}/commits/$head/status" \
      --jq '.statuses[] | [.state, .context] | @tsv' || true)
    workflows=$("$GH" api --paginate "repos/{owner}/{repo}/actions/runs?head_sha=$head&per_page=100" \
      --jq '.workflow_runs[] | .status' || true)
    total=$(printf '%s\n%s\n' "$runs" "$statuses" | grep -c . || true)
    pending=$(
      {
        printf '%s\n' "$runs" | awk -F '\t' 'NF && $1 != "completed"'
        printf '%s\n' "$statuses" | awk -F '\t' 'NF && $1 == "pending"'
      } | grep -c . || true
    )
    started_runs=$(printf '%s\n' "$workflows" | grep -c . || true)
    pending_workflows=$(printf '%s\n' "$workflows" | awk 'NF && $1 != "completed" { n++ } END { print n+0 }')
    failures=$(
      printf '%s\n' "$runs" | awk -F '\t' '$1 == "completed" && $2 ~ /^(failure|cancelled|timed_out|action_required)$/ { print "check\t" $4 "\t" $3 }'
      printf '%s\n' "$statuses" | awk -F '\t' '$1 ~ /^(failure|error)$/ { print "status\t" $1 "\t" $2 }'
    )
    if [ "$pending" -gt 0 ] || [ "$pending_workflows" -gt 0 ]; then
      confirmed=$(printf '%s\n\n%s\n' "$previous_failures" "$failures" |
        awk 'NF == 0 { current=1; next } !current { seen[$0]=1; next } $0 in seen')
    else
      confirmed=$failures
    fi
    previous_failures=$failures
    failed=$(printf '%s\n' "$confirmed" | awk -F '\t' 'NF { print $3 }' |
      sort -u | paste -sd ',' - | sed 's/,/, /g')
    if [ -n "$failed" ]; then
      if [ "$pending" -gt 0 ] || [ "$pending_workflows" -gt 0 ]; then
        wake "failed so far: $failed; $pending checks still running"
      fi
      wake "failed: $failed"
    fi
    if [ "$started_runs" -gt 0 ] && [ "$total" -gt 0 ] &&
       [ "$pending" -eq 0 ] && [ "$pending_workflows" -eq 0 ]; then
      wake "green ($total checks)"
    fi
    note "pending $pending checks and $pending_workflows workflows; $started_runs workflow runs, $total checks"
  else
    note "waiting for merge"
  fi
  elapsed=$(($("$CLOCK" +%s) - started))
  if [ "$elapsed" -ge "$cap" ]; then
    wake "no final state after $((cap / 60)) min; this wait ended"
  fi
  phase=interval
  jitter=$(awk 'BEGIN { srand(); print int(rand() * 31) }')
  "$SLEEP" $((interval + jitter)) 3>&-
done
