#!/usr/bin/env python3
"""Write dist-manifest.json and sha256.sum for Go product archives.

Usage: go-dist-manifest.py <plan.json> <distrib-dir>

cargo-dist cannot build the Go executable, so it cannot write the release
manifest from its own builds. This takes the plan for the same tag, which
go-dist-plan.py writes as cargo-dist's `dist plan` did, as the manifest's
skeleton: its releases, artifact names, kinds, target triples and
archive assets stay as cargo-dist planned them. For every planned archive it
requires the Go archive in <distrib-dir>, checks that its entries are exactly
the top directory and the planned assets, checks its .sha256 file, and fills
the archive's checksum the way a cargo-dist build does. It also writes the
unified sha256.sum. Nothing else is invented: a planned artifact this cannot
account for stops it.
"""

import hashlib
import json
import sys
import tarfile
from pathlib import Path


def fail(message):
    raise SystemExit(message)


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def main():
    if len(sys.argv) != 3:
        fail(__doc__.strip().splitlines()[2])
    plan = json.loads(Path(sys.argv[1]).read_text())
    distrib = Path(sys.argv[2])
    artifacts = plan.get("artifacts")
    releases = plan.get("releases")
    if not isinstance(artifacts, dict) or not isinstance(releases, list) or len(releases) != 1:
        fail("The plan must hold one release and its artifacts.")
    release = releases[0]
    if release.get("app_name") not in ("tmt-cli", "tmt-ops", "tmt-digest", "tmt-page", "tmt-remote", "tmt-driver-herdr"):
        fail(f"Unknown Go release plan: {release.get('app_name')!r}")
    sums = []
    for name in release.get("artifacts", []):
        artifact = artifacts.get(name)
        if artifact is None:
            fail(f"The plan's release names an unplanned artifact: {name}")
        kind = artifact.get("kind")
        if kind == "executable-zip":
            archive = distrib / name
            if not archive.is_file():
                fail(f"Missing Go archive: {archive}")
            root = name.removesuffix(".tar.gz")
            planned = sorted(asset["path"] for asset in artifact.get("assets", []))
            if release["app_name"] in ("tmt-ops", "tmt-digest", "tmt-page"):
                # Resolve against the checked-out cut, not the tooling checkout.
                source_dir = "tmt-colab" if release["app_name"] == "tmt-page" else release["app_name"]
                skills = Path("extensions") / source_dir / "skills"
                if "skills" not in planned or not skills.is_dir():
                    fail("Missing extension skills inventory")
                planned.extend(str(p.relative_to(skills.parent)) for p in skills.rglob("*"))
                planned.sort()
            if not planned:
                fail(f"The plan names no assets for {name}")
            with tarfile.open(archive, "r:gz") as tar:
                members = tar.getmembers()
            entries = sorted(member.name for member in members if member.name != root)
            if [m.name for m in members if m.name == root] != [root] or not next(
                m for m in members if m.name == root
            ).isdir():
                fail(f"{name} must hold its top directory {root}/ once")
            if entries != [f"{root}/{path}" for path in planned]:
                fail(f"{name} entries {entries} are not the planned assets {planned}")
            for member in members:
                if member.name.startswith(f"{root}/skills") and release["app_name"] in ("tmt-ops", "tmt-digest", "tmt-page"):
                    source = skills.parent / member.name.removeprefix(f"{root}/")
                    if source.is_symlink() or source.is_dir() != member.isdir():
                        fail(f"Incorrect extension skill entry: {member.name}")
                if not (member.isdir() or member.isfile()):
                    fail(f"{name} holds a link or special entry: {member.name}")
            digest = sha256(archive)
            checksum_file = distrib / f"{name}.sha256"
            if checksum_file.read_text() != f"{digest} *{name}\n\n":
                fail(f"{checksum_file} does not hold the archive's checksum")
            if artifact.get("checksum") != f"{name}.sha256":
                fail(f"The plan names another checksum file for {name}")
            artifact["checksums"] = {"sha256": digest}
            sums.append((name, digest))
        elif kind == "checksum":
            if not (distrib / name).is_file():
                fail(f"Missing checksum file: {name}")
        elif kind == "unified-checksum":
            continue
        else:
            fail(f"The plan holds an artifact this producer cannot make: {name} ({kind})")
    if not sums:
        fail("The plan holds no archive.")
    # cargo-dist ends both checksum files with one empty line.
    (distrib / "sha256.sum").write_text("".join(f"{digest} *{name}\n" for name, digest in sorted(sums)) + "\n")
    (distrib / "dist-manifest.json").write_text(json.dumps(plan, indent=2) + "\n")
    print(f"Wrote dist-manifest.json and sha256.sum for {len(sums)} Go archives.")


main()
