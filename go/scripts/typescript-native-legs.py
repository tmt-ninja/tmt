"""Name the native TypeScript legs' inputs, and reuse a green receipt for them.

The native arm of a TypeScript parity leg runs the pinned published tmt release
beside native fixtures built from main's sources; of go/, only the pins file,
the script that fetches the release and go/VERSION (the suites read the CLI
version) reach it. Its inputs are every tracked path outside go/ and
.github/workflows/ (the test image copies the whole tree), those three go/
files, the two jobs that build and run the legs (with the case selection list),
the shard weights and this script. `key` hashes them.

`check` proves the key's reach on scratch trees built from HEAD: one changed
file under each named input changes it, and a go/-only change does not.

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

ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = ".github/workflows/go.yml"
# The CLI version source: inside the excluded go/ tree, so hashed on its own.
CLI_VERSION = "go/VERSION"
WEIGHTS = "go/scripts/typescript-parity-weights.json"
SCRIPT = "go/scripts/typescript-native-legs.py"
EXCLUDED = ("go/", ".github/workflows/")
# The test image fetches the native arm's tmt with these (typescript/test/e2e/Dockerfile).
PINNED = ("go/test/parity/native-release.pins", "go/scripts/native-release-oracle.sh")
VERSION = b"typescript-native-legs/v1\0"


def git(*args, **kwargs):
    return subprocess.check_output(["git", "-C", str(ROOT), *args], **kwargs)


def blob(tree, path):
    return git("cat-file", "blob", f"{tree}:{path}")


def workflow_inputs(tree):
    lines = blob(tree, WORKFLOW).decode().splitlines(keepends=True)

    def index(line):
        if lines.count(line) != 1:
            raise ValueError(f"go.yml must contain {line.strip()!r} exactly once")
        return lines.index(line)

    # typescript-parity-leg (it defines the case selection) and
    # typescript-parity-image follow each other up to the aggregate job.
    jobs = lines[index("  typescript-parity-leg:\n"):index("  typescript-parity:\n")]
    # The CLI version step reads go/VERSION, which key() hashes on its own.
    start = index("      - &parity-cli-version\n")
    end = next(i for i in range(start + 1, len(lines)) if lines[i].startswith("      - "))
    return "".join(jobs) + "".join(lines[start:end])


def key(tree="HEAD"):
    """Hash a tree's native inputs; every byte comes from git, not the checkout."""
    digest = hashlib.sha256(VERSION)
    entries = [entry for entry in git("ls-tree", "-r", "--full-tree", "-z", tree).split(b"\0") if entry]
    if not entries:
        raise ValueError("empty tree")
    for entry in entries:
        path = entry.split(b"\t", 1)[1].decode()
        if not path.startswith(EXCLUDED) or path in PINNED:
            digest.update(entry + b"\0")
    for name, data in (
        ("go.yml jobs", workflow_inputs(tree).encode()),
        ("weights", blob(tree, WEIGHTS)),
        ("cli version", blob(tree, CLI_VERSION)),
        ("script", blob(tree, SCRIPT)),
    ):
        digest.update(f"{name}\0{len(data)}\0".encode() + data)
    return digest.hexdigest()


def changed_tree(path, change):
    """HEAD's tree with one file's bytes replaced, written to the object store only."""
    data = change(blob("HEAD", path))
    with tempfile.TemporaryDirectory(prefix="native-key-index-") as directory:
        env = {**os.environ, "GIT_INDEX_FILE": str(Path(directory) / "index")}
        git("read-tree", "HEAD", env=env)
        mode = git("ls-tree", "HEAD", "--", path).split(b" ", 2)[0].decode()
        oid = git("hash-object", "-w", "--stdin", input=data).decode().strip()
        git("update-index", "--cacheinfo", f"{mode},{oid},{path}", env=env)
        return git("write-tree", env=env).decode().strip()


def first_file(directory):
    files = git("ls-tree", "-r", "--name-only", "HEAD", "--", directory).decode().splitlines()
    if not files:
        raise ValueError(f"no tracked file under {directory}")
    return files[0]


def replace_once(old, new):
    def change(data):
        text = data.decode()
        if text.count(old) != 1:
            raise ValueError(f"expected {old!r} exactly once")
        return text.replace(old, new).encode()
    return change


def check():
    base = key()
    append = lambda data: data + b"\n"
    must_change = [
        ("rust/", first_file("rust/"), append),
        ("typescript/test/native/", first_file("typescript/test/native/"), append),
        ("typescript/test/e2e/", first_file("typescript/test/e2e/"), append),
        ("typescript/test/support/", first_file("typescript/test/support/"), append),
        ("the selection list", WORKFLOW, replace_once(
            '"rejects misplaced run options before binding, configuration or storage effects"',
            '"rejects misplaced run options before binding, configuration or storage effect"')),
        ("the leg definition", WORKFLOW, replace_once(
            "    needs: typescript-parity-image\n    runs-on: ubuntu-latest\n    timeout-minutes: 60\n",
            "    needs: typescript-parity-image\n    runs-on: ubuntu-latest\n    timeout-minutes: 61\n")),
        ("the shard weights", WEIGHTS, append),
        ("the CLI version", CLI_VERSION, append),
        *(("the pinned release", path, append) for path in PINNED),
    ]
    must_keep = [
        ("a go/-only change", first_file("go/internal/"), append),
        ("a go.yml change outside the legs", WORKFLOW, replace_once(
            "    runs-on: ${{ matrix.os }}\n    timeout-minutes: 22\n",
            "    runs-on: ${{ matrix.os }}\n    timeout-minutes: 23\n")),
    ]
    failures = []
    for label, path, change in must_change + must_keep:
        changed = key(changed_tree(path, change)) != base
        expected = (label, path, change) in must_change
        print(f"{'ok  ' if changed == expected else 'FAIL'} {label} ({path}): key "
              f"{'changes' if changed else 'stays'}")
        if changed != expected:
            failures.append(label)
    if failures:
        raise ValueError(f"native key reach is wrong for: {', '.join(failures)}")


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
        elif operation == "check" and not args:
            check()
        elif operation == "reuse" and len(args) == 5:
            native_key, suite, shard, plan_path, reports = args
            reuse(native_key, suite, int(shard), plan_path, reports)
        else:
            raise ValueError("usage: key | check | reuse <key> <suite> <shard> <plan.json> <reports>")
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
