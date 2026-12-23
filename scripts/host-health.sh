#!/bin/sh
# The host's gate before a heavy local job (macOS; read-only, writes nothing).
#   host-health.sh --gate       two readings about 60 s apart; one final GO or WAIT
#                               line; a first WAIT returns at once
#   host-health.sh --gate-once  one reading
# Exit 0 = GO, 1 = WAIT, 2 = usage. GO needs load1 below the number of cores,
# memory free >= 20% with normal pressure and swap < 4 GB; a reading that cannot
# be taken is a WAIT. With --calm after either option load1 must be below 8, for
# a run that measures time or smoothness.
# The Codex wait guard pins this file's content (scripts/hooks/codex-wait-guard.mjs).
set -u
export LC_ALL=C

calm=
if [ "$#" -eq 2 ] && [ "$2" = --calm ]; then
  calm=--calm
  set -- "$1"
fi
case "$#:${1:-}" in
  1:--gate)
    first=$("$0" --gate-once $calm) || { printf '%s (first reading)\n' "$first"; exit 1; }
    sleep 60
    second=$("$0" --gate-once $calm) || { printf '%s (second reading, 60 s after GO)\n' "$second"; exit 1; }
    printf '%s (two readings 60 s apart)\n' "$second"
    exit 0
    ;;
  1:--gate-once) ;;
  *)
    printf '%s\n' 'usage: host-health.sh --gate | --gate-once [--calm]' >&2
    exit 2
    ;;
esac

# Passed through the environment: BSD awk refuses a newline in a -v value.
calm=$calm \
  load=$(sysctl -n vm.loadavg 2>/dev/null) \
  cores=$(sysctl -n hw.ncpu 2>/dev/null) \
  swapusage=$(sysctl -n vm.swapusage 2>/dev/null) \
  level=$(sysctl -n kern.memorystatus_vm_pressure_level 2>/dev/null) \
  memory=$(memory_pressure -Q 2>/dev/null) \
  physmem=$(top -l 1 -n 0 2>/dev/null | grep '^PhysMem') \
  awk '
function number(text) { return text ~ /^[0-9]+(\.[0-9]+)?$/ }
# "512.00M" as GB, or -1.
function gigabytes(text,   unit, value) {
  unit = substr(text, length(text))
  value = substr(text, 1, length(text) - 1)
  if (!number(value) || index("KMGT", unit) == 0) return -1
  if (unit == "K") return value / 1048576
  if (unit == "M") return value / 1024
  return unit == "G" ? value + 0 : value * 1024
}
function deny(text) { why = why (why == "" ? "" : "; ") text }
BEGIN {
  load = ENVIRON["load"]; swapusage = ENVIRON["swapusage"]; level = ENVIRON["level"]
  memory = ENVIRON["memory"]; physmem = ENVIRON["physmem"]
  gsub(/[{}]/, "", load)
  split(load, loads, " ")
  l1 = loads[1]
  limit = ENVIRON["calm"] == "" ? ENVIRON["cores"] : "8"
  free = match(memory, /free percentage: [0-9]+%/) ? substr(memory, RSTART + 17, RLENGTH - 18) : ""
  swap = match(swapusage, /used = [0-9.]+[KMGT]/) ? gigabytes(substr(swapusage, RSTART + 7, RLENGTH - 7)) : -1
  unused = match(physmem, /[0-9.]+[KMGT] unused/) ? gigabytes(substr(physmem, RSTART, RLENGTH - 7)) : -1

  if (!number(l1)) deny("load1 unreadable")
  else if (!number(limit) || limit + 0 <= 0) deny("core count unreadable")
  else if (l1 + 0 >= limit + 0) deny(sprintf("load1 %.1f >= %d", l1, limit))
  if (!number(free) || !number(level)) deny("memory pressure unreadable")
  else if (free + 0 < 20 || level + 0 > 1) deny(sprintf("memory pressure: free %d%%, level %d", free, level))
  if (swap < 0) deny("swap unreadable")
  else if (swap >= 4) deny(sprintf("swap %.1f GB >= 4", swap))

  info = sprintf("load1 %s, memory free %s%% (pressure level %s), swap %s GB, unused %s GB (info)",
    number(l1) ? sprintf("%.1f", l1) : "?", number(free) ? free : "?", number(level) ? level : "?",
    swap < 0 ? "?" : sprintf("%.2f", swap), unused < 0 ? "?" : sprintf("%.1f", unused))
  if (why == "") { print "GO " info; exit 0 }
  print "WAIT " why " | " info
  exit 1
}'
