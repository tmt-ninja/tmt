#!/usr/bin/env python3
"""Write the Go product's release plan, the file `dist plan` wrote for it.

Usage: go-dist-plan.py [--ops|--digest|--remote|--colab|--driver-herdr] <tag> [<target>]

Prints the plan JSON for a CLI or product tag, for one target or, without a
target, for all of them. go-dist-manifest.py fills it with the archives'
checksums, and the release jobs read the result where they read cargo-dist's
plan. It is cargo-dist 0.32.0's plan for the tmt-cli package and its
dist-workspace.toml, with every field those readers use, except `systems`
(the cargo version and build host of the run), which nothing reads.

testdata/dist-plan holds the manifests of published releases.
go-dist-plan.test.mjs requires this plan to equal each of them without
`systems`, the filled checksums and the later application schema.
"""

import json
import re
import sys

APP = "tmt-cli"
BINARY = "tmt"
ENV_PREFIX = "TMT_CLI"
# cargo-dist's release order; the artifacts map is sorted by name.
TARGETS = ["x86_64-unknown-linux-musl", "aarch64-unknown-linux-musl", "aarch64-apple-darwin"]
# The archive's files besides the executable, in the order cargo-dist listed them.
INCLUDES = ["LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"]
COMPANION = "tmt-driver-herdr"
SEMVER = re.compile(
    r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$"
)


def fail(message):
    raise SystemExit(message)


def unknown(name):
    return {"name": name, "path": name, "kind": "unknown"}


def archive(target, app, binary):
    name = f"{app}-{target}.tar.gz"
    assets = [unknown(path) for path in INCLUDES]
    assets.append(
        {"id": f"{app}-{target}-exe-{binary}", "name": binary, "path": binary, "kind": "executable"}
    )
    if app in ("tmt-ops", "tmt-digest", "tmt-colab", "tmt-remote"):
        assets.append(unknown("TMT-USES.json"))
        if app in ("tmt-ops", "tmt-digest", "tmt-colab"):
            assets.append(unknown("skills"))
    elif app == APP:
        assets.append(unknown(COMPANION))
    return name, {
        "name": name,
        "kind": "executable-zip",
        "target_triples": [target],
        "assets": assets,
        "checksum": f"{name}.sha256",
    }


def plan(tag, targets, product):
    app, binary, env_prefix, prefix = APP, BINARY, ENV_PREFIX, "v"
    if product != "cli":
        app = binary = f"tmt-{product}"
        env_prefix, prefix = f"TMT_{product.upper().replace('-', '_')}", f"{app}-v"
    match = SEMVER.fullmatch(tag[len(prefix):]) if tag.startswith(prefix) else None
    if match is None:
        fail(f"Invalid {app} release tag: {tag!r}")
    version = tag[len(prefix):]
    names = ["sha256.sum"]
    artifacts = {"sha256.sum": {"name": "sha256.sum", "kind": "unified-checksum"}}
    for target in targets:
        name, entry = archive(target, app, binary)
        names += [name, f"{name}.sha256"]
        artifacts[name] = entry
        artifacts[f"{name}.sha256"] = {
            "name": f"{name}.sha256",
            "kind": "checksum",
            "target_triples": [target],
        }
    env = {
        "install_dir_env_var": "INSTALL_DIR",
        "unmanaged_dir_env_var": "UNMANAGED_INSTALL",
        "disable_update_env_var": "DISABLE_UPDATE",
        "no_modify_path_env_var": "NO_MODIFY_PATH",
        "print_quiet_env_var": "PRINT_QUIET",
        "print_verbose_env_var": "PRINT_VERBOSE",
        "download_url_env_var": "DOWNLOAD_URL",
        "github_base_url_env_var": "INSTALLER_GITHUB_BASE_URL",
        "ghe_base_url_env_var": "INSTALLER_GHE_BASE_URL",
        "github_token_env_var": "GITHUB_TOKEN",
    }
    return {
        "dist_version": "0.32.0",
        "announcement_tag": tag,
        "announcement_tag_is_implicit": False,
        "announcement_is_prerelease": match.group(4) is not None,
        "announcement_title": tag,
        "releases": [
            {
                "app_name": app,
                "app_version": version,
                "env": {key: f"{env_prefix}_{value}" for key, value in env.items()},
                "display_name": app,
                "display": True,
                "artifacts": names,
            }
        ],
        "artifacts": dict(sorted(artifacts.items())),
        "publish_prereleases": False,
        "force_latest": False,
        "linkage": [],
        "upload_files": [],
    }


def main():
    product = "cli"
    if sys.argv[1:2] in (["--ops"], ["--digest"], ["--remote"], ["--colab"], ["--driver-herdr"]):
        product = sys.argv.pop(1)[2:]
    if len(sys.argv) not in (2, 3):
        fail(__doc__.strip().splitlines()[2])
    targets = TARGETS
    if len(sys.argv) == 3:
        if sys.argv[2] not in TARGETS:
            fail(f"Not a Go release target: {sys.argv[2]!r}")
        targets = [sys.argv[2]]
    print(json.dumps(plan(sys.argv[1], targets, product), indent=2))


if __name__ == "__main__":
    main()
