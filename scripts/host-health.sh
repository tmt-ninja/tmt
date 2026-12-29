#!/bin/sh
# The host's gate before a heavy local job (macOS; read-only, writes nothing).
#   host-health.sh --gate       two readings about 60 s apart; one final GO or WAIT
#                               line; a first WAIT returns at once
#   host-health.sh --gate-once  one reading
# Exit 0 = GO, 1 = WAIT, 2 = usage. Each reading needs load1 below the number of
# cores and memory free >= 20% with normal pressure; a value that cannot be read is
# a WAIT. With --calm after either option load1 must be below 8, for a run that
# measures time or smoothness.
# Swap: macOS leaves pages there long after a peak, so used swap tells of the past
# and new swap-outs of the present.
#   --gate       no swap-outs between the readings; used swap of 4 GB or more also
#                needs memory free >= 50% on that reading
#   --gate-once  used swap below 4 GB, as one reading cannot show swap-outs
# The Codex wait guard pins this file's content (scripts/hooks/codex-wait-guard.mjs).
set -u
export LC_ALL=C

calm=
if [ "$#" -eq 2 ] && [ "$2" = --calm ]; then
  calm=--calm
  set -- "$1"
fi
# More pages than this swapped out between the readings of --gate are a WAIT.
# Zero: a quiet Mac swapped out no page in ten minutes (measured for #9805).
swapout_noise=0

# The pages swapped out since the host started, or nothing if that cannot be read.
# At most 15 digits, which awk compares exactly.
swapouts() {
  listing=$(vm_stat 2>/dev/null) || return 0
  printf '%s\n' "$listing" | awk '
/^Swapouts:/ { lines++; pages = $0 ~ /^Swapouts: +[0-9]+\.$/ ? substr($2, 1, length($2) - 1) : "" }
END { if (lines == 1 && length(pages) <= 15) print pages }'
}

# Prints one reading as a GO or WAIT line and returns 0 or 1. --gate passes the
# swap-out counter of its first reading and that of this one.
reading() {
  # Passed through the environment: BSD awk refuses a newline in a -v value.
  gate=$# before=${1:-} after=${2:-} noise=$swapout_noise \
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
  gate = ENVIRON["gate"] > 0; before = ENVIRON["before"]; after = ENVIRON["after"]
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
  else if (swap >= 4 && !gate) deny(sprintf("swap %.1f GB >= 4", swap))
  else if (swap >= 4 && !(number(free) && free + 0 >= 50 && number(level) && level + 0 == 1))
    deny(sprintf("swap %.1f GB >= 4 without clear room (free %s%%, level %s)", swap,
      number(free) ? free : "?", number(level) ? level : "?"))
  if (gate) {
    if (before == "" || after == "") deny("swap-outs unreadable")
    else if (after + 0 < before + 0) deny("the swap-out counter went backwards")
    else if (after - before > ENVIRON["noise"] + 0)
      deny(sprintf("swap-outs between readings: %.0f", after - before))
  }

  info = sprintf("load1 %s, memory free %s%% (pressure level %s), swap %s GB, unused %s GB (info)",
    number(l1) ? sprintf("%.1f", l1) : "?", number(free) ? free : "?", number(level) ? level : "?",
    swap < 0 ? "?" : sprintf("%.2f", swap), unused < 0 ? "?" : sprintf("%.1f", unused))
  if (why == "") { print "GO " info; exit 0 }
  print "WAIT " why " | " info
  exit 1
}'
}

case "$#:${1:-}" in
  1:--gate)
    before=$(swapouts)
    first=$(reading "$before" "$before") || { printf '%s (first reading)\n' "$first"; exit 1; }
    sleep 60 || {
      printf 'WAIT the 60 s between the readings failed | %s (first reading)\n' "${first#GO }"
      exit 1
    }
    second=$(reading "$before" "$(swapouts)") || {
      printf '%s (second reading, 60 s after GO)\n' "$second"
      exit 1
    }
    printf '%s (two readings 60 s apart)\n' "$second"
    ;;
  1:--gate-once) reading ;;
  *)
    printf '%s\n' 'usage: host-health.sh --gate | --gate-once [--calm]' >&2
    exit 2
    ;;
esac
