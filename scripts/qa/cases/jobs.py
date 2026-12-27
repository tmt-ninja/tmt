"""QA-109: a scheduled job goes on after the board closes, the computer restarts and an upgrade."""
import json, os, re, shutil, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
import first_start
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


def extra(runs, regular):
    """The runs that are not at the job's own minute, which `regular` shows: those that make up for a gap."""
    return [at for at in runs if 8 < (at - regular) % 60 < 52]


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
    regular = ran(w)[-1]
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
    after = [t for t in ran(w) if t >= since]
    w.check(len(extra(after, regular)) <= 1, 'what was missed runs once, not once for each minute', [round(t - since) for t in after])
    steady(w, since)


def waiting(w):
    """Why a message waits: TMT's own reason for each one, and which reports of the member it got."""
    code, out = w.tmt('inbox', '--identity', 'worker', '--json')
    said = [(item['preview'][:20], item['delivery'], item['messageState']) for item in json.loads(out)['items']] if code == 0 else out
    print('what waits:', json.dumps(said, indent=1))
    print('reports:', [(row['event'], row.get('error')) for row in w.rows('hooks')])
    return [row['event'] for row in w.rows('hooks')]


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
            f'runs at {[round(t - since) for t in ran(w)]} s\n{waiting(w)}\n{w.tmt("service", "status")[1]}')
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


def says_so(stop):
    """The clock dies or hangs under an open board: the title says since when and how many jobs wait,
    and its Start brings another clock."""
    def case(w):
        w.member('worker')
        w.squad('qa', 'worker')
        for every, text in (('1m', TEXT), ('4h', 'second-job')):
            w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', every, text, '--identity', 'worker')
        w.must('config', 'set', 'service.mode', 'manual', '--global')
        holder = lambda: (json.loads(w.tmt('service', 'status', '--json')[1]).get('holder') or {}).get('pid')
        board = Terminal(w, 'tmt', 'ops', 'ui', cols=170)
        board.wait('Actions')
        time.sleep(1)
        board.send('\x1b')  # The welcome window takes the first click.
        old = until('the clock of the board', lambda: holder() in w.programs() and holder(), 70)
        time.sleep(6)
        title = lambda: board.text().splitlines()[0]
        if 'clock' in title():
            raise NotTested('control: the title speaks of the clock while it runs: ' + title())
        os.kill(old, stop)
        gone = r'(no clock for|clock silent for) \d+[sm] · 2 jobs wait · Start'
        try:
            until('the title', lambda: re.search(gone, title()), 60, Failed)
        except Failed:
            raise Failed('the title says since when there is no clock, that 2 jobs wait, and offers Start; it says: ' + title().strip()[-90:]) from None
        w.check(' ready' not in board.text(), 'nothing is called ready while no clock runs', board.text()[:600])
        board.clicked(*board.find('· Start'))
        board.wait('Start clock', 6)
        board.send('\r')
        until('another clock', lambda: holder() not in (None, old) and holder() in w.programs(), 12, Failed)
        until('the title to be calm again', lambda: 'clock' not in title(), 10, Failed)
        w.check(old not in w.programs(), 'the old clock is gone', w.programs())
    return case



def comes_back(stop):
    """An installed TMT in its normal mode: the clock dies or hangs, nobody does anything, another one
    comes and the missed job runs once. It installs a public release: only on a hosted runner."""
    def case(w):
        view, _ = first_start.install(w)
        if not view:
            return
        said = first_start.accept(view, 'clear; tmt setup; echo "setup: $?"', 'setup: ', 60)
        if 'setup: 0' not in said:
            raise NotTested('control: `tmt setup` does not succeed:\n' + said)
        # Under TMT's test guard the clock does not look into the folders of package managers, where a Mac has its tmux.
        if not os.path.exists('/usr/bin/tmux'):
            os.symlink(shutil.which('tmux'), w.home + '/.local/bin/tmux')
        if w.tmt('ops', '--version')[0]:
            w.must('extension', 'install', 'ops', '--yes', timeout=120)
        print('installed:', w.must('--version').strip(), '|', w.must('ops', '--version').strip(), flush=True)
        w.member('worker')
        w.squad('qa', 'worker')
        w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '1m', TEXT, '--identity', 'worker')
        status = lambda: json.loads(w.must('service', 'status', '--json'))
        holder = lambda: (status().get('holder') or {}).get('pid')
        board = Terminal(w, 'tmt', 'ops', 'ui', cols=170)
        board.wait('Actions')
        try:
            old = until('a clock that nobody started', holder, 90)
        except NotTested:
            seen = [json.dumps(status())]
            for n in range(3):  # Does the next action of an agent start it?
                began = time.time()
                w.must('talk', 'worker', f'hello-{n}', '--detach')
                time.sleep(6)
                seen.append(f'{time.time() - began:.1f} s after a message to the agent: {json.dumps(status())}')
            raise NotTested('control: no clock starts by itself:\n' + '\n'.join(seen) + f'\nload {os.getloadavg()}\n{board.text().splitlines()[0]}') from None
        if status()['mode'] != 'auto' or not more(w, 1, 130):
            raise NotTested('control: no job runs in auto mode:\n' + json.dumps(status()))
        time.sleep(5)
        title = lambda: board.text().splitlines()[0]
        if 'clock' in title():
            raise NotTested('control: the title speaks of the clock while it runs: ' + title())
        before, since = len(ran(w)), time.time()
        regular = ran(w)[-1]
        os.kill(old, stop)
        told, titles = [], []
        def back():
            if title() not in titles:
                titles.append(title())
            if re.search(r'(no clock|clock silent) for \d+[sm] · 1 jobs? waits? · Start', title()):
                told.append(round(time.time() - since))
            return holder() not in (None, old) and status()['state'] == 'running'
        try:
            until('another clock', back, 240, Failed)
        except Failed:
            raise Failed(f'another clock comes by itself; after 4 minutes: {json.dumps(status())}\n{title()}') from None
        took = round(time.time() - since)
        # A look every 30 seconds, and no start within a minute of the last one.
        w.check(took <= (100 if stop == signal.SIGKILL else 180), 'another clock comes by itself, soon', f'{took} s')
        w.check(told, 'meanwhile the title says since when there is none', f'back after {took} s; ' + ' / '.join(re.sub(r'.*\^G .', '', one).strip() for one in titles[:6]))
        until('the title to be calm again', lambda: 'clock' not in title(), 15, Failed)
        w.check(more(w, before + 1, 90), 'the missed job runs')
        more(w, before + 3, 150)
        after = ran(w)[before:]
        w.check(len(extra(after, regular)) <= 1, 'and it runs once, not once for each missed minute', [round(t - since) for t in after])
        steady(w, since)
    return case


if __name__ == '__main__':
    from page_upgrade import core1000
    main({'core1000': core1000, 'comes-back': comes_back(signal.SIGKILL), 'comes-back-after-a-hang': comes_back(signal.SIGSTOP), 'clock-gone': says_so(signal.SIGKILL), 'clock-hangs': says_so(signal.SIGSTOP), 'clock-crashed': clock_crashed, 'board-closed': board_closed, 'restarted': restarted, 'upgraded': upgraded(True), 'upgraded-mid-turn': upgraded(False)}, __doc__)
