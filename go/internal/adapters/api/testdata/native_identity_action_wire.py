"""Compare guarded identity stop and remove on a private fake tmux foreground."""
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

binaries = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
assert len(binaries) == 2
tmux = Path(shutil.which("tmux")).resolve(strict=True)
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp").resolve()
host_default = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve() / f"tmux-{os.getuid()}" / "default"
missing = "7e16a9d0-513e-437d-913b-2bd861b2f7dc"

def compare(binary, world):
    socket = world / "action.sock"
    assert not socket.exists() and socket != host_default and socket.parent == world
    for folder in ("state", "home", "mux", "xdg", "bin"):
        (world / folder).mkdir(parents=True, mode=0o700)
    (world / "bin" / "tmux").symlink_to(tmux)
    env = dict(HOME=str(world / "home"), TMT_HOME=str(world / "state"),
               XDG_CONFIG_HOME=str(world / "xdg"), TMUX_TMPDIR=str(world / "mux"),
               PATH=f"{world / 'bin'}:/usr/bin:/bin", LC_ALL="C", TZ="UTC", TERM="xterm-256color",
               GOMAXPROCS="3")

    def run(args, payload=None, check=True):
        return subprocess.run(args, env=env, cwd=world, input=payload, text=True,
                              capture_output=True, timeout=12, check=check)

    compiler = Path(shutil.which("cc")).resolve(strict=True)
    source = world / "fake.c"
    source.write_text("#include <unistd.h>\nint main(void) { for (;;) pause(); }\n")
    compiled = run([compiler, source, "-o", world / "bin" / "codex"], check=False)
    assert compiled.returncode == 0, compiled.stderr

    def mux(*args, check=True):
        assert socket != host_default
        return run([tmux, "-f", "/dev/null", "-S", socket, *args], check=check)

    def api(operation, identity, expected, **other):
        input = dict(identityId=identity, expectedName=expected, **other)
        body = json.dumps(dict(version=1, operation=operation, input=input))
        result = run([binary, "api"], body, check=False)
        assert not result.stderr, result.stderr
        return result.returncode, json.loads(result.stdout)

    def identity(name):
        result = run([binary, "identity", "create", name, "--json"])
        return json.loads(result.stdout)["identity"]["id"]

    def cursor():
        with sqlite3.connect(world / "state" / "tmt.db") as db:
            return db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()[0]

    def await_file(path):
        deadline = time.monotonic() + 8
        while not path.exists() or not path.stat().st_size:
            assert time.monotonic() < deadline, path
            time.sleep(0.025)
        return path.read_text().strip()

    def check(result, code=None, outcome=None):
        status, value = result
        if code is not None:
            assert status == 1 and value["error"]["code"] == code, result
        else:
            assert status == 0 and value["outcome"] == outcome, result
        outcomes.append(result)
        return value

    outcomes = []
    check(api("identity.stop", missing, "Missing"), code="API_INPUT_INVALID")
    assert not (world / "state" / "tmt.db").exists()
    offline = identity("Offline")
    before = cursor()
    check(api("identity.stop", offline, "Offline", close=True), outcome="not-running")
    check(api("identity.remove", offline, "Wrong"), outcome="conflict")
    assert cursor() == before
    check(api("identity.remove", offline, "Offline"), outcome="removed")
    check(api("identity.stop", offline, "Offline", close=False), outcome="not-found")

    pidfile, exitfile, bind = [world / name for name in ("pid", "exit", "binding.json")]
    fake = shlex.quote(str(world / "bin" / "codex"))
    child = f'echo "$$" > {shlex.quote(str(pidfile))}; exec {fake} 120'
    shell = (f'{shlex.quote(str(binary))} add --save "$TMUX_PANE" Worker --json > {shlex.quote(str(bind))}'
             f' && /bin/sh -c {shlex.quote(child)}; echo "$?" > {shlex.quote(str(exitfile))}; exec /bin/sleep 120')
    pane = mux("new-session", "-d", "-P", "-F", "#{pane_id}", "/bin/sh", "-c", shell).stdout.strip()
    try:
        binding_output = await_file(bind)
        with sqlite3.connect(world / "state" / "tmt.db") as db:
            held = db.execute("SELECT identity_id FROM bindings WHERE pane_id=?", (pane,)).fetchone()
            assert held is not None, binding_output
            worker, = held
        pid = int(await_file(pidfile))
        observed = run(["/bin/ps", "-p", str(pid), "-o", "lstart="], check=False)
        assert observed.returncode == 0, (mux("capture-pane", "-t", pane, "-p").stdout, exitfile.read_text() if exitfile.exists() else "running")
        started = observed.stdout
        start = "ps-v1:" + " ".join(started.split())
        session = "ed3e0815-19b0-468f-897d-c4217150d2df"
        no_session = check(api("identity.stop", worker, "Worker", close=False), code="RESUME_UNAVAILABLE")
        assert no_session["error"]["signalled"] is False
        with sqlite3.connect(world / "state" / "tmt.db") as db:
            db.execute("""UPDATE bindings SET runtime_state='running',runtime_pid=?,runtime_start_identity=?,
                       observed_provider_session_id=? WHERE identity_id=?""", (pid, start, session, worker))
            db.execute("""INSERT INTO identity_session_preferences
                       (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
                       VALUES (?,'codex','codex','embedded',?)""", (worker, session))
        before = cursor()
        check(api("identity.stop", worker, "Wrong", close=False), outcome="conflict")
        check(api("identity.remove", worker, "Worker"), code="AGENT_RUNNING")
        assert not exitfile.exists() and before == cursor()

        with sqlite3.connect(world / "state" / "tmt.db") as db:
            db.execute("UPDATE identity_session_preferences SET runtime_mode='shared' WHERE identity_id=?", (worker,))
        unsupported = check(api("identity.stop", worker, "Worker", close=False), code="RESUME_UNSUPPORTED")
        assert unsupported["error"]["signalled"] is False and not exitfile.exists()
        with sqlite3.connect(world / "state" / "tmt.db") as db:
            db.execute("UPDATE identity_session_preferences SET runtime_mode='embedded' WHERE identity_id=?", (worker,))
        check(api("identity.stop", worker, "Worker", close=False), outcome="stopped")
        assert await_file(exitfile) == "143"
        ended = check(api("identity.stop", worker, "Worker", close=True), outcome="already-ended")
        assert ended["pane"] == "kept"
        check(api("identity.remove", worker, "Worker"), outcome="removed")
        check(api("identity.remove", worker, "Worker"), outcome="not-found")
        assert mux("list-panes", "-a", "-F", "#{pane_id}").stdout.strip() == pane
    finally:
        mux("kill-server", check=False)
        assert mux("list-sessions", check=False).returncode != 0

    def normalize(data):
        return json.dumps(data, sort_keys=True).replace(offline, "<offline>").replace(worker, "<worker>")
    return [normalize(outcome) for outcome in outcomes]

with tempfile.TemporaryDirectory(prefix="tmt-identity-action-", dir=tmp) as temporary:
    results = [compare(binary, Path(temporary).resolve() / str(index)) for index, binary in enumerate(binaries)]
assert results[0] == results[1], results
print("paired exact identity stops, removal guards, and private TERM passed")
