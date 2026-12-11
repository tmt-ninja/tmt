"""Compare skills.list and stat-only stamps against the main-derived native binary."""
import hashlib
import json
import os
from pathlib import Path
import shlex
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import uuid

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:3])
repo = Path(__file__).resolve().parents[5]
tmux_binary = Path(shutil.which("tmux")).resolve(strict=True)
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp").resolve()
host_default = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve() / f"tmux-{os.getuid()}" / "default"


def skill(directory, description):
    directory.mkdir(parents=True)
    (directory / "SKILL.md").write_text(f"---\ndescription: {description}\n---\n", encoding="utf-8")


with tempfile.TemporaryDirectory(prefix="tmt-skills-", dir=tmp) as temporary:
    world = Path(temporary).resolve()
    socket = world / "skills.sock"
    assert socket != host_default and socket.parent == world and not socket.exists()
    for folder in ("state", "home", "xdg", "project", "mux", "bin"):
        (world / folder).mkdir(mode=0o700)
    (world / "bin" / "tmux").symlink_to(tmux_binary)
    env = dict(HOME=str(world / "home"), TMT_HOME=str(world / "state"),
               XDG_CONFIG_HOME=str(world / "xdg"), TMUX_TMPDIR=str(world / "mux"),
               PATH=f"{world / 'bin'}:/usr/bin:/bin", LANG="en_US.UTF-8", TERM="xterm-256color",
               CODEX_HOME="fake-codex", CLAUDE_CONFIG_DIR="fake-claude", GOMAXPROCS="3")

    def run(args, payload=None, check=True):
        return subprocess.run(args, env=env, cwd=world, input=payload, text=True,
                              capture_output=True, timeout=15, check=check)

    def mux(*args, check=True):
        assert socket != host_default
        return run([tmux_binary, "-f", "/dev/null", "-S", socket, *args], check=check)

    def both(data, code=None):
        payload = json.dumps(dict(version=1, operation="skills.list", input=data))
        results = []
        for binary in (native, go):
            done = run([binary, "api"], payload, check=False)
            assert not done.stderr, done.stderr
            body = json.loads(done.stdout)
            if code:
                assert done.returncode == 1 and body["error"]["code"] == code, body
            else:
                assert done.returncode == 0 and isinstance(body.pop("observedAtMs"), int), body
            results.append(body)
        assert results[0] == results[1], (data, str(results[0])[:800], str(results[1])[:800])
        return results[0]

    def identity(name):
        output = run([native, "identity", "create", name, "--json"])
        return json.loads(output.stdout)["identity"]["id"]

    def names(body):
        return [(entry["source"]["group"], entry["name"]) for entry in body["skills"]]

    offline = identity("Offline")
    unsupported = identity("Unsupported")
    db_path = world / "state" / "tmt.db"

    def remembered(member, driver):
        with sqlite3.connect(db_path) as db:
            db.execute(
                """INSERT INTO identity_session_preferences
                (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
                VALUES(?,'pi',?,'default','exact-session')
                ON CONFLICT(identity_id) DO UPDATE SET remembered_harness=excluded.remembered_harness""",
                (member, driver),
            )

    remembered(unsupported, "pi")
    remembered(offline, "codex")
    asset = world / "state" / "skill-assets"
    content = [((repo / "skills" / n / "SKILL.md").read_bytes()) for n in ("tmt", "tmt-inbox")]
    bundle = hashlib.sha256(b"".join(len(b).to_bytes(8, "big") + b for b in content)).hexdigest()
    skill(asset / bundle / "bundled", "bundled")
    digest = "a" * 64
    owned = asset / "owners" / "ops" / digest / "extension"
    skill(owned, "owned")
    ledger = world / "state" / "skill-owners.json"
    ledger.write_text(json.dumps(dict(version=1, skills={
        "extension": dict(owner="ops", digest=digest, targets=[]),
    })))

    missing = str(uuid.uuid4())
    supported = both(dict(identityId=missing))
    assert supported["driver"] is None and supported["syntax"] == dict(kind="unsupported")
    assert names(supported) == [("tmt", "bundled"), ("tmt", "extension")]
    assert names(both(dict(identityId=unsupported))) == names(supported)
    assert both(dict(identityId=unsupported))["driver"] == "pi"
    assert both(dict(identityId=missing, ifStamp=supported["rootsStamp"])) == {
        "unchanged": True, "rootsStamp": supported["rootsStamp"],
    }

    shared = world / "home" / ".agents" / "skills"
    skill(shared / "alpha", "first  two")
    skill(world / "fake-codex" / "skills" / "alpha", "duplicate")
    skill(world / "fake-codex" / "skills" / "beta", "second")
    (shared / "extension").symlink_to(owned, target_is_directory=True)
    (shared / "external").symlink_to(world / "fake-codex" / "skills" / "beta", target_is_directory=True)
    (shared / "linked-file").mkdir()
    (shared / "linked-file" / "SKILL.md").symlink_to(owned / "SKILL.md")
    (shared / "fifo").mkdir()
    os.mkfifo(shared / "fifo" / "SKILL.md")
    codex = both(dict(identityId=offline, ifStamp=None))
    assert codex["syntax"] == dict(kind="prefix", sigil="$") and codex["driver"] == "codex"
    assert names(codex) == [("tmt", "extension"), ("user", "alpha"), ("user", "beta")]
    assert codex["skills"][1]["description"] == "first two"
    changed = both(dict(identityId=offline, ifStamp=codex["rootsStamp"].upper()))
    assert changed == codex
    assert both(dict(identityId=offline, ifStamp=codex["rootsStamp"]))["unchanged"]
    before = (shared / "alpha" / "SKILL.md").stat()
    (shared / "alpha" / "SKILL.md").write_text("---\ndescription: edited metadata\n---\n")
    assert (shared / "alpha" / "SKILL.md").stat().st_size != before.st_size
    assert both(dict(identityId=offline, ifStamp=codex["rootsStamp"]))["rootsStamp"] != codex["rootsStamp"]

    seen = world / "binding.json"
    startup = f"{shlex.quote(str(native))} add --save \"$TMUX_PANE\" Online --json >{shlex.quote(str(seen))}; exec sleep 120"
    pane = mux("new-session", "-d", "-P", "-F", "#{pane_id}", "-c", world / "project", "/bin/sh", "-c", startup).stdout.strip()
    try:
        deadline = time.monotonic() + 8
        while True:
            with sqlite3.connect(db_path) as db:
                row = db.execute("SELECT id FROM identities WHERE canonical_name='online'").fetchone()
            if row and seen.exists() and seen.stat().st_size > 0:
                break
            assert time.monotonic() < deadline, seen.read_text() if seen.exists() else pane
            time.sleep(0.05)
        online, = row
        remembered(online, "claude")
        claude = world / "fake-claude"
        plugin = claude / "plugins" / "cache" / "one"
        skill(claude / "skills" / "home", "Claude user")
        skill(plugin / "skills" / "run", "Plugin")
        skill(world / "project" / ".claude" / "skills" / "current", "Pane project")
        skill(world / ".claude" / "skills" / "caller", "Invocation directory must not qualify")
        index = claude / "plugins" / "installed_plugins.json"
        index.write_text(json.dumps(dict(plugins={
            "kit@market": [dict(installPath=str(plugin.relative_to(world)))],
            "escape@market": [dict(installPath=str(world / "fake-codex"))],
            "bad token@market": [dict(installPath=str(plugin))],
        })))
        result = both(dict(identityId=online))
        assert result["syntax"] == dict(kind="prefix", sigil="/")
        assert names(result) == [("user", "home"), ("plugin", "kit:run"), ("project", "current")], result
        assert "plugin" in result["skills"][1]["source"]
        mux("set-option", "-pu", "-t", pane, "@tmt.agent")
        assert names(both(dict(identityId=online))) == [("user", "home"), ("plugin", "kit:run")]
        # A corrupt owner document suppresses even the bundle for fallback.
        ledger.write_text("{}")
        assert names(both(dict(identityId=missing))) == []
        # The wire cap is applied after ordering and deduplication.
        for number in range(260):
            skill(shared / f"bounded-{number:03}", "bounded")
        bounded = both(dict(identityId=offline))
        assert bounded["truncated"] and len(bounded["skills"]) == 256
        assert names(bounded)[-1] == ("user", "bounded-252")
        for data in (
            {}, dict(identityId=missing, unexpected=True), dict(identityId=missing, ifStamp="g" * 64),
            dict(identityId=missing.upper()), dict(identityId="00000000-0000-0000-0000-000000000000"),
        ):
            both(data, "API_INPUT_INVALID")
    finally:
        mux("kill-server", check=False)
        assert mux("list-sessions", check=False).returncode != 0
print("skill inventory parity passed")
