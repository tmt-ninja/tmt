"""QA-121: a running member moves between tmux and the built-in host, and back, and loses nothing."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until

NOTE, OPEN = 'remember the blue door', 'open question'


def notes(w):
    path = w.must('notes', 'path', '--identity', 'worker').strip()
    os.makedirs(os.path.dirname(path), exist_ok=True)
    return path


def team(w, host):
    """A member with a conversation, notes, a squad, a job and a request that it has not answered."""
    w.member('worker', host=host)
    w.squad('qa', 'worker')
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '6h', 'job text', '--identity', 'worker')
    with open(notes(w), 'w') as book:
        book.write(NOTE + '\n')
    w.must('talk', 'worker', OPEN, '--detach')
    first = w.agent('worker')
    until('the open question', lambda: w.deliveries(OPEN), 15)
    time.sleep(1)
    return first


def move(w, host):
    if host == 'tmux':
        return typed(w)
    return w.tmt('resume', 'worker', '--move', '--host', 'pty')


def typed(w):
    """The agent takes the pane, so the command has no end to wait for."""
    pane = w.pane()
    w.type(pane, 'tmt resume worker --move')
    time.sleep(1)
    return None, lambda: w.screen(pane)


def running(w, first):
    return [a for a in w.agents() if a['session'] == first['session']]


def arrived(w, first, host, before, said):
    try:
        until('the member in its new place', lambda: (w.identity('worker') or {}).get('host') == host
              and any(a['pid'] not in before for a in running(w, first)), 25, Failed)
    except Failed:
        pass
    time.sleep(1)
    known, live = w.identity('worker'), running(w, first)
    seen = f'{known} {live}\n{said() if callable(said) else said}'
    good = w.check(known['host'] == host and len(live) == 1 and live[0]['pid'] not in before, f'it runs in {host}, once, with its conversation', seen)
    w.check(len(w.agents()) == 1, 'no other agent runs', w.agents())
    return good


def kept(w, first, place):
    w.check(open(notes(w)).read() == NOTE + '\n', f'{place}: its notes are the same')
    w.check('worker' in w.must('ops', 'squad', 'ls'), f'{place}: it is in its squad')
    w.check('job text' in w.must('ops', 'squad', 'cron', 'ls'), f'{place}: its job is there')
    w.check(OPEN in w.must('inbox', '--identity', 'worker'), f'{place}: the open request waits for its answer')
    w.must('talk', 'worker', f'hello in {place}', '--detach')
    try:
        until('the message', lambda: w.deliveries(f'hello in {place}'), 15, Failed)
    except Failed:  # Late and lost are two faults (#9371): wait on to tell which one it is.
        try:
            until('the message', lambda: w.deliveries(f'hello in {place}'), 100, Failed)
            word = 'it came later than 15 s'
        except Failed:
            word = 'it did not come within 115 s'
        w.check(False, f'{place}: a message arrives within 15 s', f"{word}\n{w.tmt('ls')[1]}\n{w.tmt('inbox', '--identity', 'worker', '--json')[1][:2500]}")
    time.sleep(2)
    w.check(len(w.deliveries(f'hello in {place}')) == 1, f'{place}: a message arrives once', w.deliveries(f'hello in {place}'))


def trip(*hosts):
    def case(w):
        first = team(w, hosts[0])
        for host in hosts[1:]:
            before = {a['pid'] for a in w.agents()}
            code, said = move(w, host)
            if code:
                w.check(False, f'the move to {host} is accepted', said)
            if not arrived(w, first, host, before, said):
                return
            kept(w, first, host)
    return case


def broken(start, end):
    """The provider cannot start in the new place. The member must not be in two places or in none."""
    def case(w):
        first = team(w, start)
        repair = w.break_provider('claude')
        code, said = move(w, end)
        time.sleep(8)
        live = running(w, first)
        seen = f'exit {code}\n{said() if callable(said) else said}'
        w.check(len(live) <= 1, 'it does not run twice', live)
        repair()
        if live:
            w.check(live[0]['pid'] == first['pid'], 'it still runs in the old place', seen)
        else:
            if end == 'pty':
                w.check(code not in (0, None), 'the failed move says so', seen)
            w.follow(first, seen)
            if not running(w, first):
                return
        kept(w, first, 'after it')
    return case


if __name__ == '__main__':
    main({'from-tmux': trip('tmux', 'pty', 'tmux'), 'from-built-in': trip('pty', 'tmux', 'pty'),
          'broken-built-in': broken('tmux', 'pty'), 'broken-tmux': broken('pty', 'tmux')}, __doc__)
