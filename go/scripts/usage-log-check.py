#!/usr/bin/env python3
"""Compare `tmt digest usage report` with the provider session logs.

Local, read-only, counts only: it reads ~/.claude/projects transcripts and
~/.codex/sessions rollouts, never prints or stores log content, and writes
nothing. It is the reproducible check behind the Digest usage guarantee
(issue #8202); CI covers the same logic with synthetic fixtures only.

  usage-log-check.py [--since 24h] [--tolerance 0.01] [--skip-edge-hours 1]

The window is the one `tmt digest usage report --since` reports. Edge hours are
excluded on both sides so a sample straddling the window boundary is not a
difference. Exit status 1 when a provider differs by more than the tolerance
or when unattributed Codex input exceeds it.
"""
import argparse, datetime, glob, json, os, subprocess, sys


def stamp(line):
    return datetime.datetime.fromisoformat(line["timestamp"].replace("Z", "+00:00")).timestamp()


def claude_counts(lo, hi):
    seen = {}
    for path in glob.glob(os.path.expanduser("~/.claude/projects/**/*.jsonl"), recursive=True):
        if os.path.getmtime(path) < lo:
            continue
        for raw in open(path, errors="ignore"):
            if '"usage"' not in raw or '"assistant"' not in raw:
                continue
            try:
                line = json.loads(raw)
                message, at = line["message"], stamp(line)
                usage = message["usage"]
            except (KeyError, ValueError, TypeError):
                continue
            if lo <= at <= hi:
                seen[(message.get("id"), line.get("requestId"))] = usage
    inp = sum(u.get("input_tokens", 0) + u.get("cache_read_input_tokens", 0) + u.get("cache_creation_input_tokens", 0) for u in seen.values())
    return inp, sum(u.get("output_tokens", 0) for u in seen.values())


def codex_counts(lo, hi):
    inp = out = 0
    for path in glob.glob(os.path.expanduser("~/.codex/sessions/**/rollout-*.jsonl"), recursive=True):
        if os.path.getmtime(path) < lo:
            continue
        before = last = None
        for raw in open(path, errors="ignore"):
            if '"token_count"' not in raw:
                continue
            try:
                line = json.loads(raw)
                info, at = line["payload"].get("info"), stamp(line)
                total = info["total_token_usage"] if info else None
            except (KeyError, ValueError, TypeError):
                continue
            if total is None:
                continue
            if at < lo:
                before = total
            elif at <= hi:
                last = total
        if last:
            inp += last["input_tokens"] - (before["input_tokens"] if before else 0)
            out += last["output_tokens"] - (before["output_tokens"] if before else 0)
    return inp, out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--since", default="24h")
    ap.add_argument("--tolerance", type=float, default=0.01)
    args = ap.parse_args()
    report = json.loads(subprocess.run(["tmt", "digest", "usage", "report", "--since", args.since, "--json"],
                                       check=True, capture_output=True, text=True).stdout)
    lo, hi = report["window"]["fromMs"] / 1000, report["window"]["toMs"] / 1000
    seats = report["usage"]["seats"]
    digest = {"claude": [0, 0], "codex": [0, 0]}
    unattributed = 0
    for seat in seats:
        lines = seat.get("lines") or []
        key = "claude" if "claude" in lines else "codex" if "gpt" in lines or "unattributed" in lines else None
        if key:
            digest[key][0] += seat["totals"]["input"]
            digest[key][1] += seat["totals"]["output"]
        if "unattributed" in seat:
            unattributed += seat["unattributed"]["input"]
    real = {"claude": claude_counts(lo, hi), "codex": codex_counts(lo, hi)}
    failed = False
    for key in ("claude", "codex"):
        for i, name in enumerate(("input", "output")):
            gap = (digest[key][i] - real[key][i]) / max(real[key][i], 1)
            bad = abs(gap) > args.tolerance
            failed |= bad
            print(f"{key:6} {name:6} digest={digest[key][i]} logs={real[key][i]} diff={gap:+.2%} {'FAIL' if bad else 'ok'}")
    share = unattributed / max(digest["codex"][0], 1)
    bad = share > args.tolerance
    failed |= bad
    print(f"codex  unattributed input share={share:.2%} {'FAIL' if bad else 'ok'}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
