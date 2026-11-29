"""Compare the hidden auxiliary PTY supervisor against the native executable."""

import os
from pathlib import Path
import select
import socket
import struct
import subprocess
import sys
import tempfile
import time


TERMINAL = "term_3100477f93aa4621ba06dc93221d0246"
OWNER = b"c6fe6ab1-dd9a-4f4c-8910-f8a03277413a"


def word(value):
    return struct.pack(">H", len(value)) + value


def frame(peer, tag, value=b""):
    peer.sendall(struct.pack(">BI", tag, len(value)) + value)


def receive(reader):
    header = reader.read(5)
    assert len(header) == 5, header
    tag, size = struct.unpack(">BI", header)
    value = reader.read(size)
    assert len(value) == size, (tag, value)
    return tag, value


def control(peer, reader, tag, value=b""):
    frame(peer, tag, value)
    while True:
        kind, payload = receive(reader)
        if kind == 0x82:  # Output may interleave with a control reply.
            continue
        return kind, payload


def inspect(binary):
    with tempfile.TemporaryDirectory(prefix="tmt-aux-", dir="/tmp") as temp:
        world = Path(temp)
        private = world / "home"
        state = world / "state"
        cwd = world / "cwd"
        for directory in (private, state, cwd, state / "pty", world / "tmux"):
            directory.mkdir(mode=0o700)
        env = {
            "HOME": str(private), "TMT_HOME": str(state), "TMT_GO_HOME": str(state),
            "TMUX_TMPDIR": str(world / "tmux"), "PATH": "/usr/bin:/bin",
            "LC_ALL": "C", "TZ": "UTC", "TMT_PTY_PANE": "forged",
            "TMT_PTY_SOCKET": "forged", "CODEX_THREAD_ID": "forged", "CLAUDECODE": "1",
        }
        pid = os.getpid()
        start = b"ps-v1:" + b" ".join(subprocess.check_output(
            ["/bin/ps", "-p", str(pid), "-o", "lstart="], env=env).split())
        shell = (
            "test -z \"${TMT_PTY_PANE}${TMT_PTY_SOCKET}${CODEX_THREAD_ID}${CLAUDECODE}\" && "
            "pwd > location && printf ready > shell-ready; "
            "read line; printf '%s' \"$line\" > typed; read hold"
        )
        args = [binary, "__pty-serve", "--terminal-owner", OWNER.decode(),
                "--member-pid", str(pid), "--member-start", start.decode(), "--created-ms", "42",
                "--terminal-directory", str(cwd), str(state / "pty"), TERMINAL,
                "80", "24", "/bin/bash", "--noprofile", "--norc", "-c", shell]
        with subprocess.Popen(args, env=env, cwd=private, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE) as supervisor:
            try:
                assert select.select([supervisor.stdout], [], [], 5)[0], "supervisor readiness"
                ready = supervisor.stdout.readline()
                assert ready.startswith(b"ready ") and int(ready[6:]) > 0, ready
                endpoint = state / "pty" / (TERMINAL + ".sock")
                with socket.socket(socket.AF_UNIX) as peer:
                    peer.settimeout(5)
                    peer.connect(str(endpoint))
                    with peer.makefile("rb") as reader:
                        frame(peer, 1, b"\x00\x01")
                        assert receive(reader) == (0x81, b"\x00\x01\x00\x50\x00\x18")
                        assert control(peer, reader, 0x2a) == (0xa5, b"\x3d")
                        detail = word(OWNER) + struct.pack(">QB", 42, 0) + word(b"bash") + word(b"")
                        assert control(peer, reader, 0x2f) == (0xa7, detail)
                        publish = struct.pack(">I", 1) + word(b"fixture") + word(b"marker")
                        assert control(peer, reader, 0x21, publish) == (0xa3, b"an extra terminal has no binding")
                        command = word(b"auxiliary-verified")
                        stale = word(OWNER) + struct.pack(">Q", pid) + word(start + b" drift")
                        assert control(peer, reader, 0x30, stale + command) == (0xa8, b"\x01")
                        assert not (cwd / "typed").exists()
                        # Keep readiness synchronized with the shell, not just the socket.
                        deadline = time.monotonic() + 3
                        while not (cwd / "shell-ready").exists() and time.monotonic() < deadline:
                            time.sleep(0.01)
                        assert (cwd / "shell-ready").read_bytes() == b"ready"
                        assert Path((cwd / "location").read_text().strip()).resolve() == cwd.resolve()
                        exact = word(OWNER) + struct.pack(">Q", pid) + word(start)
                        assert control(peer, reader, 0x30, exact + command) == (0xa8, b"\x00")
                        # The shell echoes the input after the reply and writes a second marker.
                        # Send a harmless second line so it exits only after the capture.
                        frame(peer, 2, b"\r")
                        while receive(reader)[0] != 0x83:
                            pass
                assert supervisor.wait(timeout=5) == 0, supervisor.stderr.read()
                assert (cwd / "typed").read_bytes() == b"auxiliary-verified"
                assert not endpoint.exists(), endpoint
            finally:
                if supervisor.poll() is None:
                    supervisor.terminate()
                    supervisor.wait(timeout=5)
    print(binary, "auxiliary supervisor wire and cleanup passed")


for executable in sys.argv[1:]:
    inspect(str(Path(executable).resolve()))
