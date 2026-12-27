"""QA-191: after Rex ended, members open in new tabs, and no pane that was there before gets text or keys (#8731).

Needs Rex and QA_CLI, as QA-130; the Rex server is the case's own. Rex starts the shell of a pane that a
person opens through login, which sets HOME back to that of the account. The folder in ZDOTDIR keeps this
shell off the person's own start files and history and gives it the private HOME; the case proves that in
the pane before it starts anything there."""
import json, os, pwd, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, NotTested, until
from member_states import reached
import restore_elsewhere  # Beside this file.

NAMES = ('worker', 'second')


def blocks(w, session):
    return sorted(set(re.findall(r'block:[0-9a-f-]+', w.rex('block', 'ls', '-s', session, '--json'))))


def own_pane(w):
    """The person opens a session by hand; its shell is that of the account."""
    out = w.rex('new', 'mine', '--cwd', w.work, '--json')
    found = re.search(r'block:[0-9a-f-]+', out)
    if not found:
        raise NotTested(out)
    pane = found.group(0)
    time.sleep(2)
    code, out = w.rask(pane, 'env; echo "RUNS=$(command -v claude) $(command -v tmt)"')
    got = dict(line.split('=', 1) for line in out.splitlines() if '=' in line)
    if (got.get('HOME'), got.get('TMT_HOME'), got.get('REX_SERVER'), got.get('RUNS')) != (w.home, w.home + '/tmt', w.url(), f'{w.bin}/claude {w.bin}/tmt') \
            or got.get('TMUX') or got.get('HISTFILE') or got.get('TMT_GO_TEST_TMUX_GUARD') != w.guard:
        raise NotTested('the pane that a person opens is not private:\n' + out[:1500])
    wrong = W.strangers(w.rask(pane, W.RESOLVE)[1], w.bin)
    if wrong:
        raise NotTested(f'that pane reaches programs of the person: {wrong}')
    return pane


def begin(w):
    if not pwd.getpwuid(os.getuid()).pw_shell.endswith('zsh'):
        raise NotTested('needs an account with zsh: ZDOTDIR keeps only that shell private')
    start = w.root + '/zdot'
    os.mkdir(start)
    for name in ('.zshenv', '.zprofile', '.zshrc'):  # The last one also follows /etc/zshrc, which sets a history file.
        with open(f'{start}/{name}', 'w') as file:
            file.write(f"export PATH='{w.env['PATH']}' REX_SERVER='{w.url()}' HOME='{w.home}'; unset HISTFILE TMUX TMUX_PANE\n")
    w.env['ZDOTDIR'] = start
    w.start_rex()
    w.rprivate()
    restore_elsewhere.approve(w)
    pane = own_pane(w)
    w.rtype(pane, 'tmt run --save worker claude')
    until('worker to start', lambda: w.agent('worker'), 25)
    hosts = json.loads(w.must('host', 'templates', '--json'))['hosts']
    argv = next((h['launch']['argv'] for h in hosts if h['host'] == 'rex'), None)
    if not argv:
        raise NotTested('TMT has no launch template for Rex')
    code, out = w.run(*[{'{session}': 'work', '{command}': 'tmt run --save second codex'}.get(x, x) for x in argv])
    if code:
        raise NotTested(out)
    until('second to start', lambda: w.agent('second'), 25)
    first = {name: w.agent(name) for name in NAMES}
    for name in NAMES:
        w.must('talk', name, f'before for {name}', '--detach', '--no-reply')
        until('the first turn', lambda: w.turns(first[name]['session']))
    restore_elsewhere.saved(w, first)
    return pane, first, {name: w.identity(name)['pane'] for name in NAMES}


def back(w, first, said):
    """Everybody runs once in Rex, with the old conversation, and gets a message."""
    reached('the team', lambda: all(restore_elsewhere.running(w, one) for one in first.values()), 25)
    time.sleep(2)
    for name, one in first.items():
        good = len(restore_elsewhere.running(w, one)) == 1 and (w.identity(name) or {}).get('host') == 'rex'
        w.check(good, f'{name} runs in Rex, once, with its conversation', (w.identity(name), said[-900:]))
        w.must('talk', name, f'after for {name}', '--detach', '--no-reply', '--urgent')
        reached('the message', lambda: w.deliveries(f'after for {name}'), 15)
        w.check(len(w.deliveries(f'after for {name}')) == 1, f'a message reaches {name}, once')
    w.check(len(w.agents()) == len(first), 'nobody else runs', w.agents())


def screen(w, pane):
    """What the pane of a member shows. TMT names a pane rex_<hex>, Rex names it block:<uuid>."""
    h = pane.removeprefix('rex_')
    shown = w.rscreen(f'block:{h[:8]}-{h[8:12]}-{h[12:16]}-{h[16:20]}-{h[20:]}')
    if not shown.strip():
        raise NotTested(f'the screen of {pane} cannot be read')
    return shown


def left_alone(w, first, was, before, said):
    """A pane that was there before the restore gets no text and no key: a person may have typed in it."""
    back(w, first, said)
    for name, pane in was.items():
        now = screen(w, pane)
        w.check(now == before[name], f'the old pane of {name} is as it was before the restore', (before[name][-500:], now[-900:]))
        w.check((w.identity(name) or {}).get('pane') not in was.values(), f'{name} is in a new tab', (was, w.identity(name)))
    pids = {a['pid'] for a in w.agents()}
    restore_elsewhere.restore(w, 'rex')
    time.sleep(4)
    w.check({a['pid'] for a in w.agents()} == pids and len(pids) == len(first), 'a second restore starts nobody', w.agents())


def same(host=None):
    """Rex ends and starts again; with another host the team is there in between."""
    def case(w):
        _, first, was = begin(w)
        if host:
            restore_elsewhere.lose(w, True)
            restore_elsewhere.restore(w, host)
            until('the team in the other host', lambda: all((w.identity(name) or {}).get('host') == host and w.agent(name) for name in NAMES), 30)
            restore_elsewhere.saved(w, first)
        restore_elsewhere.lose(w, True)
        time.sleep(6)
        before = {name: screen(w, pane) for name, pane in was.items()}
        left_alone(w, first, was, before, restore_elsewhere.restore(w, 'rex'))
    return case


def typed(seconds):
    """Words typed this long after the shell started again."""
    def case(w):
        pane, first, was = begin(w)
        restore_elsewhere.lose(w, True)
        began = time.time()
        time.sleep(seconds)
        w.rtype(pane, 'my own words', enter=False)
        print(f'     typed {time.time() - began:.1f} s after Rex was there again')
        until('the words', lambda: w.rscreen(pane).rstrip().endswith('my own words'))
        before = {name: screen(w, one) for name, one in was.items()}
        if 'my own words' not in before['worker']:
            raise NotTested('the words are not in the pane of worker')
        left_alone(w, first, was, before, restore_elsewhere.restore(w, 'rex'))
    return case


def refused(w):
    """The person answers q to the question of the restore."""
    _, first, was = begin(w)
    restore_elsewhere.lose(w, True)
    time.sleep(6)
    before = {name: screen(w, pane) for name, pane in was.items()}
    said = restore_elsewhere.restore(w, 'rex', refuse=True)
    time.sleep(4)
    w.check(w.exit == 1 and 'Nothing was restored' in said, 'it says that nothing was restored, with exit code 1', (w.exit, said[-600:]))
    w.check(not w.agents(), 'q starts nobody', w.agents())
    left_alone(w, first, was, before, restore_elsewhere.restore(w, 'rex'))


if __name__ == '__main__':
    W.World = RexWorld
    W.main({'same': same(), 'after-tmux': same('tmux'), 'after-built-in': same('pty'), 'refused': refused, 'typed-1s': typed(.5), 'typed-2s': typed(2), 'typed-4s': typed(3.9), 'typed-6s': typed(6)}, __doc__)
