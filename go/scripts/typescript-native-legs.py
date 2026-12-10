"""Name the native TypeScript legs' inputs, and reuse a green receipt for them.

The native arm of a TypeScript parity leg runs the native CLI from main's
sources; nothing under go/ reaches it. Its inputs are every tracked path outside
go/ and .github/workflows/ (the test image copies the whole tree), the two jobs
that build and run the legs (with the case selection list), the shard weights
and this script. `key` hashes them.

`reuse` looks for the receipt a green native leg of an earlier go.yml run
uploaded under that key. Only an exact key match from this repository's go.yml
counts; anything else (no receipt, an API error, a receipt that does not
validate) leaves reused=false and the leg runs as before.
"""

import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parents[1]
WORKFLOW = ROOT / ".github/workflows/go.yml"
EXCLUDED = ("go/", ".github/workflows/")
VERSION = b"typescript-native-legs/v1\0"


def workflow_inputs():
    lines = WORKFLOW.read_text().splitlines(keepends=True)

    def index(line):
        if lines.count(line) != 1:
            raise ValueError(f"go.yml must contain {line.strip()!r} exactly once")
        return lines.index(line)

    # typescript-parity-leg (it defines the case selection) and
    # typescript-parity-image follow each other up to the aggregate job.
    jobs = lines[index("  typescript-parity-leg:\n"):index("  typescript-parity:\n")]
    start = index("      - &parity-workspace-version\n")
    end = next(i for i in range(start + 1, len(lines)) if lines[i].startswith("      - "))
    return "".join(jobs) + "".join(lines[start:end])


def key():
    digest = hashlib.sha256(VERSION)
    tree = subprocess.check_output(["git", "-C", str(ROOT), "ls-tree", "-r", "--full-tree", "-z", "HEAD"])
    entries = [entry for entry in tree.split(b"\0") if entry]
    if not entries:
        raise ValueError("empty tree")
    for entry in entries:
        path = entry.split(b"\t", 1)[1].decode()
        if not path.startswith(EXCLUDED):
            digest.update(entry + b"\0")
    for name, data in (
        ("go.yml jobs", workflow_inputs().encode()),
        ("weights", (SCRIPTS / "typescript-parity-weights.json").read_bytes()),
        ("script", Path(__file__).read_bytes()),
    ):
        digest.update(f"{name}\0{len(data)}\0".encode() + data)
    return digest.hexdigest()


def receipt_name(suite, shard, native_key):
    return f"typescript-native-receipt-{suite}-{shard}-{native_key}"


def gh_json(*args):
    return json.loads(subprocess.check_output(["gh", "api", *args], text=True))


def selected_cases(plan, suite, shard):
    files = set(plan["suites"][suite]["shards"][shard])
    return sorted(json.dumps(case) for case in plan["suites"][suite]["cases"] if case[0] in files)


def valid_proof(proof, native_key, suite, shard, run_id, plan):
    cases = proof.get("passedCases")
    return (
        isinstance(proof, dict)
        and proof.get("nativeKey") == native_key
        and proof.get("arm") == "native"
        and proof.get("suite") == suite
        and proof.get("shard") == shard
        and proof.get("exitCode") == 0
        and proof.get("runId") == str(run_id)
        and re.fullmatch(r"[a-f0-9]{40}", proof.get("sha") or "") is not None
        and isinstance(cases, list) and cases
        and proof.get("selected") == proof.get("passed") == len(cases)
        and sorted(json.dumps(case) for case in cases) == selected_cases(plan, suite, shard)
    )


def find(native_key, suite, shard, plan, repository):
    name = receipt_name(suite, shard, native_key)
    artifacts = gh_json(f"repos/{repository}/actions/artifacts?name={name}&per_page=20")["artifacts"]
    for artifact in sorted(artifacts, key=lambda item: item["id"], reverse=True):
        run_id = (artifact.get("workflow_run") or {}).get("id")
        if artifact.get("expired") or artifact.get("name") != name or not isinstance(run_id, int):
            continue
        run = gh_json(f"repos/{repository}/actions/runs/{run_id}")
        if (run.get("path") != ".github/workflows/go.yml"
                or run.get("repository", {}).get("full_name") != repository
                or (run.get("head_repository") or {}).get("full_name") != repository):
            print(f"Skipping {name} from run {run_id}: not this repository's go.yml")
            continue
        with tempfile.TemporaryDirectory(prefix="native-receipt-") as directory:
            subprocess.run(["gh", "run", "download", str(run_id), "-R", repository, "-n", name, "-D", directory],
                           check=True)
            try:
                proof = json.loads((Path(directory) / "typescript-proof.json").read_text())
            except (OSError, ValueError):
                print(f"Skipping {name} from run {run_id}: unreadable receipt")
                continue
        if valid_proof(proof, native_key, suite, shard, run_id, plan):
            return proof, {"nativeKey": native_key, "sourceRunId": str(run_id), "artifactId": artifact["id"]}
        print(f"Skipping {name} from run {run_id}: receipt does not match this leg")
    return None, None


def reuse(native_key, suite, shard, plan_path, reports):
    plan = json.loads(Path(plan_path).read_text())
    if plan.get("nativeKey") != native_key:
        raise ValueError("the TypeScript plan names a different native key")
    try:
        proof, origin = find(native_key, suite, shard, plan, os.environ["GITHUB_REPOSITORY"])
    except (subprocess.CalledProcessError, OSError, ValueError, KeyError, TypeError) as error:
        print(f"Native receipt lookup failed, running the leg: {error}")
        proof = None
    lines = []
    if proof is None:
        lines.append(f"TypeScript native-{suite}-{shard}: no green receipt for native key {native_key}; running it.")
        reused = "false"
    else:
        reports = Path(reports)
        reports.mkdir(parents=True, exist_ok=True)
        (reports / "typescript-proof.json").write_text(json.dumps(proof) + "\n")
        (reports / "native-reuse.json").write_text(json.dumps(origin) + "\n")
        lines.append(f"TypeScript native-{suite}-{shard}: reused the green receipt of run {origin['sourceRunId']} "
                     f"(head {proof['sha']}) for native key {native_key}: {proof['passed']} exact cases.")
        reused = "true"
    for line in lines:
        print(line)
        if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
            with open(summary, "a") as stream:
                print(line, file=stream)
    if environment := os.environ.get("GITHUB_ENV"):
        with open(environment, "a") as stream:
            print(f"NATIVE_LEG_REUSED={reused}", file=stream)


if __name__ == "__main__":
    try:
        operation, *args = sys.argv[1:]
        if operation == "key" and not args:
            print(key())
        elif operation == "reuse" and len(args) == 5:
            native_key, suite, shard, plan_path, reports = args
            reuse(native_key, suite, int(shard), plan_path, reports)
        else:
            raise ValueError("usage: key | reuse <key> <suite> <shard> <plan.json> <reports>")
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
