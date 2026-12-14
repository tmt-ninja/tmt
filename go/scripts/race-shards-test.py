"""Offline receipt vectors and a live, read-only package inventory check."""

import json
import os
from pathlib import Path
import re
import runpy
import subprocess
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
        self.assertTrue(concurrent <= suite["RACE_PACKAGES"], concurrent - suite["RACE_PACKAGES"])
        for invalid in (packages + packages[:1], sorted(ordinary)):
            with self.assertRaises(ValueError):
                suite["partition"](module, invalid)

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        env = patch.dict(os.environ, WORKSPACE_BUDGET_TESTS="^(TestRaceBudget|TestOrdinaryBudget)$",
                         WORKSPACE_BUDGET_COUNT="2")
        env.start()
        self.addCleanup(env.stop)
        race = sorted("m/" + pkg for pkg in suite["RACE_PACKAGES"])
        self.ordinary = "m/test/e2e"
        packages = [*race, self.ordinary]
        inventory = {("m/" + pkg, f"Test{i}") for pkg in suite["PACKAGE_SHARDS"] for i in range(5)}
        self.skipped = ("m/internal/ops", "TestSkip")
        inventory.update([self.skipped, ("m/internal/cli", "TestRaceBudget")])
        for shard in suite["SHARDS"]:
            keys = suite["select"](inventory, shard, "m", {})
            self.receipt(shard, "race-" + shard, keys, assigned=sorted(keys),
                         inventory=sorted(inventory), allPackages=packages, packages=race)
        normal = (self.ordinary, "TestOrdinary")
        budget = (self.ordinary, "TestOrdinaryBudget")
        for kind, key in (("ordinary", normal), ("ordinary-workspace", budget)):
            self.receipt("ordinary", kind, [key], inventory=[normal, budget],
                         allPackages=packages, packages=[self.ordinary])
        tagged = (self.ordinary, "TestTagged")
        self.receipt("nativecompat", "race-nativecompat", [tagged, self.skipped],
                     inventory=[tagged, self.skipped, normal], requested=[self.skipped],
                     absent=[], skipNotes=[])

    def receipt(self, artifact, name, keys, **extra):
        path = self.directory / ("go-race-" + artifact) / (name + ".json")
        results = {key: ("skip" if key == self.skipped and artifact != "nativecompat" else "pass", 1)
                   for key in keys}
        suite["write_receipt"](path, "m", 0, set(keys), results, **extra)

    def test_exact_disjoint_receipts(self):
        self.assertEqual(suite["verify"](self.directory), 0)

    def test_nightly_covers_every_package_without_ordinary_receipts(self):
        with patch.dict(os.environ, GO_FULL_RACE="true"):
            for path in self.directory.glob("go-race-ordinary/*.json"):
                path.unlink()
            reference = json.loads((self.directory / "go-race-remainder/race-remainder.json").read_text())
            packages = reference["allPackages"]
            self.assertEqual(suite["partition"]("m", packages), (set(packages), set()))
            inventory = set(map(tuple, reference["inventory"]))
            inventory.update([(self.ordinary, "TestOrdinary"), (self.ordinary, "TestOrdinaryBudget")])
            for shard in suite["SHARDS"]:
                keys = suite["select"](inventory, shard, "m", {})
                self.receipt(shard, "race-" + shard, keys, assigned=sorted(keys),
                             inventory=sorted(inventory), allPackages=packages, packages=sorted(packages))
            self.assertEqual(suite["verify"](self.directory), 0)
            with patch.dict(os.environ, WORKSPACE_BUDGET_COUNT="3"), self.assertRaises(ValueError):
                suite["verify"](self.directory)
        with self.assertRaises(ValueError):
            suite["verify"](self.directory)

    def test_reject_incomplete_or_overlapping_receipts(self):
        for filename, field, value in (
            ("ordinary/ordinary", "packages", [self.ordinary, "m/internal/cli"]),
            ("ordinary/ordinary-workspace", "started", []),
            ("remainder/race-remainder", "packages", []),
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


if __name__ == "__main__":
    unittest.main()
