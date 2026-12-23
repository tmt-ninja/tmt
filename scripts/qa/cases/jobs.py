"""QA-109: a scheduled job goes on after the board closes, the computer restarts and an upgrade."""
import json, os, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, Terminal, main, until

TEXT = 'job-tick'


def ran(w):
    return w.deliveries(TEXT)


def build(w):
    w.member('worker')
    w.squad('qa', 'worker')
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '1m', TEXT, '--identity', 'worker')
    if w.tmt('service', 'status')[0] == 0:  # Only an installed TMT starts its clock by itself.
        w.must('service', 'start')
        return True
    return False


def more(w, count, seconds):
    try:
        until('the job', lambda: len(ran(w)) >= count, seconds, Failed)
        return True
    except Failed:
        return False


def steady(w, since=0):
    """Runs are a minute apart: none twice, none in a burst. The first one after a gap may be early."""
    at = [t for t in ran(w) if t >= since]
    gaps = [round(b - a) for a, b in zip(at, at[1:])]
    w.check(all(gap >= 45 for gap in gaps[1:]) and all(gap >= 5 for gap in gaps[:1]), 'the job runs once a minute, never twice', gaps)


def board_closed(w):
    background = build(w)
    board = Terminal(w, 'tmt', 'ops', 'ui')
    board.wait('Actions')
    if not more(w, 1, 130):
        raise NotTested('control: the job does not run while the board is open:\n' + w.tmt('tick', 'status')[1])
    board.close()
    until('the board to close', lambda: not any('tmt-ops' in name for name in w.programs().values()), 15)
    time.sleep(1)
    before = len(ran(w))
    w.check(more(w, before + 2, 160), 'the job runs two more times after the board was closed',
            f'{len(ran(w)) - before} more; background clock: {background}\n{w.tmt("tick", "status")[1]}')
    steady(w)


def clock(w):
    pane = w.pane()
    w.type(pane, 'tmt tick run')
    return pane


def restarted(w):
    build(w)
    clock(w)
    if not more(w, 1, 130):
        raise NotTested('control: the job does not run with a clock')
    w.end_everything()
    time.sleep(100)  # The computer is off while at least one run is due.
    pane, since = w.pane(), time.time()
    w.type(pane, 'tmt resume worker')
    until('the member', lambda: w.agent('worker'))
    if w.tmt('service', 'status')[0] == 0:
        w.must('service', 'start')
    else:
        clock(w)
    before = len(ran(w))
    w.check(more(w, before + 2, 160), 'the job goes on after the computer restarted', w.tmt('ops', 'squad', 'cron', 'ls')[1])
    w.check(len([t for t in ran(w) if since <= t < since + 45]) <= 1, 'missed runs do not arrive in a burst', [round(t - since) for t in ran(w)])
    steady(w, since)


def upgraded(settled):
    return lambda w: over_an_upgrade(w, settled)


def over_an_upgrade(w, settled):
    if not w.old:
        raise NotTested('needs --old: a folder with an older release')
    w.install(w.old)  # Nothing of the new version may touch the store before the upgrade.
    build(w)
    clock(w)
    if not more(w, 1, 130):
        raise NotTested('control: the job does not run with the old clock')
    if settled:
        time.sleep(5)  # Otherwise the upgrade meets the hook that reports the end of the member's turn.
    w.install(w.binaries)
    w.must('ls')
    if w.tmt('service', 'status')[0] == 0:
        # The old clock ends when it sees the new store. An installed TMT then starts its own by
        # itself; a build in a folder does not, so this does what a person does.
        until('the old clock to end', lambda: json.loads(w.must('tick', 'status', '--json')).get('state') == 'stopped', 90)
        w.must('service', 'start')
    before, since = len(ran(w)), time.time()
    w.check(more(w, before + 2, 160), 'the job goes on after the upgrade',
            f'runs at {[round(t - since) for t in ran(w)]} s; {w.tmt("ops", "squad", "cron", "ls")[1]}\n{w.tmt("service", "status")[1]}\n{w.tmt("inbox", "--identity", "worker")[1]}')
    steady(w)


def clock_crashed(w):
    """The clock that the board started dies while the board stays open. The steps are qa-claude-2's."""
    w.member('worker')
    w.squad('qa', 'worker')
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '1m', TEXT, '--identity', 'worker')
    if w.tmt('service', 'status')[0] == 0:
        w.must('config', 'set', 'service.mode', 'manual', '--global')  # The board starts the clock, as in a build without an installation.
    clocks = lambda: [pid for pid, line in w.programs().items() if ' tick run' in line]
    board = Terminal(w, 'tmt', 'ops', 'ui')
    board.wait('Actions')
    old = until('the clock of the board', clocks, 60)
    if not more(w, 1, 130):
        raise NotTested('control: the job does not run while the board is open:\n' + w.tmt('tick', 'status')[1])
    time.sleep(5)
    before = len(ran(w))
    for pid in old:
        os.kill(pid, signal.SIGKILL)
    w.check(more(w, before + 1, 180), 'the job runs again within 3 minutes after the clock crashed',
            f'clocks now: {clocks()}\n{w.tmt("tick", "status")[1]}\n{board.text()[:600]}')


if __name__ == '__main__':
    main({'clock-crashed': clock_crashed, 'board-closed': board_closed, 'restarted': restarted, 'upgraded': upgraded(True), 'upgraded-mid-turn': upgraded(False)}, __doc__)
