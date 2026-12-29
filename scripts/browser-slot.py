"""The host's slots: one for Playwright/Chromium (#8136), places for heavy and quick jobs (#8666).
Start both through browser-slot.sh.

  browser-slot.sh --identity <self> --tests N --minutes M [--calm] [--lead-ok <ref>] -- <command...>
  browser-slot.sh --heavy [--wait-min N] -- <command...>
  browser-slot.sh --quick [--wait-min N] -- <command...>
  any of the three with --rank 1 or --rank 2 before the --
  browser-slot.sh --two-places <reason> | --all-places
  browser-slot.sh --status | --pause <reason> | --resume

Heavy jobs (Go or vitest suites, builds, installs, tree copies) share places 1 and 2,
first come, first served, waiting up to 3 hours by default. Places 3 and up are
given only while load1 is below the number of cores, memory pressure is normal and
more than 60 GiB are free on /, at most one per 60 s, because a new job takes that
long to show in the load.

A quick job, such as one build, has one more place and its own line. After 180 s
its process group is stopped and the exit code is 76: run it with --heavy instead.

--rank puts a call before the ones that wait without it: 1 before 2, and 2 before the
rest, in the order they came within a rank. It stops no running job and skips no gate.
tmt-infra-lead says which seats use it and until when. The logs name the rank.
A heavy job started below a benchmark's directory (bb<number>-...) gets a place only
when no other heavy job waits.

Either kind gets GOMAXPROCS=3 unless one is set, and a call below a process that
holds a place passes through. Exit 75: no place in time, the command did not run;
otherwise the command's own code. Each job is logged to jobs.log beside the places.
--pause stops browser runs only.

--two-places leaves places 1 and 2 alone for every caller: no extra place, and
--quick is an ordinary heavy job. Running jobs finish. --all-places undoes it, and
so does whatever clears the directory, such as a restart of the host.

The places are POSIX record locks on files of one directory (1, 2, ... and quick),
which is what zsh's `zsystem flock` takes, so a script using it counts the same places.

Browser runs are first come, first served. Every waiter holds a kernel lock on its
own numbered ticket, so a holder that dies frees its place at once; there is no
timeout. The holder runs the host-health gate, keeping its place and asking again
while the host is busy, looks for other browsers right before the command, and
keeps the slot closed while anything its run started is still alive. For such a
browser or leftover it waits up to 5 minutes in its place before it is refused, so
a short browser run outside the line does not empty the line. A browser that another
program started during the run is named and does not count, if the list of processes
proves it: no marker and no group of the run, a readable environment and a live
parent. A live window, whose profile is below ~/.tmt-live-ui, stands open for hours
and does not count.
While it waits at that gate no heavy place is given out, only the quick one: the
running jobs end, the host calms down, the browser runs, and the line goes on in its
order.
After 10 minutes without passing, the lines get a turn of up to 10 minutes, which
ends early when nothing waits, and the browser run steps back in its own line: behind
the last waiter of its rank, or behind the next one if it is alone there. With nobody
to let pass it stays and asks on. It is refused after the third such 10 minutes.
During a turn a --calm run lets the others pass at once, for a turn is never calm.

The gate wants load1 below the number of cores, and below 8 with --calm, which a
run that measures time or smoothness passes. A run that failed after starting at
a load above 8 may be repeated once without the GUI lead's OK.

Exit codes: the command's own; 2 usage or needs the GUI lead's OK; 3 refused
before the command started; 70 the run left processes behind.

The gate is this repository's host-health.sh; TMT_HOST_HEALTH names another for tests.
TMT_HEAVY_SLOT_DIR, TMT_BROWSER_SLOT_DIR, TMT_BROWSER_SLOT_PS,
TMT_BROWSER_SLOT_POLL, TMT_BROWSER_SLOT_GATE_WAIT, TMT_BROWSER_SLOT_TURN,
TMT_BROWSER_SLOT_BROWSER_WAIT, TMT_HEAVY_EXTRA_SETTLE,
TMT_QUICK_SECONDS, TMT_HOST_READING (a file holding
"<load1> <cores> <pressure level> <GiB free on />")
and TMT exist for isolated tests: another directory is another queue.
"""

import argparse
import fcntl
import hashlib
import json
import os
import re
import shutil
import signal
import stat
import subprocess
import sys
import time
import uuid
from contextlib import contextmanager
from pathlib import Path

LEAD_MINUTES = 6
CALM_LOAD = 8
GATE_WAIT_SECONDS = 600
BROWSER_WAIT_SECONDS = 300
HEAVY_TURN_SECONDS = 600
GATE_ROUNDS = 3
GATE_POLL_SECONDS = 60
MARKER = "TMT_BROWSER_SLOT_RUN"
GATE = os.path.join(os.path.dirname(os.path.realpath(__file__)), "host-health.sh")
# Never a browser or a runner, whatever their command line quotes.
NOT_BROWSERS = re.compile(r"^(-?(sh|bash|zsh|dash|fish)|grep|rg|pgrep|awk|sed|ps|[Pp]ython[\d.]*)$")
BROWSER = re.compile(
    r"ms-playwright/.*(chrome|headless_shell|chrome-headless-shell|firefox|pw_run|Chromium|Chrome for Testing)"
    r"|--user-data-dir=\S*playwright_\w*dev_profile"
    r"|^(\S*/)?(chrome-headless-shell|headless_shell)( |$)"
)
# The profiles of the live windows that people keep open (extensions/tmt-page/scripts/live-ui.mjs, #9611).
LIVE_PROFILES = os.path.expanduser("~/.tmt-live-ui")
RUNNER = re.compile(r"((playwright(-core)?|@playwright/test)/cli\.js|(^|/)playwright) test( |$)")
DOORS = ("tmt-remote", "tmt-page")
FOREIGN_SHOWN = 10
VARIABLE = re.compile(r"\s*[A-Za-z_]\w*=")
BENCHMARK = re.compile(r"/bb\d+-")
HIGHEST_PLACE = 4
BASE_PLACES = ("1", "2")
EXTRA_PLACES = tuple(str(number) for number in range(3, HIGHEST_PLACE + 1))
QUICK = "quick"
PLACES = (*BASE_PLACES, *EXTRA_PLACES, QUICK)
EXTRA_SETTLE_SECONDS = 60
EXTRA_FREE_GIB = 60
QUICK_SECONDS = 180
QUICK_STOP_GRACE_SECONDS = 5
TOO_LONG = 76
HEAVY_WAIT_MINUTES = 180  # Giving up loses the place in line, and the caller starts again behind the others.
HEAVY_POLL_SECONDS = 2
NO_PLACE = 75


class Refused(Exception):
    pass


class StillRunning(Refused):
    """Something else runs that may end by itself."""


def say(text):
    print(f"browser-slot: {text}", file=sys.stderr, flush=True)


def own_dir(path):
    path.mkdir(mode=0o700, parents=True, exist_ok=True)
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
        sys.exit(f"browser-slot: {path} is not this user's own directory; nothing started.")
    return path


def queue_dir(path):
    """A directory that take_ticket and wait_for_turn keep a line in."""
    own_dir(path)
    (path / "tickets").mkdir(mode=0o700, exist_ok=True)
    return path


def state_dir():
    return queue_dir(Path(os.environ.get("TMT_BROWSER_SLOT_DIR") or f"/tmp/tmt-browser-slot-{os.getuid()}"))


def heavy_dir():
    # Fixed, not per user or TMPDIR: every caller on the host must count the same places.
    shared = "/private/tmp" if os.path.isdir("/private/tmp") else "/tmp"
    return own_dir(Path(os.environ.get("TMT_HEAVY_SLOT_DIR") or f"{shared}/tmt-heavy-slots"))


@contextmanager
def mutex(root):
    with open(root / "mutex", "a") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX)
        yield


def read_json(path):
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError):
        return None


def write_json(path, value):
    partial = path.with_name(path.name + ".part")
    partial.write_text(json.dumps(value))
    partial.replace(path)


def locked(handle):
    try:
        fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        return True
    except BlockingIOError:
        return False


def rank_prefix(rank):
    # "!" sorts before every digit, so a ranked ticket stands before the others.
    return f"!{rank}-" if rank else ""


def new_ticket(root, record, prefix):
    """The returned handle holds the ticket while it is open. Call under the mutex."""
    counter = root / "sequence"
    number = int(counter.read_text() if counter.exists() else 0) + 1
    counter.write_text(str(number))
    path = root / "tickets" / f"{prefix}{number:012d}"
    handle = open(path, "w+")
    fcntl.flock(handle, fcntl.LOCK_EX)
    handle.write(json.dumps(record))
    handle.flush()
    return path, handle


def take_ticket(root, record, prefix=""):
    """A new last place among the tickets with this prefix."""
    with mutex(root):
        return new_ticket(root, record, prefix)


def step_back(root, mine, handle, record, rank):
    """A ticket behind the last waiter of this rank, or behind the next waiter, in place of `mine`."""
    with mutex(root):
        others = [path for path in queued(root) if path != mine]
        if not others:
            return mine, handle
        same = [path for path in others if path.name.startswith(rank_prefix(rank) or tuple("0123456789"))]
        # "+" sorts before every digit: right after that ticket, before the one that follows it.
        ticket = new_ticket(root, record, f"{(same or others[:1])[-1].name}+")
        mine.unlink()
        # A new file, not a new name: the waiters wait for this lock.
        handle.close()
    return ticket


def others_wait(root, mine):
    with mutex(root):
        return any(path != mine for path in queued(root))


def holding(entry):
    if not entry.get("since"):
        return "not started"
    return f"{(time.time() - entry['since']) / 60:.0f} of {entry.get('minutes')} min"


def queued(root):
    """The live tickets in order, dropping those whose process is gone. Call under the mutex."""
    live = []
    for path in sorted((root / "tickets").iterdir()):
        with open(path) as handle:
            if locked(handle):
                path.unlink()
            else:
                live.append(path)
    return live


def ahead_of(root, mine):
    """The live tickets that go before `mine`. Call under the mutex.

    A browser run that has its turn comes first, also when a ranked ticket sorts before it."""
    others = [path for path in queued(root) if path != mine]
    having = [path for path in others if (read_json(path) or {}).get("since")]
    return having + [path for path in others if path not in having and path.name < mine.name]


def wait_for_turn(root, mine, describe_first=None, deadline=None, claim=None):
    """Waits until no live ticket goes before `mine`; False once `deadline` passes.

    `claim` runs under the mutex that found the turn, so that no later ticket sees it free."""
    announced = None
    while True:
        with mutex(root):
            ahead = ahead_of(root, mine)
            if not ahead and claim:
                claim()
        if not ahead:
            return True
        if deadline is not None and time.time() >= deadline:
            return False
        previous = ahead[-1]
        if previous != announced:
            first = read_json(ahead[0]) or {}
            say(f"waiting, {len(ahead)} ahead; {(describe_first or holder_text)(first)}")
            announced = previous
        if deadline is not None:
            time.sleep(poll(HEAVY_POLL_SECONDS))
            continue
        try:
            # Returns when that process releases its ticket or dies.
            with open(previous) as handle:
                fcntl.flock(handle, fcntl.LOCK_EX)
        except FileNotFoundError:
            pass


def holder_text(entry):
    return f"{entry.get('seat')} (pid {entry.get('pid')}) holds the slot, {holding(entry)}"


def poll(default):
    return float(os.environ.get("TMT_BROWSER_SLOT_POLL", default))


def wait_while_paused(root):
    pause = root / "paused"
    announced = False
    while pause.exists():
        if not announced:
            say(f"paused: {pause.read_text().strip()}")
            announced = True
        time.sleep(poll(10))


def output(args):
    return subprocess.run(args, capture_output=True, text=True, errors="replace").stdout


def processes():
    """(pid, ppid, group, command) of every process, or a refusal when they cannot be listed."""
    listing = output([os.environ.get("TMT_BROWSER_SLOT_PS", "ps"), "-axww", "-o", "pid=,ppid=,pgid=,command="])
    rows = []
    for line in listing.splitlines():
        parts = line.split(None, 3)
        if len(parts) == 4:
            rows.append((int(parts[0]), int(parts[1]), int(parts[2]), parts[3]))
    if not rows:
        raise Refused("the process list cannot be read")
    return rows


def own_line(rows):
    parents = {pid: ppid for pid, ppid, _, _ in rows}
    pid, line = os.getpid(), set()
    while pid > 1 and pid not in line:
        line.add(pid)
        pid = parents.get(pid, 0)
    return line


def live_window(command):
    """Whether every profile that the command names is a folder below LIVE_PROFILES, written plainly."""
    flag = "--user-data-dir="
    profiles = [word[len(flag):] for word in command.split() if word.startswith(flag)]
    return bool(profiles) and all(
        path.startswith(LIVE_PROFILES + "/") and path == os.path.normpath(path) for path in profiles
    )


def live_windows(rows):
    """The live windows and their helpers, which name no profile: Chromium starts them itself, with --type."""
    windows = {pid for pid, _, _, command in rows if live_window(command)}
    return windows | {pid for pid, ppid, _, command in rows if ppid in windows and " --type=" in command}


def is_browser(command):
    program = os.path.basename(command.split(" ", 1)[0])
    if NOT_BROWSERS.match(program):
        return False
    if BROWSER.search(command):
        return True
    runner = program in ("node", "playwright") and RUNNER.search(command)
    return bool(runner) and "--list" not in command.split()


def marked(token, commands):
    """Processes that inherited this run's environment, however they detached, and those whose environment was seen.

    `commands` holds each process's command as `ps` lists it without the environment."""
    needle = f"{MARKER}={token}"
    found, seen = set(), set()
    if os.path.isdir("/proc/self"):
        for entry in os.listdir("/proc"):
            if entry.isdigit():
                try:
                    with open(f"/proc/{entry}/environ", "rb") as handle:
                        environment = handle.read().decode(errors="replace").split("\0")
                except OSError:
                    continue
                if any(map(VARIABLE.match, environment)):
                    seen.add(int(entry))
                if needle in environment:
                    found.add(int(entry))
        return found, seen
    for line in output(["ps", "-axEww", "-o", "pid=,command="]).splitlines():
        if needle in line:
            found.add(int(line.split(None, 1)[0]))
        pid, _, text = line.strip().partition(" ")
        command = commands.get(int(pid)) if pid.isdecimal() else None
        # macOS hides some environments, and an argument can look like one: only what follows the command counts.
        if command and text.startswith(f"{command} ") and VARIABLE.match(text[len(command):]):
            seen.add(int(pid))
    return found, seen


def working_directory(pid):
    try:
        return os.readlink(f"/proc/{pid}/cwd")
    except OSError:
        pass
    try:
        found = re.search(r"^n(.+)$", output(["lsof", "-a", "-d", "cwd", "-Fn", "-p", str(pid)]), re.M)
    except OSError:
        return ""
    return found[1] if found else ""


def is_door(pid, command, tree):
    """A tmt-remote or tmt-page started from this worktree."""
    program = command.split(" ", 1)[0]
    inside = tree + os.sep
    return os.path.basename(program) in DOORS and (
        program.startswith(inside) or (working_directory(pid) + os.sep).startswith(inside)
    )


def installed(command):
    """A door of the host's installed release, which anybody may restart during a run."""
    program = command.split(" ", 1)[0]
    name = os.path.basename(program)
    releases = os.path.realpath(os.path.expanduser(f"~/.local/lib/{name}/releases")) + os.sep
    return os.path.isabs(program) and os.path.realpath(program).startswith(releases)


def born(pid):
    """With the pid, names one process: a reused pid has another start time."""
    return output(["ps", "-o", "lstart=", "-p", str(pid)]).strip()


def standing_doors(rows, tree):
    """The doors alive before a run, which are never its leftovers."""
    return {str(pid): born(pid) for pid, _, _, command in rows if is_door(pid, command, tree)}


def foreign_parent(pid, table, ours, seen, above):
    """The live process of another program that this browser runs below, or None unless the whole chain proves it."""
    chain = []
    while pid != 1:
        if pid in chain or pid in ours or pid not in table:
            return None
        chain.append(pid)
        pid = table[pid][0]
    # A browser right below pid 1 was detached, and everything below it with it.
    if not chain or is_browser(table[chain[-1]][1]):
        return None
    # A hidden environment may hold the marker, in a helper as in its browser.
    if any(is_browser(table[each][1]) and each not in seen for each in chain):
        return None
    parent = next(each for each in chain if not is_browser(table[each][1]))
    # Where a process above the slot adopts orphans instead of pid 1, being its child proves nothing.
    return parent if parent not in above else None


def leftovers(run):
    """What still runs after `run`: browsers, its own descendants and its worktree's new doors.

    Beside them, a line for each browser that is proven to be another program's."""
    rows = processes()
    skip = own_line(rows)
    table = {pid: (ppid, command) for pid, ppid, _, command in rows}
    inherited, seen = marked(run["token"], {pid: command for pid, (_, command) in table.items()})
    before = run.get("before", {})
    live = live_windows(rows)
    found, browsers = {}, {}
    for pid, _, group, command in rows:
        if pid in skip:
            continue
        # An installed door counts only by the run's marker or group, below.
        door = (
            is_door(pid, command, run["worktree"])
            and not installed(command)
            and before.get(str(pid)) != born(pid)
        )
        # macOS hides a system binary's environment, so its process group is checked too.
        if door or pid in inherited or group == run.get("group"):
            found[pid] = command
        elif is_browser(command) and pid not in live:
            browsers[pid] = command
    ours = {*found, os.getpid()}
    foreign = []
    for pid, command in browsers.items():
        parent = foreign_parent(pid, table, ours, seen, skip)
        if parent:
            line = f"  pid {pid}: {command[:200]}\n    below pid {parent}: {table[parent][1][:200]}"
            foreign.append((table[pid][0] != parent, pid, line))
        else:
            found[pid] = command
    # Browsers before their helpers.
    return found, [line for _, _, line in sorted(foreign)]


def describe(found):
    return "\n".join(f"  pid {pid}: {command[:200]}" for pid, command in sorted(found.items()))


def hold_back_heavy():
    """Keeps new heavy jobs waiting while the returned handle is open, so a killed holder cannot."""
    handle = open(heavy_dir() / "browser-waits", "a")
    fcntl.flock(handle, fcntl.LOCK_SH)
    return handle


def browser_waits(root):
    """Whether a browser run holds its slot and waits at the host-health gate."""
    with open(root / "browser-waits", "a") as handle:
        return not locked(handle)


def jobs_wait():
    """Whether a heavy or quick job stands in line."""
    for line in ("queue", "quick-queue"):
        queue = queue_dir(heavy_dir() / line)
        with mutex(queue):
            if queued(queue):
                return True
    return False


def gate(calm, root, ticket, rounds):
    """(whether the host-health gate passed, rounds used); not passed means: let the next run pass."""
    script = os.environ.get("TMT_HOST_HEALTH") or GATE
    if not os.access(script, os.X_OK):
        raise Refused(f"no executable host-health gate at {script}; check TMT_HOST_HEALTH")
    hold = float(os.environ.get("TMT_BROWSER_SLOT_GATE_WAIT", GATE_WAIT_SECONDS))
    turn = float(os.environ.get("TMT_BROWSER_SLOT_TURN", HEAVY_TURN_SECONDS))
    # The turn of the heavy line outlives the run that gave it.
    turn_end = root / "heavy-turn"
    waiting = until = None
    try:
        while True:
            options = ["--gate", "--calm"] if calm else ["--gate"]
            result = subprocess.run([script, *options], capture_output=True, text=True, errors="replace")
            verdict = (result.stdout + result.stderr).strip()
            if result.returncode == 0:
                say(f"host-health: {verdict}")
                return True, rounds
            # 1 is the gate's WAIT; anything else is a broken gate and will not clear.
            over = until is not None and time.time() >= until
            if result.returncode != 1 or (over and rounds == GATE_ROUNDS):
                raise Refused(f"the host-health gate refused: {verdict}")
            if over:
                say(f"not calm yet: the heavy line gets a turn (round {rounds} of {GATE_ROUNDS})")
                write_json(turn_end, time.time() + turn)
                waiting.close()
                rounds, waiting, until = rounds + 1, None, None
                if others_wait(root, ticket):
                    return False, rounds
            turning = time.time() < (read_json(turn_end) or 0) and jobs_wait()
            if not turning and not waiting:
                # Ends a turn that nobody uses, so a later job does not start it again.
                write_json(turn_end, 0)
                waiting, until = hold_back_heavy(), time.time() + hold
            say(f"host busy, keeping the place: {verdict}")
            time.sleep(poll(GATE_POLL_SECONDS))
            if turning and calm and others_wait(root, ticket):
                return False, rounds
    finally:
        if waiting:
            waiting.close()


def worktree():
    result = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True)
    return os.path.realpath(result.stdout.strip() if result.returncode == 0 else os.getcwd())


def fingerprint(tree, command):
    """One value per command on one state of the tree: a fix makes a new one."""
    digest = hashlib.sha256()
    for part in [tree, os.getcwd(), *command]:
        digest.update(part.encode() + b"\0")
    for args in (["rev-parse", "HEAD"], ["diff", "HEAD"], ["status", "--porcelain"]):
        digest.update(subprocess.run(["git", "-C", tree, *args], capture_output=True).stdout)
    untracked = ["git", "-C", tree, "ls-files", "--others", "--exclude-standard", "-z"]
    for name in subprocess.run(untracked, capture_output=True).stdout.split(b"\0"):
        path = os.path.join(os.fsencode(tree), name)
        if name and os.path.isfile(path):
            with open(path, "rb") as handle:
                digest.update(hashlib.sha256(handle.read()).digest())
    return digest.hexdigest()[:16]


def repeat_needs_ok(root, print_id):
    """Whether this run repeats a failed one on the same tree and the GUI lead must allow it."""
    ran = []
    try:
        for line in (root / "runs.log").read_text().splitlines():
            entry = json.loads(line)
            # A refusal started nothing, so it does not replace a run's result.
            if entry.get("fingerprint") == print_id and entry.get("result") != "refused":
                ran.append(entry)
    except (OSError, ValueError):
        pass
    failed = [str(entry.get("result")).startswith(("failed", "leftovers")) for entry in ran]
    if not ran or not failed[-1]:
        return False
    # A failure on a loaded host proves little, so it is run once more.
    loaded = str(ran[-1].get("result")).startswith("failed") and (ran[-1].get("load1") or 0) > CALM_LOAD
    return not loaded or failed[-2:] == [True, True]


def run_command(root, record):
    """Runs the command while holder.json names it; returns (exit code, leftovers) and names foreign browsers."""
    holder = root / "holder.json"
    write_json(holder, record)
    child = None
    stopped = []

    def name_group():
        # In the child, before the command exists: a killed holder leaves no unnamed run.
        write_json(holder, {**record, "group": os.getpid()})

    def forward(number, _frame):
        stopped.append(number)
        if child:
            try:
                os.killpg(child.pid, number)
            except ProcessLookupError:
                pass

    for number in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(number, forward)
    try:
        child = subprocess.Popen(
            record["command"],
            env={**os.environ, MARKER: record["token"]},
            start_new_session=True,
            preexec_fn=name_group,
        )
        record = {**record, "group": child.pid}
        code = child.wait()
    except OSError as error:
        say(f"cannot start the command: {error}")
        code = 127
    if stopped:
        code = 128 + stopped[0]
    try:
        found, foreign = leftovers(record)
    except Refused as unknown:
        found, foreign = {0: f"unknown, {unknown}"}, []  # not proven clean: the record stays
    if foreign:
        more = [f"  and {len(foreign) - FOREIGN_SHOWN} more"] if len(foreign) > FOREIGN_SHOWN else []
        lines = "\n".join(foreign[:FOREIGN_SHOWN] + more)
        say(f"another program's browser ran beside this run and is not counted:\n{lines}")
    if not found:
        holder.unlink()
    return (128 - code if code < 0 else code), found


def clear_previous(root):
    """A holder record that outlived its holder stays until its processes are gone."""
    holder = root / "holder.json"
    previous = read_json(holder)
    if previous:
        found, _ = leftovers(previous)
        if found:
            raise StillRunning(
                f"still running after the last run ({previous['seat']}, {previous['worktree']}); "
                "a browser here may not be that run's:\n"
                f"{describe(found)}\nIts owner stops them; the next run then clears the record."
            )
    holder.unlink(missing_ok=True)


def no_other_browser():
    """The processes right before a run, none of them a browser."""
    rows = processes()
    mine = own_line(rows) | live_windows(rows)
    others = {pid: cmd for pid, _, _, cmd in rows if pid not in mine and is_browser(cmd)}
    if others:
        raise StillRunning(f"another browser is running:\n{describe(others)}")
    return rows


def once_ended(check):
    """The result of `check`, asked again for a while, in the caller's place, as long as something runs."""
    limit = float(os.environ.get("TMT_BROWSER_SLOT_BROWSER_WAIT", BROWSER_WAIT_SECONDS))
    deadline = time.time() + limit
    announced = False
    while True:
        try:
            return check()
        except StillRunning as busy:
            if time.time() >= deadline:
                raise
            if not announced:
                say(f"keeping the place for up to {limit:.0f} s: {busy}")
                announced = True
        time.sleep(poll(5))


def wake(identity, text):
    """Claude Code wakes on its finished background task; other seats need a message."""
    env = os.environ
    if env.get("CLAUDECODE") and not (env.get("CODEX_TOOL_CALL_ID") or env.get("ANTIGRAVITY_AGENT")):
        return
    kept = {k: env[k] for k in ("PATH", "HOME", "TMT_HOME", "XDG_CONFIG_HOME") if k in env}
    try:
        sent = subprocess.run(
            [env.get("TMT", "tmt"), "talk", identity, text, "--no-reply", "--urgent", "--kind", "fyi"],
            env=kept,
            capture_output=True,
        ).returncode == 0
    except OSError:
        sent = False
    if not sent:
        say(f"the wake message to {identity} was not sent; not retried")


def let_display_sleep():
    """Turns the macOS display off when nobody has used the Mac for its own display-sleep time.

    A headless screenshot holds the display awake and restarts that time, so back-to-back
    runs would keep it on all night. `displaysleepnow` does not sleep the Mac.
    """
    try:
        minutes = re.search(r"^\s*displaysleep\s+(\d+)", output(["pmset", "-g"]), re.M)
        idle = re.search(r'"HIDIdleTime" = (\d+)', output(["ioreg", "-r", "-d", "1", "-c", "IOHIDSystem"]))
        held = re.search(r"^\s*PreventUserIdleDisplaySleep\s+(\d+)", output(["pmset", "-g", "assertions"]), re.M)
        # 0 minutes means never; a held display belongs to another app, such as a video.
        if not (minutes and idle and held) or int(minutes[1]) == 0 or int(held[1]) != 0:
            return
        if int(idle[1]) > int(minutes[1]) * 60 * 10**9:
            subprocess.run(["pmset", "displaysleepnow"], capture_output=True)
    except OSError:
        pass  # Not macOS.


def take_place(path):
    """The lock on one place if it is free; closing the handle gives it back."""
    handle = open(path, "a")
    try:
        fcntl.lockf(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        return handle
    except OSError:
        handle.close()
        return None


def holder_of(root, place):
    """(pid, directory) that the holder of a place wrote; stale once the place is free."""
    try:
        pid, _, where = (root / f"{place}.holder").read_text().strip().partition(" ")
        return int(pid), where
    except (OSError, ValueError):
        return 0, ""


def place_held(root, place):
    handle = take_place(root / place)
    if handle:
        handle.close()
    return not handle


def nested(root):
    """Whether a live holder of a place is above this process. An inherited variable proves nothing."""
    above = own_line(processes()) - {os.getpid()}
    return any(holder_of(root, place)[0] in above and place_held(root, place) for place in PLACES)


def host_reading():
    """(load1, cores, memory pressure level; 1 is normal, GiB free on /). None for what cannot be read."""
    fake = os.environ.get("TMT_HOST_READING")
    try:
        if fake:
            load, cores, level, *disk = Path(fake).read_text().split()
            try:
                free = float(disk[0])
            except (IndexError, ValueError):
                free = None
            return float(load), int(cores), int(level), free
        load, cores = os.getloadavg()[0], os.cpu_count()
    except (OSError, ValueError):
        return None, None, None, None
    try:
        level = int(output(["sysctl", "-n", "kern.memorystatus_vm_pressure_level"]))
    except (OSError, ValueError):
        level = None
    try:
        free = shutil.disk_usage("/").free / 2**30
    except OSError:
        free = None
    return load, cores, level, free


def no_extra_place():
    """Why the host has no room for an extra heavy place now, or None."""
    load, cores, level, free = host_reading()
    if load is None or not cores:
        return "load1 cannot be read"
    if load >= cores:
        return f"load1 {load:.1f} is not below {cores} cores"
    if level != 1:
        return "memory pressure is not normal"
    if free is None:
        return "the free space on / cannot be read"
    if free <= EXTRA_FREE_GIB:
        # Four jobs fill the Go cache faster than it is trimmed.
        return f"{free:.0f} GiB free on /, more than {EXTRA_FREE_GIB} needed"
    return None


def two_places(root):
    """The switch back to places 1 and 2 only."""
    return (root / "two-places").exists()


def take_heavy(root):
    """(place, lock handle) of a heavy place this caller may have now, or None."""
    for place in BASE_PLACES:
        taken = take_place(root / place)
        if taken:
            return place, taken
    if two_places(root):
        return None
    given = root / "extra-given"
    try:
        since = time.time() - float(given.read_text())
    except (OSError, ValueError):
        since = float("inf")
    if since < float(os.environ.get("TMT_HEAVY_EXTRA_SETTLE", EXTRA_SETTLE_SECONDS)):
        return None
    if no_extra_place():
        return None
    for place in EXTRA_PLACES:
        taken = take_place(root / place)
        if taken:
            # Written by the head of the line, so the next one reads it.
            given.write_text(str(time.time()))
            return place, taken
    return None


def take_quick(root):
    taken = take_place(root / QUICK)
    return (QUICK, taken) if taken else None


def acquire(root, command, deadline, quick, rank):
    """(place, lock handle) in the order of the line, or None at the deadline."""
    queue = queue_dir(root / ("quick-queue" if quick else "queue"))
    kind = "quick" if quick else "heavy"
    record = {"pid": os.getpid(), "worktree": os.getcwd(), "command": command}
    # "~" sorts after every digit: a benchmark stands behind whoever comes.
    last = not quick and BENCHMARK.search(os.getcwd())
    ticket, handle = take_ticket(queue, record, "~" if last else rank_prefix(rank))
    try:
        first = lambda entry: f"pid {entry.get('pid')} is next for a {kind} place"
        announced = None
        while True:
            # Asked each time: a ranked ticket may have come before this one.
            if not wait_for_turn(queue, ticket, first, deadline):
                return None
            if quick and two_places(root):
                say("the quick place was switched off while waiting; run it again")
                return None
            # One quick job is small and short: it does not keep the host busy.
            held_back = not quick and browser_waits(root)
            got = None if held_back else (take_quick if quick else take_heavy)(root)
            if got:
                return got
            if time.time() >= deadline:
                return None
            busy = "a browser run waits for a calm host" if held_back else f"no {kind} place free"
            if busy != announced:
                say(f"{busy}, waiting up to {(deadline - time.time()) / 60:.0f} min")
                announced = busy
            # Polled: a holder outside this line wakes nobody.
            time.sleep(poll(HEAVY_POLL_SECONDS))
    finally:
        with mutex(queue):
            ticket.unlink(missing_ok=True)
        handle.close()


def signal_group(child, number):
    try:
        os.killpg(child.pid, number)
    except (ProcessLookupError, PermissionError):
        pass  # Gone; macOS says EPERM for a group of zombies.


def stop_overdue(child):
    signal_group(child, signal.SIGTERM)
    try:
        child.wait(QUICK_STOP_GRACE_SECONDS)
    except subprocess.TimeoutExpired:
        pass
    signal_group(child, signal.SIGKILL)
    child.wait()


def log_job(root, command, place, waited, ran, code, load, rank):
    entry = {
        "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "place": place,
        "waitedSeconds": round(waited),
        "ranSeconds": round(ran),
        "exit": code,
        "load1": None if load is None else round(load, 1),
        **({"rank": rank} if rank else {}),
        "worktree": os.getcwd(),
        "command": " ".join(command)[:160],
    }
    try:
        with open(root / "jobs.log", "a") as log:
            log.write(json.dumps(entry) + "\n")
    except OSError as error:
        say(f"the job was not logged: {error}")


def run_job(command, wait_minutes, quick, rank):
    root = heavy_dir()
    if quick and two_places(root):
        say("only places 1 and 2 are given now: --quick runs as a heavy job")
        quick = False
    try:
        inside = nested(root)
    except Refused as unknown:
        say(f"{unknown}; queueing as a new job")
        inside = False
    env = {**os.environ, "GOMAXPROCS": os.environ.get("GOMAXPROCS") or "3"}
    place = handle = load = None
    asked = started = time.time()
    if not inside:
        got = acquire(root, command, asked + wait_minutes * 60, quick, rank)
        if not got:
            say(f"no {'quick' if quick else 'heavy'} place in time, command NOT run")
            log_job(root, command, None, time.time() - asked, 0, NO_PLACE, host_reading()[0], rank)
            return NO_PLACE
        place, handle = got
        say(f"got {'the quick place' if quick else f'heavy place {place}'}")
        (root / f"{place}.holder").write_text(f"{os.getpid()} {os.getcwd()}\n")
        # Only a script that trusts the variable reads it, so its nested calls still pass.
        env["TMT_HEAVY_SLOT"] = place
        started, load = time.time(), host_reading()[0]
    # A nested call is bounded by its holder. A quick job needs a group of its own to be stopped.
    limit = float(os.environ.get("TMT_QUICK_SECONDS", QUICK_SECONDS)) if quick and handle else None
    child = None
    stopped = []

    def forward(number, _frame):
        stopped.append(number)
        if child:
            signal_group(child, number) if limit else child.send_signal(number)

    for number in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(number, forward)
    try:
        # A heavy job keeps the caller's process group, so whatever stops the caller stops it.
        child = subprocess.Popen(command, env=env, close_fds=False, start_new_session=bool(limit))
        if stopped:
            forward(stopped.pop(), None)
        try:
            code = child.wait(limit)
        except subprocess.TimeoutExpired:
            say(f"stopped after {limit:g} s, too long for --quick: run it with --heavy")
            stop_overdue(child)
            code = TOO_LONG
    except OSError as error:
        say(f"cannot start the command: {error}")
        code = 127
    finally:
        if handle:
            (root / f"{place}.holder").unlink(missing_ok=True)
            handle.close()
    if stopped:
        code = 128 + stopped[0]
    elif code < 0:
        code = 128 - code
    if place:
        log_job(root, command, place, started - asked, time.time() - started, code, load, rank)
    return code


def heavy_status():
    root = heavy_dir()
    for place in PLACES:
        name = "quick" if place == QUICK else f"heavy {place}"
        if place_held(root, place):
            pid, where = holder_of(root, place)
            print(f"{name} holds: pid {pid or 'unknown'} {where}")
        else:
            extra = ""
            if place in EXTRA_PLACES:
                why = no_extra_place()
                extra = f" (not given now: {why})" if why else " (the host has room)"
            print(f"{name}: free{extra}")
    if two_places(root):
        print(f"heavy: only places 1 and 2 are given: {(root / 'two-places').read_text().strip()}")
    if browser_waits(root):
        print("heavy: no new place while a browser run waits for a calm host")
    for kind, line in (("heavy", "queue"), ("quick", "quick-queue")):
        queue = queue_dir(root / line)
        with mutex(queue):
            for path in queued(queue):
                entry = read_json(path) or {}
                print(f"{kind} waits: pid {entry.get('pid')} {entry.get('worktree')} {' '.join(entry.get('command', []))}")
    print(f"jobs log: {root / 'jobs.log'}")


def status(root):
    paused = root / "paused"
    if paused.exists():
        print(f"paused: {paused.read_text().strip()}")
    with mutex(root):
        for path in queued(root):
            entry = read_json(path) or {}
            role = "holds" if entry.get("since") else "waits"
            held = f" ({holding(entry)})" if entry.get("since") else ""
            print(f"{role}: {entry.get('seat')} pid {entry.get('pid')}{held} {' '.join(entry.get('command', []))}")
    previous = read_json(root / "holder.json")
    if previous:
        print(f"last holder record: {previous['seat']} {previous['worktree']}")
    print(f"log: {root / 'runs.log'}")


def arguments(argv):
    parser = argparse.ArgumentParser(prog="browser-slot.sh", allow_abbrev=False)
    parser.add_argument("--identity")
    parser.add_argument("--tests", type=int)
    parser.add_argument("--minutes", type=int)
    parser.add_argument("--lead-ok", help="where tmt-gui-lead allowed this long or repeated run")
    parser.add_argument("--calm", action="store_true", help="the run measures time or smoothness")
    parser.add_argument("--heavy", action="store_true")
    parser.add_argument("--quick", action="store_true")
    parser.add_argument("--wait-min", type=int, help="heavy and quick jobs only")
    parser.add_argument("--rank", type=int, choices=(1, 2), help="before the waiting calls without it")
    parser.add_argument("--two-places", metavar="REASON", help="no extra place and no quick place")
    parser.add_argument("--all-places", action="store_true")
    parser.add_argument("--status", action="store_true")
    parser.add_argument("--pause", metavar="REASON")
    parser.add_argument("--resume", action="store_true")
    cut = argv.index("--") if "--" in argv else len(argv)
    args = parser.parse_args(argv[:cut])
    args.command = argv[cut + 1 :]
    if args.heavy or args.quick:
        other = args.identity or args.tests or args.minutes or args.lead_ok or args.calm
        if not args.command or other or (args.heavy and args.quick):
            parser.error("--heavy or --quick takes only --wait-min, --rank and -- <command>")
        return args
    if args.wait_min is not None:
        parser.error("--wait-min goes with --heavy or --quick")
    switch = args.status or args.resume or args.all_places
    if not (switch or args.pause is not None or args.two_places is not None):
        if not (args.identity and args.command and (args.tests or 0) > 0 and (args.minutes or 0) > 0):
            parser.error("--identity, --tests, --minutes and -- <command> are required")
    return args


def main():
    args = arguments(sys.argv[1:])
    if args.heavy or args.quick:
        wait = HEAVY_WAIT_MINUTES if args.wait_min is None else args.wait_min
        return run_job(args.command, wait, args.quick, args.rank)
    if args.two_places is not None:
        (heavy_dir() / "two-places").write_text(args.two_places)
        return 0
    if args.all_places:
        (heavy_dir() / "two-places").unlink(missing_ok=True)
        return 0
    root = state_dir()
    if args.status:
        status(root)
        heavy_status()
        return 0
    if args.pause is not None:
        (root / "paused").write_text(args.pause)
        return 0
    if args.resume:
        (root / "paused").unlink(missing_ok=True)
        return 0
    tree = worktree()
    print_id = fingerprint(tree, args.command)
    if not args.lead_ok:
        why = None
        if args.minutes > LEAD_MINUTES:
            why = f"a run over {LEAD_MINUTES} minutes"
        elif repeat_needs_ok(root, print_id):
            why = "a repeat of a failed run on an unchanged tree"
        if why:
            say(f"{why} needs tmt-gui-lead's OK; pass --lead-ok '<where it was given>'. Nothing started.")
            return 2
    record = {
        "seat": args.identity,
        "pid": os.getpid(),
        "worktree": tree,
        "command": args.command,
        "minutes": args.minutes,
        "token": uuid.uuid4().hex,
    }
    entry = {
        "seat": args.identity,
        "worktree": tree,
        "command": args.command,
        "tests": args.tests,
        "minutes": args.minutes,
        "leadOk": args.lead_ok,
        "calm": args.calm,
        **({"rank": args.rank} if args.rank else {}),
        "fingerprint": print_id,
    }
    asked = time.time()
    ticket, handle = take_ticket(root, record, rank_prefix(args.rank))
    started = None

    def claim():
        handle.seek(0)
        handle.truncate()
        handle.write(json.dumps({**record, "since": time.time()}))
        handle.flush()

    try:
        passed, rounds = False, 1
        while not passed:
            wait_for_turn(root, ticket, claim=claim)
            wait_while_paused(root)
            once_ended(lambda: clear_previous(root))
            passed, rounds = gate(args.calm, root, ticket, rounds)
            if not passed:
                say("letting the next run pass")
                ticket, handle = step_back(root, ticket, handle, record, args.rank)
        rows = once_ended(no_other_browser)
        started = time.time()
        record["before"] = standing_doors(rows, tree)
        load = host_reading()[0]
        entry["load1"] = None if load is None else round(load, 1)
        code, found = run_command(root, record)
        entry["result"] = "passed" if code == 0 else f"failed ({code})"
        if found:
            say(f"LEFTOVER PROCESSES, the slot is not handed over:\n{describe(found)}")
            entry["result"] = f"leftovers ({len(found)}), command exit {code}"
            code = 70
    except Refused as refusal:
        say(f"refused, nothing started: {refusal}")
        entry.update(result="refused", reason=str(refusal))
        code = 3
    finally:
        with mutex(root):
            ticket.unlink(missing_ok=True)
        handle.close()
    entry["at"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    entry["waitedSeconds"] = round((started or time.time()) - asked)
    entry["ranSeconds"] = round(time.time() - started) if started else 0
    with mutex(root), open(root / "runs.log", "a") as log:
        log.write(json.dumps(entry) + "\n")
    if started:
        let_display_sleep()
    outcome = f"browser-slot: {entry['result']} after {entry['ranSeconds']} s"
    say(f"{entry['result']}; start load {entry.get('load1')}; log {root / 'runs.log'}")
    wake(args.identity, outcome)
    return code


if __name__ == "__main__":
    sys.exit(main())
