"""Run one race shard or verify their complete top-level test inventory."""

import json
import os
import re
import subprocess
import sys
from pathlib import Path

CLI_SHARDS = ("cli-0", "cli-1", "cli-2")
SHARDS = (*CLI_SHARDS, "other", "workspace")
CLI = "./internal/cli"
GO_RACE = ["go", "test", "-race", "-json"]
TERMINAL = {"pass", "skip", "fail"}


def budget_pattern():
    return re.compile(os.environ["WORKSPACE_BUDGET_TESTS"])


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
                finished[key] = action
        status = child.wait()
    return status, runs, finished


def report(line):
    print(line)
    with Path(os.environ["GITHUB_STEP_SUMMARY"]).open("a") as summary:
        print(line, file=summary)


def run(shard, output):
    cli_package = subprocess.check_output(["go", "list", "-race", CLI], text=True).strip()
    budget = os.environ["WORKSPACE_BUDGET_TESTS"]
    if shard == "other":
        packages = subprocess.check_output(["go", "list", "-race", "./..."], text=True).splitlines()
        if packages.count(cli_package) != 1:
            raise ValueError("CLI package missing or duplicated in the original race package list")
        inventory = list_tests(["./..."])
        args = ["-skip", budget, *[p for p in packages if p != cli_package]]
    elif shard == "workspace":
        packages = os.environ["WORKSPACE_BUDGET_PACKAGES"].split()
        inventory = list_tests(packages)
        args = ["-p", "1", "-run", budget, *packages]
    else:
        inventory = list_tests([CLI])
        names = sorted(name for _, name in select(inventory, shard, cli_package))
        args = ["-run", "^(" + "|".join(map(re.escape, names)) + ")$", CLI]
    expected = select(inventory, shard, cli_package)
    if not expected:
        raise ValueError(f"empty race shard: {shard}")
    if shard == "workspace" and len(expected) != int(os.environ["WORKSPACE_BUDGET_COUNT"]):
        raise ValueError(f"workspace budget list matches {len(expected)} tests")
    status, runs, finished = record_tests(args)
    output.write_text(json.dumps({
        "cli_package": cli_package,
        "inventory": sorted(inventory) if shard == "other" else None,
        "assigned": sorted(expected),
        "started": sorted(runs),
        "finished": sorted((*key, state) for key, state in finished.items()),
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


def verify(directory):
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
    skips = set()
    for shard, record in manifest.items():
        if record["cli_package"] != cli_package:
            raise ValueError(f"{shard} identified a different CLI package")
        expected = select(inventory, shard, cli_package)
        assigned = set(map(tuple, record["assigned"]))
        results = {(package, name): status for package, name, status in record["finished"]}
        started = set(map(tuple, record["started"]))
        if (len(assigned) != len(record["assigned"]) or len(started) != len(record["started"])
                or len(results) != len(record["finished"])):
            raise ValueError(f"duplicate identity in {shard} evidence")
        exact(expected, assigned, f"{shard} assignment")
        exact(expected, started, f"{shard} starts")
        exact(expected, set(results), f"{shard} results")
        if not expected or union & expected or any(state not in {"pass", "skip"} for state in results.values()):
            raise ValueError(f"invalid results or overlapping assignment for {shard}")
        union.update(expected)
        skips.update(key for key, state in results.items() if state == "skip")
        report(f"Race {shard}: {len(expected)} identities, {sum(s == 'skip' for s in results.values())} skipped")
    exact(inventory, union, "race shard union")
    report(f"Exact race union: {len(union)} identities, {len(skips)} runtime skips.")
    for package, name in sorted(skips):
        report(f"- Runtime skip: `{package} {name}`")
    return 0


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
