#!/usr/bin/env python3
"""Manage disposable macOS seat directories and the shared Go build cache.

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
import stat
import subprocess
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
# The program itself, not an argument: a wrapper that waits to start Go uses no cache yet.
GO = r"^([^[:space:]]*/)?(go([0-9.]+)?|compile|link|vet)([[:space:]]|$)"
PGREP = "/usr/bin/pgrep"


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


def sweep_go(now, apply):
    if not CACHE.exists():
        return
    device = directory(CACHE, private=False).st_dev
    if not quiet(PGREP, "-f", GO):
        return report(CACHE, "keep", "Go active or unknown")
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
            info = entry.lstat()
            if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid()
                    or info.st_nlink != 1 or info.st_dev != device):
                continue
            total += info.st_blocks * 512
            if info.st_mtime < now - GO_IDLE and info.st_blocks:
                oldest.append((info.st_mtime_ns, entry, info))
    report(CACHE, "inventory", "allocated Go cache bytes", total)
    if total <= CAP or not oldest:
        return
    if not idle(CACHE):
        return report(CACHE, "keep", "busy or unknown")
    for _, entry, info in sorted(oldest):
        if total <= CAP:
            break
        size = info.st_blocks * 512
        report(entry, "eligible", "above soft cap and unused over 6h", size)
        if apply:
            if not quiet(PGREP, "-f", GO):
                return report(CACHE, "keep", "Go active or unknown")
            if entry.resolve() != entry or identity(entry.lstat()) != identity(info):
                return report(entry, "keep", "cache changed")
            entry.unlink()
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
            sweep_go(now, True)
            return
    report(ROOT, "preview", "first daily run for review")
    sweep_seats(now, False)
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
        sweep_go(now, args.apply)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        raise SystemExit(str(error))
