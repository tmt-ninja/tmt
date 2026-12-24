#!/usr/bin/env python3
"""Manage disposable macOS seat directories, leftovers of test runs and the shared Go build cache.

new SEAT scratch|evidence prints a private directory. After merge, release SEAT
PATH marks it disposable. sweep prints a JSON-lines manifest. --apply enables
removal. daily --apply previews on its first local day and applies thereafter.
Run from outside the managed directories.
"""
import argparse
import datetime
import json
import os
import re
import secrets
import shutil
import stat
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path("/private/tmp") / f"tmt-dev-{os.getuid()}"
CACHE = Path.home() / "Library/Caches/go-build"
CAP = 40_000_000_000
DAY = 86400
# Go refreshes an entry it reuses once the entry is an hour old, so six idle hours means unused.
GO_IDLE = 6 * 3600
SEAT = re.compile(r"[a-z0-9][a-z0-9-]{0,63}")
TASK = re.compile(r"(scratch|evidence)-[a-f0-9]{24}")
PGREP = "/usr/bin/pgrep"
# What stopped or careless test runs leave in the user's temporary folder.
LEFTOVERS = {
    "vitest cache": re.compile(r"(?!tmtgo-tmux-)[A-Za-z0-9_-]{21}"),
    "Go build folder": re.compile(r"go-build\d+"),
    "Go test home": re.compile(r"tmt-core-test-process-\d+"),
    "Go test folder": re.compile(r"Test[A-Z]\w*\d+"),
}


def report(path, action, reason, size=0):
    print(json.dumps(dict(path=str(path), action=action, reason=reason, bytes=size)), flush=True)


def directory(path, private=True):
    info = path.lstat()
    if (path.resolve() != path or not stat.S_ISDIR(info.st_mode)
            or info.st_uid != os.getuid() or (private and stat.S_IMODE(info.st_mode) != 0o700)):
        raise ValueError(f"unsafe directory {path}")
    return info


def seat_root(seat, create=False):
    if not SEAT.fullmatch(seat):
        raise ValueError("invalid seat")
    for path in (ROOT, ROOT / seat):
        if create:
            path.mkdir(mode=0o700, exist_ok=True)
        directory(path)
    return ROOT / seat


def release(seat, path):
    parent = seat_root(seat)
    if path.parent != parent or not TASK.fullmatch(path.name):
        raise ValueError("expected this seat's managed task path")
    info = directory(path)
    # A separate receipt binds release to this directory, outside its payload.
    with (parent / (path.name + ".released")).open("x") as receipt:
        json.dump([info.st_dev, info.st_ino, time.time()], receipt)


def quiet(*command):
    # Both tools use 1 for no matches. Diagnostics, partial results and
    # timeouts cannot establish that a path is idle.
    result = subprocess.run(command, capture_output=True, timeout=30)
    return result.returncode == 1 and not result.stdout and not result.stderr


def idle(path):
    return (quiet(PGREP, "-f", re.escape(str(path).removeprefix("/private")))
            and quiet("/usr/sbin/lsof", "-nP", "-S", "3", "+D", str(path)))


def identity(info):
    return info.st_dev, info.st_ino, info.st_mtime_ns, info.st_ctime_ns


def inventory(path, device, cutoff):
    entries = {}
    for base, dirs, files in os.walk(path, onerror=fail):
        for name in dirs + files:
            item = Path(base) / name
            info = item.lstat()
            if (name.casefold() == ".git" or info.st_dev != device or info.st_uid != os.getuid()
                    or info.st_mtime >= cutoff or not (stat.S_ISDIR(info.st_mode)
                    or (stat.S_ISREG(info.st_mode) and info.st_nlink == 1))):
                raise ValueError("recent, Git, linked or unsafe contents")
            entries[item] = info
    return entries


def fail(error):
    raise error


def sweep_task(path, match, now, apply):
    receipt = path.with_name(path.name + ".released")
    if not receipt.exists():
        return report(path, "keep", "unreleased")
    info = directory(path)
    stamp = receipt.lstat()
    if (not stat.S_ISREG(stamp.st_mode) or stamp.st_uid != os.getuid()
            or stamp.st_nlink != 1 or stamp.st_size > 128):
        raise ValueError("unsafe receipt")
    days = 2 if match[1] == "scratch" else 3
    cutoff = now - days * DAY
    record = json.loads(receipt.read_bytes())
    if (not isinstance(record, list) or len(record) != 3
            or record[:2] != [info.st_dev, info.st_ino]
            or not isinstance(record[2], (int, float)) or not 0 < record[2] < cutoff
            or max(stamp.st_mtime, info.st_mtime) >= cutoff):
        return report(path, "keep", "retention or changed identity")
    entries = inventory(path, info.st_dev, cutoff)
    if not idle(path):
        return report(path, "keep", "busy or unknown")
    size = sum(s.st_blocks * 512 for s in entries.values())
    report(path, "eligible", f"released {match[1]} older than {days} days", size)
    if not apply:
        return
    if identity(directory(path)) != identity(info) or identity(receipt.lstat()) != identity(stamp):
        raise ValueError("changed since inspection")
    # Only remove inspected names, bottom up. Never follow a replacement link.
    for item, original in reversed(entries.items()):
        current = item.lstat()
        if item.resolve() != item or not os.path.samestat(original, current):
            raise ValueError("path changed")
        if stat.S_ISDIR(original.st_mode):
            item.rmdir()
        elif identity(original) == identity(current):
            item.unlink()
        else:
            raise ValueError("file changed")
    path.rmdir()
    receipt.unlink()
    report(path, "removed", "released", size)


def sweep_seats(now, apply):
    if not ROOT.exists():
        return
    directory(ROOT)
    for seat in ROOT.iterdir():
        if not SEAT.fullmatch(seat.name):
            continue
        try:
            for path in seat_root(seat.name).iterdir():
                match = TASK.fullmatch(path.name)
                if match:
                    try:
                        sweep_task(path, match, now, apply)
                    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
                        report(path, "keep", str(error))
        except (OSError, ValueError) as error:
            report(seat, "keep", str(error))


def temporary():
    # _CS_DARWIN_USER_TEMP_DIR, which Python has no name for. TMPDIR may point elsewhere.
    return Path(os.confstr(65537)).resolve() if sys.platform == "darwin" else None


def leftover(path, kind, cutoff):
    """(identity, allocated bytes) of a finished run's folder, or ValueError with what speaks against it."""
    top = directory(path, private=False)
    size = 0
    for base, dirs, files in os.walk(path, onerror=fail):
        # Nobody deletes a Colab store, also not one of a test.
        if {"pages.db", "space.db"} & set(files):
            raise ValueError("Colab store")
        if kind == "vitest cache":
            root = Path(base) == path
            if (root and (files or not dirs or not set(dirs) <= {"ssr", "client", "web"})
                    or not root and (dirs or not all(re.fullmatch("[0-9a-f]{40}", name) for name in files))):
                raise ValueError("not only a vitest cache")
        for item in [Path(base), *(Path(base) / name for name in files)]:
            info = item.lstat()
            if info.st_dev != top.st_dev or info.st_uid != os.getuid():
                raise ValueError("foreign contents")
            if info.st_mtime >= cutoff:
                raise ValueError("used in the last day")
            size += info.st_blocks * 512
    return identity(top), size


def sweep_leftovers(now, apply):
    folder = temporary()
    if not folder or not folder.exists():
        return
    for path in list(folder.iterdir()):
        kind = next((name for name, form in LEFTOVERS.items() if form.fullmatch(path.name)), None)
        try:
            if not kind or path.lstat().st_mtime >= now - DAY:
                continue
            seen, size = leftover(path, kind, now - DAY)
            # Asked last: a program may have opened it since.
            if not idle(path):
                report(path, "keep", "busy or unknown")
                continue
            report(path, "eligible", f"{kind} older than a day", size)
            if apply:
                if identity(directory(path, private=False)) != seen:
                    raise ValueError("changed since inspection")
                shutil.rmtree(path)
                report(path, "removed", kind, size)
        except (OSError, ValueError, subprocess.TimeoutExpired) as error:
            report(path, "keep", str(error))


def sweep_go(now, apply):
    if not CACHE.exists():
        return
    device = directory(CACHE, private=False).st_dev
    total = 0
    oldest = []
    for bucket in CACHE.iterdir():
        if not re.fullmatch("[0-9a-f]{2}", bucket.name):
            continue
        if directory(bucket, private=False).st_dev != device:
            raise ValueError("foreign cache volume")
        for entry in bucket.iterdir():
            if not re.fullmatch(bucket.name + "[0-9a-f]{62}-[ad]", entry.name):
                continue
            try:
                info = entry.lstat()
            except FileNotFoundError:
                continue  # Go trimmed it meanwhile.
            if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid()
                    or info.st_nlink != 1 or info.st_dev != device):
                continue
            total += info.st_blocks * 512
            if info.st_mtime < now - GO_IDLE and info.st_blocks:
                oldest.append((info.st_mtime_ns, entry, info))
    report(CACHE, "inventory", "allocated Go cache bytes", total)
    if total <= CAP or not oldest:
        return
    for _, entry, info in sorted(oldest):
        if total <= CAP:
            break
        size = info.st_blocks * 512
        report(entry, "eligible", "above soft cap and unused over 6h", size)
        if apply:
            # Go trims its own cache beside running builds in the same way: a hit first
            # refreshes an entry this old, and a missing entry is a miss that Go rebuilds.
            try:
                if identity(entry.lstat()) != identity(info):
                    report(entry, "keep", "used since the scan")
                    continue
                entry.unlink()
            except FileNotFoundError:
                pass  # Go trimmed it first.
            report(entry, "removed", "Go cache", size)
        total -= size


def daily(now):
    # A redelivery on the preview day cannot turn that preview into a deletion.
    ROOT.mkdir(mode=0o700, exist_ok=True)
    directory(ROOT)
    marker = ROOT / ".first-preview"
    today = datetime.date.fromtimestamp(now)
    if marker.exists():
        info = marker.lstat()
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid()
                or info.st_nlink != 1 or info.st_size != 10):
            raise ValueError("invalid preview marker")
        if datetime.date.fromisoformat(marker.read_text()) < today:
            sweep_seats(now, True)
            sweep_leftovers(now, True)
            sweep_go(now, True)
            return
    report(ROOT, "preview", "first daily run for review")
    sweep_seats(now, False)
    sweep_leftovers(now, False)
    sweep_go(now, False)
    if not marker.exists():
        with marker.open("x") as first:
            first.write(today.isoformat())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    new = commands.add_parser("new")
    new.add_argument("seat")
    new.add_argument("kind", choices=["scratch", "evidence"])
    done = commands.add_parser("release")
    done.add_argument("seat")
    done.add_argument("path", type=Path)
    for command in ("sweep", "daily"):
        commands.add_parser(command, allow_abbrev=False).add_argument("--apply", action="store_true")
    args = parser.parse_args()
    if args.command == "new":
        path = seat_root(args.seat, create=True) / (args.kind + "-" + secrets.token_hex(12))
        path.mkdir(mode=0o700)
        print(path)
    elif args.command == "release":
        release(args.seat, args.path)
    elif args.command == "daily" and args.apply:
        daily(time.time())
    else:
        now = time.time()
        sweep_seats(now, args.apply)
        sweep_leftovers(now, args.apply)
        sweep_go(now, args.apply)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        raise SystemExit(str(error))
