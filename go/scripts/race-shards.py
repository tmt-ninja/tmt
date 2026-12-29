"""Partition Go packages, run each test in its assigned mode and verify the receipts."""

import json
import math
import os
import re
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

CLI = "internal/cli"
API = "internal/adapters/api"
STORAGE = "internal/adapters/storage"
WORKSPACE = "internal/adapters/workspace"
PACKAGE_SHARDS = {
    CLI: ("cli-0", "cli-1", "cli-2", "cli-3"),
    API: ("api-0", "api-1"),
    STORAGE: ("storage-0", "storage-1"),
    # These packages run each selected test with the page store both off and on.
    "internal/adapters/pages/page": ("page-0", "page-1"),
    "internal/adapters/pages/serve": ("serve-0", "serve-1", "serve-2"),
    "internal/pagecmd": ("pagecmd-0", "pagecmd-1", "pagecmd-2"),
}
SHARD_PACKAGE = {shard: pkg for pkg, group in PACKAGE_SHARDS.items() for shard in group}
# Every other package, placed whole by its measured duration (#9794). The first shard also
# lists the tests of every package, internal/cli included: the inventory that `verify` checks
# all shards against. That takes 212 s, in which a shard gets through about 3.5 s of package
# time a second; in hundredths of a second as the weights.
REMAINDER_SHARDS = ("remainder-0", "remainder-1")
REFERENCE_SHARD = REMAINDER_SHARDS[0]
REMAINDER_LOADS = (742_00, 0)
SHARDS = (*SHARD_PACKAGE, *REMAINDER_SHARDS, "workspace")
# Ordinary (no -race) shards for CI's Go tests job and go.yml's dispatched test jobs:
# internal/cli split by measured test duration, and every other package placed
# by its measured duration (#9600). The workspace package alone fills a shard, so
# its tests are placed one by one (#9733). The workspace budget tests run in their
# own workflow step beside the last rest shard.
ORDINARY_CLI_SHARDS = tuple(f"ordinary-cli-{index}" for index in range(4))
ORDINARY_REST_SHARDS = tuple(f"ordinary-rest-{index}" for index in range(3))
# What the later steps of each rest job in ci.yml cost, in hundredths of a second as the
# weights: the Pages sharing tests, and the workspace budget tests. A step has the job to
# itself, while a shard gets through about 2.5 s of package time a second.
ORDINARY_REST_STEPS = (175_00, 0, 51_00)
ORDINARY_REST_SPEED = 2.5
ORDINARY_SHARDS = (*ORDINARY_CLI_SHARDS, *ORDINARY_REST_SHARDS)
GO_TEST = ["go", "test", "-trimpath", "-json"]
GO_RACE = [*GO_TEST, "-race"]
GO_NATIVE_RACE = [*GO_RACE, "-tags", "nativecompat"]
TERMINAL = {"pass", "skip", "fail"}
WORKFLOW = Path(__file__).resolve().parents[2] / ".github/workflows/go.yml"
DURATION_WEIGHTS = Path(__file__).with_name("race-duration-weights.json")


# Keep full owners in sync with archtest's production goroutine allowlist.
RACE_PACKAGES = frozenset({
    "internal/extobjects/carrier", "internal/ops/run",
    *(f"internal/adapters/{name}" for name in (
        "channel", "extserve", "headless", "process", "pty", "release", "remote/door", "remote/line",
        "remote/objecthub", "tick",
    )),
})

# Only these top-level identities move out of their package's ordinary run.
TARGETS = {
    CLI: {
        "TestConfigProcessConcurrentLocalWritesKeepOpaqueData",
        "TestEmbeddedCodexResumeWaitsForFlusher",
        "TestLegacyDigestNoticeHasOneExclusivePrivateWinner",
        "TestAgentNamingFinishReturnsTheOutcomeOfAnEndedWorkerOnly",
    },
    STORAGE: {
        "TestHookWriterReserveScopesBusyTimeout",
        "TestBoundedReadRestoresWriterBusyTimeout",
        "TestConcurrentFreshOpen",
        "TestConcurrentRoomJoinsPreserveExistingRoster",
        "TestProviderFormsOrderScopeAndMarkSentOnce",
        "TestRoomDispatchReceiptFailureRollsBackAndRetryPublishesOnce",
    },
    "internal/adapters/remote/session": {
        "TestConcurrentDuplicateHasOneAdmissionWinner",
        "TestConcurrentSessionsShareOneDeviceJournalAndIdempotentAck",
    },
    "internal/adapters/remote/objects": {"TestConcurrentReservation"},
    "internal/adapters/pages/serve": {
        "TestLocksAreTakenInOneOrder",
        "TestASaveDoesNotWaitForAnotherPage",
        "TestEditsOfOnePageWaitForEachOther",
        "TestAnEditOfAPageThatMovedIsPreparedAgain",
    },
    "internal/adapters/pagedecoder": {
        "TestOnlyTwoChildrenRunAtATime",
        "TestConcurrentReadsOfOnePageStartOneChild",
    },
}


def targets(module):
    return {(f"{module}/{pkg}", name) for pkg, names in TARGETS.items() for name in names}


def pattern(names):
    return "^(" + "|".join(map(re.escape, sorted(names))) + ")$"


def ordinary_skip(budget, packages):
    names = [name for pkg in packages for name in TARGETS[pkg]]
    return budget if not names else budget + "|" + pattern(names)


def full_race():
    return os.environ.get("GO_FULL_RACE") == "true"


def partition(module, packages):
    all_packages = set(packages)
    race = {f"{module}/{p}" for p in RACE_PACKAGES}
    required = race | {f"{module}/{p}" for p in TARGETS}
    if len(all_packages) != len(packages) or not required <= all_packages:
        raise ValueError(f"Invalid Go package inventory, missing: {sorted(required - all_packages)}")
    return (all_packages, set()) if full_race() else (race, all_packages - race)


def package_list(tags=()):
    return subprocess.check_output(["go", "list", *tags, "./..."], text=True).splitlines()


def concurrent(output):
    tags = ["-tags", os.environ["ORDINARY_TAGS"]] if os.environ.get("ORDINARY_TAGS") else []
    command = [*GO_RACE, *tags]
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    packages = package_list(tags)
    owners, _ = partition(module, packages)
    budget = budget_pattern()
    expected = list_tests(sorted(owners), command)
    exact(owners, {pkg for pkg, _ in expected}, "concurrent package inventory")
    expected |= targets(module)
    if any(budget.fullmatch(name) for _, name in expected):
        raise ValueError("Concurrent owners overlap the isolated workspace budget")
    status, started, finished = record_tests(command, "25m", sorted(owners))
    for package, names in TARGETS.items():
        if status:
            break
        code, runs, results = record_tests(command, "25m", ["-run", pattern(names), f"./{package}"])
        started.update(runs)
        finished.update(results)
        status = code
    write_receipt(output, module, status, started, finished, inventory=sorted(expected),
                  assigned=sorted(expected), allPackages=packages, packages=sorted(owners))
    if not status:
        exact(expected, started, "concurrent starts")
        exact(expected, set(finished), "concurrent results")
        report(f"Concurrent: {len(expected)} identities, "
               f"{sum(state == 'skip' for state, _ in finished.values())} skipped.")
    return status


def budget_packages(packages):
    roots = os.environ["WORKSPACE_BUDGET_PACKAGES"].split()
    selected = sorted(p for p in packages if any(p.endswith(root[1:]) for root in roots))
    if not selected:
        raise ValueError("No workspace budget packages for this mode")
    return selected


def budget_pattern():
    pattern = os.environ.get("WORKSPACE_BUDGET_TESTS")
    if pattern is None:
        line = re.search(r"^  WORKSPACE_BUDGET_TESTS: '(.*)'$", WORKFLOW.read_text(), re.MULTILINE)
        pattern = line[1] if line else ""
    # Go's -run and -skip search while Python below matches the full name.
    # Anchored literal alternatives make their selections identical.
    if not re.fullmatch(r"\^\([A-Za-z_][A-Za-z0-9_]*(?:\|[A-Za-z_][A-Za-z0-9_]*)*\)\$", pattern):
        raise ValueError("WORKSPACE_BUDGET_TESTS must use anchored literal alternatives: ^(TestA|TestB)$")
    return re.compile(pattern)


def duration_weights():
    try:
        weights = json.loads(DURATION_WEIGHTS.read_text())
    except (OSError, ValueError):
        return {}
    if not isinstance(weights, dict):
        return {}
    return {
        package: {name: max(10, round(seconds * 100)) for name, seconds in entries.items()
                  if type(seconds) in (int, float) and 0 <= seconds <= 25 * 60}
        for package, entries in weights.items() if isinstance(entries, dict)
    }


def remainder_packages(module, packages, weights):
    """Each remainder shard's packages, the slowest first: go test starts them in this order."""
    costs = {f"{module}/{name}": cost for name, cost in weights.get("race-remainder", {}).items()}
    whole = set(packages) - {f"{module}/{package}" for package in PACKAGE_SHARDS}
    loads = REMAINDER_LOADS if costs else ()
    return [sorted(group, key=lambda package: (-costs.get(package, 100), package))
            for group in balance(whole, len(REMAINDER_SHARDS), costs, name=lambda package: package, loads=loads)]


def select(inventory, shard, module, weights, packages):
    budget = budget_pattern()
    if shard == "workspace":
        return {key for key in inventory if budget.fullmatch(key[1])}
    ordinary = {key for key in inventory if not budget.fullmatch(key[1])}
    if shard in REMAINDER_SHARDS:
        owned = remainder_packages(module, packages, weights)[REMAINDER_SHARDS.index(shard)]
        return {key for key in ordinary if key[0] in owned}

    package = SHARD_PACKAGE[shard]
    shards = PACKAGE_SHARDS[package]
    candidates = {key for key in ordinary if key[0] == f"{module}/{package}"}
    # Largest measured test first. Give unmeasured tests one second and
    # measured zero-duration tests a 0.10s floor. Weights affect placement
    # only: live discovery is always the source of membership.
    return balance(candidates, len(shards), weights.get(package, {}))[shards.index(shard)]


def balance(candidates, count, weights, name=lambda key: key[1], loads=()):
    costs = {key: weights.get(name(key), 100) for key in candidates}
    buckets = [set() for _ in range(count)]
    loads = list(loads) or [0] * count
    for key in sorted(candidates, key=lambda item: (-costs[item], item)):
        i = min(range(count), key=lambda index: (loads[index], len(buckets[index]), index))
        buckets[i].add(key)
        loads[i] += costs[key]
    return buckets


def rest_units(module, packages, workspace_tests):
    """Each rest shard's (package, "") for a whole package and (package, test) for a workspace test."""
    # Placement only: what has no measured duration counts one second.
    weights = duration_weights()
    costs = {(f"{module}/{name}", ""): cost for name, cost in weights.get("ordinary-rest", {}).items()}
    costs |= {(f"{module}/{WORKSPACE}", name): cost for name, cost in weights.get(WORKSPACE, {}).items()}
    units = {(package, "") for package in packages if package != f"{module}/{WORKSPACE}"}
    steps = ORDINARY_REST_STEPS if costs else (0,) * len(ORDINARY_REST_SHARDS)
    # The workspace tests run one after another, so they stay out of the first shard and its long step.
    tests = [set(), *balance(workspace_tests, len(steps) - 1, costs, name=lambda unit: unit, loads=steps[1:])]
    loads = [ORDINARY_REST_SPEED * step + sum(costs.get(unit, 100) for unit in group)
             for step, group in zip(steps, tests)]
    return [group | rest for group, rest in zip(tests, balance(units, len(steps), costs, name=lambda unit: unit, loads=loads))]


def list_tests(packages, command=GO_RACE):
    listed = subprocess.check_output([*command, "-list", ".", *packages], text=True)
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


def watch(child):
    """Stop a go test whose output never ends, before the job's limit erases its log.

    go test's own -timeout ends a hung test with its stacks. It does not end the
    wait for a process that a finished test left alive holding the output pipe,
    so that case is named here: the processes still alive are printed and the
    step fails. TMT_GO_TEST_WATCHDOG_SECONDS unset or 0 leaves the wait unbounded.
    """
    seconds = int(os.environ.get("TMT_GO_TEST_WATCHDOG_SECONDS", "0"))
    if seconds <= 0:
        return None

    def expire():
        report(f"go test (pid {child.pid}) had not ended its output after {seconds}s; processes alive:")
        listing = subprocess.run(["ps", "-eo", "pid,ppid,pgid,etime,args"], capture_output=True, text=True)
        for line in listing.stdout.splitlines():
            print(line[:300])
        sys.stdout.flush()
        os._exit(3)

    timer = threading.Timer(seconds, expire)
    timer.daemon = True
    timer.start()
    return timer


def record_tests(command, timeout, args, skip_notes=None):
    runs, finished = set(), {}
    last_output = {}
    # A repeated test fails the run only after all output is printed: a second copy
    # of a package's tests (colabpages.Twice) puts its failure reason after them.
    repeated = None
    with subprocess.Popen([*command, "-count=1", "-timeout", timeout, *args],
                          stdout=subprocess.PIPE, text=True) as child:
        watchdog = watch(child)
        for line in child.stdout:
            event = json.loads(line)
            action, name = event["Action"], event.get("Test")
            if action in ("output", "build-output"):
                print(event["Output"], end="", flush=True)
            if not name:
                continue
            key = (event["Package"], name)
            if skip_notes is not None:
                if action == "output":
                    note = re.fullmatch(r"\s+[^:\n]+\.go:\d+:\s+([^\r\n]+)\s*", event["Output"])
                    if note:
                        last_output[key] = "".join(c for c in note[1] if c.isprintable())[:240]
                elif action in TERMINAL:
                    note = last_output.pop(key, "")
                    if action == "skip":
                        skip_notes[key] = note
            if "/" in name:
                continue
            if action == "run":
                if key in runs:
                    repeated = repeated or f"test started more than once: {key}"
                runs.add(key)
            elif action in TERMINAL:
                if key in finished:
                    repeated = repeated or f"test finished more than once: {key}"
                # Go omits zero Elapsed values from its JSON stream.
                finished[key] = (action, elapsed_seconds(event.get("Elapsed", 0)))
        status = child.wait()
        if watchdog:
            watchdog.cancel()
    if repeated:
        raise ValueError(repeated)
    return status, runs, finished


def report(line):
    print(line)
    if summary_path := os.environ.get("GITHUB_STEP_SUMMARY"):
        with Path(summary_path).open("a") as summary:
            print(line, file=summary)


def run(shard, output):
    budget_pattern()
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    weights = duration_weights()
    budget = os.environ["WORKSPACE_BUDGET_TESTS"]
    all_packages = package_list()
    packages, _ = partition(module, all_packages)
    if shard == REFERENCE_SHARD:
        with tempfile.TemporaryDirectory(prefix="go-race-cli-") as tmp:
            start = time.monotonic()
            subprocess.run(["go", "test", "-trimpath", "-race", "-c", "-o", str(Path(tmp) / "cli.test"), f"./{CLI}"], check=True)
            report(f"Race {shard} CLI test compile for independent inventory: {time.monotonic() - start:.2f}s.")
    start = time.monotonic()
    if shard in REMAINDER_SHARDS:
        owned = remainder_packages(module, packages, weights)[REMAINDER_SHARDS.index(shard)]
        inventory = list_tests(sorted(packages) if shard == REFERENCE_SHARD else owned)
        args = ["-skip", budget, *owned]
    elif shard == "workspace":
        owned = budget_packages(packages)
        inventory = list_tests(owned)
        args = ["-p", "1", "-run", budget, *owned]
    else:
        package = SHARD_PACKAGE[shard]
        inventory = list_tests([f"./{package}"])
        names = sorted(name for _, name in select(inventory, shard, module, weights, packages))
        if not names:
            raise ValueError(f"empty race shard: {shard}")
        args = ["-run", "^(" + "|".join(map(re.escape, names)) + ")$", f"./{package}"]
    report(f"Race {shard} discovery, including any remaining test compilation: {time.monotonic() - start:.2f}s.")
    expected = select(inventory, shard, module, weights, packages)
    if not expected:
        raise ValueError(f"empty race shard: {shard}")
    start = time.monotonic()
    status, runs, finished = record_tests(GO_RACE, "25m", args)
    report(f"Race {shard} test command: {time.monotonic() - start:.2f}s.")
    write_receipt(output, module, status, runs, finished,
                  inventory=sorted(inventory) if shard == REFERENCE_SHARD else None,
                  packages=sorted(packages) if shard == REFERENCE_SHARD else None,
                  allPackages=all_packages if shard == REFERENCE_SHARD else None,
                  assigned=sorted(expected))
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


def run_context():
    return [os.environ.get("GITHUB_SHA"), os.environ.get("GITHUB_RUN_ID")]


def write_receipt(output, module, status, started, finished, **extra):
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps({
        "context": run_context(),
        "module": module,
        "exitCode": status,
        "started": sorted(started),
        "finished": sorted((*key, state, seconds) for key, (state, seconds) in finished.items()),
        **extra,
    }) + "\n")


def record_workspace(output):
    budget = os.environ["WORKSPACE_BUDGET_TESTS"]
    budget_pattern()
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    all_packages = package_list()
    _, packages = partition(module, all_packages)
    args = ["-p", "1", "-run", budget, *budget_packages(packages)]
    status, started, finished = record_tests(GO_TEST, "14m", args)
    write_receipt(output, module, status, started, finished,
                  allPackages=all_packages, packages=sorted(packages))
    return status


def record_ordinary_shard(shard, output):
    # ORDINARY_TAGS selects a build flavour (main CI's nativecompat leg). It is an
    # explicit -tags argument, never GOFLAGS, which tests' own go builds inherit.
    tags = ["-tags", os.environ["ORDINARY_TAGS"]] if os.environ.get("ORDINARY_TAGS") else []
    command = [*GO_TEST, *tags]
    budget = budget_pattern()
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    split = os.environ.get("GO_SPLIT_CONCURRENT") == "true"
    moved = targets(module) if split else set()
    all_packages = package_list(tags)
    if shard in ORDINARY_CLI_SHARDS:
        packages = [f"{module}/{CLI}"]
        inventory = list_tests([f"./{CLI}"], command) - moved
        candidates = {key for key in inventory if not budget.fullmatch(key[1])}
        expected = balance(candidates, len(ORDINARY_CLI_SHARDS),
                           duration_weights().get(CLI, {}))[ORDINARY_CLI_SHARDS.index(shard)]
        names = sorted(name for _, name in expected)
        args = ["-run", "^(" + "|".join(map(re.escape, names)) + ")$", f"./{CLI}"]
    else:
        packages = all_packages
        if split:
            _, packages = partition(module, packages)
            packages = sorted(packages)
        if packages.count(f"{module}/{CLI}") != 1:
            raise ValueError("internal/cli missing or duplicated in the package list")
        packages = [package for package in packages if package != f"{module}/{CLI}"]
        tests = set()
        if f"{module}/{WORKSPACE}" in packages:
            tests = {key for key in list_tests([f"./{WORKSPACE}"], command) - moved if not budget.fullmatch(key[1])}
        units = rest_units(module, packages, tests)[ORDINARY_REST_SHARDS.index(shard)]
        elsewhere = {name for _, name in tests - units}
        packages = sorted({package for package, _ in units})
        inventory = list_tests(packages, command) - moved
        # -skip works on names in every package of the command, so a name may not stand for two tests here.
        if clash := sorted(key for key in inventory - tests if key[1] in elsewhere):
            raise ValueError(f"These tests have the name of a {WORKSPACE} test; rename them: {clash}")
        expected = {key for key in inventory if not budget.fullmatch(key[1]) and key[1] not in elsewhere}
        skip = ordinary_skip(budget.pattern, TARGETS.keys() - {CLI} if split else [])
        args = ["-skip", f"{skip}|{pattern(elsewhere)}" if elsewhere else skip, *packages]
    if not expected:
        raise ValueError(f"empty test shard: {shard}")
    status, started, finished = record_tests(command, "14m", args)
    write_receipt(output, module, status, started, finished, assigned=sorted(expected),
                  inventory=sorted(inventory), allPackages=all_packages, packages=packages)
    if status != 0:
        return status
    exact(expected, started, f"{shard} starts")
    exact(expected, set(finished), f"{shard} results")
    report(f"Test {shard}: {len(expected)} identities, "
           f"{sum(state == 'skip' for state, _ in finished.values())} skipped.")
    return 0


def read_receipt(directory, artifact, filename):
    try:
        return json.loads((directory / artifact / filename).read_text())
    except FileNotFoundError as error:
        raise ValueError(f"Missing race receipt {artifact}/{filename}; check the job that uploads {artifact}.") from error


def receive(record, label, expected, context, module):
    if record["module"] != module or record.get("context") != context:
        raise ValueError(f"{label} identified a different module, revision, or workflow run")
    results = {}
    for package, name, status, seconds in record["finished"]:
        elapsed_seconds(seconds)
        results[package, name] = status
    started = set(map(tuple, record["started"]))
    if len(started) != len(record["started"]) or len(results) != len(record["finished"]):
        raise ValueError(f"duplicate identity in {label} evidence")
    exact(expected, started, f"{label} starts")
    exact(expected, set(results), f"{label} results")
    if any(state not in TERMINAL for state in results.values()):
        raise ValueError(f"invalid terminal state in {label} evidence")
    return results


def reference_receipt(directory):
    shard = REFERENCE_SHARD if full_race() else "concurrent"
    return read_receipt(directory, f"go-race-{shard}", f"race-{shard}.json")


def verify_standalone(directory):
    budget_pattern()
    manifest = {
        shard: read_receipt(directory, f"go-race-{shard}", f"race-{shard}.json")
        for shard in (SHARDS if full_race() else ("concurrent",))
    }
    reference = manifest[REFERENCE_SHARD if full_race() else "concurrent"]
    race, _ = partition(reference["module"], reference["allPackages"])
    if sorted(race) != reference["packages"]:
        raise ValueError("Invalid race package selection")
    original = reference["inventory"]
    inventory = set(map(tuple, original))
    moved = set() if full_race() else targets(reference["module"])
    exact(moved, {key for key in inventory if key[0] not in race}, "targeted race tests")
    if not full_race():
        exact(race, {pkg for pkg, _ in inventory - moved}, "concurrent owner receipts")
    if not inventory or len(inventory) != len(original):
        raise ValueError("empty or duplicated original race inventory")
    module, context = reference["module"], reference.get("context")
    if any(run_context()) and context != run_context():
        raise ValueError("race receipts do not identify this revision and workflow run")

    weights = duration_weights()
    union = {}
    failed = False
    for shard, record in manifest.items():
        expected = select(inventory, shard, module, weights, race) if full_race() else inventory
        assigned = set(map(tuple, record["assigned"]))
        if not expected or union.keys() & expected or len(assigned) != len(record["assigned"]):
            raise ValueError(f"empty, overlapping, or duplicated assignment in {shard}")
        exact(expected, assigned, f"{shard} assignment")
        results = receive(record, shard, expected, context, module)
        union.update(results)
        failed |= record["exitCode"] != 0 or "fail" in results.values()
        report(f"Race {shard}: {len(expected)} identities, "
               f"{sum(s == 'skip' for s in results.values())} skipped, "
               f"{sum(s == 'fail' for s in results.values())} failed.")
    exact(inventory, set(union), "race shard union")
    report(f"Exact race union: {len(union)} identities, {sum(s == 'pass' for s in union.values())} passed, "
           f"{sum(s == 'skip' for s in union.values())} runtime skips, {sum(s == 'fail' for s in union.values())} failed.")
    return inventory, module, context, union, failed


def verify_ordinary(directory, race_inventory, module, context):
    reference = reference_receipt(directory)
    all_packages = reference["allPackages"]
    race, packages = partition(module, all_packages)
    ordinary = {}
    failed = False
    budget = budget_pattern()
    inventory = set()
    if not full_race():
        listed = {}
        for shard in ORDINARY_SHARDS:
            record = read_receipt(directory, f"go-race-{shard}", f"{shard}.json")
            if record["allPackages"] != all_packages:
                raise ValueError(f"Inconsistent package partition in {shard}")
            tests = identities(record["inventory"], f"{shard} inventory")
            if any(pkg not in record["packages"] for pkg, _ in tests):
                raise ValueError(f"Invalid ordinary inventory in {shard}")
            inventory |= tests
            listed["cli" if shard in ORDINARY_CLI_SHARDS else shard] = record["packages"]
            assigned = identities(record["assigned"], f"{shard} assignment")
            if not assigned or ordinary.keys() & assigned:
                raise ValueError(f"empty or overlapping assignment in {shard}")
            results = receive(record, shard, assigned, context, module)
            ordinary.update(results)
            failed |= record["exitCode"] != 0 or "fail" in results.values()
        # Every ordinary package was listed by one shard, the split workspace package by
        # one or more, and every listed test ran in one.
        rows = [package for group in listed.values() for package in group]
        workspace_package = f"{module}/{WORKSPACE}"
        whole = [package for package in rows if package != workspace_package]
        if sorted(whole + [workspace_package] * (workspace_package in rows)) != sorted(packages):
            raise ValueError("The ordinary shards do not cover each package once")
        if inventory & race_inventory:
            raise ValueError("Invalid ordinary inventory")
        workspace = {key for key in inventory if budget.fullmatch(key[1])}
        exact(inventory - workspace, set(ordinary), "ordinary shard union")
        record = read_receipt(directory, f"go-race-{ORDINARY_REST_SHARDS[-1]}", "ordinary-workspace.json")
        if record["allPackages"] != all_packages or record["packages"] != sorted(packages):
            raise ValueError("Inconsistent package partition in ordinary-workspace")
        results = receive(record, "ordinary-workspace", workspace, context, module)
        ordinary.update(results)
        failed |= record["exitCode"] != 0 or "fail" in results.values()
    budget_names = budget.pattern[2:-2].split("|")
    matched = [name for _, name in inventory | race_inventory if budget.fullmatch(name)]
    count = int(os.environ.get("WORKSPACE_BUDGET_COUNT", len(budget_names)))
    if len(matched) != count or sorted(matched) != sorted(budget_names):
        raise ValueError("Workspace budget inventory mismatch across ordinary and race")
    report(f"Exact package partition: {len(race)} race + {len(packages)} ordinary = {len(all_packages)} packages.")
    return ordinary, failed


def record_nativecompat(directory, output):
    race_inventory, module, context, standalone, failed = verify_standalone(directory)
    ordinary, ordinary_failed = verify_ordinary(directory, race_inventory, module, context)
    failed |= ordinary_failed
    standalone.update(ordinary)
    if failed:
        raise ValueError("Cannot derive nativecompat selection from failed standalone race shards")
    skipped = {key for key, state in standalone.items() if state == "skip"}
    start = time.monotonic()
    packages = package_list()
    reference = reference_receipt(directory)
    if reference["allPackages"] != packages:
        raise ValueError("Nativecompat worker has a different Go package inventory")
    race, ordinary_packages = partition(module, packages)
    # Include nativecompat-only tests as well as standalone runtime skips.
    inventory = list_tests(sorted(race), GO_NATIVE_RACE)
    if ordinary_packages:
        inventory |= list_tests(sorted(ordinary_packages), [*GO_TEST, "-tags", "nativecompat"])
        exact(targets(module), targets(module) & inventory, "nativecompat targets")
    selected = (inventory - standalone.keys()) | (skipped & inventory)
    report(f"Nativecompat discovery: {time.monotonic() - start:.2f}s.")

    start = time.monotonic()
    status, started, finished, skip_notes = 0, set(), {}, {}
    groups = {}
    for package, name in selected:
        instrument = package in race or (package, name) in targets(module)
        groups.setdefault((package, instrument), []).append(name)
    for (package, instrument), names in sorted(groups.items()):
        names.sort()
        pattern = "^(" + "|".join(map(re.escape, names)) + ")$"
        exit_code, runs, results = record_tests(
            GO_NATIVE_RACE if instrument else [*GO_TEST, "-tags", "nativecompat"],
            "25m", ["-p", "1", "-run", pattern, package], skip_notes
        )
        if started & runs or finished.keys() & results.keys():
            raise ValueError(f"Overlapping nativecompat test executions for {package}")
        status = status or exit_code
        started.update(runs)
        finished.update(results)
    report(f"Nativecompat commands: {time.monotonic() - start:.2f}s.")
    write_receipt(output, module, status, started, finished,
                  requested=sorted(skipped), inventory=sorted(inventory),
                  absent=sorted(skipped - inventory),
                  skipNotes=sorted((*key, note) for key, note in skip_notes.items()))
    if status == 0:
        exact(selected, started, "nativecompat starts")
        exact(selected, set(finished), "nativecompat results")
    return status


def identities(rows, label):
    if any(not isinstance(row, list) or len(row) != 2 or not all(isinstance(value, str) for value in row)
           for row in rows):
        raise ValueError(f"Malformed identity in {label}")
    unique = {tuple(row) for row in rows}
    if len(unique) != len(rows):
        raise ValueError(f"Duplicate identity in {label}")
    return unique


def verify_nativecompat(directory, module, context, standalone):
    record = read_receipt(directory, "go-race-nativecompat", "race-nativecompat.json")
    skipped = {key for key, state in standalone.items() if state == "skip"}
    exact(skipped, identities(record["requested"], "nativecompat request"), "nativecompat request")
    inventory = identities(record["inventory"], "nativecompat discovery")
    packages = reference_receipt(directory)["allPackages"]
    if not inventory or any(package not in packages or not name.isidentifier() for package, name in inventory):
        raise ValueError("Nativecompat discovery contains an invalid or unrelated test")
    absent = skipped - inventory
    exact(absent, identities(record["absent"], "nativecompat absent"), "nativecompat absent")
    selected = (inventory - standalone.keys()) | (skipped & inventory)
    results = receive(record, "nativecompat", selected, context, module)
    for package, name in sorted(absent):
        report(f"Absent under the nativecompat build: {package} {name}")
    skipped_in_nativecompat = {key for key, state in results.items() if state == "skip"}
    notes = {}
    for package, name, note in record["skipNotes"]:
        key = (package, name)
        if key in notes or (package, name.split("/", 1)[0]) not in results or not isinstance(note, str):
            raise ValueError("Invalid nativecompat skip evidence")
        notes[key] = note
    exact(skipped_in_nativecompat, {key for key in notes if "/" not in key[1]}, "nativecompat top-level skips")
    for (package, name), note in sorted(notes.items()):
        report(f"Still skipped under nativecompat: {package} {name}: {note or 'no reason in test output'}")
    report(f"Nativecompat complement: {len(skipped)} requested, {len(absent)} absent, "
           f"{sum(state == 'pass' for state in results.values())} top-level passes, "
           f"{len(skipped_in_nativecompat)} top-level skips, {sum('/' in key[1] for key in notes)} subtest skips, "
           f"{sum(state == 'fail' for state in results.values())} failed.")
    return record["exitCode"] != 0 or "fail" in results.values()


def verify(directory):
    inventory, module, context, union, failed = verify_standalone(directory)
    ordinary, ordinary_failed = verify_ordinary(directory, inventory, module, context)
    failed |= ordinary_failed
    union.update(ordinary)
    failed |= verify_nativecompat(directory, module, context, union)
    return int(failed)


if __name__ == "__main__":
    try:
        if sys.argv[1:] == ["cli-shards"]:  # For a caller that runs them on separate runners.
            print(json.dumps({"package": CLI, "shards": ORDINARY_CLI_SHARDS}))
            sys.exit()
        operation, path, *extra = sys.argv[1:]
        if operation == "nativecompat":
            output, = extra
            sys.exit(record_nativecompat(Path(path), Path(output)))
        if extra:
            raise ValueError(f"unexpected arguments for {operation}")
        if operation == "verify":
            sys.exit(verify(Path(path)))
        if operation == "ordinary-workspace":
            sys.exit(record_workspace(Path(path)))
        if operation == "concurrent" and not full_race():
            sys.exit(concurrent(Path(path)))
        if operation in ORDINARY_SHARDS:
            sys.exit(record_ordinary_shard(operation, Path(path)))
        if operation not in SHARDS:
            raise ValueError(f"unknown race shard: {operation}")
        sys.exit(run(operation, Path(path)))
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
