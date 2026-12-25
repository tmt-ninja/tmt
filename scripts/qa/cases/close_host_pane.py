"""QA-196: a close or delete of a member never ends a person's program in its pane without a question: Rex, Herdr and tmux.

Needs Rex or Herdr on this computer; the server is the case's own, as in QA-130. QA_CLI is the folder of
an unpacked tmt-cli archive; its tmt is the one tested, also with --bin, so a head needs its own build there. TMT closes panes in Rex only: a Herdr or tmux pane has to stay."""
import json, os, re, shlex, shutil, signal, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, NotTested, until
from member_states import dialog, reached
from delete_member import ask, deleted, press

PROGRAM = 'recorder'  # Writes down each line that it reads, so that its record proves that it still works.


def programs(w):
    return [a['pid'] for a in w.agents() if a['provider'] == PROGRAM]


def agents(w):
    """Without the store: while no TMT program has it open, a suspended agent's record cannot be read."""
    return [a['pid'] for a in w.agents() if a['provider'] != PROGRAM]


class Rex(RexWorld):
    def begin(self):
        self.start_rex()
        self.rprivate()

    def open(self):
        """Opens the member's pane as the board does, from TMT's own template."""
        self.rask(self.block(), 'tmt ls')  # The driver is approved in a pane of its host.
        hosts = json.loads(self.must('host', 'templates', '--json'))['hosts']
        argv = next((h['launch']['argv'] for h in hosts if h['host'] == 'rex'), None)
        if not argv:
            raise NotTested('TMT has no launch template for Rex')
        code, out = self.run(*[{'{session}': 'work', '{command}': 'tmt run --save worker claude'}.get(x, x) for x in argv])
        if code:
            raise NotTested(out)
        self.opened = 'block:' + re.sub(r'^rex_(.{8})(.{4})(.{4})(.{4})(.{12})$', r'\1-\2-\3-\4-\5', out.strip())

    def line(self, text):
        self.rtype(self.opened, text) if text else self.rex('send-key', '-b', self.opened, 'enter')

    def there(self):
        return self.opened in self.rex('block', 'ls', '--json')


class Tmux(W.World):
    """A pane from TMT's own template in the world's own tmux server."""
    def begin(self):
        self.pane()  # Another window keeps the session.
        self.private()

    def open(self):
        hosts = json.loads(self.ask(self.pane(), 'tmt host templates --json')[1])['hosts']
        argv = next(h['launch']['argv'] for h in hosts if h['host'] == 'tmux')
        code, out = self.ask(self.pane(), shlex.join({'{session}': 'team', '{command}': 'tmt run --save worker claude'}.get(x, x) for x in argv))
        self.opened = out.strip()
        if code or not self.tmux('show-options', '-p', '-v', '-t', self.opened, '@tmt.opened'):
            raise NotTested(f'TMT marked no pane as its own: {out}')

    def line(self, text):
        self.type(self.opened, text)

    def there(self):
        return self.opened in self.tmux('list-panes', '-a', '-F', '#{pane_id}').split()


class Herdr(Rex):
    def __init__(self, *args):
        if not shutil.which('herdr'):
            raise NotTested('needs Herdr')
        super().__init__(*args)
        for name in [name for name in self.env if name.startswith('HERDR')]:
            self.env.pop(name)
        os.symlink(shutil.which('herdr'), self.bin + '/herdr')
        self.herdrs, self.env['HERDR_SOCKET_PATH'] = [], self.root + '/herdr.sock'

    def herdr(self, *argv, may_fail=False):
        code, out = self.run(self.bin + '/herdr', *argv)
        if code and not may_fail:
            raise NotTested(f'herdr {argv}: {code} {out}')
        return out

    def begin(self):
        log = open(self.root + '/herdr.log', 'a')
        self.herdrs.append(subprocess.Popen([self.bin + '/herdr', 'server'], env=self.env, cwd=self.work, stdout=log, stderr=log))
        until('the Herdr server', lambda: re.search(r'"running": ?true', self.herdr('status', 'server', '--json', may_fail=True)), 15)
        self.herdr('workspace', 'create', '--cwd', self.work)
        self.opened = json.loads(self.herdr('pane', 'list'))['result']['panes'][-1]['pane_id']
        seen = self.root + '/pane-env'
        self.line(f'env >{seen}.part; mv {seen}.part {seen}')
        until('the pane', lambda: os.path.exists(seen))
        got = dict(row.split('=', 1) for row in open(seen).read().splitlines() if '=' in row)
        if got.get('HERDR_SOCKET_PATH') != self.env['HERDR_SOCKET_PATH'] or got.get('HOME') != self.home or got.get('TMUX') or got.get('TMT_HOME') != self.home + '/tmt':
            raise NotTested('the Herdr pane is not private')

    def open(self):
        self.line('tmt run --save worker claude')

    def line(self, text):
        self.herdr('pane', 'run', self.opened, text)

    def there(self):
        return self.opened in self.herdr('pane', 'list')

    def end_everything(self):
        for server in getattr(self, 'herdrs', []):
            if server.poll() is None:
                server.send_signal(signal.SIGTERM)
                try: server.wait(8)
                except subprocess.TimeoutExpired: server.kill(); server.wait()
        super().end_everything()


def member(w, program=True):
    """The member's agent has ended in its pane, and a person started a program there."""
    w.begin()
    w.open()
    until('worker to start', lambda: w.agent('worker'), 20)
    time.sleep(1.5)
    w.line('/exit')
    until('the agent to end', lambda: not w.agents())
    time.sleep(2)
    w.line('')  # Leaves the offer to resume, where there is one.
    if program:
        time.sleep(1)
        w.line(f'{w.bin}/{PROGRAM}')  # By its path, as the world finds its own programs.
        until('the program', lambda: programs(w))


def stays(w, what):
    pids, words = programs(w), f'still there {time.time_ns()}'
    if w.check(w.there() and len(pids) == 1, f'{what}: the pane and the program are still there', (w.there(), pids)):
        w.line(words)
        w.check(reached('its record', lambda: words.encode() in w.received(pids[0]), 5), 'and the program still records what is typed')


def gone(w):
    w.check(reached('the pane to close', lambda: not w.there() and not programs(w), 10), 'after the yes the pane is closed')


def board(w):
    member(w)
    w.squad('qa', 'worker')
    view = W.Board(w, 'worker', rows=46, cols=170)
    ask(view)
    named = reached('the question', lambda: "recorder runs in worker's shell and will end" in dialog(view), 15)
    if not w.check(named, 'the dialog names the program', dialog(view) or view.footer()):
        return stays(w, 'without a question')
    stays(w, 'during the question')
    w.check(not deleted(w, 'worker'), 'and nothing is deleted yet')
    press(view, 'End it and delete')
    w.check(reached('the delete', lambda: deleted(w, 'worker'), 20), 'the yes deletes the member', dialog(view))
    gone(w)


def person(w):
    member(w)
    shell = W.Terminal(w)
    shell.shell('tmt stop worker --close')
    if not w.check(reached('the question', lambda: 'End it?' in shell.text(), 15), 'tmt stop --close asks', shell.text()):
        return stays(w, 'without a question')
    stays(w, 'during the question')
    shell.send('y\r')
    gone(w)


def script(w):
    """A caller without a terminal gets the refusal, with the command for the person."""
    member(w)
    for more in ([], ['--json']):
        code, out = w.tmt('stop', 'worker', '--close', *more)
        w.check(code == 5 and 'recorder runs in' in out and 'tmt stop --close -- worker' in out, f'the refusal names program and command {more}', (code, out))
        stays(w, 'after the refusal')


def nothing(w):
    member(w, program=False)
    code, out = w.tmt('stop', 'worker', '--close')
    w.check(code == 0 and reached('the pane to close', lambda: not w.there(), 10), 'without a program it closes the first time', out)


def kept(w, suspended=False):
    """Where TMT closes no pane: nothing to ask, and the program stays through both."""
    member(w, program=not suspended)
    if suspended:
        w.line('tmt resume worker')
        until('worker to come back', lambda: w.agent('worker'), 20)
        time.sleep(1.5)
        w.tmux('send-keys', '-t', w.opened, 'C-z')
        time.sleep(1)
        w.line(f'{w.bin}/{PROGRAM}')
        until('the program beside the suspended agent', lambda: programs(w) and agents(w))
    code, out = w.tmt('stop', 'worker', '--close')
    w.check(code == 1 and 'pane was left open' in out, 'tmt stop --close says that the pane stays', (code, out))
    w.check(not agents(w), 'no agent of the member is left', agents(w))
    stays(w, 'after tmt stop --close')
    w.squad('qa', 'worker')
    view = W.Board(w, 'worker', rows=46, cols=170)
    ask(view)
    w.check(reached('the delete', lambda: deleted(w, 'worker'), 20), 'the member is deleted the first time', dialog(view))
    w.check(reached('the word', lambda: 'its pane is still open' in view.text(), 5), 'the board says that the pane stays', view.footer())
    stays(w, 'after the delete')


VARIANTS = {'board': (Rex, board), 'person': (Rex, person), 'script': (Rex, script), 'nothing': (Rex, nothing),
            'herdr': (Herdr, kept), 'tmux': (Tmux, kept), 'tmux-suspended': (Tmux, lambda w: kept(w, suspended=True))}


if __name__ == '__main__':
    W.World = next((VARIANTS[a][0] for a in sys.argv[1:] if a in VARIANTS), Rex)
    W.main({name: case for name, (_, case) in VARIANTS.items()}, __doc__)
