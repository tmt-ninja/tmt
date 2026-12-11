"""Compare extensions.uses and the capability registry in an isolated HOME."""

import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

runtimes = tuple(Path(arg).resolve(strict=True) for arg in sys.argv[1:])
assert len(runtimes) == 2
private_tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp")
release_id = "11111111-1111-4111-8111-111111111111"
feature = {"extension": "colab", "feature": "browser-access"}
declared_use = {"feature": feature["feature"], "label": "Browser access",
                "extension": "remote", "requires": ">=1.2.3-alpha.10"}


def digest(data):
    return hashlib.sha256(data).hexdigest()


with tempfile.TemporaryDirectory(prefix="g1extensionuses.", dir=private_tmp) as directory:
    root = Path(directory).resolve()
    home = root / "home"
    home.mkdir()
    (root / "mux").mkdir(mode=0o700)
    state = root / "state"
    prefix = home / ".local"
    env = dict(HOME=str(home), TMT_HOME=str(state), XDG_CONFIG_HOME=str(root / "xdg"),
               TMUX_TMPDIR=str(root / "mux"), PATH="/usr/bin:/bin", LC_ALL="C", TZ="UTC")

    def call(binary, operation, data):
        result = subprocess.run([binary, "api"], env=env, cwd=root, timeout=10,
                                input=json.dumps(dict(version=1, operation=operation, input=data)),
                                text=True, capture_output=True)
        assert not result.stderr, result.stderr
        return result.returncode, json.loads(result.stdout)

    def snapshot():
        return {
            str(entry.relative_to(home)): (entry.lstat().st_mode, entry.lstat().st_mtime_ns,
                                          entry.readlink() if entry.is_symlink()
                                          else entry.read_bytes() if entry.is_file()
                                          else None)
            for entry in home.rglob("*")
        }

    def both(data=feature, fault=None):
        before = snapshot()
        native, go = (call(binary, "extensions.uses", data) for binary in runtimes)
        assert native == go, (data, native, go)
        assert snapshot() == before and not state.exists()
        status, body = go
        if fault:
            assert status == 1 and body["error"]["code"] == fault, body
        else:
            assert status == 0, body
        return body

    def install(name, version, files=None, requires_cli=None):
        binary = f"tmt-{name}"
        install_root = prefix / "lib" / binary
        active = install_root / "releases" / release_id
        active.mkdir(parents=True, exist_ok=True)
        (prefix / "bin").mkdir(exist_ok=True)
        current = install_root / "current"
        command = prefix / "bin" / binary
        if not current.is_symlink():
            current.symlink_to(f"releases/{release_id}")
        if not command.is_symlink():
            command.symlink_to(f"../lib/{binary}/current/{binary}")
        inventory = {binary: b"unused executable", "LICENSE": b"license",
                     "NATIVE-INSTALL.md": b"install", "THIRD-PARTY-NOTICES.txt": b"notices"}
        inventory.update(files or {})
        for key, data in inventory.items():
            file = active / key
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_bytes(data)
        (active / binary).chmod(0o755)
        receipt = dict(schema_version=1, release_id=release_id, prefix=str(prefix),
                       version=version, channel="alpha" if "-alpha" in version else "stable",
                       pinned_version=None, archive=f"{binary}.tar.gz", archive_sha256=digest(b"archive"),
                       target="private-fixture", source="local-archive",
                       file_sha256={key: digest(data) for key, data in inventory.items()})
        if requires_cli:
            receipt["requires_cli"] = requires_cli
        (active / "receipt.json").write_text(json.dumps(receipt))
        return active

    operations = [call(binary, "capabilities", {})[1]["operations"] for binary in runtimes]
    assert len(operations[0]) == len(operations[1]) == 76
    assert set(operations[0]) == set(operations[1])
    for invalid in ({}, feature | {"extension": "cli"}, feature | {"extension": "Colab"},
                    feature | {"feature": "Browser"}, feature | {"feature": "a" * 33},
                    feature | {"feature": None}, feature | {"extra": ""}):
        both(invalid, "API_INPUT_INVALID")
    both(fault="EXTENSION_USE_UNDECLARED")
    assert not prefix.exists()

    colab = install("colab", "1.0.0")
    both(fault="EXTENSION_USE_UNDECLARED")
    declaration = dict(version=1, requiresCli=">=1.0.0", messageProtocols=[1, 255],
                       uses=[declared_use])
    install("colab", "1.0.0", {
        "TMT-USES.json": json.dumps(declaration).encode(),
        "dist-hosted/index.html": b"index",
        "dist-hosted/THIRD-PARTY-NOTICES.txt": b"notices",
        "dist-hosted/assets/style.css": b"style",
    }, declaration["requiresCli"])
    missing = both()
    assert missing["reason"] == "missing" and missing["installed"] is None

    remote = install("remote", "1.2.3-alpha.9", {"skills/remote/SKILL.md": b"skill"})
    old = both()
    assert old["reason"] == "tooOld" and old["installed"] == "1.2.3-alpha.9"
    install("remote", "1.2.3-alpha.10", {"skills/remote/SKILL.md": b"skill"})
    available = both()
    assert available == dict(feature="browser-access", label="Browser access",
                             extension="remote", requires=">=1.2.3-alpha.10",
                             available=True, installed="1.2.3-alpha.10", reason=None, hint="")
    extra = remote / "skills" / "remote" / "unexpected"
    extra.symlink_to("SKILL.md")
    assert both()["reason"] == "damaged"
    extra.unlink()
    (remote / "LICENSE").write_text("modified")
    assert both()["reason"] == "damaged"
    (prefix / "bin" / "tmt-remote").unlink()
    assert both() == missing
    (colab / "dist-hosted" / "assets" / "style.css").write_text("modified")
    both(fault="API_UNAVAILABLE")
print("76 identical operation names and paired private extension receipt outcomes")
