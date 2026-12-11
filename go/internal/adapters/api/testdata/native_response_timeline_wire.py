"""Compare native and Go capture timeline bodies, coverage and acknowledgment evidence."""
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
with tempfile.TemporaryDirectory(prefix="tmt-timeline-", dir=tmp) as temporary:
    root = Path(temporary)
    for folder in ("state", "home", "xdg", "mux"):
        (root / folder).mkdir(mode=0o700)
    assert (root / "mux").resolve() != host_mux
    env = dict(HOME=str(root / "home"), TMT_HOME=str(root / "state"),
               XDG_CONFIG_HOME=str(root / "xdg"), TMUX_TMPDIR=str(root / "mux"),
               PATH="/usr/bin:/bin", LANG="en_US.UTF-8", GOMAXPROCS="3")

    def run(binary, args, payload=None):
        done = subprocess.run([binary, *args], env=env, cwd=root, input=payload, text=True,
                              capture_output=True, timeout=12)
        assert not done.stderr, (args, done.stderr)
        return done.returncode, json.loads(done.stdout)

    def identity(name):
        status, body = run(native, ["identity", "create", name, "--json"])
        assert status == 0, body
        return body["identity"]["id"]

    def api(binary, operation, data, caller=None):
        wire = dict(version=1, operation=operation, input=data)
        if caller:
            wire["identity"] = caller
        return run(binary, ["api"], json.dumps(wire))

    worker = identity("Viewer")
    sender = identity("Sender")
    query = dict(identityId=worker)

    def dispatch(text):
        status, body = api(native, "dispatch.create",
                          dict(operationId=str(uuid.uuid4()), recipientIds=[worker], message=text), sender)
        assert status == 0, body
        return body["items"][0]["requestId"]

    long = "x" * 16382 + "🐈tail"
    original = dispatch(long)
    other = dispatch("will have a final")
    ack_requests = sorted([original, other, *(dispatch("ack fixture") for _ in range(49))])
    missing = "req_" + str(uuid.uuid4())
    database = root / "state" / "tmt.db"
    now = int(time.time() * 1000)
    with sqlite3.connect(database) as db:
        attempt, = db.execute("SELECT attempt_id FROM request_attempts WHERE request_id=?", (other,)).fetchone()
        db.execute("""INSERT INTO request_responses
            (request_id,attempt_id,route_kind,route_recipient_identity_id,body,body_bytes,submitted_at_ms,response_expires_at_ms)
            VALUES(?,?,'inbox',?,'reply',5,?,?)""", (other, attempt, worker, now, now + 60000))
        retained = db.execute("""INSERT INTO recent_responses
            (identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes)
            VALUES(?,'captured',?,'pi',0,'session',?,8)""", (worker, now, now + 60000)).lastrowid
        expired = db.execute("""INSERT INTO recent_responses
            (identity_id,text,ended_ms,provider,truncated,expires_ms,original_bytes)
            VALUES(?,'old',?,'pi',0,?,3)""", (worker, now - 2000, now - 1000)).lastrowid

        def entry(kind, **fields):
            values = dict(identity_id=worker, kind=kind, created_ms=now, **fields)
            columns = ",".join(values)
            bind = ",".join("?" for _ in values)
            return db.execute(f"INSERT INTO capture_entries({columns}) VALUES({bind})",
                              tuple(values.values())).lastrowid

        older = entry("input", request_id=original)
        entry("input", request_id=other, source="result", delivery="uncertain")
        entry("input", request_id=missing)
        entry("reply", request_id=other)
        final = entry("final", response_sequence=retained)
        entry("final", response_sequence=expired)
        latest = entry("failure", failure="worker_error")
        entry("input", request_id=other, source="timeout", delivery="pending")
        db.execute("INSERT INTO capture_entries(identity_id,kind,failure,created_ms) VALUES(?,'failure','budget_timeout',?)",
                   (worker, now - 7 * 86400000 - 1000))
        db.executemany("INSERT INTO capture_acknowledgements VALUES(?,?,?,1)",
                       [(final, request, sender) for request in [*ack_requests, missing]])
        db.execute("""INSERT INTO identity_session_preferences
            (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
            VALUES(?,'pi','pi','default','session')""", (worker,))

    def both(data, error=None):
        want = api(native, "responses.timeline", data)
        got = api(go, "responses.timeline", data)
        assert want == got, (data, str(want)[:750], str(got)[:750])
        if error:
            assert want[0] == 1 and want[1]["error"]["code"] == error, want
        else:
            assert want[0] == 0, want
        return want[1]

    with sqlite3.connect(database) as db:
        before, = db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()
    page = both(dict(query, limit=3))
    assert [row["kind"] for row in page["entries"]] == ["final", "final", "failure"]
    assert page["entries"][-1] == dict(entryId=f"ce_{latest}", kind="failure",
                                      failure=dict(code="worker_error", nextStep="See the agent's pane."))
    assert page["entries"][1]["availability"] == "unavailable"
    assert page["nextBefore"] == f"ce_{final}" and page["capture"] == dict(enabled=True)
    assert page["coverage"] == dict(olderDropped=True)
    assert page["responses"][0]["text"] == "captured" and page["responses"][0]["responseId"] == f"rsp_{retained}"
    anchors = page["entries"][0]
    assert anchors["acknowledgementsTruncated"]
    assert [key["requestId"] for key in anchors["acknowledgements"]] == ack_requests[:50]
    earlier = both(dict(query, before=page["nextBefore"]))
    assert "nextBefore" not in earlier and earlier["responses"] == []
    prompt, result, absent, reply = earlier["entries"]
    assert prompt["entryId"] == f"ce_{older}" and prompt["text"] == "x" * 16382
    assert prompt["originalBytes"] == len(long.encode()) and prompt["truncated"]
    assert prompt["sender"] == dict(identityId=sender, name="Sender")
    assert result["sender"] == dict(identityId=worker, name="Viewer") and result["text"] == "reply"
    assert result["delivery"] == "uncertain"
    assert absent["availability"] == "unavailable" and absent["sender"] == {}
    assert reply["text"] == "reply" and reply["acknowledgements"] == []
    both(dict(query, before=None), "API_INPUT_INVALID")
    both(dict(query, before="rsp_1"), "API_INPUT_INVALID")
    both(dict(query, before="ce_01"), "API_INPUT_INVALID")
    both(dict(query, limit=None), "API_INPUT_INVALID")
    assert both(dict(identityId=str(uuid.uuid4())))["entries"] == []
    with sqlite3.connect(database) as db:
        after, = db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()
    assert after == before
    print("Native and Go matched seven timeline outcomes, including bodies, sequence order and read-only acknowledgment keys.")
