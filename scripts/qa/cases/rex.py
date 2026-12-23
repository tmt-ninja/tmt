"""QA-130: Rex as a host: a member lives in a pane of a private Rex server, restarts with it, and moves.

Needs Rex on this computer. The Rex server is the case's own: own HOME, state, configuration and
socket; every REX_ variable of the caller is dropped, and a pane proves it before a member starts.
QA_CLI is the folder of an unpacked tmt-cli archive; the case gives it the layout of an installed
release inside its own folder, because only an installed release offers its Rex driver."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, Failed, NotTested, until
import moving  # Beside this file.


def start(w, name='worker', provider='claude'):
    pane = w.block()
    w.rtype(pane, f'tmt run --save {name} {provider}')
    until(f'{name} to start', lambda: w.agent(name), 20)
    time.sleep(.7)
    return pane


def alive(w, first):
    return [a for a in w.agents() if a['session'] == first['session']]


def restart(kill):
    """Rex ends and comes back; two members resume in each other's old pane and stay themselves."""
    def case(w):
        a, b = start(w), start(w, 'second', 'codex')
        ran = {n: w.agent(n) for n in ('worker', 'second')}
        w.stop_rex(kill)
        time.sleep(1)
        w.must('talk', 'worker', 'sent while Rex was down', '--detach')
        w.start_rex()
        time.sleep(1)
        w.check(not w.agents() and w.must('ls').count('tmt resume') == 2, 'after the restart nobody is bound to an old pane', w.must('ls'))
        w.rtype(a, 'tmt resume second'); w.rtype(b, 'tmt resume worker')
        try:
            until('both members', lambda: all(alive(w, first) for first in ran.values()), 20, Failed)
        except Failed:
            pass
        time.sleep(1)
        w.check(all(len(alive(w, first)) == 1 for first in ran.values()), 'both run once, with their conversation', w.agents())
        for name, first in ran.items():
            w.must('talk', name, f'only for {name}', '--detach'); time.sleep(2.5)
            w.check([t['session'] for t in w.turns() if f'only for {name}' in t['text']] == [first['session']], f'a message for {name} reaches {name}, once')
        w.check('sent while Rex was down' in w.must('inbox', '--identity', 'worker') or w.deliveries('sent while Rex was down'), 'the message from the time without Rex is not lost')
    return case


def moves(*hosts):
    def move(w, host):
        if host == 'pty':
            return w.tmt('resume', 'worker', '--move', '--host', 'pty')
        if host == 'tmux':
            return moving.typed(w)
        pane = w.block()
        w.rtype(pane, 'tmt resume worker --move')
        time.sleep(1)
        return None, lambda: w.rscreen(pane)

    def case(w):
        ordinary = w.member
        if hosts[0] == 'rex':
            w.member = lambda name, host=None: start(w, name)
        moving.move = move
        try:
            moving.trip(*hosts)(w)
        finally:
            w.member = ordinary
    return case


def close(provider):
    """TMT opened the pane, so `tmt stop --close` closes it."""
    def case(w):
        w.rask(w.block(), 'tmt ls')
        shipped = next(h for h in json.loads(w.must('host', 'templates', '--json'))['hosts'] if h['host'] == 'rex')
        code, out = w.run(*[{'{session}': 'work', '{command}': f'tmt run --save worker {provider}'}.get(x, x) for x in shipped['launch']['argv']])
        if code:
            raise NotTested(out)
        until('worker to start', lambda: w.agent('worker'), 20)
        time.sleep(1.5)
        before = len(w.rex('block', 'ls', '-s', 'work').splitlines())
        code, out = w.tmt('stop', 'worker', '--close')
        time.sleep(1)
        w.check(not w.agents(), 'the agent ended')
        w.check(code == 0 and len(w.rex('block', 'ls', '-s', 'work').splitlines()) == before - 1, 'the pane that TMT opened is closed', out)
    return case


def marks(damage):
    """The driver's own file is lost or damaged while a member runs."""
    def case(w):
        pane = start(w)
        first, path = w.agent('worker'), w.home + '/tmt/driver-state/rex/markers.json'
        if damage:
            open(path, 'w').write('{broken')
        else:
            os.remove(path)
        said = w.must('ls')
        w.check('warning' in said, '`tmt ls` says that something is wrong', said)
        w.check('↻ tmt resume worker' not in said, '`tmt ls` does not offer to resume a member that runs', said)
        w.check(len(alive(w, first)) == 1, 'the agent runs on')
        w.rtype(pane, '/exit')
        until('the agent to end', lambda: not w.agents(), 10)
        time.sleep(1)
        # The person does what TMT names, in the member's own pane, up to three commands.
        line, tried = 'tmt resume worker', []
        while line and len(tried) < 3 and not alive(w, first):
            w.rtype(pane, 'clear'); time.sleep(.5)
            w.rtype(pane, line); tried.append(line); time.sleep(6)
            said = w.rscreen(pane).split(line, 1)[-1]
            if 'delete it' in said and os.path.exists(path):
                os.remove(path); tried.append('delete the file'); line = 'tmt resume worker'; continue
            line = next((n for n in re.findall(r'tmt (?:name --save worker|unbind|resume (?:--\w+ )*(?:-- )?worker)', said) if n not in tried), None)
        w.check(len(alive(w, first)) == 1, 'the commands that TMT names bring the same conversation back', f'{tried}\n{said}')
    return case


VARIANTS = {'restart': restart(False), 'crash': restart(True), 'tmux-and-back': moves('tmux', 'rex', 'tmux'), 'built-in-and-back': moves('rex', 'pty', 'rex'),
            'close-claude': close('claude'), 'close-codex': close('codex'), 'marks-lost': marks(False), 'marks-damaged': marks(True)}

if __name__ == '__main__':
    def ready(run):
        def case(w):
            w.start_rex(); w.rprivate(); run(w)
        return case
    W.World = RexWorld
    W.main({name: ready(run) for name, run in VARIANTS.items()}, __doc__)
