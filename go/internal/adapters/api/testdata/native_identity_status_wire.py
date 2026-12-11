"""Compare status across Rust and Go on one private live tmux binding."""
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

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmux = Path(shutil.which("tmux")).resolve(strict=True)
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp").resolve()
host_default = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve() / f"tmux-{os.getuid()}" / "default"
missing = "7e16a9d0-513e-437d-913b-2bd861b2f7dc"

with tempfile.TemporaryDirectory(prefix="tmt-identity-status-", dir=tmp) as temporary:
    world = Path(temporary).resolve()
    socket = world / "status.sock"
    assert not socket.exists() and socket != host_default
    for folder in ("state", "home", "mux", "xdg", "bin"):
        (world / folder).mkdir(mode=0o700)
    (world / "bin" / "tmux").symlink_to(tmux)
    env = dict(HOME=str(world / "home"), TMT_HOME=str(world / "state"),
               XDG_CONFIG_HOME=str(world / "xdg"), TMUX_TMPDIR=str(world / "mux"),
               PATH=f"{world / 'bin'}:/usr/bin:/bin", LANG="en_US.UTF-8", TERM="xterm-256color",
               GOMAXPROCS="3")

    def run(args, payload=None, check=True):
        return subprocess.run(args, env=env, cwd=world, input=payload, text=True,
                              capture_output=True, timeout=12, check=check)

    def mux(*args, check=True):
        assert socket != host_default
        return run([tmux, "-f", "/dev/null", "-S", socket, *args], check=check)

    def both(input, code=None):
        results = []
        for binary in (native, go):
            payload = json.dumps(dict(version=1, operation="identities.status", input=input))
            done = run([binary, "api"], payload, check=False)
            assert not done.stderr, done.stderr
            result = json.loads(done.stdout)
            if code:
                assert done.returncode == 1 and result["error"]["code"] == code, result
            else:
                assert done.returncode == 0, result
            results.append(result)
        assert results[0] == results[1], results
        return results[0]

    def identity(name):
        result = run([native, "identity", "create", name, "--json"])
        return json.loads(result.stdout)["identity"]["id"]

    path = world / "state" / "tmt.db"
    both(dict(identityIds=[missing.upper()]), "API_INPUT_INVALID")
    both(dict(identityIds=[missing] * 257), "API_INPUT_INVALID")
    assert not path.exists()
    offline, retired = identity("Offline"), identity("Retired")
    seen = world / "binding.json"
    command = f"{shlex.quote(str(native))} add --save \"$TMUX_PANE\" Online --json >{shlex.quote(str(seen))}; exec /bin/sleep 120"
    pane = mux("new-session", "-d", "-P", "-F", "#{pane_id}", "/bin/sh", "-c", command).stdout.strip()
    try:
        deadline = time.monotonic() + 8
        while not seen.exists() or not seen.stat().st_size:
            assert time.monotonic() < deadline, pane
            time.sleep(0.05)
        with sqlite3.connect(path) as db:
            row = db.execute("SELECT identity_id,pane_pid,pane_incarnation FROM bindings WHERE pane_id=?", (pane,)).fetchone()
            assert row is not None, seen.read_text()
            active, pid, start = row
            session = "ed3e0815-19b0-468f-897d-c4217150d2df"
            state = dict(activity=dict(session=session, pid=pid, start=start, state="waiting",
                                       turn=None, sinceMs=12, lastActivityMs=13))
            db.execute("""UPDATE bindings SET runtime_state='running', runtime_pid=?, runtime_start_identity=?,
                       observed_provider_session_id=? WHERE identity_id=?""", (pid, start, session, active))
            db.execute("""INSERT INTO identity_session_preferences
                       (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
                        driver_state_version,driver_state) VALUES (?,'codex','codex','embedded',?,3,?)""",
                       (active, session, json.dumps(state)))
            db.execute("UPDATE identities SET retired_at_ms=1 WHERE id=?", (retired,))
            db.execute("INSERT INTO identity_status VALUES (?,'Reviewing',NULL,100,1200)", (offline,))

        def revision():
            with sqlite3.connect(path) as db:
                return db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()[0]

        before = revision()
        input = dict(identityIds=[missing, offline, active, retired, active])
        rows = both(input)["identities"]
        assert rows[0] == dict(id=missing, found=False)
        assert rows[1]["status"] == dict(activity="Reviewing", mood=None, updatedAtMs=100, expiresAtMs=1200, stale=True)
        assert rows[3]["found"] and rows[3]["status"] is None
        assert rows[2] == rows[4]
        assert rows[2]["canPassthrough"] == dict(available=False, reason="awaiting_approval")
        assert rows[2]["session"]["activity"] == dict(state="waiting", sinceMs=12, lastActivityMs=13, providers={})
        mux("set-option", "-pu", "-t", pane, "@tmt.agent")
        row = both(dict(identityIds=[active]))["identities"][0]
        assert row["session"]["activity"] == dict(state="unknown", sinceMs=None, lastActivityMs=13, providers={})
        assert row["canPassthrough"] == dict(available=False, reason="awaiting_approval")
        assert before == revision()
    finally:
        mux("kill-server", check=False)
        assert mux("list-sessions", check=False).returncode != 0
print("paired identity status exact activity, marker drift and no-write boundaries passed")
