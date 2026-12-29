"""A private TMT world for a QA case: own HOME, store, tmux server and fake providers.

A case compares what the fake agents recorded with what it did, not what a screen seemed to
show. Nothing here may reach the person's tmux server, store, clipboard or browser: TMT's test
guard refuses the host's tmux directories, and a run in which it had to refuse is not a pass.
"""
import argparse, base64, fcntl, glob, json, os, pty, re, shutil, signal, sqlite3, struct, subprocess, sys, tempfile
import termios, threading, time, traceback, unicodedata

LIB = os.path.dirname(os.path.realpath(__file__))
TMUX = shutil.which('tmux')
PRIVATE_TMUX = os.path.join(os.path.dirname(LIB), '..', 'private-tmux.sh')
PRODUCTS = ('tmt', 'tmt-ops', 'tmt-digest')
FAULTS = ('forgets', 'loses', 'doubles')  # A resumed conversation, or every third message.
STUBS = {'open': 'echo "$@" >>"$HOME/opened"', 'osascript': 'exit 0', 'launchctl': 'exit 1',
         'pbcopy': 'cat >"$HOME/clipboard"', 'pbpaste': 'cat "$HOME/clipboard" 2>/dev/null'}
LINUX_CLIPBOARD = ('xclip', 'xsel', 'wl-copy', 'wl-paste')  # A stub that fails, only where the computer has the program.
PATH_AFTER = ':/usr/bin:/bin:/usr/sbin:/sbin'


class Failed(Exception):
    """The product did not do what the case expects."""


class NotTested(Exception):
    """The case could not be set up, so it says nothing about the product."""


def until(what, ready, seconds=20, fault=NotTested):
    end = time.time() + seconds
    while True:
        value = ready()
        if value:
            return value
        if time.time() > end:
            raise fault(f'{what}: not within {seconds} s')
        time.sleep(.1)


def arrives(w, text, said, seconds=15):
    """Waits for a message. One that TMT told its sender it holds comes with the clock, which does not run here.
    One tick lasts until the end of its minute."""
    end, ticks = time.time() + seconds, 3 if 'will follow automatically' in said else 0
    while not w.deliveries(text):
        if time.time() > end:
            if not ticks:
                return False
            w.tmt('digest', 'tick')
            end, ticks = time.time() + seconds, ticks - 1
        time.sleep(.1)
    return True


def fake_binary():
    """Builds the fake agent once per source version."""
    source = os.path.join(os.path.dirname(LIB), 'fake', 'main.go')
    stamp = f'{int(os.stat(source).st_mtime)}-{os.stat(source).st_size}'
    folder = os.path.join(tempfile.gettempdir(), f'tmt-qa-fake-{os.getuid()}')
    os.makedirs(folder, mode=0o700, exist_ok=True)
    binary = os.path.join(folder, stamp)
    if not os.path.exists(binary):
        building = f'{binary}.{os.getpid()}'
        built = subprocess.run(['go', 'build', '-trimpath', '-o', building, source], capture_output=True, text=True,
                               cwd=folder, env={**os.environ, 'GOFLAGS': '-trimpath', 'GO111MODULE': 'off'})
        if built.returncode:
            raise NotTested('the fake agent does not build: ' + built.stderr)
        os.replace(building, binary)
    return binary


def stubs(folder, home):
    """Puts the stand-ins first, also in a login shell: /etc/profile of macOS sorts its own folders before them."""
    for name, body in {**STUBS, **{name: 'exit 1' for name in LINUX_CLIPBOARD if shutil.which(name)}}.items():
        with open(f'{folder}/{name}', 'w') as stub:
            stub.write(f'#!/bin/sh\n{body}\n')
        os.chmod(f'{folder}/{name}', 0o755)
    for name in ('.profile', '.zprofile'):
        with open(f'{home}/{name}', 'w') as profile:
            profile.write(f"PATH='{folder}{PATH_AFTER}'; export PATH\n")


NAMES = ' '.join((*STUBS, *LINUX_CLIPBOARD))
# Resolves the names in the shell itself and in a login shell. It never starts one of the programs.
RESOLVE = f"{{ for n in {NAMES}; do command -v $n; done; for s in sh bash zsh; do [ ! -x /bin/$s ] || /bin/$s -lc 'for n in {NAMES}; do command -v $n; done'; done; }} 2>/dev/null; echo end"


def strangers(said, folder):
    """What is wrong in the output of RESOLVE: programs of the person, or stand-ins that nothing finds."""
    found = said.split()
    outside = sorted({path for path in found[:-1] if os.path.dirname(path) != folder})
    missing = [name for name in STUBS if f'{folder}/{name}' not in found]
    return outside + missing + ([] if found[-1:] == ['end'] else ['no complete answer'])


def programs_of(root):
    """The programs of one world, by process id: started from its folder, or working in it. The second also finds a tmux
    server whose socket is gone, and a hook that runs as a bare `tmt`."""
    found, pid = {}, 0
    for row in subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout.splitlines():
        number, _, command = row.strip().partition(' ')
        if command.strip().startswith(f'{root}/b/'):
            found[int(number)] = command.strip()
    if sys.platform == 'darwin':
        for row in subprocess.run(['lsof', '-nP', '-d', 'cwd', '-Fpn'], capture_output=True, text=True).stdout.splitlines():
            if row[0] == 'p':
                pid = int(row[1:])
            elif row[0] == 'n' and (row[1:] + '/').startswith(root + '/'):
                found.setdefault(pid, row[1:])
    else:
        for link in glob.glob('/proc/[0-9]*/cwd'):
            try:
                folder = os.readlink(link)
            except OSError:
                continue  # It ended, or it is not ours.
            if (folder + '/').startswith(root + '/'):
                found.setdefault(int(link.split('/')[2]), folder)
    found.pop(os.getpid(), None)
    return found


def end_programs_of(root):
    """Ends them until none is left: one that still runs can start another."""
    for _ in range(50):
        left = programs_of(root)
        if not left:
            return
        for pid in left:
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        time.sleep(.1)
    raise NotTested(f'processes of the world do not end: {left}')


def sweep():
    """Removes the worlds of runs that were killed, so that they could not do it themselves. A kept world names no owner."""
    for owner in glob.glob('/tmp/tmtqa-*/owner'):
        try:
            with open(owner) as record:
                os.kill(int(record.read()), 0)
        except ProcessLookupError:
            root = os.path.realpath(os.path.dirname(owner))
            end_programs_of(root)
            shutil.rmtree(root, ignore_errors=True)
        except (OSError, ValueError):
            pass  # Removed meanwhile, still being written, or a run of somebody else.


class World:
    def __init__(self, binaries, old=None):
        # Short: a socket path has room for about 100 characters.
        self.root = os.path.realpath(tempfile.mkdtemp(prefix='tmtqa-', dir='/tmp'))
        with open(self.root + '/owner', 'w') as owner:
            owner.write(str(os.getpid()))
        self.home, self.bin, self.work = (f'{self.root}/{d}' for d in 'hbw')
        for folder in (self.home, self.bin, self.work, self.home + '/tmt'):
            os.mkdir(folder, 0o700)
        self.binaries, self.old = binaries, old
        self.server = self.root + '/t'  # The folder of the private tmux server; its socket is t/tmux.sock.
        host = [f'/tmp/tmux-{os.getuid()}', f'{os.environ.get("TMUX_TMPDIR") or "/tmp"}/tmux-{os.getuid()}']
        if os.environ.get('TMUX', '').startswith('/'):
            host.append(os.path.dirname(os.environ['TMUX'].split(',')[0]))
        self.host = [os.path.realpath(folder) for folder in host]
        self.guard = self.root + '/host-refusals'
        with open(self.guard, 'x') as marker:
            marker.write(json.dumps(self.host) + '\n')
        os.chmod(self.guard, 0o600)
        for name in ('claude', 'codex', 'recorder'):
            shutil.copy(fake_binary(), f'{self.bin}/{name}')
        stubs(self.bin, self.home)
        if not TMUX:
            raise NotTested('tmux is not installed')
        os.symlink(TMUX, self.bin + '/tmux')
        self.install(binaries)
        subprocess.run(['git', 'init', '-q', self.work], check=True)
        self.env = {
            'HOME': self.home, 'TMT_HOME': self.home + '/tmt', 'TMPDIR': self.root, 'TMUX_TMPDIR': self.root,
            'PATH': self.bin + PATH_AFTER, 'SHELL': '/bin/sh', 'PS1': 'SHELL> ',
            'TERM': 'xterm-256color', 'LANG': 'en_US.UTF-8', 'USER': 'qa', 'TMT_HINTS': 'off',
            'TMT_DIGEST_PRICING_URL': 'off', 'TMT_EXECUTABLE': self.bin + '/tmt', 'TMT_GO_TEST_TMUX_GUARD': self.guard}
        self.terminals, self.log = [], []

    # Commands -------------------------------------------------------------------------------

    def install(self, folder):
        """Puts another build behind the same names, as an upgrade does."""
        for name in PRODUCTS:
            if os.path.exists(f'{folder}/{name}'):
                shutil.copy(f'{folder}/{name}', f'{self.bin}/{name}.next')
                os.replace(f'{self.bin}/{name}.next', f'{self.bin}/{name}')

    def touch_ops(self):
        """Installs the same board as a new version: other bytes, a new file, the same behaviour."""
        following = self.bin + '/tmt-ops.next'
        shutil.copy(self.bin + '/tmt-ops', following)
        if sys.platform == 'darwin':  # Other bytes with a valid signature.
            subprocess.run(['codesign', '-f', '-s', '-', '-i', f'qa.{time.time_ns()}', following], capture_output=True, check=True)
        else:
            with open(following, 'ab') as program:
                program.write(b'\0')
        os.replace(following, self.bin + '/tmt-ops')

    def run(self, *argv, timeout=60, text='', env=None):
        """Runs a program outside every terminal; returns its exit code and all output."""
        try:
            done = subprocess.run(argv, env={**self.env, **(env or {})}, cwd=self.work, input=text,
                                  capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            return 'timeout', f'{" ".join(argv)}: no end in {timeout} s'
        return done.returncode, done.stdout + done.stderr

    def tmt(self, *argv, **options):
        return self.run('tmt', *argv, **options)

    def must(self, *argv, **options):
        """A step of the setup: its failure says nothing about the case."""
        code, out = self.tmt(*argv, **options)
        if code:
            raise NotTested(f'tmt {" ".join(argv)}: exit {code}: {out.strip()[:600]}')
        return out

    def tmux(self, *argv, server=None, may_fail=False):
        """Always through the repository's guard, which refuses every host socket folder."""
        code, out = self.run('/bin/sh', PRIVATE_TMUX, server or self.server, *argv)
        if code and not may_fail:
            raise NotTested(f'tmux {argv[0]}: {out.strip()}')
        return None if code else out.rstrip('\n')

    # Panes of the world's own tmux server -----------------------------------------------------

    def pane(self, command='/bin/sh'):
        """A new window, always in the session `team`."""
        if self.tmux('has-session', '-t', '=team', may_fail=True) is None:
            return self.tmux('new-session', '-d', '-s', 'team', '-x', '180', '-y', '50', '-P', '-F', '#{pane_id}', command)
        return self.tmux('new-window', '-d', '-t', '=team:', '-P', '-F', '#{pane_id}', command)

    def end_session(self, name='team'):
        """The person closes one tmux session of the world's own server."""
        self.tmux('kill-session', '-t', f'={name}')

    def type(self, pane, line, enter=True):
        self.tmux('send-keys', '-t', pane, '-l', line)
        if enter:
            self.tmux('send-keys', '-t', pane, 'Enter')

    def screen(self, pane, back=200):
        return self.tmux('capture-pane', '-p', '-J', '-S', f'-{back}', '-t', pane)

    def ask(self, pane, command, timeout=30):
        """Types a command in a pane; returns its exit code and output."""
        self.asked = getattr(self, 'asked', 0) + 1
        path = f'{self.root}/ask-{self.asked}'
        self.type(pane, f'{{ {command}; }} >{path} 2>&1; echo $? >{path}.rc')
        until(command, lambda: os.path.exists(path + '.rc') and open(path + '.rc').read().strip(), timeout, Failed)
        return int(open(path + '.rc').read()), open(path).read()

    # Members ----------------------------------------------------------------------------------

    def member(self, name, provider='claude', host='tmux'):
        """Starts a saved member and waits until its agent runs; returns its pane, if it has one."""
        pane = None
        if host == 'tmux':
            pane = self.pane()
            self.type(pane, f'tmt run --save {name} {provider}')
        else:
            self.must('run', '--host', host, '--save', name, *([provider] if isinstance(provider, str) else provider))
        until(f'{name} to start', lambda: self.agent(name) or self.shows(pane))
        return pane

    def shows(self, pane):
        if pane and 'error:' in self.screen(pane):
            raise NotTested(self.screen(pane).strip()[-600:])

    def agents(self):
        """The agents that run now, from their own records and the process list."""
        folder, live = self.home + '/agents', []
        running = self.programs()
        for pid in os.listdir(folder) if os.path.isdir(folder) else []:
            if int(pid) in running:
                try:
                    with open(f'{folder}/{pid}') as record:
                        live.append(dict(json.load(record), pid=int(pid)))
                except ValueError:
                    pass  # Still being written.
        return live

    def query(self, sql, *values):
        """Reads the store; a moment between two writers may refuse the open."""
        path, end = self.home + '/tmt/tmt.db', time.time() + 10
        if not os.path.exists(path):
            return []
        while True:
            try:
                store = sqlite3.connect(f'file:{path}?mode=ro', uri=True, timeout=5)
                try:
                    return store.execute(sql, values).fetchall()
                finally:
                    store.close()
            except sqlite3.OperationalError:
                if time.time() > end:
                    raise
                time.sleep(.1)

    def identity(self, name):
        rows = self.query('''SELECT i.id, b.transport, b.pane_id, p.provider_session_id FROM identities i
            LEFT JOIN bindings b ON b.identity_id = i.id LEFT JOIN identity_session_preferences p ON p.identity_id = i.id
            WHERE i.name = ? AND i.retired_at_ms IS NULL''', name)
        return dict(zip(('id', 'host', 'pane', 'session'), rows[0])) if rows else None

    def agent(self, name):
        """The running agent of a member: the one that has the session TMT remembers."""
        known = self.identity(name)
        if not known or not known['host'] or not known['session']:
            return None
        return next((a for a in self.agents() if a['session'] == known['session']), None)

    def received(self, pid):
        """Every byte that an agent read from its terminal."""
        try:
            with open(f'{self.home}/input/{pid}', 'rb') as record:
                return record.read()
        except FileNotFoundError:
            return b''

    def rows(self, name):
        try:
            with open(f'{self.home}/{name}.jsonl') as record:
                return [json.loads(line) for line in record if line.endswith('\n')]
        except FileNotFoundError:
            return []

    def turns(self, session=None):
        """The messages that agents took, in order."""
        return [row for row in self.rows('turns') if session in (None, row['session'])]

    def deliveries(self, text):
        """When a message reached an agent, in seconds: as a turn, or as context that a hook gave it. The
        list of what still waits for an answer, which TMT repeats at each start, is only a reminder."""
        turns = [turn['at'] for turn in self.turns() for _ in range(turn['text'].count(text))]
        hooks = [row['at'] for row in self.rows('hooks') for _ in range(row['output'].split('Still waiting for your reply')[0].count(text))]
        return sorted(at / 1000 for at in turns + hooks)

    def took(self, session, text, seconds=8):
        """Whether the agent with this session got the message, once."""
        try:
            until(text, lambda: any(turn['text'] == text for turn in self.turns(session)), seconds, Failed)
        except Failed:
            return False
        time.sleep(.3)
        return sum(turn['text'] == text for turn in self.turns()) == 1

    def break_provider(self, name):
        """From now on this provider ends at once, as after a bad update or without a network; returns the repair."""
        program = f'{self.bin}/{name}'
        os.rename(program, program + '.aside')
        with open(program, 'w') as stub:
            stub.write('#!/bin/sh\necho "provider is broken" >&2\nexit 1\n')
        os.chmod(program, 0o755)
        return lambda: os.replace(program + '.aside', program)

    def follow(self, first, seen='', pane=None):
        """Does what a person does: `tmt resume`, then the command that each answer names to keep the conversation."""
        running = lambda: [a for a in self.agents() if a['session'] == first['session']]
        pane, line, tried = pane or self.pane(), 'tmt resume worker', []
        while line and len(tried) < 4 and not running():
            self.tmux('clear-history', '-t', pane)
            self.type(pane, 'clear')
            time.sleep(.5)
            self.type(pane, line)
            tried.append(line)
            try:
                until('an answer', lambda: running() or 'error:' in self.screen(pane), 20)
                time.sleep(1)
            except NotTested:
                pass
            said = self.screen(pane)
            print(f'     {line}\n       ' + '\n       '.join(row for row in said.splitlines() if re.match('error|hint|warning', row)))
            named = re.findall(r'tmt resume --(?:retry|move)(?: --)? worker', said.split(line, 1)[-1])
            line = next((way for way in named if way not in tried), None)
            if len(tried) == 1 and named:
                self.check('--forget' not in said.split(named[0])[0], 'the first way that it names keeps the conversation', said)
        self.check(len(running()) == 1, 'the commands that TMT names bring the same conversation back', f'{tried}\n{seen}')
        self.check(len(tried) <= 2, 'in at most two commands', tried)

    def squad(self, name, *members, lead=None):
        self.must('config', 'set', 'user.name', 'qa-person', '--global')
        self.must('ops', 'squad', 'init', name)
        if members:
            self.must('ops', 'squad', 'add', *members, '--squad', name)
        if lead:
            self.must('ops', 'squad', 'lead', lead, '--squad', name, '--yes')

    # Verdicts ---------------------------------------------------------------------------------

    def check(self, good, what, seen=''):
        """One pass criterion. All of them run, so that one failure does not hide another."""
        self.log.append((bool(good), what))
        print(f'{"ok  " if good else "FAIL"} {what}' + (f'\n     seen: {str(seen)[:900]}' if seen != '' and not good else ''), flush=True)
        return bool(good)

    def private(self):
        """Proves that a pane cannot lead to the person's tmux server or clipboard before any member starts."""
        pane = self.pane()
        code, out = self.ask(pane, "printf '%s\\n' \"$TMT_GO_TEST_TMUX_GUARD\" \"$TMUX_TMPDIR\" \"$TMUX\"", 10)
        guard, folder, server = (out.split('\n') + ['', '', ''])[:3]
        if code or guard != self.guard or folder != self.server or server.split(',')[0] != self.server + '/tmux.sock':
            raise NotTested(f'the pane is not private: {out}')
        for where, (code, out) in (('a pane', self.ask(pane, RESOLVE, 10)), ('a program outside a pane', self.run('/bin/sh', '-c', RESOLVE))):
            wrong = strangers(out, self.bin)
            if wrong:
                raise NotTested(f'{where} reaches programs of the person: {wrong}')

    def end_drawing(self, server):
        """Ends a private server that only draws; it lies in this world's own folder."""
        if not server.startswith(self.root + '/'):
            raise NotTested(f'not a server of this world: {server}')
        self.tmux('kill-server', server=server, may_fail=True)

    def programs(self):
        """Command lines of the programs started from this world's own folder, by process id."""
        rows = subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout.splitlines()
        return {int(row[0]): row[1] for row in (row.strip().split(None, 1) for row in rows)
                if len(row) == 2 and row[1].startswith(self.bin + '/')}

    def end_everything(self):
        """What a reboot ends: the tmux server, every member host and every agent of this world."""
        self.tmux('kill-server', may_fail=True)
        # A command in a terminal without tmux can start one at the default place, which is inside this world (TMUX_TMPDIR).
        own = f'{self.root}/tmux-{os.getuid()}'
        for name in os.listdir(own) if os.path.isdir(own) else []:
            if os.path.realpath(own) not in self.host:
                self.run('tmux', '-S', f'{own}/{name}', 'kill-server')
        for _ in range(50):
            left = self.programs()
            if not left:
                break
            for pid in left:
                try:
                    os.kill(pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            time.sleep(.1)
        else:
            raise NotTested(f'processes of the world do not end: {left}')

    def close(self, keep=False):
        for terminal in self.terminals:
            terminal.close()
        self.end_everything()
        end_programs_of(self.root)
        if keep:
            os.remove(self.root + '/owner')
            print('kept:', self.root)
        else:
            self.remove()

    def remove(self):
        """Removes the world. A hook of an ended agent can still run then, under the bare name `tmt`, and
        make its data folder again; so the folder has to stay away for a second."""
        end, away = time.time() + 10, 0
        while away < 5 and time.time() < end:
            away = 0 if os.path.exists(self.root) else away + 1
            shutil.rmtree(self.root, ignore_errors=True)
            time.sleep(.2)
        if os.path.exists(self.root):
            raise NotTested(f'the world does not go away: {self.root}')


class Terminal:
    """A terminal window that is not inside tmux. A private tmux server only draws what the
    program printed, so that `text` is a real screen."""

    def __init__(self, world, *argv, rows=40, cols=140):
        self.world, self.raw, self.size = world, bytearray(), (rows, cols)
        self.draw = f'{world.root}/draw-{len(world.terminals)}'
        os.mkdir(self.draw, 0o700)
        pipe = self.draw + '/output'
        os.mkfifo(pipe, 0o600)
        world.tmux('new-session', '-d', '-x', str(cols), '-y', str(rows), f'stty raw -echo; exec cat {pipe}', server=self.draw)
        world.tmux('set-option', '-g', 'status', 'off', server=self.draw)
        world.tmux('resize-window', '-x', str(cols), '-y', str(rows), server=self.draw)
        self.screen = open(pipe, 'wb', buffering=0)
        self.pid, self.fd = pty.fork()
        if self.pid == 0:
            os.chdir(world.work)
            os.execve(shutil.which(argv[0], path=world.env['PATH']) if argv else '/bin/sh', argv or ('/bin/sh', '-i'), world.env)
        self.resize(rows, cols, draw=False)
        self.ended = self.closed = False
        threading.Thread(target=self.read, daemon=True).start()
        world.terminals.append(self)

    def read(self):
        while True:
            try:
                data = os.read(self.fd, 65536)
            except OSError:
                data = b''
            if not data:
                self.ended = True
                return
            self.raw += data
            try:
                self.screen.write(data)
            except OSError:
                pass  # The drawing server is gone; the raw output stays.

    def resize(self, rows, cols, draw=True):
        if draw:
            self.world.tmux('resize-window', '-x', str(cols), '-y', str(rows), server=self.draw)
        self.size = (rows, cols)
        fcntl.ioctl(self.fd, termios.TIOCSWINSZ, struct.pack('HHHH', rows, cols, 0, 0))
        os.kill(self.pid, signal.SIGWINCH)

    def text(self):
        return self.world.tmux('capture-pane', '-p', server=self.draw)

    def lines(self):
        return self.text().split('\n')

    def send(self, data, pause=0):
        """Writes as a keyboard does, and never blocks on a program that stopped reading."""
        data = data.encode() if isinstance(data, str) else data
        for at in range(0, len(data), 512):
            os.write(self.fd, data[at:at + 512])
        time.sleep(pause)

    def wait(self, wanted, seconds=15, fault=NotTested):
        wanted = [wanted] if isinstance(wanted, str) else wanted
        try:
            return until(f'the screen to show {" or ".join(map(repr, wanted))}',
                         lambda: next((w for w in wanted if w in self.text()), None), seconds, fault)
        except fault as error:
            raise fault(f'{error}; it shows:\n{self.text().strip()[-1500:]}')

    def shell(self, line, wanted=None, seconds=15):
        self.send(line + '\r')
        return self.wait(wanted, seconds) if wanted else None

    def clicked(self, column, row, button=0, times=1):
        self.send(f'\x1b[<{button};{column};{row}M\x1b[<{button};{column};{row}m' * times)

    def find(self, label):
        """Column and row of a text on the screen, counted in cells from 1."""
        for row, line in enumerate(self.lines(), 1):
            at = line.find(label)
            if at >= 0:
                return width(line[:at]) + 1, row
        raise NotTested(f'{label!r} is not on the screen:\n{self.text()[-1500:]}')

    def copied(self, since=0):
        """What the program put on the clipboard with OSC 52."""
        found = re.findall(rb'\x1b\]52;[a-z]*;([A-Za-z0-9+/=]*)', bytes(self.raw[since:]))
        return [base64.b64decode(value).decode('utf-8', 'replace') for value in found]

    def close(self):
        if self.closed:
            return
        self.closed = True
        for sent in (signal.SIGHUP, signal.SIGKILL):
            try:
                os.kill(self.pid, sent)
                time.sleep(.1)
                if os.waitpid(self.pid, os.WNOHANG)[0]:
                    break
            except (ProcessLookupError, ChildProcessError):
                break
        self.world.end_drawing(self.draw)


def width(text):
    return sum(0 if unicodedata.combining(c) else 2 if unicodedata.east_asian_width(c) in 'WF' else 1 for c in text)


class Board(Terminal):
    """The Ops board, with one member selected."""

    def __init__(self, world, member, **size):
        super().__init__(world, 'tmt', 'ops', 'ui', **size)
        self.member = member
        self.wait('Actions')
        self.select()

    def select(self):
        """Goes to the member's row by keys, as a person does, and stops when it is selected."""
        for key in ('', '\r', '\x1b[B', '\x1b[C', *['\x1b[B'] * 12):
            self.send(key, .5)
            if self.selected():
                return
        raise NotTested(f'{self.member} cannot be selected:\n{self.text()[:2500]}')

    def selected(self):
        # The name can also stand in the chat, right of the bar.
        return any(line.startswith('▌') and self.member in line.split('│')[0] for line in self.lines())

    def footer(self):
        return next((line.strip() for line in reversed(self.lines()) if line.strip(' │')), '')

    def zoom(self, ready):
        """Opens the member's own terminal in full screen; `ready` is on its screen."""
        self.send('z')
        self.wait(ready)


def detach():
    """Goes on in a process without the caller among its ancestors; the caller waits for its exit status.

    TMT looks at the ancestors of a board to tell a person from an agent. A case plays a person,
    also when an agent or a scheduled job starts it."""
    reader, writer = os.pipe()
    first = os.fork()
    if first == 0:
        os.setsid()
        if os.fork():
            os._exit(0)
        os.close(reader)
        until('its own parent to be gone', lambda: os.getppid() != os.getsid(0), 5)
        os.write(writer, f'{os.getpid()}\n'.encode())
        return writer
    os.close(writer)
    os.waitpid(first, 0)
    with os.fdopen(reader) as said:
        worker = int(said.readline() or 0)
        for number in (signal.SIGTERM, signal.SIGINT):
            signal.signal(number, lambda *_: worker and os.kill(worker, signal.SIGTERM))
        sys.exit(int(said.readline() or 2))


def main(variants, documentation):
    """Runs one variant of a case once. Exit status: 0 pass, 1 fail, 2 could not test."""
    parser = argparse.ArgumentParser(description=documentation, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('variant', choices=variants)
    parser.add_argument('--bin', required=True, help='folder with the tmt, tmt-ops and tmt-digest under test')
    parser.add_argument('--old', help='folder with an older release, for the variants that upgrade')
    parser.add_argument('--fault', choices=FAULTS, help='the fake agent makes this mistake, so the case has to fail')
    parser.add_argument('--keep', action='store_true', help='keep the world of a run that did not pass')
    args = parser.parse_args()
    report = detach()
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(2))
    code, world = 2, None
    try:
        sweep()
        world = World(os.path.realpath(args.bin), args.old and os.path.realpath(args.old))
        world.private()
        if args.fault:
            with open(world.home + '/fault', 'w') as fault:
                fault.write(args.fault)
        variants[args.variant](world)
        code = 0 if world.log and all(good for good, _ in world.log) else 1 if world.log else 2
    except Failed as error:
        print(f'FAIL {error}')
        code = 1
    except NotTested as error:
        print(f'NOT TESTED {error}')
        # A criterion that failed before the setup broke is still a failure.
        code = 1 if world and any(not good for good, _ in world.log) else 2
    except Exception:  # noqa: BLE001 - a fault of the script is never a pass or a failure of the product.
        print('NOT TESTED\n' + traceback.format_exc())
    finally:
        if world:
            with open(world.guard) as marker:
                refusals = len(marker.read().splitlines()) - 1
            if refusals:
                print(f'NOT TESTED the guard refused {refusals} calls to the host tmux')
                code = 2
            try:
                world.close(args.keep and code != 0)
            except NotTested as error:
                print(f'NOT TESTED cleanup: {error}')
                code = 2
    print({0: 'PASS', 1: 'FAIL', 2: 'NOT TESTED'}[code], flush=True)
    os.write(report, f'{code}\n'.encode())
    sys.exit(code)
