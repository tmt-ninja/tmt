"""Run one race shard or verify their complete top-level test inventory."""

import csv
import json
import math
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path

CLI = "internal/cli"
API = "internal/adapters/api"
STORAGE = "internal/adapters/storage"
PACKAGE_SHARDS = {
    CLI: ("cli-0", "cli-1", "cli-2", "cli-3"),
    API: ("api-0", "api-1"),
    STORAGE: ("storage",),
}
SHARDS = (*PACKAGE_SHARDS[CLI], *PACKAGE_SHARDS[API], *PACKAGE_SHARDS[STORAGE], "remainder", "workspace")
GO_RACE = ["go", "test", "-race", "-json"]
TERMINAL = {"pass", "skip", "fail"}
EXPECTED_SKIPS = Path(__file__).with_name("race-expected-skips.json")
SKIP_REASONS = Path(__file__).with_name("race-skip-reasons.tsv")
DURATION_WEIGHTS = Path(__file__).with_name("race-duration-weights.json")

def budget_pattern():
    pattern = os.environ["WORKSPACE_BUDGET_TESTS"]
    # Go's -run and -skip search while Python below matches the full name.
    # Anchored literal alternatives make their selections identical.
    if not re.fullmatch(r"\^\([A-Za-z_][A-Za-z0-9_]*(?:\|[A-Za-z_][A-Za-z0-9_]*)*\)\$", pattern):
        raise ValueError("WORKSPACE_BUDGET_TESTS must use anchored literal alternatives: ^(TestA|TestB)$")
    return re.compile(pattern)


def duration_weights():
    return {
        package: {name: max(10, round(elapsed_seconds(seconds) * 100)) for name, seconds in weights.items()}
        for package, weights in json.loads(DURATION_WEIGHTS.read_text()).items()
    }


def select(inventory, shard, module, weights):
    budget = budget_pattern()
    if shard == "workspace":
        return {key for key in inventory if budget.fullmatch(key[1])}
    ordinary = {key for key in inventory if not budget.fullmatch(key[1])}
    if shard == "remainder":
        excluded = {f"{module}/{package}" for package in PACKAGE_SHARDS}
        return {key for key in ordinary if key[0] not in excluded}

    package, shards = next((pkg, group) for pkg, group in PACKAGE_SHARDS.items() if shard in group)
    candidates = {key for key in ordinary if key[0] == f"{module}/{package}"}
    if len(shards) == 1:
        return candidates
    # Largest measured test first. Give unmeasured tests one second and
    # measured zero-duration tests a 0.10s floor. Weights affect placement
    # only: live discovery is always the source of membership.
    costs = {key: weights[package].get(key[1], 100) for key in candidates}
    buckets = [set() for _ in shards]
    loads = [0 for _ in shards]
    for key in sorted(candidates, key=lambda item: (-costs[item], item)):
        i = min(range(len(shards)), key=lambda index: (loads[index], len(buckets[index]), index))
        buckets[i].add(key)
        loads[i] += costs[key]
    return buckets[shards.index(shard)]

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
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    weights = duration_weights()
    budget = os.environ["WORKSPACE_BUDGET_TESTS"]
    if shard == "remainder":
        packages = subprocess.check_output(["go", "list", "-race", "./..."], text=True).splitlines()
        excluded = {f"{module}/{package}" for package in PACKAGE_SHARDS}
        if any(packages.count(package) != 1 for package in excluded):
            raise ValueError("split package missing or duplicated in the original race package list")
        with tempfile.TemporaryDirectory(prefix="go-race-cli-") as tmp:
            start = time.monotonic()
            subprocess.run(["go", "test", "-race", "-c", "-o", str(Path(tmp) / "cli.test"), f"./{CLI}"], check=True)
            report(f"Race remainder CLI test compile for independent inventory: {time.monotonic() - start:.2f}s.")
        start = time.monotonic()
        inventory = list_tests(["./..."])
        args = ["-skip", budget, *[p for p in packages if p not in excluded]]
    elif shard == "workspace":
        packages = os.environ["WORKSPACE_BUDGET_PACKAGES"].split()
        start = time.monotonic()
        inventory = list_tests(packages)
        args = ["-p", "1", "-run", budget, *packages]
    elif shard == "storage":
        start = time.monotonic()
        inventory = list_tests([f"./{STORAGE}"])
        args = ["-skip", budget, f"./{STORAGE}"]
    else:
        package = CLI if shard in PACKAGE_SHARDS[CLI] else API
        start = time.monotonic()
        inventory = list_tests([f"./{package}"])
        names = sorted(name for _, name in select(inventory, shard, module, weights))
        if not names:
            raise ValueError(f"empty race shard: {shard}")
        args = ["-run", "^(" + "|".join(map(re.escape, names)) + ")$", f"./{package}"]
    report(f"Race {shard} discovery, including any remaining test compilation: {time.monotonic() - start:.2f}s.")
    expected = select(inventory, shard, module, weights)
    if not expected:
        raise ValueError(f"empty race shard: {shard}")
    if shard == "workspace" and len(expected) != int(os.environ["WORKSPACE_BUDGET_COUNT"]):
        raise ValueError(f"workspace budget list matches {len(expected)} tests")
    start = time.monotonic()
    status, runs, finished = record_tests(args)
    report(f"Race {shard} test command: {time.monotonic() - start:.2f}s.")
    output.write_text(json.dumps({
        "module": module,
        "inventory": sorted(inventory) if shard == "remainder" else None,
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
    original = manifest["remainder"]["inventory"]
    inventory = set(map(tuple, original))
    if not inventory or len(inventory) != len(original):
        raise ValueError("empty or duplicated original race inventory")
    module = manifest["remainder"]["module"]
    weights = duration_weights()
    union = set()
    skips, failures = set(), set()
    for shard, record in manifest.items():
        if record["module"] != module:
            raise ValueError(f"{shard} identified a different module")
        expected = select(inventory, shard, module, weights)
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
    with SKIP_REASONS.open(newline="") as ledger:
        reasons = {}
        for row in csv.DictReader(ledger, delimiter="\t"):
            key = (row["package"], row["test"])
            if key in reasons or not row["reason"]:
                raise ValueError(f"missing or duplicate reason for expected skip: {key}")
            reasons[key] = row["reason"]
    exact(expected, set(reasons), "checked-in race skip reasons")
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
