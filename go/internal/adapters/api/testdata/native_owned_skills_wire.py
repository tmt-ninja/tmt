"""Compare native and Go skill publication using fake homes and exact ledger bytes."""
import json
import subprocess
import sys
import tempfile
from pathlib import Path
binaries = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
assert len(binaries) == 2
results = []
with tempfile.TemporaryDirectory(prefix="tmt-private-skill-owners-") as directory:
    for sequence, binary in enumerate(binaries):
        world = (Path(directory) / str(sequence)).resolve()
        for name in ("home", "home/.codex", "fake-claude", "fake-pi", "tmux", "global", "custom", "xdg"):
            (world / name).mkdir(parents=True)
        env = dict(HOME=str(world/"home"), TMT_HOME=str(world/"global"), XDG_CONFIG_HOME=str(world/"xdg"),
                   CLAUDE_CONFIG_DIR="fake-claude", PI_CODING_AGENT_DIR="fake-pi", TMUX_TMPDIR=str(world/"tmux"),
                   PATH="/usr/bin:/bin", GOMAXPROCS="3", LANG="en_US.UTF-8")
        custom = world / "custom"
        (custom / "tmt").mkdir()
        (world / "global" / "skill-installations.json").write_text(json.dumps(dict(version=1, targets=[str(custom/"tmt")])))
        ledger = world / "global" / "skill-owners.json"
        settings = world / "fake-claude" / "settings.json"
        settings.write_bytes(b'{"sentinel":"fixture only"}')
        def call(name, **kwargs):
            proc = subprocess.run([binary, "api"], env=env, cwd=world, text=True, capture_output=True,
                                  input=json.dumps(dict(version=1, operation=name, input=kwargs)), timeout=8)
            assert proc.returncode == 0 and not proc.stderr, (binary, proc.stdout, proc.stderr)
            return json.loads(proc.stdout)
        fields = dict(owner="addon", consent=True, skills=[dict(name="fixture", files=[
            dict(path="references/detail.md", content="details"), dict(path="SKILL.md", content="main")])])
        install = call("skills.install", **fields)
        assert [x["agent"] for x in install["published"]] == [None, "claude", "pi", "codex"], install
        raw_ledger = ledger.read_bytes()
        link_targets = [str(Path(x["target"]).readlink()) for x in install["published"]]
        replay = call("skills.install", **fields)
        assert not any(x["changed"] for x in replay["published"])
        assert ledger.read_bytes() == raw_ledger
        remove = call("skills.remove", owner="addon", consent=True, skills=["fixture"])
        assert all(not Path(x).is_symlink() for x in remove["removed"])
        assert settings.read_bytes() == b'{"sentinel":"fixture only"}'
        assert not (world / "global" / "tmt.db").exists()
        def normalize(text):
            return text.replace(str(world), "<fixture>")
        results.append((normalize(raw_ledger.decode()), normalize(json.dumps(install, sort_keys=True)),
                        [normalize(t) for t in link_targets], normalize(json.dumps(remove, sort_keys=True))))
assert results[0] == results[1], results
print("paired owned-skill provider roots, exact ledger bytes, digest, replay, and selected removal passed")
