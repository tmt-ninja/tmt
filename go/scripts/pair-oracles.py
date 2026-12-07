#!/usr/bin/env python3
"""Builds the native peers the paired tests read through TMT_GO_*_ORACLE.

Each peer is one Rust file under a package's testdata that links the crates
the `native oracle` step has already compiled. Usage, from the rust tree so
rustc is the toolchain that compiled them:

    cargo build <the oracle step's arguments> --message-format=json \\
      | python3 pair-oracles.py <go directory> <output directory>

Cargo's own messages name the archives and the native link directories; a
crate with no archive or with more than one is an error, never a guess. The
script writes <output>/env.sh, which exports every variable, and fails unless
every peer is built."""
import json
import os
import subprocess
import sys

# peer file under the go directory, binary name, the variables that name it.
PEERS = (
    ("internal/adapters/runtime/testdata/native_agy_presence_peer.rs", "agy-presence",
     ("TMT_GO_AGY_PRESENCE_ORACLE",)),
    ("internal/adapters/install/testdata/offline_cli_native.rs", "offline-cli",
     ("TMT_GO_OFFLINE_CLI_ORACLE",)),
    ("internal/adapters/install/testdata/guided_detection_native.rs", "guided-detection",
     ("TMT_GO_GUIDED_DETECTION_ORACLE",)),
    ("internal/adapters/install/testdata/former_hint_native.rs", "former-hint",
     ("TMT_GO_FORMER_HINT_ORACLE",)),
    ("internal/adapters/tmux/testdata/option_rename_native.rs", "option-rename",
     ("TMT_GO_OPTION_RENAME_ORACLE",)),
    ("internal/cli/testdata/pane_cutover_native.rs", "pane-cutover",
     ("TMT_GO_PANE_CUTOVER_ORACLE",)),
    # One peer, two workers: `unpublished-capture` and `diagnostic`.
    ("internal/adapters/storage/testdata/native_queued_peer.rs", "queued",
     ("TMT_GO_UNPUBLISHED_CAPTURE_ORACLE", "TMT_GO_HOOK_DIAGNOSTIC_ORACLE")),
)
# The crates a peer names with `use`; their own dependencies come from the
# dependency directory.
CRATES = ("tmt_adapters", "tmt_core", "rusqlite", "serde_json")


def link_inputs(lines):
    """Returns ({crate: archive}, [native link directory]) from cargo's messages."""
    archives = {name: set() for name in CRATES}
    native = []
    for line in lines:
        line = line.strip()
        if not line.startswith("{"):
            continue
        message = json.loads(line)
        reason = message.get("reason")
        if reason == "compiler-artifact":
            target = message["target"]
            name = target["name"].replace("-", "_")
            if name in archives and "lib" in target["kind"]:
                archives[name].update(
                    path for path in message["filenames"] if path.endswith(".rlib"))
        elif reason == "build-script-executed":
            for path in message.get("linked_paths", []):
                if path not in native:
                    native.append(path)
    chosen = {}
    for name, found in archives.items():
        if len(found) != 1:
            raise SystemExit(f"pair oracles: expected one {name} archive, found {sorted(found)}")
        chosen[name] = next(iter(found))
    return chosen, native


def command(source, output, archives, native):
    words = ["rustc", "--edition", "2024", "--crate-type", "bin", "--cap-lints", "warn"]
    dependencies = {os.path.dirname(path) for path in archives.values()}
    for directory in sorted(dependencies):
        words += ["-L", f"dependency={directory}"]
    for path in native:
        # Cargo writes `native=<dir>` or a bare directory.
        words += ["-L", path if "=" in path else f"native={path}"]
    for name in CRATES:
        words += ["--extern", f"{name}={archives[name]}"]
    return words + [source, "-o", output]


def main():
    if len(sys.argv) != 3:
        raise SystemExit(__doc__)
    go, output = os.path.abspath(sys.argv[1]), os.path.abspath(sys.argv[2])
    archives, native = link_inputs(sys.stdin)
    os.makedirs(output, exist_ok=True)
    exports = []
    for relative, name, variables in PEERS:
        source, binary = os.path.join(go, relative), os.path.join(output, name)
        if not os.path.isfile(source):
            raise SystemExit(f"pair oracles: {source} is missing")
        built = subprocess.run(command(source, binary, archives, native))
        if built.returncode != 0 or not os.access(binary, os.X_OK):
            raise SystemExit(f"pair oracles: {relative} did not build (rustc exit {built.returncode})")
        exports += [f"export {variable}='{binary}'" for variable in variables]
        print(f"pair oracle {name}: {os.path.getsize(binary)} bytes, {', '.join(variables)}", flush=True)
    with open(os.path.join(output, "env.sh"), "w", encoding="utf-8") as out:
        out.write("\n".join(exports) + "\n")


if __name__ == "__main__":
    main()
