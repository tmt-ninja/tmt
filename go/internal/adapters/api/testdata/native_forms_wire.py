"""Pair forms and the unchanged Ops board using private roots and fake terminal input."""
import json
import os
import re
from pathlib import Path
import shlex
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time

native, go, ops = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
tmux_binary = Path(shutil.which("tmux")).resolve(strict=True)
private_tmp = Path("/private/tmp" if Path("/private/tmp").is_dir() else "/tmp")
host_default = Path(os.environ.get("TMUX_TMPDIR", private_tmp)).resolve() / f"tmux-{os.getuid()}" / "default"
plan_id = "11111111-1111-4111-8111-111111111111"
permission_id = "22222222-2222-4222-8222-222222222222"
unknown_version_id = "33333333-3333-4333-8333-333333333333"
expired_id = "44444444-4444-4444-8444-444444444444"
unknown_id = "55555555-5555-4555-8555-555555555555"
question_id = "66666666-6666-4666-8666-666666666666"

fake = """
import os, sqlite3, subprocess, tty
from pathlib import Path

with Path("bind.json").open("w") as result:
    admitted = subprocess.run(
        [os.environ["FORM_NATIVE"], "add", "--save", os.environ["TMUX_PANE"], "worker", "--json"],
        stdout=result, stderr=subprocess.STDOUT, timeout=8,
    )
if admitted.returncode != 0:
    raise SystemExit(admitted.returncode)
tty.setraw(0)
Path("ready").touch()
while True:
    data = os.read(0, 1024)
    if not data:
        break
    with sqlite3.connect("state/tmt.db", timeout=2) as db:
        (sent,) = db.execute("SELECT sent_ms FROM provider_forms WHERE form_id=?", (Path("selected").read_text(),)).fetchone()
        if sent is None:
            raise RuntimeError("the answer reached the pane before the sent mark")
        if not Path("keep-open").exists():
            db.execute("UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','working')")
    with Path("keys").open("a") as stream:
        print(data.hex(), type(sent).__name__, file=stream, flush=True)
"""

def until(action, predicate, seconds=10):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        value = action()
        if predicate(value):
            return value
        time.sleep(0.05)
    raise AssertionError(f"fixture readiness or frame was absent: {value!r}")


class World:
    def __init__(self, root, binary):
        self.root = root
        for entry in ("home", "xdg", "cache", "tmp", "bin", "state"):
            (root / entry).mkdir(parents=True, mode=0o700)
        self.socket = root / "private.sock"
        assert self.socket != host_default and not self.socket.exists()
        assert self.socket.parent.is_relative_to(private_tmp)
        self.path = root / "state" / "tmt.db"
        for name, source in (("tmt", binary), ("tmt-ops", ops), ("tmux", tmux_binary)):
            (root / "bin" / name).symlink_to(source)
        self.env = {
            "HOME": str(root / "home"), "TMT_HOME": str(root / "state"),
            "XDG_CONFIG_HOME": str(root / "xdg"), "XDG_CACHE_HOME": str(root / "cache"),
            "TMUX_TMPDIR": str(root / "tmp"), "TERM": "xterm-256color", "LANG": "en_US.UTF-8",
            "PATH": f"{root / 'bin'}:/usr/bin:/bin", "GOMAXPROCS": "3",
            "FORM_NATIVE": str(native),
        }
        self.started = False

    def run(self, *args, body=None, check=True):
        return subprocess.run(args, env=self.env, cwd=self.root, input=body,
                              text=True, capture_output=True, check=check, timeout=12)

    def mux(self, *args, check=True):
        assert self.socket != host_default
        return self.run(str(tmux_binary), "-f", "/dev/null", "-S", str(self.socket), *args, check=check)

    def start(self, *args):
        result = self.mux("new-session", "-d", "-P", "-F", "#{pane_id}", *args)
        self.started = True
        return result.stdout.strip()

    def close(self):
        if self.started:
            self.mux("kill-server", check=False)
            until(lambda: self.mux("list-sessions", check=False).returncode, lambda code: code != 0)

    def api(self, operation, data):
        lived = self.run("tmt", "api", body=json.dumps(dict(version=1, operation=operation, input=data)), check=False)
        return lived.returncode, json.loads(lived.stdout)


def forms(world):
    (world.root / "fake.py").write_text(fake)
    world.start("-s", "worker", shlex.join([sys.executable, "fake.py"]))
    try:
        until((world.root / "ready").exists, bool)
    except AssertionError as error:
        raise AssertionError((world.root / "bind.json").read_text()) from error
    with sqlite3.connect(world.path) as db:
        binding_id, identity, pid = db.execute("SELECT id,identity_id,pane_pid FROM bindings").fetchone()
        state = json.dumps(dict(activity=dict(session="fixture", pid=pid, start="fake-process",
                                               state="waiting", turn=None, sinceMs=100, lastActivityMs=100)))
        db.execute("""UPDATE bindings SET runtime_state='running',runtime_pid=?,runtime_start_identity='fake-process',
                      observed_provider_session_id='fixture' WHERE id=?""", (pid, binding_id))
        db.execute("""INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
                      runtime_mode,provider_session_id,driver_state_version,driver_state)
                      VALUES(?,'claude','claude','default','fixture',3,?)""", (identity, state))
        for form, kind, version, opened in (
            (unknown_version_id, "planApproval", "2.1.326", 102),
            (permission_id, "permission", "2.1.325", 101),
            (plan_id, "planApproval", "2.1.325", 101),
            (expired_id, "planApproval", "2.1.325", 99),
            (question_id, "question", "2.1.325", 103),
        ):
            document = dict(kind=kind, toolUseId="hidden", truncated=False)
            if kind == "planApproval":
                document["plan"] = "fake reviewed plan"
            elif kind == "permission":
                document["tool"] = dict(name="fixture", summary="fake permission")
            else:
                document["questions"] = [dict(text="Pick one", header="Choice", choice="single",
                                              options=[dict(label="One", description="First")], freeText=True)]
            db.execute("""INSERT INTO provider_forms(form_id,binding_id,identity_id,provider_session,
                          kind,opened_ms,document,provider_version) VALUES(?,?,?,'fixture',?,?,?,?)""",
                       (form, binding_id, identity, kind, opened, json.dumps(document), version))

    def answer(form, value=None):
        return world.api("forms.answer", dict(formId=form, answer=value if value is not None else {"decision": "deny"}))

    def fault(result, code):
        assert result[0] == 1 and result[1]["error"]["code"] == code, result
        return result

    scoped = world.api("forms.list", {"identityId": identity})
    assert scoped[0] == 0, scoped
    rows = scoped[1]["forms"]
    assert [row["formId"] for row in rows] == [plan_id, permission_id, unknown_version_id, question_id], rows
    assert [row["answerIn"] for row in rows] == ["client", "terminal", "terminal", "client"], rows
    assert all("toolUseId" not in row for row in rows)
    for row in rows:
        row["identityId"] = "fixture"
    results = [scoped, fault(world.api("forms.list", {"identityId": unknown_id}), "NAME_NOT_FOUND"),
               fault(world.api("forms.list", {"extra": 0}), "API_INPUT_INVALID"),
               fault(answer(unknown_id), "FORM_NOT_FOUND"), fault(answer(expired_id), "FORM_CLOSED"),
               fault(answer(permission_id), "FORM_DELIVERY_UNSUPPORTED"),
               fault(answer(unknown_version_id), "FORM_DELIVERY_UNSUPPORTED"),
               fault(answer(plan_id, {"choices": [[0]]}), "FORM_ANSWER_INVALID"),
               fault(answer(question_id, {"choices": [[None]]}), "API_INPUT_INVALID")]
    assert not (world.root / "keys").exists()
    (world.root / "selected").write_text(plan_id)
    delivered = answer(plan_id)
    assert delivered == (0, {"formId": plan_id, "delivered": True}), delivered
    results.extend([delivered, fault(answer(plan_id), "FORM_CLOSED")])
    assert world.api("forms.list", {}) == (0, {"forms": []})
    (world.root / "keep-open").touch()
    with sqlite3.connect(world.path) as db:
        db.execute("UPDATE identity_session_preferences SET driver_state=?", (state,))
        db.execute("UPDATE provider_forms SET provider_version='2.1.325' WHERE form_id=?", (unknown_version_id,))
    (world.root / "selected").write_text(unknown_version_id)
    results.append(fault(answer(unknown_version_id), "FORM_DELIVERY_UNCERTAIN"))
    results.append(fault(answer(unknown_version_id), "FORM_ANSWER_SENT"))
    assert (world.root / "keys").read_text().splitlines() == ["1b int", "1b int"]
    with sqlite3.connect(world.path) as db:
        assert db.execute("SELECT COUNT(*) FROM provider_forms WHERE sent_ms IS NOT NULL").fetchone() == (2,)
    return results


def board(world, scoped):
    (world.root / "state" / "config.json").write_text('{"user":{"name":"Fixture person"}}')
    for args in (("identity", "create", "worker"), ("room", "create", "squad-parity"),
                 ("room", "join", "squad-parity", "--identity", "worker")):
        world.run("tmt", *args, "--json")
    command = "tmt ops ui" + (" --squad parity" if scoped else "")
    command += '; result=$?; printf "\\nEXIT=%s\\n" "$result"; exec /bin/sleep 30'
    pane = world.start("-x", "140", "-y", "40", "-s", "board", "/bin/sh", "-c", command)
    screen = lambda: world.mux("capture-pane", "-p", "-t", pane).stdout
    until(screen, lambda text: "0 todo" in text and ("worker" in text or not scoped))
    tabs = dict((label, key) for key, label in
                re.findall(r"\b([1-9])\s+(Digest|Orchestration)\b", screen()))
    world.mux("send-keys", "-t", pane, tabs["Digest"])
    until(screen, lambda text: "Exchanges" in text and "AGENT" in text)
    world.mux("send-keys", "-t", pane, tabs["Orchestration"])
    until(screen, lambda text: "Who may message whom" in text and "Recorded decisions" in text)
    world.mux("send-keys", "-t", pane, "q")
    until(screen, lambda text: "EXIT=0" in text)


with tempfile.TemporaryDirectory(prefix="g1forms.", dir=private_tmp) as directory:
    base = Path(directory)
    results = []
    for label, binary in (("rust", native), ("go", go)):
        world = World(base / label, binary)
        try:
            results.append(forms(world))
        finally:
            world.close()
        for scoped in (True, False):
            world = World(base / f"{label}-{scoped}", binary)
            try:
                board(world, scoped)
            finally:
                world.close()
            print(f"{label} {'scoped' if scoped else 'unscoped'} Ops board exited cleanly", flush=True)
    assert results[0] == results[1], results
    print(f"{len(results[0])} paired form outcomes, exact first-key sent mark and no replay", flush=True)
