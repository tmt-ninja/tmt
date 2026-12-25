#!/usr/bin/env python3
"""Proof for #8844: no member is lost by a restore. Written by core-rex; QA-101 runs it.

usage: proof.py --new TMT [--old TMT] [--runs 20] [--jobs 3] [--only kill,reboot,twice,upgrade,upgradesoon,coldupgrade,reuse,stores,nested,nestedrun,nestedname]
                [--builtin] [--keep-failed] [--out DIR]

Each run builds a private team in its own world (HOME, store, tmux socket), breaks it in one
of these ways: the tmux server is killed; everything ends as in a reboot; the same twice, with
restore typed twice; a team of the older release is upgraded while it runs and ends later
(upgrade), or within seconds (upgradesoon), or ends first and is upgraded before anything else runs (coldupgrade);
a person types `tmt ls` before the restore, after a reboot (rebootls) or a reboot and an upgrade (coldls), or opens the board first (coldboard);
the older release already lost members in its own restore and ran on before the upgrade (lostbefore); a reboot of a computer so busy that each call of
tmux takes longer (busy, busier); or a new member
starts on the restarted tmux server first, where it gets the pane ID of an old one (reuse). Then it
types `tmt workspace restore` once in a new pane as a person would, and compares every member by identity id and provider session with what its own agent recorded before.
The truth comes from the fake agents and the store, never from a snapshot or a count.

A member is LOST when its session was never recorded although its agent runs (one that the older
release started is excused if the restore names it and says that it has no conversation), or when its identity is gone or not running, runs another session, runs on
another host, or runs twice. --builtin also types `tmt workspace restore --host pty`; it only
helps to tell the causes apart and is not the proof.
Two more cases cover a pane that is taken over (second cause in #8844): `stores` runs a second
TMT data directory from inside a member's pane; `nested`, `nestedrun` and `nestedname` start or name
a member in another terminal that was itself started from a tmux pane. restore_teams.py holds small
teams whose saved workspace is partial, replaced, damaged or half restored.

Every program runs with TMT's test guard, so none can reach the person's own tmux server; a
run in which the guard had to refuse something counts as broken. Before any member opens, the
panes prove that they are private, as tmuxtest.CheckPane does (#8846).
Exit status: 0 no member lost in any run, 1 members lost, 2 the script itself failed."""
import argparse, concurrent.futures, json, os, re, shlex, shutil, signal, sqlite3, subprocess, sys, tempfile, threading, time, traceback

import restore_teams, world  # Beside this file.
TMUX = shutil.which('tmux') or '/opt/homebrew/bin/tmux'
KINDS = ('kill', 'ending', 'reboot', 'twice', 'upgrade', 'upgradesoon', 'coldupgrade', 'reuse', 'detached', 'rebootls', 'coldls', 'coldboard', 'lostbefore', 'lostone', 'coldno', 'coldnobody', 'limits', 'upgradelimits', 'busy', 'busier')
# What a person gave these members to limit what they may do. It has to stand in the command of the agent that comes back.
LIMITS = {'ClaudeRun': '--permission-mode plan', 'CodexRun': '--sandbox read-only', 'ClaudeRes': '--disallowedTools Bash', 'CodexRes': '--ask-for-approval untrusted',
          'PtyClaude': '--permission-mode plan', 'PtyCodex': '--sandbox read-only --ask-for-approval untrusted', 'PtyClaudeRes': '--disallowedTools Bash',
          'Renamed': '--permission-mode plan', 'BoardClaude': '--permission-mode plan', 'PtyRenamed': '--sandbox read-only'}
LOST = ('lostbefore', 'lostone')  # The older release loses members; in the second one always the same member too.
BUSY = {'busy': .3, 'busier': .6}  # Seconds that each tmux call of TMT takes longer (#8948).
EXTRA = ('stores', 'nested', 'nestedrun', 'nestedname')  # Ways a member's pane is taken over; see takeover().
# name, host, provider, first binary, how it was started, talks after its start
TEAM = [
    ('ClaudeRun', 'tmux', 'claude', 'new', 'run', True), ('CodexRun', 'tmux', 'codex', 'new', 'run', True),
    ('ClaudeRes', 'tmux', 'claude', 'new', 'resume', True), ('CodexRes', 'tmux', 'codex', 'new', 'resume', True),
    ('ClaudeOld', 'tmux', 'claude', 'old', 'run', True), ('CodexOld', 'tmux', 'codex', 'old', 'run', True),
    ('CodexOldRes', 'tmux', 'codex', 'old', 'resume', True), ('CodexOldIdle', 'tmux', 'codex', 'old', 'resume', False),
    ('ClaudeIdle', 'tmux', 'claude', 'new', 'run', False), ('Renamed', 'tmux', 'claude', 'new', 'rename', True),
    ('BoardNamed', 'tmux', 'codex', 'new', 'board', True), ('BoardOld', 'tmux', 'codex', 'old', 'board', False),
    ('BoardClaude', 'tmux', 'claude', 'new', 'board', True), ('RenamedCodex', 'tmux', 'codex', 'new', 'rename', False),
    ('PtyClaude', 'pty', 'claude', 'new', 'run', True), ('PtyCodex', 'pty', 'codex', 'new', 'run', False),
    ('PtyClaudeRes', 'pty', 'claude', 'new', 'resume', True), ('PtyCodexOld', 'pty', 'codex', 'old', 'run', True),
    ('PtyBoard', 'pty', 'claude', 'new', 'board', True), ('PtyBoardCodex', 'pty', 'codex', 'new', 'board', False),
    ('PtyRenamed', 'pty', 'codex', 'new', 'rename', True),
]

OLD = {row[0] for row in TEAM if row[3] == 'old'}


stop = threading.Event()


class Broken(Exception):
    """The world could not be built: a fault of the proof, not a lost member."""


MISSING = re.compile(r'Start \d+ members? like this\?[^\n]*\[y/[Nn]\]$')
STARTING = re.compile('still starting .*not (?:seen running|confirmed) yet')  # A restore cannot say whether the member runs.


def until(what, ready, seconds=25):
    end = time.time() + seconds
    while True:
        value = ready()
        if value:
            return value
        if stop.is_set():
            raise Broken('stopped')
        if time.time() > end:
            raise Broken(f'{what}: never happened in {seconds}s')
        time.sleep(.15)


class World:
    def __init__(self, new, old):
        self.root = os.path.realpath(tempfile.mkdtemp(prefix='rproof-', dir='/tmp'))
        assert self.root.startswith('/private/tmp/rproof-') and len(self.root) > 24
        self.home, self.bin, self.work = (self.root + '/' + d for d in 'hbw')
        for d in (self.home, self.bin, self.work, self.home + '/tmt'):
            os.mkdir(d, 0o700)
        # The world's own "default" server. The host's own server must never be reached.
        self.new, self.old = new, old
        self.sock = f'{self.root}/tmux-{os.getuid()}/default'
        os.mkdir(os.path.dirname(self.sock), 0o700)
        host = [f'/tmp/tmux-{os.getuid()}', f'{os.environ.get("TMUX_TMPDIR") or "/tmp"}/tmux-{os.getuid()}']
        if os.environ.get('TMUX', '').startswith('/'):
            host.append(os.path.dirname(os.environ['TMUX'].split(',')[0]))
        assert os.path.realpath(os.path.dirname(self.sock)) not in map(os.path.realpath, host)
        self.guard = self.root + '/host-refusals'
        with open(self.guard, 'x') as marker:
            marker.write(json.dumps([os.path.realpath(d) for d in host]) + '\n')
        os.chmod(self.guard, 0o600)
        for name in ('claude', 'codex'):
            shutil.copy(world.fake_binary(), self.bin + '/' + name)
        world.stubs(self.bin, self.home)
        os.symlink(TMUX, self.bin + '/tmux')
        subprocess.run(['git', 'init', '-q', self.work], check=True)
        self.env = {'HOME': self.home, 'TMT_HOME': self.home + '/tmt', 'PATH': self.bin + ':/usr/bin:/bin:/usr/sbin:/sbin',
                    'SHELL': '/bin/sh', 'TERM': 'xterm-256color', 'LANG': 'en_US.UTF-8', 'TMPDIR': self.root, 'TMT_HINTS': 'off',
                    'TMUX_TMPDIR': self.root, 'TMT_GO_TEST_TMUX_GUARD': self.guard}
        self.pane, self.count, self.unrecorded, self.waited, self.holding, self.unconfirmed, self.asked, self.limited = {}, 0, [], 0, 0, [], 0, False

    def install(self, binary):
        """Replace the installed tmt in place, as an upgrade does."""
        shutil.copy(binary, self.bin + '/tmt.next')
        os.replace(self.bin + '/tmt.next', self.bin + '/tmt')

    def run(self, *argv, timeout=40, text=''):
        p = subprocess.run(argv, env=self.env, cwd=self.work, capture_output=True, text=True, timeout=timeout, input=text)
        return p.returncode, p.stdout + p.stderr

    def tmux(self, *argv):
        code, out = self.run(TMUX, '-S', self.sock, '-f', '/dev/null', *argv)
        if code:
            raise Broken(f'tmux {argv[0]}: {out.strip()}')
        return out.strip()

    def slow(self, seconds):
        """Every tmux call of TMT takes this much longer, as on a busy computer."""
        os.unlink(self.bin + '/tmux')
        with open(self.bin + '/tmux', 'w') as f:
            f.write(f'#!/bin/sh\nsleep {seconds}\nexec {TMUX} "$@"\n')
        os.chmod(self.bin + '/tmux', 0o755)

    def type(self, pane, line):
        self.tmux('send-keys', '-t', pane, '-l', line)
        self.tmux('send-keys', '-t', pane, 'Enter')

    def screen(self, pane):
        return self.tmux('capture-pane', '-p', '-J', '-S', '-200', '-t', pane)

    # Truth: the agents that live in this world, from their own records.
    def agents(self):
        live, folder = [], self.home + '/agents'
        out = subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout
        running = {l.split(None, 1)[0]: l.split(None, 1)[1] for l in out.splitlines() if len(l.split(None, 1)) == 2}
        for pid in os.listdir(folder) if os.path.isdir(folder) else []:
            if running.get(pid, '').startswith((self.bin + '/claude', self.bin + '/codex')):
                try:
                    live.append(dict(json.load(open(folder + '/' + pid)), pid=int(pid)))
                except ValueError:
                    pass  # The agent is still writing its record.
        return live

    def store(self):
        """Every identity by id: name, host, remembered provider and session."""
        rows = self.query('''SELECT i.id, i.name, b.transport, p.remembered_harness, p.provider_session_id, b.pane_id FROM identities i
            LEFT JOIN bindings b ON b.identity_id = i.id LEFT JOIN identity_session_preferences p ON p.identity_id = i.id
            WHERE i.retired_at_ms IS NULL''')
        return {i: {'name': n, 'host': h, 'provider': p, 'session': s, 'pane': pane} for i, n, h, p, s, pane in rows}

    def query(self, sql, *values):
        """Reads the store; a moment between two writers may refuse the open."""
        end = time.time() + 10
        while True:
            try:
                db = sqlite3.connect('file:' + self.home + '/tmt/tmt.db?mode=ro', uri=True, timeout=5)
                try:
                    return db.execute(sql, values).fetchall()
                finally:
                    db.close()
            except sqlite3.OperationalError:
                if time.time() > end:
                    raise
                time.sleep(.1)

    def member(self, name):
        return next((dict(m, id=i) for i, m in self.store().items() if m['name'] == name), None) if os.path.exists(self.home + '/tmt/tmt.db') else None

    def up(self, name, provider):
        m = self.member(name)
        return m and m['host'] and m['session'] and any(a['session'] == m['session'] and a['provider'] == provider for a in self.agents()) and m

    def check_pane(self, how, tmux):
        """tmuxtest.CheckPane (#8846): what a pane hands to its programs must not lead to the person's
        tmux. `how` runs a shell line there; the line starts no program that could reach any server."""
        self.count_checks = getattr(self, 'count_checks', 0) + 1
        path = f'{self.root}/pane-environment-{self.count_checks}'
        how(f"printf '%s\\n%s\\n%s\\n%s\\n' \"$TMT_GO_TEST_TMUX_GUARD\" \"$TMUX_TMPDIR\" \"$TMUX\" \"$TMUX_PANE\" > {path}.new && mv {path}.new {path}")
        until('a pane to report its environment', lambda: os.path.exists(path), 10)
        guard, folder, server, pane = open(path).read().split('\n')[:4]
        if guard != self.guard or os.path.realpath(folder or '/') != self.root:
            raise Broken(f'the pane lost the guard: {guard!r} {folder!r}')
        if tmux and (os.path.realpath(server.split(',')[0]) != os.path.realpath(self.sock) or not pane):
            raise Broken(f'the pane names tmux server {server!r}, not the private one')
        if not tmux and (server or pane):
            raise Broken(f'the pane inherited TMUX {server!r} {pane!r}')

    def private(self):
        """Proves both kinds of caller private: this world's tmux panes and its direct children."""
        self.check_pane(lambda line: self.run('/bin/sh', '-c', line), False)
        pane = self.open_pane()
        self.check_pane(lambda line: self.type(pane, line), True)
        path = self.root + '/programs'
        self.type(pane, f'{{ {world.RESOLVE}; }} >{path}.new 2>&1; mv {path}.new {path}')
        until('a pane to name its programs', lambda: os.path.exists(path), 10)
        wrong = world.strangers(open(path).read(), self.bin)
        if wrong:
            raise Broken(f'a pane reaches programs of the person: {wrong}')

    def open_pane(self):
        """A shell pane the way people arrange them: two sessions, windows and splits."""
        self.count += 1
        n, size = self.count, ('-x', '200', '-y', '60')
        if n == 1:
            return self.tmux('new-session', '-d', '-s', 'team', *size, '-P', '-F', '#{pane_id}', '/bin/sh')
        if n == 5:
            return self.tmux('new-session', '-d', '-s', 'side', *size, '-P', '-F', '#{pane_id}', '/bin/sh')
        session = 'team' if n < 5 or n % 2 else 'side'
        if n % 3 == 0:
            return self.tmux('split-window', '-d', '-t', f'={session}:', '-P', '-F', '#{pane_id}', '/bin/sh')
        return self.tmux('new-window', '-d', '-t', f'={session}:', '-P', '-F', '#{pane_id}', '/bin/sh')

    def answers(self, member, provider):
        """The member's agent is the live process that TMT itself recorded for it."""
        rows = self.query('SELECT runtime_pid FROM bindings WHERE identity_id = ?', member['id'])
        return bool(rows) and any(a['pid'] == rows[0][0] and a['provider'] == provider for a in self.agents())

    def died(self, member):
        return all(a['pid'] != member['pid'] for a in self.agents())

    def start(self, name, host, provider, how, pane=None):
        first = 'Before' + name if how in ('rename', 'board') else name
        command = f'tmt run --save {first} {provider} {LIMITS.get(name, "") if self.limited else ""}'.strip()
        if host == 'tmux':
            self.pane[name] = pane = pane or self.open_pane()
            self.type(pane, command)
        else:
            code, out = self.run(*shlex.split(command.replace('run ', 'run --host pty ')))
            if code:
                raise Broken(f'{command}: {out.strip()}')
        try:
            until(f'{name} up', lambda: self.up(first, provider))
        except Broken as error:
            m = self.member(first)
            if m and m['host'] and not m['session'] and self.answers(m, provider):
                self.unrecorded.append({'pid': self.query('SELECT runtime_pid FROM bindings WHERE identity_id = ?', m['id'])[0][0], 'member': name, 'host': host, 'provider': provider, 'named': False, 'old': self.all_old or name in OLD,
                                        'why': 'runs, but its session was never recorded: its first hook failed'})
                return
            raise Broken(f'{error}\nstore {self.member(first)}\nagents {self.agents()[-2:]}\n{self.screen(self.pane[name]) if host == "tmux" else self.run("tmt", "check", first, "30")[1]}')
        if how == 'rename':
            code, out = self.run('tmt', 'mv', first, name)
            if code:
                raise Broken(f'mv: {out}')
        if how == 'board':  # The operation that the Ops board sends.
            code, out = self.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'identity.rename', 'input': {
                'identityId': self.member(first)['id'], 'expectedName': first, 'name': name}}))
            if code or 'applied' not in out:
                raise Broken(f'board rename: {out}')
        if how == 'resume':
            session = self.member(name)['session']
            if host == 'tmux':
                self.type(self.pane[name], '/exit')
            else:
                code, out = self.run('tmt', 'stop', name)
                if code:
                    raise Broken(f'stop {name}: {out}')
            until(f'{name} ended', lambda: all(a['session'] != session for a in self.agents()))
            if host == 'tmux':
                until(f'{name} prompt', lambda: self.screen(self.pane[name]).splitlines()[-1].strip().endswith('$'))
                self.type(self.pane[name], f'tmt resume {name}')
            else:
                code, out = self.run('tmt', 'resume', '--host', 'pty', name)
                if code:
                    raise Broken(f'resume {name}: {out}')
            m = until(f'{name} resumed', lambda: self.up(name, provider))
            if m['session'] != session:
                raise Broken(f'{name} resumed another session')

    def build(self, all_old):
        self.all_old = all_old
        self.private()
        waves = [('old', self.old), ('new', self.new)] if not all_old else [('old', self.old)]
        for wave, binary in waves:
            self.install(binary)
            # One after another inside a wave would hide races between starts; pairs keep them.
            for name, host, provider, first, how, talks in TEAM:
                if all_old or first == wave:
                    self.start(name, host, provider, how)
                    if talks:
                        self.run('tmt', 'talk', name, 'work on it', '--detach')
            self.tmux('split-window', '-d', '-t', '=team:', '/bin/sh')  # A person's own shell.
        time.sleep(self.settle)
        expected = {}
        for name, host, provider, *_ in TEAM:
            if name in [u['member'] for u in self.unrecorded]:
                continue  # Already lost: it can never be resumed.
            m = self.up(name, provider)
            if not m or m['host'] != host:
                raise Broken(f'{name} is not running before the test: {m}')
            expected[m['id']] = m
        return expected

    def kill_tmux(self):
        self.tmux('kill-server')
        until('tmux gone', lambda: self.run(TMUX, '-S', self.sock, 'list-sessions')[0] != 0)

    def kill_all(self):
        """What a reboot ends: the tmux server, every member host and every agent of this world."""
        try:
            self.kill_tmux()
        except Broken:
            pass
        for sent in (signal.SIGKILL, signal.SIGKILL):
            for pid in self.processes():
                try:
                    os.kill(pid, sent)
                except ProcessLookupError:
                    pass
        until('world processes gone', lambda: not self.processes(), 10)
        if os.path.exists(self.sock):
            os.unlink(self.sock)

    def processes(self):
        """Only programs started from this world's own bin folder."""
        prefix = self.bin + '/'
        assert prefix.startswith('/private/tmp/rproof-')
        out = subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout
        rows = [l.strip().split(None, 1) for l in out.splitlines()]
        return [int(r[0]) for r in rows if len(r) == 2 and r[1].startswith(prefix)]

    def finished(self, done):
        return os.path.exists(done) and open(done).read().strip()

    def restore(self, *options, answer='y', person=True):
        """A person opens a terminal, starts tmux, and types the command once."""
        if self.run(TMUX, '-S', self.sock, 'list-sessions')[0]:
            pane = self.tmux('new-session', '-d', '-s', '0', '-x', '200', '-y', '60', '-P', '-F', '#{pane_id}', '/bin/sh')
        else:
            pane = self.tmux('new-window', '-d', '-P', '-F', '#{pane_id}', '/bin/sh')
        self.count += 1
        done = f'{self.root}/restore-{self.count}'
        nobody = '' if person else ' < /dev/null 2>&1 | cat'
        self.type(pane, f'tmt workspace restore {" ".join(options)}{nobody}; echo $? > {done}')
        answered, agreed, held, began = False, False, os.path.exists(self.home + '/slowend') and not os.path.exists(self.home + '/letend'), time.time()
        for _ in range(900):
            if held:
                panes = self.tmux('list-panes', '-a', '-F', '#{pane_id}').split()
                self.waited = max(self.waited, sum('is still ending. Waiting for it' in self.screen(p) for p in panes))
                began = time.time() if not self.waited else began
                if self.waited >= self.holding or time.time() - began > 4 or self.finished(done):
                    open(self.home + '/letend', 'w').close()
                    held = False
            if os.path.exists(done) and open(done).read().strip():
                break
            text = self.screen(pane).rstrip()
            last = (text.splitlines() or [''])[-1]
            if not answered and ('Restore this smaller workspace' in text or 'Which one?' in last):
                self.type(pane, 'y' if 'Restore this smaller' in text else '')  # Enter: everybody, each where they were.
                answered = time.time()
            elif not agreed and MISSING.search(text):
                self.type(pane, answer)  # Members of an older version: their start options are not known.
                answered = agreed = self.asked = time.time()
            elif time.time() - (answered or began) > 15 and re.search(r'\?( \[.*\])?:?$', last):
                raise Broken(f'the restore asks something that this proof has no answer for: {last}')
            time.sleep(.2)
        else:
            return 'no answer in 180s\n' + self.screen(pane)
        said = self.screen(pane)
        self.look(said)
        return f'exit {open(done).read().strip()}{" after one answer" if answered else ""}\n' + said

    def keep(self, when, expected, said):
        """Keeps what a restore left of the tmux members that do not run: each pane, the records and its words (#9129)."""
        running = {a['session'] for a in self.agents()}
        gone = [m['name'] for m in expected.values() if m['host'] == 'tmux' and m['session'] not in running]
        if all(name.startswith('Board') for name in gone):
            return  # The older release never brings those back.
        print(f'{when} these do not run: {gone}; kept in {self.evidence(said)}', flush=True)

    def rows(self):
        """What `tmt ls` says of each member."""
        code, text = self.run('tmt', 'ls', '--json')
        return {row['name']: json.dumps(row) for row in json.loads(text)['identities']} if code == 0 else {}

    def look(self, said):
        """A member that a restore could not confirm is a fault, also when it runs later (#9066)."""
        lines = [line.strip() for line in said.splitlines() if STARTING.search(line)]
        if lines:
            kept = self.evidence(said)
            self.unconfirmed += [{'member': f'"{line[:140]}"; screens in {kept}', 'host': 'tmux', 'provider': '', 'why': '', 'named': True} for line in lines]

    def evidence(self, said, logs=False):
        """Keeps what a person would see now, before the members go on: the cause of #9066 is not known."""
        folder = tempfile.mkdtemp(prefix='tmtqa-evidence-', dir='/private/tmp')
        listed = self.run(TMUX, '-S', self.sock, 'list-panes', '-a', '-F', '#{pane_id}')[1].split()
        records = self.query('SELECT i.name, b.* FROM identities i LEFT JOIN bindings b ON b.identity_id = i.id')
        seen = {'restore': said, 'records': '\n'.join(map(str, records)), 'tmt-ls': self.run('tmt', 'ls')[1], 'load': str(os.getloadavg()),
                'agents': json.dumps(self.agents(), indent=1), 'inside': str(self.inside()), **{f'pane-{p[1:]}': self.run(TMUX, '-S', self.sock, 'capture-pane', '-p', '-S', '-', '-t', p)[1] for p in listed}}
        for name, text in seen.items():
            with open(f'{folder}/{name}.txt', 'w') as file:
                file.write(text)
        for base, _, files in os.walk(self.home + '/tmt') if logs else ():
            for name in files:
                if name.endswith('.log') or name.startswith('restore-') and name.endswith('.json'):
                    shutil.copy(f'{base}/{name}', f'{folder}/log-{os.path.basename(base)}-{name}')
        return folder

    def inside(self):
        """Every process under each pane of the running tmux server: pane IDs start again after a restart."""
        code, out = self.run(TMUX, '-S', self.sock, 'list-panes', '-a', '-F', '#{pane_id} #{pane_pid}')
        if code:
            return {}
        rows = subprocess.run(['ps', '-axo', 'pid=,ppid='], capture_output=True, text=True).stdout.split()
        parent = dict(zip(map(int, rows[::2]), map(int, rows[1::2])))
        roots, found = {int(pid): pane for pane, pid in map(str.split, out.splitlines())}, {}
        for pid in parent:
            at = pid
            while at in parent and at not in roots:
                at = parent[at]
            if at in roots:
                found.setdefault(roots[at], set()).add(pid)
        return found

    def unlimited(self, expected, when):
        """Running members whose command does not have the limits that the person gave them."""
        commands = dict(line.split(None, 1) for line in subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout.splitlines() if len(line.split(None, 1)) == 2)
        running = {a['session']: commands.get(str(a['pid']), '') for a in self.agents()}
        return [{'member': m['name'], 'host': m['host'], 'provider': m['provider'], 'named': False, 'why': f'runs without {LIMITS[m["name"]]} {when}: {running[m["session"]][-200:]}'}
                for m in expected.values() if m['name'] in LIMITS and m['session'] in running and LIMITS[m['name']] not in running[m['session']]]

    def judge(self, expected, said):
        """Waits for the members to return, then names every lost one."""
        def verdicts():
            now, live, bad, inside = self.store(), self.agents(), {}, self.inside()
            for i, m in expected.items():
                same = [a for a in live if a['session'] == m['session']]
                n = now.get(i)
                if n is None:
                    bad[i] = 'identity gone'
                elif not same:
                    bad[i] = 'not running'
                elif len(same) > 1:
                    bad[i] = f'runs {len(same)} times'
                elif n['session'] != m['session']:
                    bad[i] = 'another session'
                elif n['host'] != m['host']:
                    bad[i] = f'on {n["host"]}, was on {m["host"]}'
                elif m['host'] == 'tmux' and same[0]['pid'] not in inside.get(n['pane'], ()):
                    bad[i] = f'bound to {n["pane"]}, but its agent runs elsewhere'
            return bad
        end = time.time() + 20
        while verdicts() and time.time() < end:
            time.sleep(.5)
        time.sleep(1.5)  # A second copy would start after the first.
        return [{'member': expected[i]['name'], 'host': expected[i]['host'], 'provider': expected[i]['provider'], 'why': why,
                 # Named means a line that says so, not the list of what was started.
                 'named': any(expected[i]['name'] in l and not any(w in l for w in ('started', 'resumed', 'resuming', '✓'))
                              for l in said.splitlines())} for i, why in verdicts().items()]

    def saved(self, expected):
        """Members that no newest snapshot holds, read by the binary under test."""
        held = set()
        for option in (['--socket', self.sock], ['--host', 'pty']):
            out = self.run('tmt', 'workspace', 'show', *option, '--json')[1]
            held |= {i for i in expected if i in out}
        return sorted(m['name'] for i, m in expected.items() if i not in held)

    def refused(self):
        return len(open(self.guard).read().splitlines()) - 1

    def takeover(self, kind):
        """Returns the faults of one takeover case; none is right."""
        self.private()
        self.install(self.new)
        self.start('Owner', 'tmux', 'claude', 'run')
        self.start('Mate', 'tmux', 'codex', 'run')
        owner, pane, faults = self.member('Owner'), self.pane['Owner'], []
        expected = {m['id']: m for m in (owner, self.member('Mate'))}
        bare = 'env -u TMUX -u TMUX_PANE'
        if kind == 'stores':
            second = self.home + '/second'
            os.mkdir(second, 0o700)
            # The owner's own agent runs another TMT data directory, as a test or a trial does.
            self.type(pane, f'sh:TMT_HOME={second} tmt run --save Thief codex </dev/null >{self.root}/thief 2>&1; echo $? >{self.root}/thief.rc')
        else:
            self.nested = {'nested': 'resume Inner', 'nestedrun': 'run --host tmux --save Guest claude', 'nestedname': 'name Guest'}[kind]
            self.start('Inner', 'tmux', 'claude', 'run')
            self.type(self.pane['Inner'], '/exit')
            until('Inner ended', lambda: not any(a['session'] == self.member('Inner')['session'] for a in self.agents()))
            self.tmux('kill-pane', '-t', self.pane['Inner'])  # A pane of this world's own server.
            free = self.open_pane()
            inner = lambda line: self.type(free, f'{bare} /usr/bin/script -q /dev/null /bin/sh -c {shlex.quote(line)}')
            self.check_pane(inner, False)
            time.sleep(1)  # The inner terminal must be gone, or it swallows the next line.
            until('outer prompt', lambda: self.screen(free).splitlines()[-1].strip().endswith('$'))
            inner(f'echo began >{self.root}/thief.began; tmt {self.nested}; echo $? >{self.root}/thief.rc')
            until('the inner command to begin', lambda: os.path.exists(self.root + '/thief.began'), 10)
        end = time.time() + 8
        while not os.path.exists(self.root + '/thief.rc') and time.time() < end:
            time.sleep(.2)
        time.sleep(1)
        if kind != 'stores':
            inner = self.member('Inner')
            taken = [n for (n,) in self.query("SELECT i.name FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE b.transport='tmux' AND b.pane_id=?", free)]
            taken = [n for n in taken if n != 'Owner']
            if taken:
                faults.append(f'{taken[0]} in the inner terminal claimed the outer pane')
            guest = self.member('Guest')
            result = f'Inner on {inner and inner["host"]}, Guest on {guest and guest["host"]}\n' + self.screen(free)
        else:
            marker = self.tmux('show-options', '-p', '-t', pane)
            if owner['id'] not in marker:
                faults.append("the second store replaced the owner's marker")
            result = open(self.root + '/thief').read()
        for _ in range(2):
            self.run('tmt', 'ls', '--json')
        now = self.member('Owner')
        if not now or not now['host']:
            faults.append('tmt ls detached the owner while its agent runs')
        self.run('tmt', 'talk', 'Mate', 'one more turn', '--detach')
        time.sleep(self.settle)
        unsaved = self.saved(expected)
        if unsaved:
            faults.append(f'not in a snapshot: {", ".join(unsaved)}')
        return faults, result

    def close(self, keep):
        try:
            self.kill_all()
        except Broken as error:
            print('cleanup:', error, self.root, file=sys.stderr)
            return
        if not keep:
            shutil.rmtree(self.root, ignore_errors=True)


def one(kind, number, args):
    if stop.is_set():
        return {'kind': kind, 'run': number, 'broken': 'stopped before it began'}
    began, world, result = time.time(), World(args.new, args.old), {'kind': kind, 'run': number}
    world.settle = args.settle
    lost = None
    try:
        if kind in EXTRA or kind in restore_teams.CASES:
            faults, said = world.takeover(kind) if kind in EXTRA else restore_teams.run(world, kind)
            lost = [{'member': f, 'host': 'tmux', 'provider': '', 'why': '', 'named': True} for f in faults] + world.unconfirmed
            result.update(members=2, unsaved=[], lost=lost, said=said[-6000:])
            if lost:
                print('kept, because somebody is lost:', world.evidence(said, logs=True), flush=True)
            return result
        world.limited = kind in ('limits', 'upgradelimits')
        expected = world.build('upgrade' in kind or kind.startswith('cold') or kind in LOST)
        result['members'] = len(expected) + len(world.unrecorded)
        if world.limited:
            early = world.unlimited(expected, 'before the loss')
            if kind == 'limits':
                world.unconfirmed += early
            else:  # The older release forgot them at its own resume: nothing can bring them back.
                print('without their limits under the older release:', ', '.join(m['member'] for m in early), flush=True)
        if kind in ('upgrade', 'upgradesoon', 'upgradelimits'):
            world.install(args.new)
            world.run('tmt', '__native-refresh-integrations')  # `tmt upgrade` ends with this: it learns what runs and saves it. Releases without it say so.
            world.run('tmt', 'ls')
            if kind in ('upgrade', 'upgradelimits'):
                time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
            world.run('tmt', 'talk', 'ClaudeRun', 'after the upgrade', '--detach')
            time.sleep(world.settle)
        if kind == 'detached':  # A person ended this member and took it off its pane, before the last save.
            gone = next(i for i, m in expected.items() if m['name'] == 'ClaudeIdle')
            away = expected.pop(gone)
            world.type(away['pane'], '/exit')
            until('the agent ended', lambda: all(a['session'] != away['session'] for a in world.agents()))
            time.sleep(1)
            world.type(away['pane'], 'tmt unbind')
            until('detached', lambda: not world.query('SELECT 1 FROM bindings WHERE identity_id = ?', gone))
            time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
            world.run('tmt', 'talk', 'ClaudeRun', 'after the detach', '--detach')
            time.sleep(world.settle)
        if not kind.startswith('cold'):
            result['unsaved'] = world.saved(expected)
        if kind == 'ending':  # The old agents end only when the restore has reached them.
            with open(world.home + '/slowend', 'w') as f:
                f.write('hold')
        world.kill_tmux() if kind in ('kill', 'ending', 'reuse') else world.kill_all()
        if kind == 'ending':
            world.holding = result['old_alive'] = len(world.agents()) - sum(m['host'] == 'pty' for m in expected.values())
            if world.holding < 1:
                raise Broken('not tested: no old agent was alive after its server')
        if kind.startswith('cold'):
            world.install(args.new)
            result['unsaved'] = None  # Reading it here would already touch the store.
        if kind in BUSY:
            world.slow(BUSY[kind])
        if kind == 'reuse':
            old = {m['name']: m['pane'] for m in expected.values()}
            world.tmux('new-session', '-d', '-s', 'fresh', '-x', '200', '-y', '60', '/bin/sh')
            for n in range(6):
                world.tmux('new-window', '-d', '-t', '=fresh:', '/bin/sh')
            pane = next(p for p in world.tmux('list-panes', '-s', '-t', '=fresh', '-F', '#{pane_id}').split() if p in old.values())
            world.start('Newcomer', 'tmux', 'claude', 'run', pane)
            world.run('tmt', 'ls')
            newcomer = world.up('Newcomer', 'claude')
            expected[newcomer['id']] = newcomer
            time.sleep(world.settle)
        if kind in ('rebootls', 'coldls'):  # A person looks at the list first.
            pane = world.tmux('new-session', '-d', '-s', '0', '-x', '200', '-y', '60', '-P', '-F', '#{pane_id}', '/bin/sh')
            world.type(pane, f'tmt ls; echo $? > {world.root}/listed')
            until('the list', lambda: world.finished(f'{world.root}/listed'))
        if kind == 'coldboard':  # The person opens the board first, and types the restore in another window.
            for name in ('tmt-ops', 'tmt-digest'):
                shutil.copy(f'{os.path.dirname(args.new)}/{name}', f'{world.bin}/{name}')
            pane = world.tmux('new-session', '-d', '-s', '0', '-x', '200', '-y', '60', '-P', '-F', '#{pane_id}', '/bin/sh')
            world.type(pane, 'tmt ops ui')
            try:
                until('the board', lambda: 'Common pool' in world.screen(pane) or 'ClaudeRun' in world.screen(pane))
            except Broken as error:
                raise Broken(f'{error}; it shows:\n{world.screen(pane).strip()[-600:]}')
            time.sleep(8)
        if kind in LOST:  # The older release restores first, loses some, runs on and saves the smaller team.
            old_said = world.restore()
            if kind == 'lostone':  # As when its restore lost it: no agent, no pane, and only an older snapshot names it.
                away = next(m for m in expected.values() if m['name'] == 'ClaudeIdle')
                pane = until('ClaudeIdle to run', lambda: (now := world.up('ClaudeIdle', 'claude')) and now['session'] == away['session'] and now['pane'])
                time.sleep(3)
                world.type(pane, '/exit')
                until('the agent ended', lambda: all(a['session'] != away['session'] for a in world.agents()))
                time.sleep(1)
                world.type(pane, 'tmt unbind')
                until('no pane for ClaudeIdle', lambda: not world.query('SELECT 1 FROM bindings b JOIN identities i ON i.id = b.identity_id WHERE i.name = ?', 'ClaudeIdle'))
            time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
            world.keep('after the restore by the older release', expected, old_said)
            running = {a['session'] for a in world.agents()}
            missing = [m['name'] for m in expected.values() if m['session'] not in running]
            if not missing:
                raise Broken('not tested: the older release lost nobody')
            world.tmux('new-window', '-d', '/bin/sh')
            world.run('tmt', 'talk', next(m['name'] for m in expected.values() if m['session'] in running), 'after the first restore', '--detach')
            time.sleep(world.settle)
            world.install(args.new)
            result['missing_before'] = missing
            print('the older release had lost:', ', '.join(missing), flush=True)
        # Read from the store: a `tmt ls` here could settle what the restore has to find.
        before = {row[0]: row[1:] for row in world.query('SELECT i.name, b.* FROM identities i LEFT JOIN bindings b ON b.identity_id = i.id')} if kind in LOST else {}
        if kind in ('coldno', 'coldnobody'):  # First without a yes: who does not start is named, and a yes brings them later.
            first = world.restore(answer='n', person=kind == 'coldno')
            time.sleep(5)
            running = {a['session'] for a in world.agents()}
            away = [m['name'] for m in expected.values() if m['session'] not in running]
            print(f'without a yes these do not run: {", ".join(away)}\n{first.strip()[-2500:]}', flush=True)
            if not away or kind == 'coldno' and not world.asked:
                raise Broken('not tested: nobody waits for a yes')
            unnamed = [n for n in away if n not in first]
            refused = [] if kind == 'coldnobody' else [n for n in away if n not in first.split('as you answered no:', 1)[-1]]
            world.unconfirmed += [{'member': n, 'host': '', 'provider': '', 'named': False, 'why': 'does not run without a yes, and restore does not say so'} for n in sorted({*unnamed, *refused})]
        said = world.restore()
        if args.builtin:
            said += world.restore('--host pty')
        lost = world.judge(expected, said)
        if before:
            world.keep('after the restore by the new release', expected, said)
        for name in [l['member'] for l in lost if before]:  # The two ways to leave a member out look the same afterwards (#9129).
            print(f'{name} before the restore: {before.get(name)}\n{name} after it: {world.rows().get(name)}', flush=True)
        if kind in LOST:  # A member that comes back by the command which the restore names is not lost.
            result['by_command'] = [l['member'] for l in lost if l['named'] and l['why'] == 'not running' and 'tmt resume <name>' in said]
            asking = []
            for name in result['by_command']:
                asking.append(world.tmux('new-window', '-d', '-P', '-F', '#{pane_id}', '/bin/sh').strip())
                world.type(asking[-1], f'tmt resume {name}')
            end = time.time() + 10
            while asking and time.time() < end:  # Start options from an older version are not known: a person says yes once.
                for pane in [p for p in asking if world.screen(p).rstrip().endswith(('[y/N]', '[y/n]'))]:
                    world.type(pane, 'y')
                    asking.remove(pane)
                time.sleep(.2)
            silent = [l for l in lost if not l['named']]
            lost = silent + [l for l in world.judge(expected, said) if l['member'] not in {s['member'] for s in silent}]
        if kind == 'detached':
            back = any(a['session'] == away['session'] for a in world.agents())
            if back or not any('ClaudeIdle' in l and 'resumed' not in l for l in said.splitlines()):
                lost.append({'member': 'ClaudeIdle', 'host': 'tmux', 'provider': 'claude', 'named': back,
                             'why': 'was started although a person had detached it' if back else 'was detached, and restore does not say so'})
        if kind == 'twice':
            result['first'] = lost
            said2 = world.restore()             # Asked again at once.
            again = world.judge(expected, said2)
            world.kill_all()                    # And lost again soon after.
            said3 = world.restore()
            if args.builtin:
                said3 += world.restore('--host pty')
            third = world.judge(expected, said3)
            seen = {}
            for step, losses in (('first', lost), ('asked again', again), ('second loss', third)):
                for l in losses:
                    seen.setdefault(l['member'], dict(l, step=step))
            lost, said = list(seen.values()), said + said2 + said3
        if kind == 'ending':
            result['waited'] = world.waited
        for member in world.unrecorded:
            lines = [l for l in said.splitlines() if member['member'] in l]
            member['named'] = any(re.search('no (session|remembered conversation)|without a recorded conversation', l) for l in lines)
            now = world.member(member['member'])
            member['runs_on'] = bool(now) and world.answers(now, member['provider']) and not world.died(member)
            if not member['runs_on'] and not (member['old'] and member['named']):  # No restore can bring it back; it has to say so.
                lost = lost + [member]
        if world.limited:
            lost = lost + [m for m in world.unlimited(expected, 'after the restore') if kind == 'limits' or m['member'] not in [e['member'] for e in early]]
            if world.asked:
                print('the restore asked about start options although every agent ran under the new release', flush=True)
        lost = lost + world.unconfirmed
        result['never_recorded'] = [m['member'] for m in world.unrecorded]
        result.update(lost=lost, said=said[-6000:])
        if lost:
            print('kept, because somebody is lost:', world.evidence(said, logs=True), flush=True)
    except Exception as error:  # noqa: BLE001 - every fault of the proof is reported.
        result.update(broken=str(error) if isinstance(error, Broken) else traceback.format_exc())
    finally:
        if world.refused():
            result['broken'] = f'the guard refused {world.refused()} calls to the host tmux\n' + result.get('broken', '')
        result['seconds'] = round(time.time() - began, 1)
        keep = args.keep_failed and (lost is None or lost)
        if keep:
            result['world'] = world.root
        world.close(keep)
    return result


def main():
    # A stopped proof still cleans its worlds: the signal ends the current step.
    signal.signal(signal.SIGTERM, lambda *_: os._exit(3) if stop.is_set() else stop.set())
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument('--new', required=True), p.add_argument('--old', required=True)
    p.add_argument('--runs', type=int, default=20), p.add_argument('--jobs', type=int, default=3)
    p.add_argument('--only', default=','.join(KINDS + EXTRA)), p.add_argument('--settle', type=float, default=3)
    p.add_argument('--builtin', action='store_true'), p.add_argument('--keep-failed', action='store_true')
    p.add_argument('--out', required=True)
    args = p.parse_args()
    args.new, args.old = os.path.realpath(args.new), os.path.realpath(args.old)
    kinds = args.only.split(',')
    if set(kinds) - set(KINDS + EXTRA) - set(restore_teams.CASES):
        p.error('unknown situation')
    out = f'{args.out}/{time.strftime("%m%d-%H%M%S")}'
    os.makedirs(out)
    jobs, results = [(k, n) for n in range(1, args.runs + 1) for k in kinds], []
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        for r in concurrent.futures.as_completed([pool.submit(one, k, n, args) for k, n in jobs]):
            r = r.result()
            results.append(r)
            json.dump(r, open(f'{out}/{r["kind"]}-{r["run"]}.json', 'w'), indent=1)
            if 'waited' in r:
                print(f'  {r["kind"]} #{r["run"]}: {r["old_alive"]} old agents alive at the restore, {r["waited"]} starts seen waiting')
            if 'broken' in r:
                print(f'{r["kind"]:11}#{r["run"]:<3} BROKEN {r["broken"][:600]}', flush=True)
            else:
                print(f'{r["kind"]:11}#{r["run"]:<3} lost {len(r["lost"])}/{r["members"]} {r["seconds"]}s '
                      + '; '.join(f'{l["member"]} ({l["host"]} {l["why"]}{"" if l["named"] else ", SILENT"})' if l['why'] else l['member'] for l in r['lost'])
                      + (f' | not in a snapshot: {", ".join(r["unsaved"])}' if r['unsaved'] else ''), flush=True)
                if r['lost']:  # The details below are in a temporary folder of the case.
                    print('what the restore said:\n    ' + r['said'].replace('\n', '\n    '), flush=True)
    broken = [r for r in results if 'broken' in r]
    print(f'\n{"situation":12}{"finished":>10}{"clean":>7}{"members lost":>14}{"silently":>10}{"broken":>8}')
    for k in kinds:
        rows = [r for r in results if r['kind'] == k]
        good = [r for r in rows if 'broken' not in r]
        losses = [l for r in good for l in r['lost']]
        print(f'{k:12}{f"{len(good)}/{args.runs}":>10}{sum(not r["lost"] for r in good):>7}{len(losses):>14}{sum(not l["named"] for l in losses):>10}{len(rows) - len(good):>8}')
    finished, asked = len(results) - len(broken), len(jobs)
    print(f'{finished} of {asked} runs finished' + ('' if finished == asked else ': THE PROOF IS NOT COMPLETE'))
    print('details:', out)
    sys.exit(2 if finished != asked else 1 if any(r['lost'] for r in results) else 0)


if __name__ == '__main__':
    main()
