#!/usr/bin/env python3
"""Reads `go test -json` on stdin and prints what `go test` prints without -v:
the output of failed tests and each package's result line. At the end it lists
every paired test (top-level name containing MatchNative or MatchesNative)
that ended as SKIP, with its last logged line, and writes the same list to the
file named by the first argument. A skipped pair logs nothing in a plain run,
so a green job would not show that one arm never ran.

The second argument is the allow-list: one `<package> <test>  # reason` per
line, the package as `./internal/...` and the test by its full name. A paired
skip that is not listed, and a listed test that did not skip, are both
errors: the script then exits 3, after `go test`'s own output, so the caller
can tell it from a test failure."""
import json
import re
import sys

MODULE = "github.com/tmt-ninja/tmt/go"
PAIR = re.compile(r"Match(es)?Native")
VERBOSE_ONLY = ("=== RUN", "=== PAUSE", "=== CONT", "=== NAME")


def read_allowed(path):
    """Returns {(package, test): reason}; a line without a reason is refused."""
    allowed = {}
    with open(path, encoding="utf-8") as lines:
        for number, line in enumerate(lines, 1):
            entry, _, reason = line.partition("#")
            if not entry.strip():
                continue
            words = entry.split()
            if len(words) != 2 or not words[0].startswith("./") or not reason.strip():
                raise SystemExit(f"{path}:{number}: want `./package Test/name  # reason`")
            allowed[(MODULE + words[0][1:], words[1])] = reason.strip()
    return allowed


def main():
    if len(sys.argv) != 3:
        raise SystemExit("usage: pair-skips.py <report file> <allow-list file>")
    allowed = read_allowed(sys.argv[2])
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
    seen = {(package, test) for package, test, _ in skipped}
    unlisted = sorted(key for key in seen if key not in allowed)
    stale = sorted(key for key in allowed if key not in seen)
    report = [f"pair skips: {len(skipped)} paired tests or subtests ended as SKIP"]
    for package, test, reason in sorted(skipped):
        mark = "allowed" if (package, test) in allowed else "NOT ALLOWED"
        report.append(f"  SKIP ({mark}) {package} {test}: {reason}")
    report += [f"  NO LONGER SKIPS, remove from the allow-list: {package} {test}" for package, test in stale]
    print("\n".join(report))
    with open(sys.argv[1], "w", encoding="utf-8") as out:
        out.write("\n".join(report) + "\n")
    if unlisted or stale:
        print(f"pair skips: {len(unlisted)} not on the allow-list, {len(stale)} listed without a skip")
        sys.exit(3)


if __name__ == "__main__":
    main()
