"""Offline receipt vectors and a live, read-only package inventory check."""

import contextlib
import io
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
suite = runpy.run_path(str(HERE / "race-shards.py"))


class PartitionTest(unittest.TestCase):
    def test_live_package_cover(self):
        module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
        packages = suite["package_list"]()
        race, ordinary = suite["partition"](module, packages)
        self.assertFalse(race & ordinary)
        self.assertEqual(race | ordinary, set(packages))
        self.assertIn(module + "/internal/archtest", ordinary)
        owners = (HERE.parent / "internal/archtest/goroutine_test.go").read_text()
        concurrent = set(re.findall(r'^\s*"(internal/[^"]+)",', owners, re.M))
        self.assertIn("internal/cli", concurrent)
        self.assertEqual(concurrent - {suite["CLI"]}, suite["RACE_PACKAGES"])
        self.assertEqual({pkg: len(names) for pkg, names in suite["TARGETS"].items()}, {
            suite["CLI"]: 4, suite["STORAGE"]: 6,
            "internal/adapters/remote/session": 2, "internal/adapters/remote/objects": 1,
            "internal/adapters/pages/serve": 4, "internal/adapters/pagedecoder": 2,
        })
        with patch.dict(os.environ):
            os.environ.pop("WORKSPACE_BUDGET_TESTS", None)
            budget = suite["budget_pattern"]()
        for package, name in suite["targets"](module):
            self.assertIn(package, ordinary)
            self.assertFalse(budget.fullmatch(name))
        for invalid in (packages + packages[:1], sorted(ordinary)):
            with self.assertRaises(ValueError):
                suite["partition"](module, invalid)

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        env = patch.dict(os.environ, WORKSPACE_BUDGET_TESTS="^(TestOrdinaryBudget)$",
                         WORKSPACE_BUDGET_COUNT="1")
        env.start()
        self.addCleanup(env.stop)
        race = sorted("m/" + pkg for pkg in suite["RACE_PACKAGES"])
        self.ordinary = "m/test/e2e"
        self.workspace = "m/" + suite["WORKSPACE"]
        self.normal = sorted(["m/internal/ops", "m/internal/adapters/api", self.ordinary, self.workspace,
                              *("m/" + pkg for pkg in suite["TARGETS"])])
        packages = [*race, *self.normal]
        concurrent = suite["targets"]("m") | {(owner, "TestOwner") for owner in race}
        self.skipped = (race[0], "TestOwner")
        self.receipt("concurrent", "race-concurrent", concurrent, assigned=sorted(concurrent),
                     inventory=sorted(concurrent), allPackages=packages, packages=race)
        normal = (self.ordinary, "TestOrdinary")
        budget = (self.ordinary, "TestOrdinaryBudget")
        cli = "m/" + suite["CLI"]
        cli_tests = [(cli, f"TestOrdinary{index}") for index in range(4)]
        rest = [package for package in self.normal if package not in (cli, self.ordinary, self.workspace)]
        halves = [(self.workspace, "TestOne"), (self.workspace, "TestTwo")]
        other = (rest[0], "TestOther")
        for index, key in enumerate(cli_tests):
            self.receipt(f"ordinary-cli-{index}", f"ordinary-cli-{index}", [key], assigned=[key],
                         inventory=cli_tests, allPackages=packages, packages=[cli])
        for shard, keys, listed, owners in (
            ("ordinary-rest-0", [other], [other], rest),
            ("ordinary-rest-1", halves[:1], halves, [self.workspace]),
            ("ordinary-rest-2", [normal, halves[1]], [normal, budget, *halves], [self.ordinary, self.workspace]),
        ):
            self.receipt(shard, shard, keys, assigned=keys, inventory=listed,
                         allPackages=packages, packages=owners)
        self.receipt("ordinary-rest-2", "ordinary-workspace", [budget],
                     allPackages=packages, packages=self.normal)
        tagged = (self.ordinary, "TestTagged")
        self.receipt("nativecompat", "race-nativecompat", [tagged, self.skipped],
                     inventory=[tagged, self.skipped, normal], requested=[self.skipped],
                     absent=[], skipNotes=[])

    def receipt(self, artifact, name, keys, **extra):
        path = self.directory / ("go-race-" + artifact) / (name + ".json")
        results = {key: ("skip" if key == self.skipped and artifact != "nativecompat" else "pass", 1)
                   for key in keys}
        suite["write_receipt"](path, "m", 0, set(keys), results, **extra)

    def test_split_ordinary_commands_exclude_exactly_the_race_tests(self):
        module = "m"
        packages = self.normal + [module + "/" + p for p in suite["RACE_PACKAGES"]]
        inventory = {(pkg, "TestOrdinary") for pkg in packages if pkg != self.workspace}
        inventory |= suite["targets"](module)
        inventory.add((self.ordinary, "TestOrdinaryBudget"))
        inventory.update((self.workspace, f"TestRestore{index}") for index in range(9))
        seen = set()

        def discover(paths, command):
            self.assertIn("nativecompat", command)
            owners = {p.replace("./", "m/") for p in paths}
            return {key for key in inventory if key[0] in owners}

        def record(command, timeout, args):
            flag, expr, *paths = args
            selected = {key for key in discover(paths, command)
                        if bool(re.search(expr, key[1])) == (flag == "-run")}
            self.assertFalse(seen & selected)
            seen.update(selected)
            return 0, selected, {key: ("pass", 1) for key in selected}

        # One more internal/cli test per extra ordinary cli shard, so none is empty.
        inventory.update(("m/internal/cli", f"TestOrdinary{index}")
                         for index in range(1, len(suite["ORDINARY_CLI_SHARDS"])))
        runner = suite["record_ordinary_shard"]
        with patch.dict(os.environ, GO_SPLIT_CONCURRENT="true", ORDINARY_TAGS="nativecompat"), \
                patch.object(subprocess, "check_output", return_value="m"), \
                patch.dict(runner.__globals__, package_list=lambda tags: packages, list_tests=discover,
                           duration_weights=lambda: {}, record_tests=record):
            for shard in suite["ORDINARY_SHARDS"]:
                runner(shard, self.directory / shard)
            expected = {key for key in inventory if key[0] in self.normal and key[1] != "TestOrdinaryBudget"}
            self.assertEqual(seen, expected - suite["targets"](module))
            # -skip takes out a name in every package, so a second test may not share it.
            inventory |= {(self.ordinary, f"TestRestore{index}") for index in range(9)}
            with self.assertRaisesRegex(ValueError, "rename them"):
                for shard in suite["ORDINARY_REST_SHARDS"]:
                    seen.clear()
                    runner(shard, self.directory / shard)

    def test_rest_shards_hold_every_package_once_and_share_the_measured_time(self):
        weights = suite["duration_weights"]()["ordinary-rest"]
        times = suite["duration_weights"]()[suite["WORKSPACE"]]
        packages = {f"m/{name}" for name in weights} | {f"m/new/{index}" for index in range(20)}
        tests = {(self.workspace, name) for name in [*times, "TestNew"]}
        shards = suite["rest_units"]("m", sorted(packages | {self.workspace}), tests)
        self.assertEqual(sorted(unit for shard in shards for unit in shard),
                         sorted({(package, "") for package in packages} | tests))
        self.assertFalse(shards[0] & tests)
        loads = [suite["ORDINARY_REST_SPEED"] * step + sum(times.get(name, 100) if name else weights.get(package.removeprefix("m/"), 100)
                            for package, name in shard)
                 for step, shard in zip(suite["ORDINARY_REST_STEPS"], shards)]
        self.assertEqual(len(loads), len(suite["ORDINARY_REST_SHARDS"]))
        self.assertLess(max(loads) - min(loads), 0.05 * sum(loads))
        go = suite["WORKFLOW"].parents[2] / "go"
        self.assertEqual([name for name in weights if not list((go / name).glob("*_test.go"))], [])

    def test_remainder_shards_hold_every_other_live_package_once(self):
        module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
        weights = suite["duration_weights"]()
        measured = weights["race-remainder"]
        with patch.dict(os.environ, GO_FULL_RACE="true"):
            race, _ = suite["partition"](module, suite["package_list"]())
        shards = suite["remainder_packages"](module, sorted(race), weights)
        self.assertEqual(sorted(package for shard in shards for package in shard),
                         sorted(race - {f"{module}/{package}" for package in suite["PACKAGE_SHARDS"]}))
        # Every shard and the verifying job must place alike, in whatever order they hold the packages.
        self.assertEqual(shards, suite["remainder_packages"](module, race, weights))
        costs = [[measured.get(package.removeprefix(module + "/"), 100) for package in shard] for shard in shards]
        for shard in costs:
            self.assertEqual(shard, sorted(shard, reverse=True))
        loads = [step + sum(shard) for step, shard in zip(suite["REMAINDER_LOADS"], costs)]
        self.assertEqual(len(loads), len(shards))
        self.assertLess(max(loads) - min(loads), 0.05 * sum(loads))
        self.assertLess(sum(costs[0]), sum(costs[1]))  # The first shard also lists the whole inventory.
        self.assertEqual([name for name in measured if f"{module}/{name}" not in race], [])

    def test_measured_race_shards_share_the_time_evenly(self):
        weights = suite["duration_weights"]()
        for package in (suite["STORAGE"], "internal/pagecmd"):
            times = weights[package]
            tests = {(f"m/{package}", name) for name in [*times, "TestNew"]}
            shards = [suite["select"](tests, shard, "m", weights, []) for shard in suite["PACKAGE_SHARDS"][package]]
            self.assertEqual(sorted(key for shard in shards for key in shard), sorted(tests))
            loads = [sum(times.get(name, 100) for _, name in shard) for shard in shards]
            self.assertLess(max(loads) - min(loads), 0.05 * sum(loads))

    def test_concurrent_commands_require_each_owner_and_target(self):
        runner = suite["concurrent"]
        owners = {"m/" + name for name in suite["RACE_PACKAGES"]}
        selection = {(pkg, "TestOwner") for pkg in owners}
        expected = selection | suite["targets"]("m")
        missing = set()

        def record(command, timeout, args):
            self.assertIn("-race", command)
            self.assertIn("nativecompat", command)
            if args[0] == "-run":
                keys = {key for key in expected if key[0] == args[2].replace("./", "m/")
                        and re.search(args[1], key[1])}
            else:
                self.assertEqual(set(args), owners)
                keys = selection
            keys = keys - missing
            return 0, keys, {key: ("pass", 1) for key in keys}

        with patch.dict(os.environ, ORDINARY_TAGS="nativecompat"), \
                patch.object(subprocess, "check_output", return_value="m"), \
                patch.dict(runner.__globals__, package_list=lambda tags: sorted(owners) + self.normal,
                           list_tests=lambda *args: selection.copy(), record_tests=record):
            self.assertEqual(runner(self.directory / "ok"), 0)
            missing.add(next(iter(suite["targets"]("m"))))
            with self.assertRaisesRegex(ValueError, "concurrent starts"):
                runner(self.directory / "missing")

    def test_exact_disjoint_receipts(self):
        self.assertEqual(suite["verify"](self.directory), 0)

    def test_full_matrix_matches_the_workflow(self):
        matrix = re.search(r"shard: .*inputs\.race == 'full'\) && '(\[.*?\])'", suite["WORKFLOW"].read_text())
        self.assertEqual(json.loads(matrix[1]), list(suite["SHARDS"]))

    def test_dispatched_ordinary_matrix_matches_the_shards(self):
        workflow = suite["WORKFLOW"].read_text()
        line = re.search(r"include: \$\{\{ fromJSON\((github\.event_name != 'workflow_dispatch'.*)\) \}\}", workflow)[1]
        push, both, linux = (json.loads(part) for part in re.findall(r"'(\[.*?\])'", line))
        shards = [shard.removeprefix("ordinary-") for shard in suite["ORDINARY_SHARDS"]]
        self.assertEqual(push, [{"os": "ubuntu-latest", "shard": "all"}])
        self.assertEqual(linux, [{"os": "ubuntu-latest", "shard": shard} for shard in shards])
        self.assertEqual(both, linux + [{"os": "macos-latest", "shard": shard} for shard in shards])
        self.assertIn("name: go-race-ordinary-${{ matrix.shard }}\n", workflow)

    def test_nightly_covers_every_package_without_ordinary_receipts(self):
        with patch.dict(os.environ, GO_FULL_RACE="true", WORKSPACE_BUDGET_TESTS="^(TestRaceBudget|TestOrdinaryBudget)$", WORKSPACE_BUDGET_COUNT="2"):
            self.skipped = ("m/internal/ops", "TestSkip")
            self.receipt("nativecompat", "race-nativecompat", [(self.ordinary, "TestTagged"), self.skipped],
                         inventory=[(self.ordinary, "TestTagged"), self.skipped], requested=[self.skipped],
                         absent=[], skipNotes=[])
            for path in self.directory.glob("go-race-ordinary-*/*.json"):
                path.unlink()
            inventory = {("m/" + pkg, f"Test{i}") for pkg in suite["PACKAGE_SHARDS"] for i in range(5)}
            inventory.update([self.skipped, ("m/internal/cli", "TestRaceBudget")])
            inventory.update([(self.ordinary, "TestOrdinary"), (self.ordinary, "TestOrdinaryBudget")])
            inventory.update(("m/" + pkg, "TestOwner") for pkg in suite["RACE_PACKAGES"])
            packages = sorted(set(self.normal) | {"m/" + p for p in suite["RACE_PACKAGES"]}
                              | {pkg for pkg, _ in inventory})
            self.assertEqual(suite["partition"]("m", packages), (set(packages), set()))

            def discover(paths):
                owners = {path.replace("./", "m/") for path in paths}
                return {key for key in inventory if key[0] in owners}

            def record(command, timeout, args):
                self.assertEqual(command, suite["GO_RACE"])
                self.assertEqual(timeout, "25m")
                flag, expr, *paths = args[2:] if args[:2] == ["-p", "1"] else args
                keys = {key for key in discover(paths) if bool(re.search(expr, key[1])) == (flag == "-run")}
                return 0, keys, {key: ("skip" if key == self.skipped else "pass", 1) for key in keys}

            runner = suite["run"]
            with patch.dict(os.environ, WORKSPACE_BUDGET_PACKAGES="./internal/cli ./test/e2e"), \
                    patch.object(subprocess, "check_output", return_value="m"), patch.object(subprocess, "run"), \
                    patch.dict(runner.__globals__, package_list=lambda: packages, list_tests=discover,
                               record_tests=record):
                for shard in suite["SHARDS"]:
                    path = self.directory / f"go-race-{shard}" / f"race-{shard}.json"
                    self.assertEqual(runner(shard, path), 0)
            self.assertEqual(suite["verify"](self.directory), 0)
            for shard in ("pagecmd-0", "storage-1", "remainder-0", "remainder-1"):
                path = self.directory / f"go-race-{shard}/race-{shard}.json"
                original = path.read_text()
                record = json.loads(original)
                for field in ("started", "assigned", "finished"):
                    rows = record[field]
                    for invalid in (rows[1:], rows + rows[:1]):
                        path.write_text(json.dumps({**record, field: invalid}))
                        with self.subTest(shard=shard, field=field), self.assertRaisesRegex(ValueError, shard):
                            suite["verify"](self.directory)
                path.unlink()
                with self.subTest(shard=shard), self.assertRaisesRegex(ValueError, f"Missing race receipt go-race-{shard}/"):
                    suite["verify"](self.directory)
                path.write_text(original)
            self.assertEqual(suite["verify"](self.directory), 0)
            with patch.dict(os.environ, WORKSPACE_BUDGET_COUNT="3"), self.assertRaises(ValueError):
                suite["verify"](self.directory)
        with self.assertRaises(ValueError):
            suite["verify"](self.directory)

    def test_reject_incomplete_or_overlapping_receipts(self):
        for filename, field, value in (
            ("ordinary-rest-0/ordinary-rest-0", "packages", ["m/internal/ops"]),
            ("ordinary-rest-1/ordinary-rest-1", "started", []),
            ("ordinary-rest-1/ordinary-rest-1", "assigned", [[self.workspace, "TestTwo"]]),
            ("ordinary-rest-2/ordinary-rest-2", "packages", [self.ordinary, self.workspace, "m/internal/cli"]),
            ("ordinary-rest-2/ordinary-rest-2", "packages", [self.workspace]),
            ("ordinary-rest-2/ordinary-rest-2", "allPackages", [self.ordinary]),
            ("ordinary-cli-0/ordinary-cli-0", "started", []),
            ("ordinary-cli-0/ordinary-cli-0", "assigned", [["m/internal/cli", "TestOrdinary1"]]),
            ("ordinary-cli-3/ordinary-cli-3", "inventory",
             [["m/internal/cli", f"TestOrdinary{index}"] for index in range(5)]),
            ("ordinary-rest-2/ordinary-workspace", "started", []),
            ("concurrent/race-concurrent", "packages", []),
            ("concurrent/race-concurrent", "started", []),
            ("nativecompat/race-nativecompat", "finished", []),
        ):
            with self.subTest(filename=filename):
                path = self.directory / ("go-race-" + filename + ".json")
                original = path.read_text()
                path.write_text(json.dumps({**json.loads(original), field: value}))
                try:
                    with self.assertRaises(ValueError):
                        suite["verify"](self.directory)
                finally:
                    path.write_text(original)


class RepeatedTestOutputTest(unittest.TestCase):
    def test_output_after_a_repeat_is_printed_and_the_run_fails(self):
        def event(action, output=None):
            return {"Action": action, "Package": "m/p", "Test": "TestA",
                    **({"Output": output} if output else {})}

        for repeated, message in (("run", "started"), ("pass", "finished")):
            for status in (0, 1):
                with self.subTest(repeated=repeated, status=status):
                    events = [event("run"), event("pass"), event(repeated),
                              event("output", "FAIL: page store: the reason\n")]
                    script = (f"import sys\nfor line in {[json.dumps(e) for e in events]!r}: print(line)\n"
                              f"sys.exit({status})")
                    printed = io.StringIO()
                    with contextlib.redirect_stdout(printed), \
                            self.assertRaisesRegex(ValueError, f"test {message} more than once"):
                        suite["record_tests"]([sys.executable, "-c", script], "1m", [])
                    self.assertIn("FAIL: page store: the reason", printed.getvalue())


if __name__ == "__main__":
    unittest.main()
