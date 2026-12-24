"""QA-132: no scheduled job is lost when many are due together, over a sleep, or after a stop and a start."""
import json, os, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import NotTested, main, until

MANY, SLOW = 16, 5  # Together they need more than a minute.


def job(w, text, *schedule):
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', *schedule, text, '--identity', 'worker')


def team(w):
    w.member('worker')
    w.squad('qa', 'worker')


def clock(w):
    w.type(w.pane(), 'tmt tick run')
    until('the clock', lambda: json.loads(w.must('tick', 'status', '--json')).get('state') == 'running')


def minute(ahead):
    """The start of a later minute, and its name in a daily schedule."""
    at = (int(time.time()) // 60 + ahead) * 60
    return at, time.strftime('%H:%M', time.localtime(at))


def together(w):
    team(w)
    at, name = minute(3)
    texts = [f'together-{n:02}-end' for n in range(MANY)]
    for text in texts:
        job(w, text, '--at', name)
    clock(w)
    if time.time() > at - 5:
        raise NotTested('the setup took too long')
    # A loaded computer: each command that the clock starts takes some seconds.
    os.rename(w.bin + '/tmt', w.bin + '/tmt-real')
    with open(w.bin + '/tmt.next', 'w') as slow:
        slow.write(f'#!/bin/sh\nsleep {SLOW}\nexec "{w.bin}/tmt-real" "$@"\n')
    os.chmod(w.bin + '/tmt.next', 0o755)
    os.rename(w.bin + '/tmt.next', w.bin + '/tmt')
    time.sleep(max(0, at - time.time()))
    until('the first job', lambda: any(w.deliveries(text) for text in texts), 60)
    count = lambda: [len(w.deliveries(text)) for text in texts]
    end = at + 240
    while time.time() < end and not all(count()):
        time.sleep(1)
    w.check(all(count()), 'every job that was due in that minute ran', count())
    time.sleep(70)
    w.check(max(count()) == 1, 'none ran twice', count())


def slept(w):
    team(w)
    at, name = minute(2)
    job(w, 'over-the-sleep', '--at', name)
    job(w, 'each-minute', '--every', '1m')
    clock(w)
    if time.time() > at - 5:
        raise NotTested('the setup took too long')
    asleep = [pid for pid in w.programs()]
    for pid in asleep:
        os.kill(pid, signal.SIGSTOP)
    time.sleep(at + 390 - time.time())  # A clock that forgets looks back five minutes.
    if w.deliveries('over-the-sleep'):
        raise NotTested('the job ran during the sleep')
    woke, before = time.time(), len(w.deliveries('each-minute'))
    for pid in asleep:
        os.kill(pid, signal.SIGCONT)
    time.sleep(100)
    w.check(len(w.deliveries('over-the-sleep')) == 1, 'the job that was due during the sleep runs once', w.deliveries('over-the-sleep'))
    seen = [round(t - woke) for t in w.deliveries('each-minute')[before:]]
    w.check(1 <= len(seen) <= 3, 'the job of each minute runs once for the whole sleep, then each minute', seen)


def stop_start(w):
    team(w)
    job(w, 'after-the-stop', '--every', '1m')
    w.must('service', 'start')
    state = lambda: json.loads(w.must('tick', 'status', '--json')).get('state')
    until('the clock', lambda: state() == 'running')
    lost = []
    for pause in (0, .3, .6, .9, 1.2, 1.5, 2, 3):
        w.must('service', 'stop')
        time.sleep(pause)
        code, out = w.tmt('service', 'start')
        now = state()
        time.sleep(3)  # Time for a clock that already decided to end.
        if code or now != 'running' or state() != 'running':
            lost.append((pause, code, now, out[:200]))
            w.tmt('service', 'start')
            until('the clock', lambda: state() == 'running', 30)
    w.check(not lost, 'a start right after a stop leaves a clock that runs', lost)
    before = len(w.deliveries('after-the-stop'))
    try:
        until('the job', lambda: len(w.deliveries('after-the-stop')) > before, 130)
        w.check(True, 'the job runs again')
    except NotTested:
        w.check(False, 'the job runs again', w.tmt('service', 'status')[1])


if __name__ == '__main__':
    main({'together': together, 'slept': slept, 'stop-start': stop_start}, __doc__)
