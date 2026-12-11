"""Compare retirement hook order, paging, and replay on private databases."""
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile

binaries = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
assert len(binaries) == 2
missing = "7e16a9d0-513e-437d-913b-2bd861b2f7dc"

with tempfile.TemporaryDirectory(prefix="tmt-identity-hooks-") as temporary:
    worlds = []
    for index, binary in enumerate(binaries):
        base = Path(temporary).resolve() / str(index)
        for folder in ("state", "home", "mux", "xdg"):
            (base / folder).mkdir(parents=True, mode=0o700)
        env = dict(HOME=str(base / "home"), TMT_HOME=str(base / "state"),
                   XDG_CONFIG_HOME=str(base / "xdg"), TMUX_TMPDIR=str(base / "mux"),
                   PATH="/usr/bin:/bin", LANG="en_US.UTF-8", GOMAXPROCS="3")
        cases = []

        def run(args, raw=None):
            proc = subprocess.run([binary, *args], env=env, cwd=base, input=raw,
                                  capture_output=True, text=True, timeout=8)
            assert not proc.stderr, proc.stderr
            return proc.returncode, json.loads(proc.stdout)

        def api(operation, body, code=None):
            payload = json.dumps(dict(version=1, operation=operation, input=body))
            status, result = run(["api"], payload)
            if code:
                assert status == 1 and result["error"]["code"] == code, result
            else:
                assert status == 0, result
            cases.append(result)
            return result

        def hook(ref, consumer="ops-cron", member=missing):
            return dict(consumer=consumer, identityId=member, reference=ref)

        for bad in (hook("a b"), hook("good", "Ops"), hook("good", member=missing.replace("-4", "-3"))):
            api("identityHooks.register", bad, "API_INPUT_INVALID")
        api("identityHooks.pending", dict(consumer="ops-cron", limit=17), "API_INPUT_INVALID")
        db_path = base / "state" / "tmt.db"
        assert not db_path.exists()
        api("identityHooks.register", hook("missing"), "IDENTITY_NOT_FOUND")
        member = run(["identity", "create", "Hook Member", "--json"])[1]["identity"]["id"]

        def named(ref, consumer="ops-cron"):
            return hook(ref, consumer, member)

        def page(limit=16, consumer="ops-cron"):
            return api("identityHooks.pending", dict(consumer=consumer, limit=limit))

        def cursor():
            with sqlite3.connect(db_path) as db:
                return db.execute("SELECT value FROM change_cursor WHERE id=1").fetchone()[0]

        assert api("identityHooks.register", named("ref-00")) == dict(state="registered")
        before = cursor()
        assert api("identityHooks.register", named("ref-00")) == dict(state="registered")
        assert page() == dict(hooks=[], pending=0)
        api("identityHooks.ack", named("ref-00"), "HOOK_NOT_PENDING")
        assert before == cursor()

        assert api("identity.remove", dict(identityId=member, expectedName="Hook Member"))["outcome"] == "removed"
        for n in range(1, 17):
            assert api("identityHooks.register", named(f"ref-{n:02}")) == dict(state="pending")
        assert api("identityHooks.register", named("foreign", "other")) == dict(state="pending")
        assert api("identityHooks.attempt", named("ref-00")) == dict(recorded=True)
        before = cursor()
        partial = page(limit=1)
        assert partial["pending"] == 17
        assert [row["reference"] for row in partial["hooks"]] == ["ref-01"]
        full = page()
        assert [row["reference"] for row in full["hooks"]] == [f"ref-{n:02}" for n in range(1, 17)]
        api("identityHooks.ack", named("ref-00", "other"), "HOOK_NOT_FOUND")
        assert before == cursor()

        assert api("identityHooks.ack", named("ref-00")) == dict(acknowledged=True)
        before = cursor()
        assert api("identityHooks.attempt", named("ref-00")) == dict(recorded=False)
        assert api("identityHooks.ack", named("ref-00")) == dict(acknowledged=False)
        assert api("identityHooks.register", named("ref-00")) == dict(state="delivered")
        assert page()["pending"] == 16 and page(consumer="other")["pending"] == 1
        assert before == cursor()
        worlds.append([json.dumps(case, sort_keys=True).replace(member, "<member>") for case in cases])
assert worlds[0] == worlds[1], worlds
print("paired identity hook ordering, pagination, and stable replays passed")
