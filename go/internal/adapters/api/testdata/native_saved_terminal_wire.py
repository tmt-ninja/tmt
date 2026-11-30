"""Compare saved terminal API operations and resulting rows on private databases."""
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp").resolve()
terminal_id = "11111111-1111-4111-8111-111111111111"
run_id = "22222222-2222-4222-8222-222222222222"
room_id = "33333333-3333-4333-8333-333333333333"
member_id = "44444444-4444-4444-8444-444444444444"
missing_id = "55555555-5555-4555-8555-555555555555"


def compare(binary, world):
    for directory in ("home", "state", "mux", "xdg"):
        (world / directory).mkdir(mode=0o700, parents=True)
    assert (world / "mux").resolve() != Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve()
    env = dict(HOME=str(world / "home"), TMT_HOME=str(world / "state"),
               XDG_CONFIG_HOME=str(world / "xdg"), TMUX_TMPDIR=str(world / "mux"),
               PATH="/usr/bin:/bin", LANG="en_US.UTF-8", GOMAXPROCS="3")
    db_path = world / "state" / "tmt.db"
    outcomes = []

    def api(runtime, operation, data):
        request = json.dumps(dict(version=1, operation=operation, input=data))
        result = subprocess.run([runtime, "api"], input=request, env=env, cwd=world,
                                text=True, capture_output=True, timeout=12)
        assert not result.stderr, result.stderr
        return result.returncode, json.loads(result.stdout)

    def move(placement, expected=1, target=terminal_id, code=None):
        status, body = api(binary, "terminal.saved.move",
                           dict(terminalId=target, expectedRevision=expected, placement=placement))
        if code is None:
            assert status == 0, body
        else:
            assert status == 1 and body["error"]["code"] == code, body
        outcomes.append((status, body))
        return body

    def snapshot():
        with sqlite3.connect(db_path) as db:
            row, = db.execute("SELECT * FROM saved_terminals WHERE terminal_id=?", (terminal_id,)).fetchall()
            cursor, = db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()
            return row, cursor

    local = dict(kind="local")
    room = dict(kind="room", roomId=room_id)
    member = dict(kind="member", identityId=member_id, roomId=room_id)
    for invalid in (None, dict(kind="room", roomId=room_id, identityId=None),
                    dict(kind="member", identityId=member_id, roomId=None, extra=True)):
        move(invalid, code="API_INPUT_INVALID")
    move(dict(kind="room", roomId="AA111111-1111-4111-8111-111111111111"), code="API_INPUT_INVALID")
    move(local, expected=0, code="API_INPUT_INVALID")
    move(local, expected=(1 << 53), code="API_INPUT_INVALID")
    assert not db_path.exists()

    assert api(native, "terminal.saved.list", {}) == (0, dict(terminals=[]))
    with sqlite3.connect(db_path) as db:
        db.execute("INSERT INTO identities (id,name,canonical_name,created_at,updated_at,lifetime) VALUES (?,'Member','member','1','1','saved')",
                   (member_id,))
        db.execute("INSERT INTO office_meeting_rooms (room_id,name,revision) VALUES (?,'Room',1)", (room_id,))
        db.execute("INSERT INTO office_meeting_members (room_id,identity_id) VALUES (?,?)", (room_id, member_id))
        db.execute("""INSERT INTO saved_terminals
                   (terminal_id,last_run_id,command,cwd,started_ms,ended_ms,exit_code,stdout,stderr)
                   VALUES (?,?,'echo fixture','/private/fixture',10,20,7,?,?)""",
                   (terminal_id, run_id, bytes((0xff, 0, 0x61)), bytes((0x80, 10))))
    initial, before = snapshot()
    move(local, target=missing_id, code="TERMINAL_SAVED_NOT_FOUND")
    move(dict(kind="room", roomId=missing_id), expected=2, code="TERMINAL_SAVED_REVISION_CONFLICT")
    move(dict(kind="room", roomId=missing_id), code="TERMINAL_SAVED_PARENT_UNAVAILABLE")
    move(dict(kind="member", identityId=member_id), code="TERMINAL_SAVED_PARENT_UNAVAILABLE")
    assert move(local)["revision"] == 1
    assert move(dict(kind="local", roomId=None, extra=7))["revision"] == 1
    assert snapshot() == (initial, before)

    assert move(room)["revision"] == 2
    assert move(member, expected=2)["revision"] == 3
    assert move(member, expected=3)["revision"] == 3
    assert move(local, expected=3)["revision"] == 4
    final, after = snapshot()
    assert after == before + 3
    assert final[:1] + final[2:] == initial[:1] + initial[2:], (initial, final)
    assert final[1] == 4
    return outcomes, final, after


with tempfile.TemporaryDirectory(prefix="tmt-saved-", dir=tmp) as temp:
    root = Path(temp)
    assert compare(native, root / "native") == compare(go, root / "go")
print("paired saved-terminal move, revisions, raw rows and change cursors passed")
