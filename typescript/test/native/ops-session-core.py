"""Public-Core fixture: remembered observation and a foreground refusal, no provider launch."""
import json
import os
import pathlib
import select
import subprocess
import sys
import termios

spec = json.loads(pathlib.Path(sys.argv[1]).read_text())
args = sys.argv[2:]
root = pathlib.Path(spec["root"])
proof = root / "handoff.json"


def leaked_pipes(pipes):
    leaked = []
    for name in os.listdir("/dev/fd"):
        try:
            fd = int(name)
            if fd < 3:
                continue
            stat = os.fstat(fd)
            if (stat.st_dev, stat.st_ino) in {tuple(item) for item in pipes}:
                leaked.append(fd)
        except OSError:
            pass
    return leaked


def modes(fd):
    value = termios.tcgetattr(fd)
    value[-1] = [v.hex() if isinstance(v, bytes) else v for v in value[-1]]
    return value


def member_evidence(value):
    rows = [row for row in value["identities"] if row["id"] == spec["recipient"]]
    if len(rows) != 1:
        raise ValueError("expected one session recipient in member listing")
    row = rows[0]
    row.update(driverSupport="full", location={"host": spec.get("host", "tmux"), "session": "work", "window": "agents"},
               resume={"driver": "codex", "session": "fixture-only", "staleAtMs": None})
    if "unbound" in spec:
        row["session"] = {**(row.get("session") or {}), "unbound": spec["unbound"]}
    return json.dumps(value).encode() + b"\n"


def frame(line):
    if not line.endswith(b"\n"):
        raise ValueError("missing or incomplete session frame")
    value = json.loads(line)
    if not isinstance(value, dict):
        raise ValueError("expected a session object")
    return value


def relay_session():
    # Core has no request IDs. The board sends one request at a time and
    # never opts into progress. Raw reads leave extra frames visible to select.
    with subprocess.Popen(spec["cli"] + args, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        requests, replies = sys.stdin.buffer.raw, child.stdout.raw
        while True:
            ready, _, _ = select.select([requests, replies], [], [])
            if replies in ready:
                if replies.read(1):
                    raise ValueError("unsolicited session reply")
                child.stdin.close()
                return child.wait() or 1
            line = requests.readline()
            if not line:
                break
            operation = frame(line)["operation"]
            if not isinstance(operation, str) or not operation:
                raise ValueError("missing session operation")
            child.stdin.write(line)
            child.stdin.flush()
            reply = replies.readline()
            if not reply:
                child.stdin.close()
                return child.wait() or 1
            value = frame(reply)
            if operation == "board.members":
                reply = member_evidence(value)
            sys.stdout.buffer.write(reply)
            sys.stdout.buffer.flush()
        child.stdin.close()
        if replies.read(1):
            raise ValueError("extra session reply")
        return child.wait()


if args and args[0] == "resume":
    with (root / "resume-calls.jsonl").open("a") as output:
        output.write(json.dumps(args) + "\n")
    if "--show" in args:
        assert args == ["resume", "--show", "--", spec["recipient"]]
        print(json.dumps({"identity": "worker", "launch": None}))
        sys.exit(0)
    assert not spec.get("unbound"), "an unbound Session action must remain copy-only"
    expected = ["resume"] + (["--move"] if spec["move"] else []) + ["--", spec["recipient"]]
    assert args == expected
    active = []
    for entry in (root / "active").iterdir():
        try:
            os.kill(int(entry.name), 0)
            active.append(int(entry.name))
        except ProcessLookupError:
            pass
    sessions = [json.loads(path.read_text()) for path in (root / "sessions").glob("*.json")]
    assert sessions, "the board must have opened a session before handoff"
    leaked = sorted({fd for session in sessions for fd in leaked_pipes(session["pipes"])})
    packet = {"argv": args, "pid": os.getpid(), "tty": [os.isatty(fd) for fd in (0, 1, 2)],
              "modes": modes(0), "foreground": os.tcgetpgrp(0) == os.getpgrp(),
              "activeReads": active, "sessionPids": [session["pid"] for session in sessions],
              "leakedSessionFds": leaked}
    proof.write_text(json.dumps(packet))
    print("FOREGROUND_SESSION_REFUSAL", flush=True)
    # A real Core refusal must retain its own exit; no provider is ever started.
    sys.exit(23)

assert not proof.exists(), "a Core read started after the foreground handoff"
active = root / "active" / str(os.getpid())
active.write_text("read")
try:
    if args[:2] == ["api", "--session"]:
        # Record the board's pipes, not the relay's pipes to Core.
        pipes = [[os.fstat(fd).st_dev, os.fstat(fd).st_ino] for fd in (0, 1)]
        marker = root / "sessions" / f"{os.getpid()}.json"
        staged = marker.with_suffix(".stage")
        staged.write_text(json.dumps({"pid": os.getpid(), "pipes": pipes}))
        staged.replace(marker)
        sys.exit(relay_session())
    result = subprocess.run(spec["cli"] + args, input=sys.stdin.buffer.read(),
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=15)
    if args and args[0] == "ls" and "--json" in args and result.returncode == 0:
        sys.stdout.buffer.write(member_evidence(json.loads(result.stdout)))
    else:
        sys.stdout.buffer.write(result.stdout)
    sys.stderr.buffer.write(result.stderr)
    sys.exit(result.returncode)
finally:
    active.unlink()
