"""Compare conversation JSON and snapshot preservation on a private native-created DB."""
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import time
import uuid

native, go = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp")
host_mux = Path(os.environ.get("TMUX_TMPDIR", tmp)).resolve()
with tempfile.TemporaryDirectory(prefix="tmt-conversation-", dir=tmp) as temporary:
    root = Path(temporary)
    for folder in ("state", "home", "xdg", "mux"):
        (root / folder).mkdir(mode=0o700)
    assert (root / "mux").resolve() != host_mux
    env = dict(HOME=str(root / "home"), TMT_HOME=str(root / "state"),
               XDG_CONFIG_HOME=str(root / "xdg"), TMUX_TMPDIR=str(root / "mux"),
               PATH="/usr/bin:/bin", LANG="en_US.UTF-8", GOMAXPROCS="3")
    config = root / "state" / "config.json"
    config.write_text('{"user":{"name":"Viewer"}}')
    database = root / "state" / "tmt.db"

    def command(binary, args, body=None):
        done = subprocess.run([binary, *args], env=env, cwd=root, input=body, text=True,
                              capture_output=True, timeout=12)
        assert not done.stderr, (args, done.stderr)
        return done.returncode, json.loads(done.stdout)

    def cli(*args):
        status, result = command(native, [*args, "--json"])
        assert status == 0, (args, result)
        return result

    def api(binary, operation, data, sender=None):
        request = dict(version=1, operation=operation, input=data)
        if sender:
            request["identity"] = sender
        return command(binary, ["api"], json.dumps(request))

    def both(data, expected=None):
        want = api(native, "requests.list", data)
        got = api(go, "requests.list", data)
        assert want == got, (data, want, got)
        if expected is None:
            assert want[0] == 0, (data, want)
        else:
            assert want[0] != 0 and want[1]["error"]["code"] == expected, want
        return want[1]

    def dispatch(sender, receiver, text, **extras):
        status, accepted = api(native, "dispatch.create", dict(operationId=str(uuid.uuid4()),
                               recipientIds=[receiver], message=text, **extras), sender)
        assert status == 0, accepted
        return accepted["items"][0]["requestId"]

    status, user = api(native, "user.identity", {})
    assert status == 0, user
    viewer = user["identityId"]
    member = cli("identity", "create", "Member")["identity"]["id"]
    other = cli("identity", "create", "Other")["identity"]["id"]
    cli("room", "create", "Fixture")
    cli("room", "join", "Fixture", "--identity", "Member")
    with sqlite3.connect(database) as db:
        room, = db.execute("SELECT room_id FROM office_meeting_rooms").fetchone()

    query = dict(view="conversation", memberId=member)
    opening = both(query)
    assert opening["viewerId"] == viewer and opening["member"] == "active" and opening["items"] == []
    assert opening["changePosition"].startswith("c1-")
    viewer_request = dispatch(viewer, member, "viewer work", keepReply=True)
    incoming = dispatch(member, viewer, "member's request")
    dispatch(viewer, other, "another conversation")
    dispatch(viewer, member, "room request", room=dict(kind="direct", roomId=room))
    with sqlite3.connect(database) as db:
        now = int(time.time() * 1000)
        db.execute("UPDATE request_attempts SET prepared_at_ms=? WHERE request_id=?", (now - 2000, viewer_request))
        db.execute("UPDATE request_attempts SET prepared_at_ms=? WHERE request_id=?", (now - 1000, incoming))

    def snapshot():
        with sqlite3.connect(database) as db:
            return (db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone(),
                    db.execute("SELECT * FROM request_attempts ORDER BY request_id").fetchall())

    before = snapshot()
    page = both(dict(query, limit=1, since=opening["changePosition"]))
    assert page["changedSince"] == dict(count=2, more=False), page
    assert page["items"][0]["requestId"] == incoming and page["items"][0]["direction"] == "fromMember"
    next_page = both(dict(query, before=page["nextBefore"], limit=1, since=page["changePosition"]))
    mine = next_page["items"][0]
    assert mine["requestId"] == viewer_request and mine["direction"] == "toMember" and mine["keepReply"] == "pending"
    assert "roomId" not in mine and "recipientAcknowledged" not in mine and next_page["nextBefore"] is None
    assert next_page["changedSince"] == dict(count=0, more=False)
    assert snapshot() == before

    claim = cli("x", "show", viewer_request, "--incoming", "--identity", member)["exchange"]["reply"]["receipt"]
    cli("reply", viewer_request, "--receipt", claim, "--message", "first line\nsecond line")
    answered = both(dict(query, since=page["changePosition"]))
    assert answered["changedSince"] == dict(count=1, more=False), answered
    kept = next(item for item in answered["items"] if item["requestId"] == viewer_request)
    assert kept["keepReply"] == "kept" and kept["responsePreview"] == "first line"
    assert kept["previewTruncated"] and "response" not in kept["final"]
    assert both(dict(query, since="foreign"))["changedSince"] == "unknown"
    future = answered["changePosition"].split("-")
    future[2] = "fffffffffffff"
    assert both(dict(query, since="-".join(future)))["changedSince"] == "unknown"
    assert both(dict(query, memberId=other, since=page["changePosition"]))["changedSince"] == "unknown"
    assert both(dict(query, memberId=str(uuid.uuid4()), since=page["changePosition"]))["member"] == "unknown"
    both(dict(query, memberId=viewer), "API_INPUT_INVALID")
    both(dict(query, recipientId=viewer), "API_INPUT_INVALID")
    both(dict(query, since="bad token"), "API_INPUT_INVALID")

    with sqlite3.connect(database) as db:
        db.execute("DELETE FROM request_attempts WHERE request_id=?", (incoming,))
    assert both(dict(query, since=answered["changePosition"]))["changedSince"] == "unknown"
    with sqlite3.connect(database) as db:
        db.execute("UPDATE identities SET retired_at_ms=? WHERE id=?", (int(time.time() * 1000), member))
    retired = both(dict(query, since=page["changePosition"]))
    assert retired["member"] == "retired" and retired["items"] == [] and retired["changedSince"] == "unknown"
    config.write_text('{"user":{"name":"Nobody"}}')
    both(query, "API_UNAVAILABLE")
    print("Native and Go matched 14 conversation outcomes, including scope, keeps, cursors and no-write reads.")
