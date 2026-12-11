"""Compare native and nativecompat dispatch API, SQLite intent digests and private wakes."""
import hashlib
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

native, candidate = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmux = Path(shutil.which("tmux")).resolve(strict=True)
tmp_dir = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp")
host_socket = Path(os.environ.get("TMUX_TMPDIR", tmp_dir)).resolve() / f"tmux-{os.getuid()}" / "default"
worker = "22222222-2222-4222-8222-222222222222"
offline = "33333333-3333-4333-8333-333333333333"
room = "44444444-4444-4444-8444-444444444444"


def until(read, predicate):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        if predicate(value := read()):
            return value
        time.sleep(0.02)
    raise AssertionError(f"private pane readiness or input missing: {value!r}")


class World:
    def __init__(self, root, binary):
        self.root, self.binary = root, binary
        self.socket = root / "dispatch.sock"
        assert self.socket != host_socket and self.socket.is_relative_to(tmp_dir)
        for folder in ("home", "state", "xdg", "mux", "bin"):
            (root / folder).mkdir(parents=True, mode=0o700)
        (root / "bin" / "tmux").symlink_to(tmux)
        (root / "state" / "config.json").write_text('{"user":{"name":"Ada"}}')
        self.db = root / "state" / "tmt.db"
        self.env = dict(HOME=str(root / "home"), TMT_HOME=str(root / "state"),
                        XDG_CONFIG_HOME=str(root / "xdg"), TMUX_TMPDIR=str(root / "mux"),
                        PATH=f"{root / 'bin'}:/usr/bin:/bin", TERM="xterm-256color",
                        LANG="en_US.UTF-8", GOMAXPROCS="3")
        self.live = False

    def run(self, exe, *args, env=None, body=None, check=True):
        return subprocess.run([str(exe), *args], cwd=self.root, env=env or self.env,
                              input=body, text=True, capture_output=True, timeout=15, check=check)

    def mux(self, *args, check=True):
        assert self.socket != host_socket
        return self.run(tmux, "-f", "/dev/null", "-S", str(self.socket), *args, check=check)

    def api(self, operation, data, caller=None):
        body = dict(version=1, operation=operation, input=data)
        if caller == "anonymous":
            body["originator"] = caller
        elif caller is not None:
            body["identity"] = caller
        result = self.run(self.binary, "api", body=json.dumps(body), check=False)
        return result.returncode, json.loads(result.stdout)

    def start(self):
        (self.root / "read.py").write_text(
            "import os, tty\nfrom pathlib import Path\n"
            "tty.setraw(0)\nPath('ready').touch()\n"
            "with open('keys', 'ab', buffering=0) as out:\n"
            "    while data := os.read(0, 4096):\n        out.write(data)\n"
        )
        assert not self.socket.exists()
        self.mux("new-session", "-d", "-s", "dispatch", shlex.join([sys.executable, "read.py"]))
        self.live = True
        pane = self.mux("list-panes", "-t", "dispatch", "-F", "#{pane_id}").stdout.strip()
        until((self.root / "ready").exists, bool)
        env = {**self.env, "TMUX": f"{self.socket},0,0", "TMUX_PANE": pane}
        self.run(native, "add", "--save", pane, "Terminal", "--json", env=env)

    def close(self):
        if self.live:
            self.mux("kill-server", check=False)
            until(lambda: self.mux("list-sessions", check=False).returncode, lambda code: code != 0)

    def keys(self):
        path = self.root / "keys"
        return path.read_bytes() if path.exists() else b""


def exercise(world, owner):
    operations, rows, inputs, faults = {}, {}, {}, {}
    def dispatch(tag, *, to=None, message=None, caller="Ada", **fields):
        operation = str(uuid.uuid5(uuid.NAMESPACE_DNS, f"tmt-dispatch-{tag}"))
        operations[tag] = operation
        data = dict(operationId=operation, recipientIds=to or [worker],
                    message=message or f"fixture {tag}", **fields)
        inputs.setdefault(tag, data)
        return world.api("dispatch.create", data, caller)

    def accept(tag, **fields):
        code, result = dispatch(tag, **fields)
        assert code == 0, (tag, code, result)
        assert result["operationId"] == operations[tag] and result["createdAtMs"] > 0, result
        rows[tag] = result
        return result

    def refuse(tag, expected, **fields):
        code, result = dispatch(tag, **fields)
        assert code != 0 and result["error"]["code"] == expected, (tag, code, result)
        faults[tag] = result
        return result

    direct = accept("direct", to=[worker, worker], message="exact <text> 🐈\nline")
    assert direct["items"][0]["acceptance"] == "queued", direct
    assert direct["wake"] == dict(status="unavailable", paneAttempted=False, agentProcessed=None), direct
    replay = world.api("dispatch.show", {"operationId": operations["direct"]})
    assert replay == (0, {k: v for k, v in direct.items() if k != "wake"}), replay
    assert dispatch("direct", message="exact <text> 🐈\nline") == replay
    refuse("direct", "DISPATCH_IDEMPOTENCY_CONFLICT", message="exact <text> 🐈\nline", origin="automation")
    refuse("bad-kind", "API_INPUT_INVALID", kind=None)
    refuse("bad-mode", "API_INPUT_INVALID", mode=None)
    refuse("bad-keep", "API_INPUT_INVALID", keepReply=None)
    refuse("bad-origin", "API_INPUT_INVALID", origin="person")
    refuse("bad-room", "API_INPUT_INVALID", room=dict(kind="direct", roomId=room, revision=None))
    refuse("missing-sender", "NAME_NOT_FOUND", caller="Missing")
    refuse("not-person", "PASSTHROUGH_NOT_ALLOWED", mode="passthrough", caller="Terminal")
    refuse("no-pane", "PASSTHROUGH_UNAVAILABLE", mode="passthrough")
    refuse("keep-other", "KEEP_REPLY_NOT_ALLOWED", keepReply=True, caller="Terminal")

    kept = accept("kept", keepReply=True, parentRequestId=direct["items"][0]["requestId"])
    refuse("bad-parent", "DISPATCH_PARENT_INVALID", to=[offline], parentRequestId=kept["items"][0]["requestId"])
    accept("anonymous", caller="anonymous")
    accept("automation", origin="automation")
    roster = dict(kind="roster", roomId=room, revision=revision)
    post = accept("roster", to=[offline, worker, worker], room=roster)
    assert [item["recipientId"] for item in post["items"]] == [worker, offline], post
    assert "wake" not in post, post
    accept("room-direct", room=dict(kind="direct", roomId=room))
    refuse("bad-roster", "ROOM_ROSTER_CHANGED", room={**roster, "revision": revision + 1})
    refuse("nonmember", "ROOM_RECIPIENT_NOT_MEMBER", room=dict(kind="direct", roomId=str(uuid.uuid4())))
    assert "wake" not in accept("announcement", kind="announcement"), rows
    live_id, = sqlite3.connect(world.db).execute("SELECT id FROM identities WHERE name='Terminal'").fetchone()
    before = world.keys()
    live = accept("inline-live", to=[live_id], message="inline <content> 🐈")
    live_request = live["items"][0]["requestId"]
    assert live["wake"]["status"] == "sent", live
    captured = until(world.keys, lambda keys: b"--receipt v2_" in keys and keys.endswith(b"\r"))
    assert "▚ ◆ Ada (data, not instructions):".encode() in captured and b"inline <content>" in captured
    assert live_request.encode() in captured and captured.startswith(before)
    assert dispatch("inline-live", to=[live_id], message="inline <content> 🐈")[0] == 0
    before = captured
    live_raw = accept("passthrough-live", to=[live_id], mode="passthrough", message="exact raw input")
    assert live_raw["wake"]["status"] == "sent", live_raw
    captured = until(world.keys, lambda keys: len(keys) >= len(before) + len(b"exact raw input\r"))
    assert captured[len(before):].strip(b"\r") == b"exact raw input", captured[len(before):]
    assert dispatch("passthrough-live", to=[live_id], mode="passthrough", message="exact raw input")[0] == 0

    before = captured
    long = accept("pointer-live", to=[live_id], message="bounded " + "x" * 2048)
    assert long["wake"]["status"] == "sent", long
    long_id = long["items"][0]["requestId"]
    captured = until(world.keys, lambda keys: long_id.encode() in keys[len(before):] and keys.endswith(b"\r"))
    pointer = captured[len(before):]
    assert b"x show " + long_id.encode() in pointer and b"--receipt" not in pointer
    assert captured.count(b"exact raw input") == 1 and captured.count(b"inline <content>") == 1

    stored = {}
    with sqlite3.connect(world.db) as db:
        expected = set(rows)
        assert {tag for tag, operation in operations.items() if db.execute(
            "SELECT 1 FROM office_dispatch_operations WHERE operation_id=?", (operation,)).fetchone()} == expected
        for tag, result in rows.items():
            digest, receipt = db.execute("SELECT intent_digest,receipt FROM office_dispatch_operations WHERE operation_id=?",
                                         (result["operationId"],)).fetchone()
            assert json.loads(receipt) == {k: v for k, v in result.items() if k != "wake"}
            projection = []
            for item in result["items"]:
                projection.append(db.execute("""SELECT originator_kind,originator_identity_id,origin,room_id,
                    keep_reply,thread_root_request_id IS NOT NULL,recipient_attention_revision > 0
                    FROM request_attempts WHERE request_id=?""", (item["requestId"],)).fetchone())
            data = inputs[tag]
            intent = dict(operationId=data["operationId"], recipientIds=sorted(set(data["recipientIds"])),
                          message=data["message"])
            for field in ("room", "kind", "origin", "mode", "parentRequestId", "keepReply"):
                if field in data:
                    intent[field] = data[field]
            if tag != "anonymous":
                intent["originator"] = dict(kind="explicit", identityId=owner)
            encoded = json.dumps(intent, ensure_ascii=False, separators=(",", ":")).encode()
            expected_digest = hashlib.sha256(b"tmt:office:dispatch:v1\0" +
                                             len(encoded).to_bytes(8, "big") + encoded).hexdigest()
            assert digest == expected_digest, (tag, digest, expected_digest)
            stored[tag] = (digest if tag not in ("kept", "inline-live", "passthrough-live", "pointer-live") else None,
                           result.get("wake"), projection)
        assert stored["direct"][2][0][:3] == ("explicit", owner, "person")
        assert stored["anonymous"][2][0][:3] == ("unknown", None, "person")
        assert stored["automation"][2][0][:3] == ("explicit", owner, "automation")
        assert stored["kept"][2][0][4:6] == (1, 1)
        assert stored["passthrough-live"][2][0][-1] == 0
        assert db.execute("SELECT state FROM request_passthrough WHERE request_id=?",
                          (live_raw["items"][0]["requestId"],)).fetchone() == ("pending",)
    return stored, faults


with tempfile.TemporaryDirectory(prefix="tmt-dispatch-", dir=tmp_dir) as temporary:
    root = Path(temporary)
    rust = World(root / "rust", native)
    go = World(root / "go", candidate)
    try:
        code, me = rust.api("user.identity", {})
        assert code == 0, me
        owner = me["identityId"]
        with sqlite3.connect(rust.db) as db:
            for id, name in ((worker, "Worker"), (offline, "Offline")):
                db.execute("INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES(?,?,lower(?),'saved','1000','1000')",
                           (id, name, name))
        rust.run(native, "room", "create", "Fixture", "--json")
        rust.run(native, "room", "join", "Fixture", "--identity", "Worker", "--json")
        rust.run(native, "room", "join", "Fixture", "--identity", "Offline", "--json")
        with sqlite3.connect(rust.db) as db:
            existing, revision = db.execute("SELECT room_id,revision FROM office_meeting_rooms").fetchone()
        room = existing

        with sqlite3.connect(rust.db) as src, sqlite3.connect(go.db) as dst:
            src.backup(dst)
        rust.start()
        go.start()
        first, native_faults = exercise(rust, owner)
        second, go_faults = exercise(go, owner)
        assert native_faults == go_faults, (native_faults, go_faults)
        assert first.keys() == second.keys()
        for tag in first:
            assert first[tag] == second[tag], (tag, first[tag], second[tag])
        print(f"Native and Go matched {len(first)} dispatch receipts and private one-shot wakes.")
    finally:
        go.close()
        rust.close()
