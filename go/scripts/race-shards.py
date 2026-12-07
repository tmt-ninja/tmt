"""Run one race shard or verify their complete top-level test inventory."""

import json
import math
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path

CLI_SHARDS = ("cli-0", "cli-1", "cli-2", "cli-3")
SHARDS = (*CLI_SHARDS, "other", "workspace")
CLI = "./internal/cli"
GO_RACE = ["go", "test", "-race", "-json"]
TERMINAL = {"pass", "skip", "fail"}
EXPECTED_SKIPS = Path(__file__).with_name("race-expected-skips.json")


def budget_pattern():
    pattern = os.environ["WORKSPACE_BUDGET_TESTS"]
    # Go's -run and -skip search while Python below matches the full name.
    # Anchored literal alternatives make their selections identical.
    if not re.fullmatch(r"\^\([A-Za-z_][A-Za-z0-9_]*(?:\|[A-Za-z_][A-Za-z0-9_]*)*\)\$", pattern):
        raise ValueError("WORKSPACE_BUDGET_TESTS must use anchored literal alternatives: ^(TestA|TestB)$")
    return re.compile(pattern)


def select(inventory, shard, cli_package):
    budget = budget_pattern()
    if shard == "workspace":
        return {key for key in inventory if budget.fullmatch(key[1])}
    if shard == "other":
        return {key for key in inventory if key[0] != cli_package and not budget.fullmatch(key[1])}
    cli = sorted(key for key in inventory if key[0] == cli_package and not budget.fullmatch(key[1]))
    return set(cli[CLI_SHARDS.index(shard)::len(CLI_SHARDS)])


def list_tests(packages):
    listed = subprocess.check_output([*GO_RACE, "-list", ".", *packages], text=True)
    tests = set()
    for line in listed.splitlines():
        event = json.loads(line)
        if event["Action"] != "output":
            continue
        name = event["Output"].strip()
        if name.startswith(("Test", "Fuzz", "Example")) and name.isidentifier():
            test = (event["Package"], name)
            if test in tests:
                raise ValueError(f"duplicate test in Go list: {test}")
            tests.add(test)
    return tests


def elapsed_seconds(value):
    if type(value) not in (int, float) or not math.isfinite(value) or value < 0:
        raise ValueError(f"invalid Go test elapsed seconds: {value!r}")
    return value


def record_tests(args):
    runs, finished = set(), {}
    with subprocess.Popen([*GO_RACE, "-count=1", "-timeout", "25m", *args],
                          stdout=subprocess.PIPE, text=True) as child:
        for line in child.stdout:
            event = json.loads(line)
            action, name = event["Action"], event.get("Test")
            if action in ("output", "build-output"):
                print(event["Output"], end="", flush=True)
            if not name or "/" in name:
                continue
            key = (event["Package"], name)
            if action == "run":
                if key in runs:
                    raise ValueError(f"test started more than once: {key}")
                runs.add(key)
            elif action in TERMINAL:
                if key in finished:
                    raise ValueError(f"test finished more than once: {key}")
                # Go omits zero Elapsed values from its JSON stream.
                finished[key] = (action, elapsed_seconds(event.get("Elapsed", 0)))
        status = child.wait()
    return status, runs, finished


def report(line):
    print(line)
    with Path(os.environ["GITHUB_STEP_SUMMARY"]).open("a") as summary:
        print(line, file=summary)


def run(shard, output):
    budget_pattern()
    cli_package = subprocess.check_output(["go", "list", "-race", CLI], text=True).strip()
    budget = os.environ["WORKSPACE_BUDGET_TESTS"]
    if shard == "other":
        packages = subprocess.check_output(["go", "list", "-race", "./..."], text=True).splitlines()
        if packages.count(cli_package) != 1:
            raise ValueError("CLI package missing or duplicated in the original race package list")
        with tempfile.TemporaryDirectory(prefix="go-race-cli-") as tmp:
            start = time.monotonic()
            subprocess.run(["go", "test", "-race", "-c", "-o", str(Path(tmp) / "cli.test"), CLI], check=True)
            report(f"Race other CLI test compile for independent inventory: {time.monotonic() - start:.2f}s.")
        start = time.monotonic()
        inventory = list_tests(["./..."])
        args = ["-skip", budget, *[p for p in packages if p != cli_package]]
    elif shard == "workspace":
        packages = os.environ["WORKSPACE_BUDGET_PACKAGES"].split()
        start = time.monotonic()
        inventory = list_tests(packages)
        args = ["-p", "1", "-run", budget, *packages]
    else:
        start = time.monotonic()
        inventory = list_tests([CLI])
        names = sorted(name for _, name in select(inventory, shard, cli_package))
        args = ["-run", "^(" + "|".join(map(re.escape, names)) + ")$", CLI]
    report(f"Race {shard} discovery, including any remaining test compilation: {time.monotonic() - start:.2f}s.")
    expected = select(inventory, shard, cli_package)
    if not expected:
        raise ValueError(f"empty race shard: {shard}")
    if shard == "workspace" and len(expected) != int(os.environ["WORKSPACE_BUDGET_COUNT"]):
        raise ValueError(f"workspace budget list matches {len(expected)} tests")
    start = time.monotonic()
    status, runs, finished = record_tests(args)
    report(f"Race {shard} test command: {time.monotonic() - start:.2f}s.")
    output.write_text(json.dumps({
        "cli_package": cli_package,
        "inventory": sorted(inventory) if shard == "other" else None,
        "assigned": sorted(expected),
        "started": sorted(runs),
        "finished": sorted((*key, state, seconds) for key, (state, seconds) in finished.items()),
    }) + "\n")
    if status != 0:
        return status
    exact(expected, runs, f"{shard} starts")
    exact(expected, set(finished), f"{shard} results")
    return 0


def exact(expected, actual, label):
    if expected != actual:
        missing, unexpected = sorted(expected - actual), sorted(actual - expected)
        raise ValueError(f"{label}: {len(missing)} missing {missing[:8]}, "
                         f"{len(unexpected)} unexpected {unexpected[:8]}")


def verify(directory, expected_skips=EXPECTED_SKIPS):
    budget_pattern()
    manifest = {
        shard: json.loads((directory / f"race-{shard}.json").read_text())
        for shard in SHARDS
    }
    original = manifest["other"]["inventory"]
    inventory = set(map(tuple, original))
    if not inventory or len(inventory) != len(original):
        raise ValueError("empty or duplicated original race inventory")
    cli_package = manifest["other"]["cli_package"]
    union = set()
    skips, failures = set(), set()
    for shard, record in manifest.items():
        if record["cli_package"] != cli_package:
            raise ValueError(f"{shard} identified a different CLI package")
        expected = select(inventory, shard, cli_package)
        assigned = set(map(tuple, record["assigned"]))
        results = {}
        for package, name, status, seconds in record["finished"]:
            elapsed_seconds(seconds)
            results[package, name] = status
        started = set(map(tuple, record["started"]))
        if (len(assigned) != len(record["assigned"]) or len(started) != len(record["started"])
                or len(results) != len(record["finished"])):
            raise ValueError(f"duplicate identity in {shard} evidence")
        exact(expected, assigned, f"{shard} assignment")
        exact(expected, started, f"{shard} starts")
        exact(expected, set(results), f"{shard} results")
        if not expected or union & expected or any(state not in TERMINAL for state in results.values()):
            raise ValueError(f"invalid results or overlapping assignment for {shard}")
        union.update(expected)
        skips.update(key for key, state in results.items() if state == "skip")
        failures.update(key for key, state in results.items() if state == "fail")
        report(f"Race {shard}: {len(expected)} identities, "
               f"{sum(s == 'skip' for s in results.values())} skipped, "
               f"{sum(s == 'fail' for s in results.values())} failed.")
    exact(inventory, union, "race shard union")
    report(f"Exact race union: {len(union)} identities, {len(union) - len(skips) - len(failures)} passed, "
           f"{len(skips)} runtime skips, {len(failures)} failed.")
    for package, name in sorted(skips):
        report(f"- Runtime skip: `{package} {name}`")
    if not expected_skips.is_file():
        raise ValueError("no checked-in race runtime skip baseline; this run cannot establish clean coverage")
    rows = json.loads(expected_skips.read_text())
    if not isinstance(rows, list) or any(
        not isinstance(row, list) or len(row) != 2 or not all(isinstance(value, str) and value for value in row)
        for row in rows
    ):
        raise ValueError("race runtime skip baseline must list [package, test] entries")
    expected = set(map(tuple, rows))
    if len(expected) != len(rows):
        raise ValueError("duplicate identity in race runtime skip baseline")
    exact(expected, skips, "race runtime skip baseline")
    return int(bool(failures))


if __name__ == "__main__":
    try:
        operation, path = sys.argv[1:]
        if operation == "verify":
            sys.exit(verify(Path(path)))
        if operation not in SHARDS:
            raise ValueError(f"unknown race shard: {operation}")
        sys.exit(run(operation, Path(path)))
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
