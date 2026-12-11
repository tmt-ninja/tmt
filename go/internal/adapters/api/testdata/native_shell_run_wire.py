"""Compare shell.run and audit operation names against a native binary."""
import json
import os
from pathlib import Path
import select
import shlex
import shutil
import socket
import sqlite3
import struct
import subprocess
import sys
import tempfile
import time

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
runtimes = (native, go)
tmux = Path(shutil.which("tmux")).resolve(strict=True)
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp").resolve()
host_default = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve() / f"tmux-{os.getuid()}" / "default"
unknown = "11111111-1111-4111-8111-111111111111"

with tempfile.TemporaryDirectory(prefix="tmt-sr-", dir=tmp) as temp:
    root = Path(temp).resolve()
    mux_path = root / "test.sock"
    for directory in ("home", "state", "mux", "work", "builtin", "bin", "xdg"):
        (root / directory).mkdir(mode=0o700)
    (root / "bin" / "tmux").symlink_to(tmux)
    env = dict(HOME=str(root / "home"), TMT_HOME=str(root / "state"),
               XDG_CONFIG_HOME=str(root / "xdg"), TMUX_TMPDIR=str(root / "mux"),
               PATH=f"{root / 'bin'}:/usr/bin:/bin", LC_ALL="C", TZ="UTC",
               TERM="xterm-256color", SHELL="/bin/sh", GOMAXPROCS="3")

    def request(operation, data):
        return json.dumps(dict(version=1, operation=operation, input=data))

    def run(args, payload=None, override=None, cwd=root):
        return subprocess.run(args, input=payload, env=env | (override or {}), cwd=cwd, text=True,
                              capture_output=True, timeout=12)

    def api(binary, operation, data, override=None):
        result = run([binary, "api"], request(operation, data), override)
        assert not result.stderr, result.stderr
        return result.returncode, json.loads(result.stdout)

    def shell(binary, identity, command, override=None):
        return api(binary, "shell.run", dict(identityId=identity, command=command), override)

    def both(operation, data, code=None):
        results = [api(binary, operation, data) for binary in runtimes]
        assert results[0] == results[1], (operation, data, results)
        status, body = results[0]
        if code:
            assert status == 1 and body["error"]["code"] == code, body
        else:
            assert status == 0, body
        return body

    def mux(*args):
        assert mux_path != host_default and mux_path.parent == root
        return run([tmux, "-f", "/dev/null", "-S", mux_path, *args])

    def until(predicate):
        deadline = time.monotonic() + 6
        while not predicate():
            assert time.monotonic() < deadline
            time.sleep(0.025)

    registered = [set(api(binary, "capabilities", {})[1]["operations"]) for binary in runtimes]
    assert all("shell.run" in names for names in registered)
    print(f"native={len(registered[0])} go={len(registered[1])}; "
          f"native-only={sorted(registered[0] - registered[1])}; go-only={sorted(registered[1] - registered[0])}")
    for data in ({}, dict(identityId=unknown, command=""),
                 dict(identityId=unknown, command="two\nlines"), dict(identityId=unknown, command="\u202e"),
                 dict(identityId=unknown, command="x" * 4097),
                 dict(identityId=unknown, command="true", cwd=str(root)),
                 dict(identityId="worker", command="true")):
        both("shell.run", data, "API_INPUT_INVALID")
    db_path = root / "state" / "tmt.db"
    assert not db_path.exists()
    both("shell.run", dict(identityId=unknown, command="true"), "SHELL_RUN_UNAVAILABLE")
    offline = json.loads(run([native, "identity", "create", "Offline", "--json"]).stdout)["identity"]["id"]
    both("shell.run", dict(identityId=offline, command="true"), "SHELL_RUN_UNAVAILABLE")

    bound = root / "bound.json"
    launch = f'{shlex.quote(str(native))} add --save "$TMUX_PANE" Worker --json > {shlex.quote(str(bound))}; exec /bin/sleep 120'
    pane = mux("new-session", "-d", "-c", str(root / "work"), "-P", "-F", "#{pane_id}", "/bin/sh", "-c", launch)
    assert pane.returncode == 0, pane.stderr
    try:
        until(lambda: bound.exists() and bound.stat().st_size)
        with sqlite3.connect(db_path) as db:
            identity, = db.execute("SELECT identity_id FROM bindings WHERE pane_id=?", (pane.stdout.strip(),)).fetchone()

        def cursor():
            with sqlite3.connect(db_path) as db:
                return db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()

        before = cursor()
        result = both("shell.run", dict(identityId=identity, command="printf 'out\\377'; printf 'err' >&2; exit 7"))
        assert result == dict(identityId=identity, cwd=str(root / "work"), stdout="out�", stderr="err", exitCode=7,
                              signal=None, timedOut=False, truncated=False), result
        result = both("shell.run", dict(identityId=identity, command="kill -TERM $$"))
        assert result["signal"] == 15 and result["exitCode"] is None, result
        for binary in runtimes:
            status, body = shell(binary, identity, "/usr/bin/yes x")
            assert status == 0 and body["truncated"] and not body["timedOut"], body
            assert len(body["stdout"].encode()) + len(body["stderr"].encode()) == 65536
            status, body = shell(binary, identity, "true", {"SHELL": str(root / "no-shell")})
            assert status == 1 and body["error"]["code"] == "SHELL_RUN_FAILED", body

            def read_frame(session):
                assert select.select([session.stdout], [], [], 6)[0], "missing API frame"
                return json.loads(session.stdout.readline())

            def send_frame(session, operation, data):
                session.stdin.write((request(operation, data) + "\n").encode())
                session.stdin.flush()

            with subprocess.Popen([binary, "api", "--session"], env=env, cwd=root, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE) as session:
                try:
                    for output in ("first", "second"):
                        send_frame(session, "shell.run", dict(identityId=identity, command=f"printf {output}"))
                        assert read_frame(session)["stdout"] == output
                    send_frame(session, "terminal.command.keep", dict(runId=unknown))
                    assert read_frame(session)["error"]["code"] == "TERMINAL_COMMAND_RESULT_UNAVAILABLE"
                    pidfile = root / (binary.name + "-cancel.pid")
                    command = f'printf "%s" "$$" > {shlex.quote(str(pidfile))}; exec /bin/sleep 45'
                    send_frame(session, "shell.run", dict(identityId=identity, command=command))
                    until(lambda: pidfile.exists() and pidfile.stat().st_size)
                    child = int(pidfile.read_text())
                    session.stdin.close()
                    assert read_frame(session)["error"]["code"] == "SHELL_RUN_CANCELLED"
                    assert session.wait(timeout=6) == 0, session.stderr.read()
                    try:
                        os.kill(child, 0)
                    except ProcessLookupError:
                        pass
                    else:
                        raise AssertionError("cancelled shell child was not reaped")
                finally:
                    if session.poll() is None:
                        session.terminate()
                        session.wait(timeout=6)
        assert cursor() == before

        denied = root / "must-not-run"
        assert mux("set-option", "-pu", "-t", pane.stdout.strip(), "@tmt.agent").returncode == 0
        both("shell.run", dict(identityId=identity, command=f"touch {shlex.quote(str(denied))}"),
             "SHELL_RUN_UNAVAILABLE")
        assert not denied.exists() and cursor() == before
    finally:
        mux("kill-server")
        assert mux("list-sessions").returncode != 0

    fixture_pty = root / "state" / "pty"
    try:
        result = run([native, "run", "--host", "pty", "--save", "--", "Builtin", "/bin/bash", "-c", "read hold"],
                     cwd=root / "builtin")
        assert result.returncode == 0, (result.stdout, result.stderr)
        with sqlite3.connect(db_path) as db:
            member, path = db.execute("SELECT b.identity_id,b.socket_path FROM bindings b "
                                      "JOIN identities i ON i.id=b.identity_id WHERE i.name='Builtin'").fetchone()
        endpoint = Path(path)
        assert endpoint.parent == fixture_pty and endpoint.is_socket()
        result = both("shell.run", dict(identityId=member, command="pwd"))
        assert result["cwd"] == str(root / "builtin") and result["stdout"].rstrip() == result["cwd"], result
    finally:
        for endpoint in fixture_pty.glob("pty_*.sock"):
            assert endpoint.parent == fixture_pty and endpoint.is_socket()
            with socket.socket(socket.AF_UNIX) as peer:
                peer.settimeout(5)
                peer.connect(str(endpoint))
                peer.sendall(struct.pack(">BIH", 1, 2, 1) + struct.pack(">BI", 0x2d, 0))
                while peer.recv(4096):
                    pass
            until(lambda: not endpoint.exists())

print("paired shell.run cwd, wire, truncation, stale refusal and framed cleanup passed")
