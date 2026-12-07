#!/usr/bin/env python3
"""Reads `go test -json` on stdin and prints what `go test` prints without -v:
the output of failed tests and each package's result line. At the end it lists
every paired test (top-level name containing MatchNative or MatchesNative)
that ended as SKIP, with its last logged line, and writes the same list to the
file named by the first argument. A skipped pair logs nothing in a plain run,
so a green job would not show that one arm never ran. This script only
reports; the caller decides the exit status from `go test` itself."""
import json
import re
import sys

PAIR = re.compile(r"Match(es)?Native")
VERBOSE_ONLY = ("=== RUN", "=== PAUSE", "=== CONT", "=== NAME")


def main():
    buffered = {}
    skipped = []
    for line in sys.stdin:
        try:
            event = json.loads(line)
        except ValueError:
            sys.stdout.write(line)
            continue
        if not isinstance(event, dict) or "Action" not in event:
            sys.stdout.write(line)
            continue
        action, package, test = event["Action"], event.get("Package", ""), event.get("Test")
        if test is None:
            text = event.get("Output", "")
            # build-output carries a compile error of a package or its tests.
            if action in ("output", "build-output") and text != "PASS\n":
                sys.stdout.write(text)
                sys.stdout.flush()
            continue
        key = (package, test)
        if action == "output":
            text = event.get("Output", "")
            if not text.lstrip().startswith(VERBOSE_ONLY):
                buffered.setdefault(key, []).append(text)
        elif action == "fail":
            sys.stdout.write("".join(buffered.pop(key, [])))
            sys.stdout.flush()
        elif action == "skip":
            lines = [t.strip() for t in buffered.pop(key, []) if t.strip() and "--- SKIP" not in t]
            if PAIR.search(test.split("/", 1)[0]):
                skipped.append((package, test, lines[-1] if lines else "(no message)"))
        elif action == "pass":
            buffered.pop(key, None)
    report = [f"pair skips: {len(skipped)} paired tests or subtests ended as SKIP"]
    report += [f"  SKIP {package} {test}: {reason}" for package, test, reason in sorted(skipped)]
    print("\n".join(report))
    if len(sys.argv) > 1:
        with open(sys.argv[1], "w", encoding="utf-8") as out:
            out.write("\n".join(report) + "\n")


if __name__ == "__main__":
    main()
