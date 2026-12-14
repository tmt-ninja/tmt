"""Plan, record and verify the nativecompat suite's exact test partitions."""

import hashlib
import importlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

race = importlib.import_module("race-shards")
pair_skips = importlib.import_module("pair-skips")
GO = [*race.GO_TEST, "-tags", "nativecompat"]
EXECUTABLES = {"tmt", "tmt-driver-herdr"}

# Keep the release readers/writers together, independently of same-command
# output comparisons. Mixed scenarios (e.g. PTY reentry) stay intact. The
# budgeted workspace cases still run alone, including the Rust codec pair.
COMPATIBILITY = {
    "test/parity": (
        "TestFreshSchemaMatchesNative",
        "TestNativeReleasePinsNameEveryNativeTarget",
        "TestRollbackToTheRustReleaseKeepsTheGoStoreAndReceipts",
        "TestRollbackAfterManagedCodexCapture",
        "TestRollbackFlushesPendingAgyFinalAsEmpty",
    ),
    "internal/adapters/storage": ("TestTrialRehearsalOnNativeRootMatchesNative",),
    "internal/adapters/install": (
        "TestLegacyNativeHandoffSameLayoutMatchesNative",
        "TestNativePRLockedTransferMatchesNative",
        "TestOfflineCLIActivationMatchesNative",
        "TestOfflineOpsActivationMatchesNative",
        "TestOfflineExtensionProductsMatchNative",
    ),
    "internal/cli": (
        "TestLaunchRowsConfirmAcrossRuntimes",
        "TestPTYServeReentryConfirmsCommittedRuntime",
        "TestPTYCallerContextMatchesNative",
        "TestFixedPathDriverInstallUsesPrivateConsentAndNativeProbe",
        "TestShippedHerdrApprovalPinsActivePrivateReceipt",
        "TestNativeRenameDatabaseMatchesMainOnPrivateRoots",
        "TestAbsentExtensionCommandsBeforeTheDefaultRootCutover",
        "TestExtensionInstallPathsBeforeTheDefaultRootCutover",
        "TestManagedExtensionInstallMovesTheDefaultRootFirst",
        "TestExtensionLifecycleHumanMatchesNative",
    ),
}


def digest(path):
    sha256 = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            sha256.update(block)
    return sha256.hexdigest()


def assignments(plan):
    inventory = race.identities(plan["inventory"], "nativecompat inventory")
    module = plan["module"]
    budget = race.budget_pattern()
    workspace = {key for key in inventory if budget.fullmatch(key[1])}
    budget_packages = {module + "/" + pkg.removeprefix("./")
                       for pkg in os.environ["WORKSPACE_BUDGET_PACKAGES"].split()}
    if (len(workspace) != int(os.environ["WORKSPACE_BUDGET_COUNT"])
            or any(pkg not in budget_packages for pkg, _ in workspace)):
        raise ValueError("Nativecompat workspace inventory differs from the isolated selection")
    compatibility = race.identities([[module + "/" + pkg, name]
                                     for pkg, names in COMPATIBILITY.items() for name in names],
                                    "nativecompat state and rollback")
    # -run and -skip match names across packages. Reject stale names and
    # collisions before scheduling, even when a package moves.
    names = {name for _, name in compatibility}
    race.exact(compatibility, {key for key in inventory - workspace if key[1] in names},
               "nativecompat state and rollback")
    remaining = inventory - workspace - compatibility
    cli = {key for key in remaining if key[0] == module + "/internal/cli"}
    # Standalone race durations are the available proxy; membership comes
    # only from the nativecompat listing, with a default for unknown names.
    costs = race.duration_weights().get("internal/cli", {})
    left, right = race.balance(cli, 2, costs)
    parts = {"cli-0": left, "cli-1": right, "remainder": remaining - cli,
             "compatibility": compatibility, "workspace": workspace}
    if any(not part for part in parts.values()):
        raise ValueError("Nativecompat plan has an empty partition")
    return parts


def plan(oracle_dir, output):
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    packages = subprocess.check_output(["go", "list", "-tags", "nativecompat", "./..."], text=True).split()
    inventory = race.list_tests(["./..."], GO)
    document = {"context": race.run_context(), "module": module, "packages": packages,
                "inventory": [list(key) for key in sorted(inventory)], "oracles": {
                    name: digest(oracle_dir / name) for name in sorted(EXECUTABLES)}}
    for shard, tests in assignments(document).items():
        race.report(f"Nativecompat pairs {shard}: {len(tests)} top-level cases planned")
    output.write_text(json.dumps(document) + "\n")


def load_plan(path):
    document = json.loads(path.read_text())
    if document["context"] != race.run_context() or set(document["oracles"]) != EXECUTABLES:
        raise ValueError("Nativecompat plan has different run provenance or oracle inventory")
    return document


def setup(path, inputs, cli):
    document = load_plan(path)
    race.exact(EXECUTABLES, {entry.name for entry in inputs.iterdir()}, "nativecompat oracle artifact")
    for name, sha in document["oracles"].items():
        executable = inputs / name
        if not executable.is_file() or executable.is_symlink() or digest(executable) != sha:
            raise ValueError(f"Missing or corrupt nativecompat oracle: {name}")
        executable.chmod(0o755)
    cli.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(inputs / "tmt", cli)
    with Path(os.environ["GITHUB_ENV"]).open("a") as env:
        print(f"TMT_GO_PARITY_NATIVE={cli}", file=env)
        print(f"TMT_GO_HERDR_ORACLE={inputs / 'tmt-driver-herdr'}", file=env)


def run_pairs(args, module, selected, *, require_all):
    started, finished = set(), {}
    skipped = False
    with tempfile.TemporaryDirectory() as temp:
        allow = Path(temp) / "allow.txt"
        original = Path("test/parity/pair-skip-allow.txt")
        with allow.open("w") as stream:
            for (package, test), reason in pair_skips.read_allowed(original).items():
                if (package, test.split("/", 1)[0]) in selected:
                    print(f".{package.removeprefix(module)} {test}  # {reason}", file=stream)
        checker_cmd = [sys.executable, "scripts/pair-skips.py", str(Path(temp) / "skips.txt"), str(allow)]
        with subprocess.Popen(checker_cmd, stdin=subprocess.PIPE, text=True) as checker, \
             subprocess.Popen([*GO, "-count=1", "-timeout", "25m", *args],
                              stdout=subprocess.PIPE, text=True) as child:
            for line in child.stdout:
                checker.stdin.write(line)
                event = json.loads(line)
                name, action = event.get("Test"), event["Action"]
                if require_all and action == "skip" and name:
                    race.report(f"Required compatibility case skipped: {event['Package']} {name}")
                    skipped = True
                if not name or "/" in name:
                    continue
                key = event["Package"], name
                if action == "run":
                    if key in started:
                        raise ValueError(f"Duplicate nativecompat start: {key}")
                    started.add(key)
                elif action in race.TERMINAL:
                    if key in finished:
                        raise ValueError(f"Duplicate nativecompat result: {key}")
                    finished[key] = action, race.elapsed_seconds(event.get("Elapsed", 0))
            checker.stdin.close()
            test_status = child.wait()
            skip_status = checker.wait()
            status = test_status or skip_status or int(skipped)
            report = Path(temp) / "skips.txt"
            if report.exists():
                race.report(report.read_text().rstrip())
    return status, started, finished


def run(shard, path, output):
    document = load_plan(path)
    module = document["module"]
    parts = assignments(document)
    selected = parts[shard]
    budget = race.budget_pattern().pattern
    oracle = Path(os.environ["TMT_GO_PARITY_NATIVE"])
    if not oracle.is_absolute() or digest(oracle) != document["oracles"]["tmt"]:
        raise ValueError("Wrong pinned native CLI for nativecompat pairs")
    if shard == "workspace":
        args = ["-p", "1", "-run", budget, *os.environ["WORKSPACE_BUDGET_PACKAGES"].split()]
        status, started, finished = race.record_tests(GO, "25m", args)
    else:
        if shard == "remainder":
            excluded = "|".join(sorted(name for _, name in parts["compatibility"]))
            args = ["-skip", f"{budget}|^({excluded})$",
                    *(pkg for pkg in document["packages"] if pkg != module + "/internal/cli")]
        else:
            names = "|".join(sorted(name for _, name in selected))
            args = ["-run", f"^({names})$", *sorted({pkg for pkg, _ in selected})]
        status, started, finished = run_pairs(args, module, selected, require_all=shard == "compatibility")
    race.write_receipt(output, module, status, started, finished, planSha256=digest(path))
    return status


def verify(path, directory):
    document = load_plan(path)
    module = document["module"]
    parts = assignments(document)
    primary = set().union(*(tests for shard, tests in parts.items() if shard != "workspace"))
    for package, test in pair_skips.read_allowed(Path("test/parity/pair-skip-allow.txt")):
        if (package, test.split("/", 1)[0]) not in primary:
            raise ValueError(f"Paired skip allow-list entry did not run in the primary suite: {package} {test}")
    union = set()
    for shard, expected in parts.items():
        record = race.read_receipt(directory, f"native-pairs-receipt-{shard}", f"{shard}.json")
        if record["planSha256"] != digest(path):
            raise ValueError(f"{shard} ran a different nativecompat plan")
        results = race.receive(record, shard, expected, document["context"], module)
        if shard in ("compatibility", "workspace") and "skip" in results.values():
            raise ValueError(f"Required {shard} evidence skipped")
        if record["exitCode"] != 0 or "fail" in results.values() or union.intersection(results):
            raise ValueError(f"Failed or overlapping nativecompat partition: {shard}")
        union.update(results)
        race.report(f"Nativecompat pairs {shard}: {len(results)} exact results "
                    f"({sum(state == 'skip' for state in results.values())} skips)")
    race.exact(race.identities(document["inventory"], "nativecompat inventory"), union, "nativecompat union")
    race.report(f"Nativecompat exact union: {len(union)} top-level cases")


if __name__ == "__main__":
    try:
        operation, *args = sys.argv[1:]
        if operation == "run":
            shard, path, output = args
            sys.exit(run(shard, Path(path), Path(output)))
        {"plan": plan, "setup": setup, "verify": verify}[operation](*map(Path, args))
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
