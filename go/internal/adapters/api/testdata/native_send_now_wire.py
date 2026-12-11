"""Check native send-now faults and a single real paste in private fake tmux panes."""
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

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmux = Path(shutil.which("tmux")).resolve(strict=True)
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp")
host_socket = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve() / f"tmux-{os.getuid()}" / "default"


def until(callback, predicate):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        value = callback()
        if predicate(value):
            return value
        time.sleep(0.02)
    raise AssertionError(f"private pane check timed out: {value!r}")


def exercise(root, candidate):
    for folder in ("state", "home", "xdg", "mux", "bin"):
        (root / folder).mkdir(parents=True, mode=0o700)
    (root / "bin" / "tmux").symlink_to(tmux)
    env = dict(HOME=str(root / "home"), TMT_HOME=str(root / "state"),
               XDG_CONFIG_HOME=str(root / "xdg"), TMUX_TMPDIR=str(root / "mux"),
               PATH=f"{root / 'bin'}:/usr/bin:/bin", LANG="en_US.UTF-8",
               TERM="xterm-256color", GOMAXPROCS="3")
    socket = root / "private.sock"
    assert socket != host_socket and socket.is_relative_to(tmp) and not socket.exists()
    database = root / "state" / "tmt.db"
    config = root / "state" / "config.json"
    config.write_text('{"pasteEnterDelayMs":1}')

    def run(args, body=None, child_env=None):
        return subprocess.run(args, env=child_env or env, cwd=root, input=body,
                              text=True, capture_output=True, timeout=12)

    def mux(*args):
        assert socket != host_socket
        return run([tmux, "-f", "/dev/null", "-S", socket, *args])

    def cli(*args, child_env=None):
        done = run([native, *args, "--json"], child_env=child_env)
        assert done.returncode == 0, (args, done.stdout, done.stderr)
        return json.loads(done.stdout)

    def api(binary, operation, data, caller):
        request = dict(version=1, operation=operation, input=data)
        if caller == "anonymous":
            request["originator"] = caller
        else:
            request["identity"] = caller
        done = run([binary, "api"], json.dumps(request))
        assert not done.stderr, (operation, done.stderr)
        return done.returncode, json.loads(done.stdout)

    sender = cli("identity", "create", "Sender")["identity"]["id"]
    recipient = cli("identity", "create", "Worker")["identity"]["id"]
    other = cli("identity", "create", "Other")["identity"]["id"]
    message = "exact cafe\u0301 🐈"
    def dispatch(kind):
        code, accepted = api(native, "dispatch.create", dict(operationId=str(uuid.uuid4()),
            recipientIds=[recipient], message=message, kind=kind), sender)
        assert code == 0, accepted
        return accepted["items"][0]["requestId"]
    request = dispatch("request")
    announcement = dispatch("announcement")

    def send(caller=sender, request_id=request):
        return api(candidate, "requests.sendNow", dict(requestId=request_id), caller)

    faults = []
    def check(expected, caller=sender, request_id=request):
        code, result = send(caller, request_id)
        assert code == 1 and result["error"]["code"] == expected, (code, result)
        faults.append(result)

    check("API_INPUT_INVALID", request_id=request[:13])
    check("REQUEST_NOT_FOUND", request_id=f"req_{uuid.uuid4()}")
    check("NAME_NOT_FOUND", "Missing")
    check("SEND_NOW_NOT_ALLOWED", "anonymous")
    check("SEND_NOW_NOT_ALLOWED", other)
    check("SEND_NOW_NOT_APPLICABLE", request_id=announcement)
    check("SEND_NOW_UNREACHABLE")
    (root / "read.py").write_text(
        "import os, tty\nfrom pathlib import Path\n"
        "tty.setraw(0)\nPath('ready').touch()\n"
        "with open('keys', 'ab', buffering=0) as out:\n"
        "    while data := os.read(0, 4096):\n        out.write(data)\n"
    )
    try:
        started = mux("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "worker",
                      shlex.join([sys.executable, "read.py"]))
        assert started.returncode == 0, started.stderr
        pane = started.stdout.strip()
        until((root / "ready").exists, bool)
        cli("add", "--save", pane, "Worker", child_env={**env, "TMUX": f"{socket},0,0", "TMUX_PANE": pane})
        check("SEND_NOW_NOT_ALLOWED", other)
        assert not (root / "keys").read_bytes()
        code, fired = send()
        assert code == 0 and fired == dict(status="sent", requestId=request, state="delivered"), (code, fired)
        frame = until((root / "keys").read_bytes,
                      lambda keys: b"--receipt v2_" in keys and keys.endswith(b"\r"))
        assert message.encode() in frame and request.encode() in frame and b'from="Sender"' in frame
        code, replay = send()
        assert code == 0 and replay == dict(status="already", requestId=request, state="delivered"), (code, replay)
        with sqlite3.connect(database) as db:
            row = db.execute("""SELECT wake_state,
                recipient_attention_revision=recipient_attention_acknowledged_revision
                FROM request_attempts WHERE request_id=?""", (request,)).fetchone()
        assert row == ("sent", 1), row
        receipt = cli("x", "show", request, "--incoming", "--identity", recipient)["exchange"]["reply"]["receipt"]
        cli("reply", request, "--receipt", receipt, "--message", "finished")
        check("SEND_NOW_CLOSED")
        assert (root / "keys").read_bytes().count(message.encode()) == 1
    finally:
        if socket.exists():
            assert mux("kill-server").returncode == 0
            until(lambda: mux("list-sessions").returncode, lambda code: code != 0)
    return faults


with tempfile.TemporaryDirectory(prefix="tmt-send-now-", dir=tmp) as temporary:
    root = Path(temporary)
    want = exercise(root / "rust", native)
    got = exercise(root / "go", go)
    assert want == got, (want, got)
    print(f"Native and Go matched {len(got)} faults and the one-shot private send and replay.")
