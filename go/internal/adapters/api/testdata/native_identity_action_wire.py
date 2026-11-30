"""Compare guarded identity stop and remove on a private fake tmux foreground."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import json
import os
from pathlib import Path
import select
import shlex
import socket as unix_socket
import struct
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import uuid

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

    pty_dir = world / "state" / "pty"

    @contextmanager
    def auxiliary(owner):
        terminal_id = "term_" + uuid.uuid4().hex
        endpoint = pty_dir / (terminal_id + ".sock")
        pid = os.getpid()
        start = "ps-v1:" + " ".join(run(["/bin/ps", "-p", str(pid), "-o", "lstart="]).stdout.split())
        pty_dir.mkdir(mode=0o700, exist_ok=True)
        args = [binary, "__pty-serve", "--terminal-owner", owner, "--member-pid", str(pid),
                "--member-start", start, "--created-ms", "42", "--terminal-directory", str(world),
                str(pty_dir), terminal_id, "80", "24", "/bin/bash", "--noprofile", "--norc", "-c", "read hold"]
        with subprocess.Popen(args, env=env, cwd=world, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE) as supervisor:
            try:
                assert select.select([supervisor.stdout], [], [], 6)[0], terminal_id
                ready = supervisor.stdout.readline()
                assert ready.startswith(b"ready ") and endpoint.is_socket(), ready
                yield endpoint, supervisor
            finally:
                if supervisor.poll() is None:
                    supervisor.terminate()
                    supervisor.wait(timeout=6)

    def assert_closed(aux):
        endpoint, supervisor = aux
        assert supervisor.wait(timeout=6) == 0, supervisor.stderr.read()
        assert not endpoint.exists(), endpoint

    def refuse_peer(listener, owner):
        # Native reconnects after its list probe. Go closes on the peer that
        # reported the owner. Both must send exactly one Close.
        owner = owner.encode()
        detail = struct.pack(">H", len(owner)) + owner + struct.pack(">QB", 42, 1)
        for _ in range(2):
            peer, _ = listener.accept()
            with peer, peer.makefile("rb") as reader:
                peer.settimeout(6)
                while header := reader.read(5):
                    tag, size = struct.unpack(">BI", header)
                    payload = reader.read(size)
                    if tag == 0x01:
                        assert payload == b"\x00\x01"
                        reply, response = 0x81, b"\x00\x01\x00\x50\x00\x18"
                    elif tag == 0x2a:
                        reply, response = 0xa5, b"\x0c"
                    elif tag == 0x2e:
                        reply, response = 0xa6, detail
                    else:
                        assert tag == 0x2d and not payload
                        peer.sendall(struct.pack(">BI", 0xa1, 1) + b"\x00")
                        assert reader.read(1) == b"", "cleanup repeated a close"
                        return
                    peer.sendall(struct.pack(">BI", reply, len(response)) + response)
        raise AssertionError("owned terminal received no close")

    @contextmanager
    def refuses_close(owner, number):
        terminal_id = f"term_{number:032x}"
        endpoint = pty_dir / (terminal_id + ".sock")
        try:
            with unix_socket.socket(unix_socket.AF_UNIX) as listener, ThreadPoolExecutor(max_workers=1) as worker:
                listener.settimeout(6)
                listener.bind(str(endpoint))
                endpoint.chmod(0o600)
                listener.listen()
                future = worker.submit(refuse_peer, listener, owner)
                yield terminal_id, endpoint
                future.result(timeout=7)
        finally:
            endpoint.unlink(missing_ok=True)

    outcomes = []
    check(api("identity.stop", missing, "Missing"), code="API_INPUT_INVALID")
    assert not (world / "state" / "tmt.db").exists()
    offline = identity("Offline")
    before = cursor()
    with auxiliary(offline) as extra:
        check(api("identity.stop", offline, "Offline", close=True), outcome="not-running")
        check(api("identity.remove", offline, "Wrong"), outcome="conflict")
        assert extra[0].is_socket() and cursor() == before
        check(api("identity.remove", offline, "Offline"), outcome="removed")
        assert_closed(extra)
    check(api("identity.stop", offline, "Offline", close=False), outcome="not-found")

    via_cli = identity("RemoveCli")
    with auxiliary(via_cli) as extra, refuses_close(via_cli, 2048) as refuses:
        refused = run([binary, "rm", "RemoveCli", "--json"], check=False)
        assert refused.returncode == 5 and json.loads(refused.stdout)["error"]["code"] == "CONFIRMATION_REQUIRED"
        assert extra[0].is_socket() and refuses[1].is_socket()
        removed = run([binary, "rm", "RemoveCli", "--force", "--json"])
        assert json.loads(removed.stdout)["terminalsLeft"] == [refuses[0]]
        assert refuses[1].is_socket()
        assert_closed(extra)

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
        outsider = identity("Outsider")
        with auxiliary(worker) as extra, auxiliary(outsider) as other:
            check(api("identity.stop", worker, "Worker", close=False), outcome="stopped")
            assert await_file(exitfile) == "143"
            assert extra[0].is_socket()
            with refuses_close(worker, 2050) as first, refuses_close(worker, 2049) as second:
                ended = check(api("identity.stop", worker, "Worker", close=True), outcome="already-ended")
                assert ended["pane"] == "kept"
                assert ended["terminalsLeft"] == [second[0], first[0]]
                assert first[1].is_socket() and second[1].is_socket()
            assert_closed(extra)
            assert other[0].is_socket()
            with auxiliary(worker) as remove_extra, refuses_close(worker, 2051) as refuses:
                removed = check(api("identity.remove", worker, "Worker"), outcome="removed")
                assert removed["terminalsLeft"] == [refuses[0]] and refuses[1].is_socket()
                assert_closed(remove_extra)
            assert other[0].is_socket()
            check(api("identity.remove", outsider, "Outsider"), outcome="removed")
            assert_closed(other)
        check(api("identity.remove", worker, "Worker"), outcome="not-found")
        assert mux("list-panes", "-a", "-F", "#{pane_id}").stdout.strip() == pane
    finally:
        mux("kill-server", check=False)
        assert mux("list-sessions", check=False).returncode != 0

    def normalize(data):
        return (json.dumps(data, sort_keys=True).replace(offline, "<offline>").replace(worker, "<worker>")
                .replace(outsider, "<outsider>"))
    return [normalize(outcome) for outcome in outcomes]

with tempfile.TemporaryDirectory(prefix="tmt-identity-action-", dir=tmp) as temporary:
    results = [compare(binary, Path(temporary).resolve() / str(index)) for index, binary in enumerate(binaries)]
assert results[0] == results[1], results
print("paired identity guards, private TERM, auxiliary owner cleanup and advisory leftovers passed")
