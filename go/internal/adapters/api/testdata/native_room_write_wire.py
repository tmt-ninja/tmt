"""Compare native room write and retire contracts on private databases."""
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile

binaries = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
assert len(binaries) == 2
room = "e54cfbe1-04c3-4f91-bdd8-97ac5564ba0d"
missing = "6e464fe6-a9bf-4911-8476-3a296898bd0d"
nil_uuid = "00000000-0000-0000-0000-000000000000"

with tempfile.TemporaryDirectory(prefix="tmt-room-write-") as temporary:
    worlds = []
    for index, binary in enumerate(binaries):
        base = Path(temporary).resolve() / str(index)
        for folder in ("state", "home", "mux", "xdg"):
            (base / folder).mkdir(parents=True, mode=0o700)
        env = dict(HOME=str(base / "home"), TMT_HOME=str(base / "state"),
                   XDG_CONFIG_HOME=str(base / "xdg"), TMUX_TMPDIR=str(base / "mux"),
                   PATH="/usr/bin:/bin", LANG="en_US.UTF-8", GOMAXPROCS="3")

        def run(args, raw=None):
            proc = subprocess.run([binary, *args], env=env, cwd=base, input=raw,
                                  capture_output=True, text=True, timeout=8)
            assert not proc.stderr, proc.stderr
            return proc.returncode, json.loads(proc.stdout)

        def call(operation, data, **origin):
            wire = dict(version=1, operation=operation, input=data, **origin)
            return run(["api"], json.dumps(wire))

        def cursor():
            with sqlite3.connect(base / "state" / "tmt.db") as db:
                return db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()[0]

        cases = []
        for operation, data in (
            ("rooms.write", dict(roomId=room, room=dict(name="Review", expectedRevision=0, memberIds=None))),
            ("rooms.write", dict(roomId=room, room=dict(name="Review", expectedRevision=0, memberIds=[nil_uuid]))),
            ("rooms.retire", dict(roomId=room, expectedRevision=0)),
        ):
            result = call(operation, data, originator="anonymous")
            assert result[0] == 1 and result[1]["error"]["code"] == "API_INPUT_INVALID", result
            cases.append(result)
        assert not (base / "state" / "tmt.db").exists()

        def write(revision, name="Review", members=None, **caller):
            return call("rooms.write", dict(roomId=room, room=dict(
                expectedRevision=revision, name=name, memberIds=members if members is not None else [],
            )), **caller)

        err = write(0, identity="Absent")
        assert err[0] == 1 and err[1]["error"]["code"] == "NAME_NOT_FOUND", err
        cases.append(err)
        status, body = write(0, originator="anonymous")
        assert status == 0 and body == dict(id=room, name="Review", revision=1, retired=False, memberIds=[]), body
        cases.append((status, body))
        before = cursor()
        for result, code in (
            (write(0, name="Stale", originator="anonymous"), "ROOM_REVISION_CONFLICT"),
            (write(1, members=[missing], originator="anonymous"), "ROOM_IDENTITY_INACTIVE"),
            (call("rooms.retire", dict(roomId=room, expectedRevision=2), originator="anonymous"), "ROOM_REVISION_CONFLICT"),
        ):
            assert result[0] == 1 and result[1]["error"]["code"] == code, result
            cases.append(result)
        assert cursor() == before
        assert write(1, originator="anonymous") == (0, body)
        assert cursor() == before

        retirement = dict(roomId=room, expectedRevision=1)
        result = call("rooms.retire", retirement, originator="anonymous")
        assert result == (0, dict(body, revision=2, retired=True)), result
        cases.append(result)
        before = cursor()
        assert call("rooms.retire", retirement, originator="anonymous") == result
        assert cursor() == before
        worlds.append(cases)
assert worlds[0] == worlds[1], worlds
print("paired room write and retirement replies and no-write boundaries passed")
