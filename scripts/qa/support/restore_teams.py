"""Small teams for QA-101 whose saved workspace is partial, replaced, damaged or half restored (#8959, #8960, #8948).

Each case gets a private World of restore_proof.py and returns (faults, what TMT said); no fault is right.
The rule behind all of them: after a restart, one plain restore brings back every member that was saved
and was not taken out on purpose, once, on the host where it was last."""
import glob, json, os, re, signal, sqlite3, time

WAIT = 25


def settled(w, ready, seconds=WAIT):
    end = time.time() + seconds
    while time.time() < end and not ready():
        time.sleep(.2)
    return ready()


def team(w, *members):
    w.install(w.new)
    w.private()
    for name, host in members:
        w.start(name, host, 'codex' if name[-1] in '24680' else 'claude', 'run')
    time.sleep(2)
    return {name: w.member(name) for name, _ in members}


def running(w, member):
    return [a for a in w.agents() if a['session'] == member['session']]


def judge(w, members, away=()):
    """Every member once, on its host; nobody of `away`."""
    settled(w, lambda: all(running(w, m) for m in members.values()), 15)
    time.sleep(1.5)
    faults = []
    for name, m in members.items():
        copies, now = len(running(w, m)), w.member(name)
        if copies != 1:
            faults.append(f'{name} runs {copies} times')
        elif now['host'] != m['host']:
            faults.append(f'{name} is on {now["host"]}, was on {m["host"]}')
    return faults + [f'{name} was taken out on purpose and came back' for name, m in away if running(w, m)]


def shell(w):
    """The first terminal after a restart."""
    if w.run('tmux', '-S', w.sock, 'list-sessions')[0]:
        return w.tmux('new-session', '-d', '-s', '0', '-x', '200', '-y', '60', '-P', '-F', '#{pane_id}', '/bin/sh')
    return w.tmux('new-window', '-d', '-P', '-F', '#{pane_id}', '/bin/sh')


def saved(w):
    return '\n'.join(w.run('tmt', 'workspace', 'ls', *option)[1] for option in (['--socket', w.sock], ['--host', 'pty']))


def partial(w):
    """Most of the team came back by hand, that team was saved, and the computer went down again."""
    members = team(w, *((f'T{n}', 'tmux') for n in range(1, 7)), *((f'P{n}', 'pty') for n in range(1, 5)))
    w.kill_all()
    for n in range(1, 6):  # Five: more than half, also when the last save has not come yet.
        w.type(shell(w), f'tmt resume T{n}')
        settled(w, lambda: running(w, members[f'T{n}']))
    for n in range(1, 4):
        w.run('tmt', 'resume', '--host', 'pty', f'P{n}')
    time.sleep(4)
    before = saved(w)
    w.kill_all()
    said = w.restore()
    return judge(w, members), before + said


def newteam(w):
    """After a restart the person starts two new members first, and restores then."""
    members = team(w, ('Old1', 'tmux'), ('Old2', 'tmux'))
    w.kill_all()
    for name in ('New3', 'New4'):
        w.start(name, 'tmux', 'claude', 'run', shell(w))
        members[name] = w.member(name)
    time.sleep(3)
    said = w.restore()
    return judge(w, members), said


def unbound(host):
    def case(w):
        members = team(w, ('Stay1', host), ('Leave2', host), *([('Stay3', host)] if host == 'pty' else []))
        away = members.pop('Leave2')
        pane = w.pane.get('Leave2')
        if host == 'pty':
            pane = shell(w)
            w.type(pane, 'tmt attach Leave2')
            time.sleep(2)
        w.type(pane, 'sh:tmt unbind')
        if not settled(w, lambda: not (w.member('Leave2') or {}).get('host')):
            raise RuntimeError(f'not tested: tmt unbind did not detach the member: {w.screen(pane)[-600:]}')
        w.type(pane, '/exit')
        settled(w, lambda: not running(w, away))
        time.sleep(3)
        w.kill_all()
        said = w.restore()
        return judge(w, members, [('Leave2', away)]), said
    return case


def moved(w):
    """A member moved from the built-in host to tmux; later the built-in team saved again."""
    members = team(w, ('Stay1', 'pty'), ('Mover3', 'pty'))
    w.type(shell(w), 'tmt resume Mover3 --move')
    if not settled(w, lambda: (w.member('Mover3') or {}).get('host') == 'tmux' and running(w, members['Mover3'])):
        raise RuntimeError('not tested: the member did not move')
    time.sleep(2)
    members['Mover3'] = w.member('Mover3')
    w.start('Late5', 'pty', 'claude', 'run')
    members['Late5'] = w.member('Late5')
    time.sleep(3)
    w.kill_all()
    said = w.restore()
    return judge(w, members), said


def damaged(which):
    def case(w):
        """A file of the saved tmux workspace is damaged; a member that starts later is saved anyway."""
        members = team(w, ('Early1', 'tmux'), ('Early3', 'tmux'))
        folder = os.path.dirname(next(f for f in glob.glob(w.home + '/tmt/workspace/*/generations.json') if '/pty/' not in f))
        files = {'latest': [folder + '/latest.json'], 'index': [folder + '/generations.json'],
                 'oldest': sorted(glob.glob(folder + '/auto-*.json'), key=os.path.getmtime)[:1],
                 'newest': sorted(glob.glob(folder + '/auto-*.json'), key=os.path.getmtime)[-1:]}[which]
        for path in files:
            with open(path, 'w') as file:
                file.write('{damaged')
        if which != 'index':
            w.start('Late5', 'tmux', 'claude', 'run')
            members['Late5'] = w.member('Late5')
            time.sleep(3)
        listed = saved(w)
        w.kill_all()
        said = w.restore()
        faults = judge(w, members)
        name = os.path.basename(files[0]).removeprefix('auto-')[:12]
        if name not in listed:
            faults.append(f'`tmt workspace ls` does not name the damaged file {os.path.basename(files[0])[:20]}')
        return faults, listed + said
    return case


def ask(w, number):
    """Types a restore without waiting for its end; answers its question when it comes."""
    pane, done = shell(w), f'{w.root}/at-once-{number}'
    w.type(pane, f'tmt workspace restore; echo $? > {done}')
    return pane, done


def answered(w, asked):
    waiting, end = {pane for pane, _ in asked}, time.time() + 90
    while time.time() < end and not all(w.finished(done) for _, done in asked):
        for pane in list(waiting):
            if 'Which one?' in (w.screen(pane).rstrip().splitlines() or [''])[-1]:
                w.type(pane, '')
                waiting.discard(pane)
        time.sleep(.05)
    said = '\n'.join(w.screen(pane) for pane, _ in asked)
    w.look(said)
    return said


def together(w):
    """Two terminals restore at the same moment."""
    members = team(w, *((f'T{n}', 'tmux') for n in range(1, 7)))
    w.kill_all()
    panes = [shell(w), shell(w)]
    asked = [(pane, f'{w.root}/at-once-{n}') for n, pane in enumerate(panes)]
    for pane, done in asked:
        w.type(pane, f'tmt workspace restore; echo $? > {done}')
    settled(w, lambda: all('Which one?' in w.screen(pane) for pane in panes), 15)
    said = answered(w, asked)
    names = w.tmux('list-sessions', '-F', '#{session_name}').split()
    faults = judge(w, members)
    if any('restored' in name for name in names):
        faults.append(f'the workspace was built twice: sessions {names}')
    if 'partial restore' in said:
        faults.append('two restores disturb each other: "partial restore", where the second should say that one is running')
    return faults, said


def interrupted(w):
    """Ctrl-C ends the restore after the layout and before the first start; the person types it again."""
    members = team(w, *((f'T{n}', 'tmux') for n in range(1, 7)))
    windows = len(w.tmux('list-panes', '-a', '-F', '#{pane_id}').split())
    w.kill_all()
    pane, done = ask(w, 0)
    if not settled(w, lambda: 'Which one?' in w.screen(pane), 15):
        raise RuntimeError('not tested: the restore asked nothing')
    w.type(pane, '')
    end = time.time() + 20
    while time.time() < end and len(w.tmux('list-panes', '-a', '-F', '#{pane_id}').split()) < windows + 1:
        time.sleep(.01)
    w.tmux('send-keys', '-t', pane, 'C-c')
    settled(w, lambda: w.finished(done) or w.screen(pane).rstrip().endswith('$'), 15)
    time.sleep(3)
    first, reached = w.screen(pane), [name for name, m in members.items() if running(w, m)]
    if len(reached) == len(members):
        raise RuntimeError('not tested: the interrupt came too late, everybody runs')
    said = w.restore()
    faults = judge(w, members)
    if faults and said.startswith('exit 0'):
        faults.append('the second restore ends with exit 0 although members do not run')
    return faults, f'started before the interrupt: {reached}\n{first}\n===== typed again\n{said}'


def lockedlong(w):
    """No write for 26 s, longer than a start may wait: whoever stayed away is named, and one more restore brings them."""
    return locked(w, 26)


def lockednamed(w):
    """The same, but the person types the command that TMT names for each member that stayed away (#9137)."""
    return locked(w, 26, by_name=True)


def orphaned(w):
    """The agents run, but the programs that started them were killed. No resume and no restore may start a second one (#9142)."""
    members = team(w, ('Lone1', 'tmux'), ('Lone2', 'tmux'), ('Kept3', 'tmux'))
    first = {name: running(w, m)[0]['pid'] for name, m in members.items()}
    with open(w.home + '/slowend', 'w') as f:
        f.write('120s')  # The stand-in ends without its terminal; this keeps it alive through the whole case.
    for name in ('Lone1', 'Lone2'):
        parent = int(w.run('ps', '-o', 'ppid=', '-p', str(first[name]))[1])
        told = w.run('ps', '-o', 'command=', '-p', str(parent))[1].strip()
        opened = w.run('lsof', '-a', '-p', str(parent), '-d', 'txt', '-Fn')[1]  # What was typed says only `tmt`.
        if 'tmt' not in told or f'n{w.bin}/tmt' not in opened:
            raise RuntimeError(f'not tested: {name} was started by {told!r}, not by the tmt of this world')
        os.kill(parent, signal.SIGKILL)
    time.sleep(2)
    left = [name for name in members if [a['pid'] for a in running(w, members[name])] == [first[name]]]
    if len(left) < 3:
        raise RuntimeError(f'not tested: only {left} still run')
    said = ''
    for name in ('Lone1', 'Lone2'):
        pane = shell(w)
        w.type(pane, f'tmt resume -- {name}')
        time.sleep(6)
        said += f'\n===== tmt resume -- {name}\n' + w.screen(pane).strip()
    said += '\n===== restore\n' + w.restore()
    faults = judge(w, members)
    return faults + [f'{name}: another process than before' for name, m in members.items() if first[name] not in [a['pid'] for a in running(w, m)]], said


def locked(w, seconds=4.5, by_name=False):
    """The store takes no write for 4.5 s while the members start: longer than one start waits (#9066)."""
    members = team(w, *((f'T{n}', 'tmux') for n in range(1, 17)))
    w.kill_all()
    asked = [ask(w, 0)]
    pane, end = asked[0][0], time.time() + 40
    while time.time() < end and not w.agents():
        if 'Which one?' in (w.screen(pane).rstrip().splitlines() or [''])[-1]:
            w.type(pane, '')
        time.sleep(.05)
    store = sqlite3.connect(w.home + '/tmt/tmt.db', isolation_level=None, timeout=10)
    try:
        store.execute('BEGIN IMMEDIATE')
        early = len(w.agents())
        time.sleep(seconds)
        store.execute('ROLLBACK')
    finally:
        store.close()
    if early == len(members):
        raise RuntimeError('not tested: the lock came too late, everybody runs')
    said, first = answered(w, asked), []
    if seconds > 20:
        settled(w, lambda: all(running(w, m) for m in members.values()), 25)
        away = [name for name, m in members.items() if not running(w, m)]
        told = [line for line in said.splitlines() if not re.search('resumed|started|will start', line)]
        first = [f'{name} does not run, and the restore does not say so' for name in away if not any(re.search(rf'\b{name}\b', line) for line in told)]
        if away and w.finished(asked[0][1]) and open(asked[0][1]).read().strip() == '0':
            first.append(f'the restore ends with exit 0 although {len(away)} members do not run')
        if not away:
            raise RuntimeError('not tested: everybody came in spite of the lock')
        print(f'after the first restore {len(away)} of {len(members)} did not run: {away}', flush=True)
        if not by_name:
            said += f'\n===== {away} stayed away; typed again\n' + w.restore()
    if by_name:
        settled(w, lambda: all(running(w, m) for m in members.values()), 15)
        away = [name for name, m in members.items() if not running(w, m)]
        if not away:
            raise RuntimeError('not tested: everybody came meanwhile')
        for name in away:
            pane = shell(w)
            w.type(pane, f'tmt resume -- {name}')
            if not settled(w, lambda: running(w, members[name]) or w.screen(pane).rstrip().endswith(('[y/N]', '[y/n]'))) or not running(w, members[name]):
                w.type(pane, 'y')
                settled(w, lambda: running(w, members[name]))
            said += f'\n===== tmt resume -- {name}\n' + w.screen(pane).strip()
    faults = first + judge(w, members)

    def unrecorded():
        rows = dict(w.query('SELECT i.name, b.runtime_pid FROM identities i JOIN bindings b ON b.identity_id = i.id'))
        return [name for name, m in members.items() if rows.get(name) not in [agent['pid'] for agent in running(w, m)]]
    settled(w, lambda: not unrecorded(), 20)
    if unrecorded():
        faults.append(f'they run, but TMT does not know it: {unrecorded()}')
    return faults, f'{early} agents ran when the lock began\n{said}\n{w.run("tmt", "ls")[1]}'


def pruned(w):
    """New members and many saves come before the restore, in the same hour; the old team must still be there."""
    members = team(w, ('Old1', 'tmux'), ('Old2', 'tmux'))
    w.kill_all()
    for n in range(3, 11):  # More saves than the five newest that TMT keeps.
        w.start(f'New{n}', 'tmux', 'claude', 'run', shell(w))
        members[f'New{n}'] = w.member(f'New{n}')
        time.sleep(1.2)
    time.sleep(2)
    old = json.dumps([open(f).read() for f in glob.glob(w.home + '/tmt/workspace/*/auto-*.json')])
    said = w.restore()
    faults = judge(w, members)
    faults += [f'no saved file has {name} any more' for name in ('Old1', 'Old2') if members[name]['id'] not in old]
    return faults, saved(w) + said


def unknown(w):
    """A second restore while a live member is between two conversations, so its state is unknown."""
    members = team(w, ('Clear1', 'tmux'), ('Other2', 'tmux'))
    w.type(w.pane['Clear1'], '/half-clear')
    state = lambda: w.query('SELECT b.runtime_state FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE i.name=?', 'Clear1')
    if not settled(w, lambda: state() == [('unknown',)], 10):
        raise RuntimeError(f'not tested: the state is {state()}')
    said = w.restore()
    faults = judge(w, members)
    if re.search(r'^Not running|Clear1.*not running', said, re.M):
        faults.append('the restore calls a member that runs "not running"')
    return faults, said


def midreboot(w):
    """Codex cannot start during the restore, as in the middle of its update. The person works on with the others, and then
    the whole computer restarts. Codex is well again by then."""
    members = team(w, *((f'T{n}', 'tmux') for n in (1, 2, 3, 4, 5, 7)), *((f'P{n}', 'pty') for n in (1, 3)))
    w.kill_all()
    os.rename(w.bin + '/codex', w.bin + '/codex.away')
    first = w.restore()
    os.rename(w.bin + '/codex.away', w.bin + '/codex')
    ran = [name for name, m in members.items() if running(w, m)]
    if sorted(ran) != ['P1', 'P3', 'T1', 'T3', 'T5', 'T7']:  # Four of six in tmux: the part counts as a whole team.
        raise RuntimeError(f'not tested: the first restore started {ran}')
    for name in ran:
        pane = (w.member(name) or {}).get('pane')
        if members[name]['host'] == 'tmux' and pane:
            w.type(pane, 'hello')
    w.start('Late9', 'tmux', 'claude', 'run', shell(w))
    members['Late9'] = w.member('Late9')
    time.sleep(4)
    before = saved(w)
    w.kill_all()
    said = w.restore()
    faults = judge(w, members)
    if first.startswith('exit 0'):
        faults.append('the first restore ends with exit 0 although T2 and T4 do not run')
    return faults, f'ran before the reboot: {ran}\n{first}\n{before}\n===== after the reboot\n{said}'


def by_hand(w, faults, said):
    """What a person can still do: the command that TMT names for each missing member. It changes no verdict."""
    missing, back = [f.split()[0] for f in faults if f.endswith(' runs 0 times')], []
    for name in missing:
        if name in said and 'tmt resume' in said:
            w.type(shell(w), f'tmt resume {name}')
            member = w.member(name)
            if settled(w, lambda: running(w, member)):
                back.append(name)
    return f'missing {missing}; back by the command that TMT names: {back}\n' if missing else ''


def run(w, kind):
    faults, said = CASES[kind](w)
    return faults, by_hand(w, faults, said) + said


CASES = {'partial': partial, 'newteam': newteam, 'unboundtmux': unbound('tmux'), 'unboundpty': unbound('pty'), 'moved': moved,
         'badlatest': damaged('latest'), 'badoldest': damaged('oldest'), 'badnewest': damaged('newest'), 'badindex': damaged('index'),
         'together': together, 'interrupted': interrupted, 'locked': locked, 'lockedlong': lockedlong, 'lockednamed': lockednamed, 'orphaned': orphaned,
         'pruned': pruned, 'unknown': unknown, 'midreboot': midreboot}
