"""QA-195: after a loss a restore brings the team back in another host, and later back again (#8731).

The variants with Rex need Rex and QA_CLI, as QA-130; their Rex server is the case's own."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, Failed, NotTested, until
from moving import NOTE, OPEN, notes, running  # Beside this file.

TEAM = {'worker': ('claude', '--permission-mode plan'), 'second': ('codex', '--sandbox read-only')}
TITLES = {'pty': 'the built-in host', 'tmux': 'tmux', 'rex': 'Rex'}


class Place:
    """A terminal of the person in one host."""

    def __init__(self, w, host):
        self.w, self.rex = w, host == 'rex'
        self.at = w.block() if self.rex else w.pane()
        time.sleep(1)

    def type(self, line):
        (self.w.rtype if self.rex else self.w.type)(self.at, line)

    def text(self):
        return (self.w.rscreen if self.rex else self.w.screen)(self.at)


def approve(w):
    """The person approves the Rex driver once, as the refusal of a restore says."""
    place = Place(w, 'rex')
    place.type('tmt driver install rex')
    for _ in range(3):
        time.sleep(2)
        if re.search(r'(\[[Yy]/[Nn]\]|\?):?\s*$', place.text()):
            place.type('y')
    if 'rex' not in w.must('driver', 'ls'):
        raise NotTested(place.text())


def begin(w, host):
    """Two members with start options, one in another folder and with everything that a member can own."""
    folder = w.work + '/deep'
    os.makedirs(folder, exist_ok=True)
    for name, (provider, options) in TEAM.items():
        line = f'cd {folder if name == "worker" else w.work} && tmt run {"--host pty " if host == "pty" else ""}--save {name} {provider} {options}'
        if host == 'pty':
            code, out = w.run('/bin/sh', '-c', line)
            if code:
                raise NotTested(out)
        else:
            Place(w, host).type(line)
        until(f'{name} to start', lambda: w.agent(name))
        w.must('talk', name, 'first turn', '--detach', '--no-reply')
        until('its first turn', lambda: w.turns(w.agent(name)['session']))
    w.squad('qa', *TEAM)
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '6h', 'job text', '--identity', 'worker')
    w.must('digest', 'worker', '7m')
    with open(notes(w), 'w') as book:
        book.write(NOTE + '\n')
    w.must('talk', 'worker', OPEN, '--detach')
    until('the open question', lambda: w.deliveries(OPEN), 15)
    first = {name: w.agent(name) for name in TEAM}
    started_right(w, first, NotTested)
    saved(w, first)
    return first


def saved(w, first):
    """Hooks save the workspace at most once in 30 seconds; then each member has a turn."""
    time.sleep(32)
    for name in first:
        w.must('talk', name, 'so that it is saved', '--detach', '--no-reply', '--urgent')
    time.sleep(4)
    print('     saved:\n       ' + '\n       '.join(w.tmt('workspace', 'ls')[1].splitlines()[:12]))


def started_right(w, first, fault=None):
    """Each agent has the options that the person gave it."""
    seen = {name: [w.programs().get(a['pid'], '') for a in running(w, one)] for name, one in first.items()}
    good = all(len(lines) == 1 and TEAM[name][1] in lines[0] for name, lines in seen.items())
    if fault and not good:
        raise fault(f'control: {seen}')
    return good, seen


def lose(w, uses_rex):
    """What a restart of the computer ends."""
    w.end_everything()
    if uses_rex:
        w.start_rex()


def restore(w, host, asked_for=False, refuse=False):
    """The person types the command once in a terminal of the new host, and answers yes where it asks.

    With asked_for they do not name the host, but choose "everybody in HOST" at the question. With refuse they answer q to it."""
    place = Place(w, 'tmux' if host == 'pty' else host)
    done = f'{w.root}/restored-{len(os.listdir(w.root))}'
    place.type(f'tmt workspace restore{"" if asked_for else " --host " + host}; echo $? >{done}')
    asked, chosen = 0, not asked_for
    for _ in range(300):
        if os.path.exists(done) and open(done).read().strip():
            break
        shown = place.text()
        if not chosen and 'Which one?' in shown:
            label = 'built-in' if host == 'pty' else host
            number = re.search(rf'^\s*(\d+)\s+everybody in {label}\b', shown, re.M)
            if not number:
                place.type('q')
                raise Failed(f'the question does not offer everybody in {label}:\n{shown[-1500:]}')
            place.type(number[1])
            chosen = True
            time.sleep(1)
        elif not asked_for and not asked and shown.rstrip().endswith('Enter = yes, q = stop]'):
            asked += 1  # The list of what opens, with one question: Enter opens it, q opens nothing.
            place.type('q' if refuse else '')
            time.sleep(1)
        elif re.search(r'(\[[Yy]/[Nn]\]|\?):?\s*$', shown) and asked < 3:
            asked += 1
            place.type('y')
            time.sleep(1)
        time.sleep(.2)
    else:
        raise Failed(f'the restore does not end:\n{place.text()[-1500:]}')
    said, w.exit = place.text(), int(open(done).read())
    print(f'     {"the question, " if asked_for else "--host "}{host}: exit {open(done).read().strip()}, {asked} answers\n       ' + '\n       '.join(line for line in said.splitlines()[-14:] if line.strip()))
    for block in re.findall(r'block:[0-9a-f-]+', ' '.join(w.rex('block', 'ls', '-s', name, '--json', may_fail=True) or '' for name in ('tmt', 'work'))) if host == 'rex' and 'failed' in said else ():
        print(f'     {block}:\n       ' + '\n       '.join(w.rscreen(block).strip().splitlines()[-8:]))
    return said


def there(w, first, host, said):
    """Everybody runs once in this host, as they were started, and has all that they own."""
    where = TITLES[host]
    try:
        until('the team', lambda: all(len(running(w, one)) == 1 for one in first.values()), 25, Failed)
    except Failed:
        pass
    time.sleep(2)
    for name, one in first.items():
        w.check(len(running(w, one)) == 1 and (w.identity(name) or {}).get('host') == host, f'{name} runs in {where}, once, with its conversation', (w.identity(name), running(w, one), said[-900:]))
    w.check(len(w.agents()) == len(first), f'{where}: nobody else runs', w.agents())
    good, seen = started_right(w, first)
    w.check(good, f'{where}: each has its start options', seen)
    w.check(open(notes(w)).read() == NOTE + '\n', f'{where}: the notes are the same')
    squads = w.must('ops', 'squad', 'ls')
    w.check(all(name in squads for name in first), f'{where}: both are in their squad', squads)
    w.check('job text' in w.must('ops', 'squad', 'cron', 'ls'), f'{where}: the job is there')
    w.check('7m' in w.must('digest', 'status'), f'{where}: the Digest setting is the same', w.must('digest', 'status')[:600])
    w.check(OPEN in w.must('inbox', '--identity', 'worker'), f'{where}: the open request waits for its answer')
    for name, one in first.items():
        text = f'hello {name} in {host} {time.time():.0f}'
        w.must('talk', name, text, '--detach', '--no-reply', '--urgent')
        try:
            until('the message', lambda: w.deliveries(text), 15, Failed)
        except Failed:  # Late or lost: that decides what is wrong.
            print('     no message after 15 s:', w.tmt('ls', '--', name)[1], w.tmt('x', '--identity', 'qa-person', '--json')[1][:1500])
            for more in range(60):
                if w.deliveries(text):
                    break
                time.sleep(1)
            print(f'     it came {more} s later' if w.deliveries(text) else '     it did not come in 75 s either')
            w.check(False, f'{where}: a message reaches {name} in 15 s')
            continue
        time.sleep(1)
        got = [row['session'] for row in w.rows('turns') + w.rows('hooks') if text in row.get('text', '') + row.get('output', '').split('Still waiting for your reply')[0]]
        w.check(len(w.deliveries(text)) == 1 and got[:1] == [one['session']], f'{where}: a message reaches {name}, once', (w.deliveries(text), got, one['session']))


def trip(*hosts, asked_for=False):
    def case(w):
        first = begin(w, hosts[0])
        for host in hosts[1:]:
            lose(w, 'rex' in hosts)
            there(w, first, host, restore(w, host, asked_for))
            saved(w, first)
        again = {a['pid'] for a in w.agents()}
        restore(w, hosts[-1], asked_for)
        time.sleep(4)
        w.check({a['pid'] for a in w.agents()} == again, 'a second restore starts nobody twice', w.agents())
    return case


def halfway(old, new):
    """One provider does not start at the restore; after its repair the same command brings the rest, once."""
    def case(w):
        first = begin(w, old)
        lose(w, False)
        repair = w.break_provider('codex')
        said = restore(w, new)
        w.check('second' in said, 'the member that did not come is named', said[-900:])
        w.check(len(running(w, first['worker'])) == 1, 'the other one runs')
        w.check(w.exit, 'and the exit code says that somebody is missing', w.exit)
        repair()
        said = restore(w, new)
        w.check(w.exit == 0, 'after the repair the same command ends well', (w.exit, said[-900:]))
        there(w, first, new, said)
        again = {a['pid'] for a in w.agents()}
        restore(w, new)
        time.sleep(4)
        w.check({a['pid'] for a in w.agents()} == again, 'and once more starts nobody', w.agents())
    return case


def elder(old, new):
    """The new host has a workspace of its own from before: the others still come, or each is named with an exit code."""
    def case(w):
        line = f'tmt run {"--host pty " if new == "pty" else ""}--save elder claude'
        if new == 'pty':
            w.must(*line.split()[1:])
        else:
            Place(w, new).type(line)
        until('elder to start', lambda: w.agent('elder'))
        w.must('talk', 'elder', 'first turn', '--detach', '--no-reply')
        own = w.agent('elder')
        saved(w, {'elder': own})
        first = begin(w, old)
        lose(w, False)
        said = restore(w, new)
        everybody = {**first, 'elder': own}
        try:
            until('everybody', lambda: all(running(w, one) for one in everybody.values()), 20, Failed)
        except Failed:
            pass
        time.sleep(2)
        missing = [name for name, one in everybody.items() if len(running(w, one)) != 1]
        print(f'     not running: {missing}')
        w.check(all(name in said for name in missing), 'each member that did not come is named', said[-900:])
        w.check(not missing or w.exit, 'and the exit code says that somebody is missing', (w.exit, missing))
        w.check('elder' not in missing and (w.identity('elder') or {}).get('host') == new, f'elder runs in {TITLES[new]}, once')
        w.check(not missing, f'one restore brings everybody to {TITLES[new]}', (missing, said[-900:]))
    return case


if __name__ == '__main__':
    def ready(hosts, run):
        def case(w):
            if 'rex' in hosts:
                w.start_rex()
                w.rprivate()
                approve(w)
            run(w)
        return case
    names = {'tmux': 'tmux', 'built-in': 'pty', 'rex': 'rex'}
    ways = {name: None for name in (
        'tmux-to-built-in', 'tmux-to-rex', 'built-in-to-tmux', 'built-in-to-rex', 'rex-to-tmux', 'rex-to-built-in',
        'asked-tmux-to-built-in', 'asked-tmux-to-rex', 'asked-built-in-to-tmux', 'asked-built-in-to-rex', 'asked-rex-to-tmux', 'asked-rex-to-built-in')}
    for way in ways:
        old, new = (names[word] for word in way.removeprefix('asked-').split('-to-'))
        ways[way] = ready((old, new), trip(old, new, old, asked_for=way.startswith('asked-')))
    W.World = RexWorld if any('rex' in word for word in sys.argv[1:2]) else W.World
    W.main({**ways, 'halfway-built-in': halfway('tmux', 'pty'), 'halfway-tmux': halfway('pty', 'tmux'),
            'halfway-same-built-in': halfway('pty', 'pty'), 'halfway-same-tmux': halfway('tmux', 'tmux'),
            'elder-built-in': elder('tmux', 'pty'), 'elder-tmux': elder('pty', 'tmux')}, __doc__)
