"""Check native and Go auxiliary terminal open and list on one private member."""
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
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
        for data in ({}, dict(terminalId=missing), dict(terminalId="term_" + "a" * 32, force=None),
                     dict(terminalId="term_" + "a" * 32, extra=True)):
            expect_fault(binary, "terminal.close", data, "API_INPUT_INVALID")
        for command in ("", "line one\nline two", "echo \u202eabc", "x" * 4097):
            expect_fault(binary, "terminal.run",
                         dict(identityId=missing, terminalId="term_" + "a" * 32, command=command),
                         "API_INPUT_INVALID")
        for data in ({}, dict(identityIds=[]), dict(identityIds=[missing] * 257),
                     dict(identityIds=[missing.upper()]), dict(identityId=missing, identityIds=[missing])):
            expect_fault(binary, "terminal.list", data, "API_INPUT_INVALID")
        expect_fault(binary, "terminal.close", dict(terminalId="term_" + "a" * 32), "TERMINAL_NOT_FOUND")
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
            member_id, member_pid = db.execute(
                "SELECT identity_id,pane_pid FROM bindings WHERE pane_id=?", (pane.stdout.strip(),)).fetchone()
        start = "ps-v1:" + " ".join(
            run(["/bin/ps", "-p", str(member_pid), "-o", "lstart="], override={"LC_ALL": "C", "TZ": "UTC"}).stdout.split())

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

        batch_query = dict(identityIds=[missing, member_id, offline_id, member_id])
        status, single = api(native, "terminal.list", dict(identityId=member_id))
        assert status == 0 and api(go, "terminal.list", dict(identityId=member_id)) == (0, single)
        entries = single["terminals"]
        assert len(entries) == 8 and {Path(entry["socket"]) for entry in entries} == set(endpoints), entries
        assert [(entry["createdMs"], entry["terminalId"]) for entry in entries] == sorted(
            (entry["createdMs"], entry["terminalId"]) for entry in entries)
        for entry in entries:
            assert not entry["busy"] and entry["shell"] == shell.name and "program" not in entry, entry
        for binary in (native, go):
            assert api(binary, "terminal.list", batch_query) == (0, dict(lists=[single]))

        for index, endpoint in enumerate(endpoints):
            terminal_id = endpoint.stem
            assert api((go, native)[index % 2], "terminal.close", dict(terminalId=terminal_id)) == (
                0, dict(terminalId=terminal_id, closed=True))
            assert not endpoint.exists(), endpoint
            for binary in (native, go):
                expect_fault(binary, "terminal.close", dict(terminalId=terminal_id), "TERMINAL_NOT_FOUND")

        def start_shell(binary, terminal_id, owner, ready):
            command = f"printf ready > {shlex.quote(str(ready))}; read line; eval \"$line\"; read hold"
            return subprocess.Popen(
                [binary, "__pty-serve", "--terminal-owner", owner, "--member-pid", str(member_pid),
                 "--member-start", start, "--created-ms", "42", "--terminal-directory", str(world / "work"),
                 str(world / "state" / "pty"), terminal_id, "80", "24",
                 "/bin/bash", "--noprofile", "--norc", "-i", "-c", command],
                env=env, cwd=world, stdout=subprocess.PIPE, stderr=subprocess.PIPE)

        def until(predicate):
            deadline = time.monotonic() + 6
            while not predicate():
                assert time.monotonic() < deadline
                time.sleep(0.02)

        for server, client in ((native, go), (go, native)):
            terminal_id = "term_" + uuid.uuid4().hex
            endpoint = world / "state" / "pty" / (terminal_id + ".sock")
            ready = world / (terminal_id + ".ready")
            proof = world / (terminal_id + ".proof")
            with start_shell(server, terminal_id, member_id, ready) as shell_server:
                try:
                    until(lambda: ready.is_file() and endpoint.is_socket())
                    assert shell_server.stdout.readline().startswith(b"ready ")
                    data = dict(identityId=member_id, terminalId=terminal_id,
                                command=f"printf exact > {shlex.quote(str(proof))}; /bin/sleep 30")
                    assert api(client, "terminal.run", data) == (
                        0, dict(identityId=member_id, terminalId=terminal_id, submitted=True))
                    until(lambda: proof.exists() and proof.read_text() == "exact")

                    def busy():
                        status, result = api(client, "terminal.list", dict(identityId=member_id))
                        assert status == 0, result
                        return any(item["terminalId"] == terminal_id and item["busy"] and item.get("program") == "sleep"
                                   for item in result["terminals"])

                    until(busy)
                    for binary in (native, go):
                        expect_fault(binary, "terminal.run",
                                     data | {"command": f"printf duplicate > {shlex.quote(str(proof))}"},
                                     "TERMINAL_BUSY")
                        expect_fault(binary, "terminal.close", dict(terminalId=terminal_id), "TERMINAL_BUSY")
                    assert proof.read_text() == "exact" and endpoint.is_socket()
                    assert api(client, "terminal.close", dict(terminalId=terminal_id, force=True)) == (
                        0, dict(terminalId=terminal_id, closed=True))
                    assert shell_server.wait(timeout=6) == 0, shell_server.stderr.read()
                    assert not endpoint.exists()
                    expect_fault(client, "terminal.run", data, "TERMINAL_NOT_FOUND")
                finally:
                    if shell_server.poll() is None:
                        shell_server.terminate()
                        shell_server.wait(timeout=6)

        def word(value):
            return struct.pack(">H", len(value)) + value

        def fake_peer(listener, outcome):
            peer, _ = listener.accept()
            with peer, peer.makefile("rb") as reader:
                def receive():
                    header = reader.read(5)
                    if not header:
                        return None, b""
                    tag, size = struct.unpack(">BI", header)
                    return tag, reader.read(size)

                def frame(tag, payload):
                    peer.sendall(struct.pack(">BI", tag, len(payload)) + payload)

                peer.settimeout(6)
                assert receive() == (1, b"\x00\x01")
                frame(0x81, b"\x00\x01\x00\x50\x00\x18")
                assert receive() == (0x2a, b"")
                frame(0xa5, b"\x00" if outcome == "TERMINAL_RUN_UNSUPPORTED" else b"\x20")
                if outcome != "TERMINAL_RUN_UNSUPPORTED":
                    expected = word(member_id.encode()) + struct.pack(">Q", member_pid) + word(start.encode()) + word(b"printf proof")
                    assert receive() == (0x30, expected)
                if outcome == "TERMINAL_STALE":
                    frame(0xa8, b"\x01")
                if outcome == "TERMINAL_ENDED":
                    frame(0xa8, b"\x03")
                if outcome != "TERMINAL_RUN_UNCONFIRMED":
                    assert receive() == (None, b""), "extra control frame"
            if outcome == "TERMINAL_RUN_UNCONFIRMED":
                listener.settimeout(0.3)
                try:
                    replay, _ = listener.accept()
                except unix_socket.timeout:
                    return
                replay.close()
                raise AssertionError("unconfirmed command reconnected")

        for binary in (native, go):
            for outcome in ("TERMINAL_RUN_UNSUPPORTED", "TERMINAL_STALE", "TERMINAL_ENDED", "TERMINAL_RUN_UNCONFIRMED"):
                terminal_id = "term_" + uuid.uuid4().hex
                path = world / "state" / "pty" / (terminal_id + ".sock")
                try:
                    with unix_socket.socket(unix_socket.AF_UNIX) as listener, ThreadPoolExecutor(max_workers=1) as worker:
                        listener.settimeout(6)
                        listener.bind(str(path))
                        path.chmod(0o600)
                        listener.listen()
                        fake = worker.submit(fake_peer, listener, outcome)
                        expect_fault(binary, "terminal.run",
                                     dict(identityId=member_id, terminalId=terminal_id, command="printf proof"), outcome)
                        fake.result(timeout=7)
                finally:
                    path.unlink(missing_ok=True)

        # Recreate one live terminal to pin the non-probing batch path below.
        endpoints.clear()
        remember(open_terminal(go))
        status, single = api(go, "terminal.list", dict(identityId=member_id))
        assert status == 0 and len(single["terminals"]) == 1, single

        # Revoking only the marker proves the batch does not consult the host.
        assert mux("set-option", "-pu", "-t", pane.stdout.strip(), "@tmt.agent").returncode == 0
        for binary in (native, go):
            expect_fault(binary, "terminal.list", dict(identityId=member_id), "TERMINAL_STREAM_UNAVAILABLE")
            assert api(binary, "terminal.list", batch_query) == (0, dict(lists=[single]))
    finally:
        mux("kill-server")
        assert mux("list-sessions").returncode != 0
        deadline = time.monotonic() + 6
        while any((world / "state" / "pty").glob("term_*.sock")):
            assert time.monotonic() < deadline, endpoints
            time.sleep(0.05)

print("paired native/Go terminal open, list, close, run and private cleanup passed")
