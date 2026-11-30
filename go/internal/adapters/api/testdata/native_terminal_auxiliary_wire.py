"""Check native and Go auxiliary terminal open and list on one private member."""
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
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

with tempfile.TemporaryDirectory(prefix="tmt-a-", dir=tmp) as temporary:
    world = Path(temporary).resolve()
    socket = world / "fixture.sock"
    assert not socket.exists() and socket != host_default
    for folder in ("state", "home", "mux", "xdg", "bin", "work"):
        (world / folder).mkdir(mode=0o700)
    (world / "bin" / "tmux").symlink_to(tmux)
    shell = world / "bin" / "fixture-shell"
    shell.write_text("#!/bin/sh\nread hold\n")
    shell.chmod(0o700)
    env = dict(HOME=str(world / "home"), TMT_HOME=str(world / "state"),
               XDG_CONFIG_HOME=str(world / "xdg"), TMUX_TMPDIR=str(world / "mux"),
               PATH=f"{world / 'bin'}:/usr/bin:/bin", LANG="en_US.UTF-8", TERM="xterm-256color",
               GOMAXPROCS="3", SHELL=str(shell))

    def run(args, payload=None, override=None):
        return subprocess.run(args, env=env if override is None else env | override,
                              cwd=world, input=payload, text=True, capture_output=True, timeout=12)

    def mux(*args):
        assert socket != host_default
        return run([tmux, "-f", "/dev/null", "-S", socket, *args])

    def api(binary, operation, data, override=None):
        payload = json.dumps(dict(version=1, operation=operation, input=data))
        result = run([binary, "api"], payload, override)
        assert not result.stderr, (binary, result.stderr)
        return result.returncode, json.loads(result.stdout)

    def expect_fault(binary, operation, data, code, override=None):
        status, body = api(binary, operation, data, override)
        assert status == 1 and body["error"]["code"] == code, (binary, status, body)
        return body["error"]

    for binary in (native, go):
        for data in ({}, dict(identityIds=[]), dict(identityIds=[missing] * 257),
                     dict(identityIds=[missing.upper()]), dict(identityId=missing, identityIds=[missing])):
            expect_fault(binary, "terminal.list", data, "API_INPUT_INVALID")
    db_path = world / "state" / "tmt.db"
    assert not db_path.exists()

    offline = run([native, "identity", "create", "Offline", "--json"])
    assert offline.returncode == 0, offline.stderr
    offline_id = json.loads(offline.stdout)["identity"]["id"]
    seen = world / "binding.json"
    launch = (f"{shlex.quote(str(native))} add --save \"$TMUX_PANE\" Online --json "
              f">{shlex.quote(str(seen))}; exec /bin/sleep 120")
    pane = mux("new-session", "-d", "-c", str(world / "work"), "-P", "-F", "#{pane_id}", "/bin/sh", "-c", launch)
    assert pane.returncode == 0, pane.stderr
    endpoints = []
    try:
        deadline = time.monotonic() + 8
        while not seen.exists() or not seen.stat().st_size:
            assert time.monotonic() < deadline, pane.stdout
            time.sleep(0.05)
        with sqlite3.connect(db_path) as db:
            member_id, = db.execute("SELECT identity_id FROM bindings WHERE pane_id=?", (pane.stdout.strip(),)).fetchone()

        for binary in (native, go):
            for operation in ("terminal.open", "terminal.list"):
                expect_fault(binary, operation, dict(identityId=missing), "NAME_NOT_FOUND")
                expect_fault(binary, operation, dict(identityId=offline_id), "TERMINAL_STREAM_UNAVAILABLE")
            assert api(binary, "terminal.list", dict(identityId=member_id)) == (0, dict(identityId=member_id, terminals=[]))
            error = expect_fault(binary, "terminal.open", dict(identityId=member_id), "TERMINAL_OPEN_UNCONFIRMED",
                                 {"SHELL": str(world / "does-not-exist")})
            assert re.fullmatch(r"term_[a-f0-9]{32}", error["terminalId"])

        def remember(result):
            status, body = result
            assert status == 0, result
            assert set(body) == {"identityId", "terminalId", "socket", "pane", "directory"}, body
            assert body["identityId"] == member_id and body["terminalId"] == body["pane"], body
            assert re.fullmatch(r"term_[a-f0-9]{32}", body["terminalId"]), body
            assert Path(body["directory"]).resolve() == world / "work", body
            endpoint = Path(body["socket"])
            assert endpoint.is_socket() and endpoint.parent.resolve() == world / "state" / "pty", body
            endpoints.append(endpoint)

        def open_terminal(binary):
            return api(binary, "terminal.open", dict(identityId=member_id))

        for binary in (native, go, native, go, native, go, native):
            remember(open_terminal(binary))
        with ThreadPoolExecutor(max_workers=2) as workers:
            results = list(workers.map(open_terminal, (native, go)))
        accepted, limited = sorted(results, key=lambda result: result[0])
        remember(accepted)
        assert limited[0] == 1 and limited[1]["error"]["code"] == "TERMINAL_LIMIT", limited
        for binary in (native, go):
            expect_fault(binary, "terminal.open", dict(identityId=member_id), "TERMINAL_LIMIT")

        data = dict(identityIds=[missing, member_id, offline_id, member_id])
        status, single = api(native, "terminal.list", dict(identityId=member_id))
        assert status == 0 and api(go, "terminal.list", dict(identityId=member_id)) == (0, single)
        entries = single["terminals"]
        assert len(entries) == 8 and {Path(entry["socket"]) for entry in entries} == set(endpoints), entries
        assert [(entry["createdMs"], entry["terminalId"]) for entry in entries] == sorted(
            (entry["createdMs"], entry["terminalId"]) for entry in entries)
        for entry in entries:
            assert not entry["busy"] and entry["shell"] == shell.name and "program" not in entry, entry
        for binary in (native, go):
            assert api(binary, "terminal.list", data) == (0, dict(lists=[single]))

        # Revoking only the marker proves the batch does not consult the host.
        assert mux("set-option", "-pu", "-t", pane.stdout.strip(), "@tmt.agent").returncode == 0
        for binary in (native, go):
            expect_fault(binary, "terminal.list", dict(identityId=member_id), "TERMINAL_STREAM_UNAVAILABLE")
            assert api(binary, "terminal.list", data) == (0, dict(lists=[single]))
    finally:
        mux("kill-server")
        assert mux("list-sessions").returncode != 0
        deadline = time.monotonic() + 6
        while any((world / "state" / "pty").glob("term_*.sock")):
            assert time.monotonic() < deadline, endpoints
            time.sleep(0.05)

print("paired native/Go terminal open, concurrent limit, exact list and cleanup passed")
