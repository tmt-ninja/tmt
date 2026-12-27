"""A private Rex server and the layout of an installed release, on top of the QA world. Written by qa-claude-2."""
import hashlib, json, os, re, shutil, signal, subprocess, time, uuid
from urllib.parse import quote

import world as W
from world import Failed, NotTested, until  # noqa: F401 - the case takes them from here.

REX = shutil.which('rex') or os.path.expanduser('~/Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS/rex')
CLI = os.environ.get('QA_CLI', '')


class RexWorld(W.World):
    def __init__(self, binaries, old=None, managed=True):
        if not os.path.exists(REX):
            raise NotTested('needs Rex')
        if managed and not os.path.isfile(CLI + '/tmt-driver-herdr'):
            raise NotTested('needs QA_CLI: the folder of an unpacked tmt-cli archive')
        super().__init__(binaries, old)
        self.rexes = []
        os.symlink(REX, self.bin + '/rex')
        for name in ('REX_SERVER', 'REX_BLOCK', 'REX_SESSION', 'REX_CLIENT', 'REX_CONFIG'):
            self.env.pop(name, None)
        if managed:
            self.manage()
        self.sock = self.home + '/Library/Application Support/rex/server.sock'  # Rex's default place, below the private HOME

    def manage(self):
        """The layout and receipt that an installed release has, inside this world."""
        prefix, rid = self.root + '/p', str(uuid.uuid4())
        rel = f'{prefix}/lib/tmt/releases/{rid}'
        os.makedirs(rel, 0o755); os.makedirs(prefix + '/bin', 0o755)
        files = ['LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt', 'tmt', 'tmt-driver-herdr']
        sums = {}
        for f in files:
            shutil.copy(f'{CLI}/{f}', f'{rel}/{f}')
            sums[f] = hashlib.sha256(open(f'{rel}/{f}', 'rb').read()).hexdigest()
        version = subprocess.run([rel + '/tmt', '--version'], env=self.env, capture_output=True, text=True).stdout.strip()
        json.dump({'schema_version': 1, 'release_id': rid, 'prefix': prefix, 'version': version, 'channel': 'alpha',
                   'pinned_version': None, 'archive': 'tmt-cli-aarch64-apple-darwin.tar.gz', 'archive_sha256': '0' * 64,
                   'target': 'aarch64-apple-darwin', 'file_sha256': sums, 'source': 'local-archive'}, open(rel + '/receipt.json', 'w'))
        os.chmod(rel + '/receipt.json', 0o600)
        os.symlink('releases/' + rid, prefix + '/lib/tmt/current')
        os.symlink('../lib/tmt/current/tmt', prefix + '/bin/tmt')
        os.remove(self.bin + '/tmt'); os.symlink(prefix + '/bin/tmt', self.bin + '/tmt')
        self.env.pop('TMT_EXECUTABLE', None)

    def programs(self):
        rows = subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout.splitlines()
        return {int(r[0]): r[1] for r in (r.strip().split(None, 1) for r in rows)
                if len(r) == 2 and r[1].startswith((self.bin + '/', self.root + '/p/'))}

    # Rex
    def url(self, sock=None):
        return 'unix://' + quote(sock or self.sock)

    def start_rex(self):
        assert self.sock.startswith(self.root + '/') and 'REX_SERVER' not in self.env
        os.makedirs(os.path.dirname(self.sock), 0o700, exist_ok=True)
        open(self.root + '/init.lua', 'a').close()
        env = {**self.env, 'TMPDIR': self.root}
        log = open(self.root + '/rex.log', 'a')
        s = subprocess.Popen([self.bin + '/rex', 'server', 'run', '--listen', self.url(), '--state-dir', self.root + '/rs',
                              '--config', self.root + '/init.lua'], env=env, cwd=self.work, stdout=log, stderr=log)
        self.rexes.append(s)
        until('the Rex server', lambda: os.path.exists(self.sock) and self.rex('ls', may_fail=True) is not None, 15)
        return s

    def stop_rex(self, kill=False):
        s = self.rexes[-1]
        if s.poll() is None:
            s.send_signal(signal.SIGKILL if kill else signal.SIGINT)
            try: s.wait(15)
            except subprocess.TimeoutExpired: s.kill(); s.wait()

    def rex(self, *argv, may_fail=False):
        code, out = self.run(self.bin + '/rex', '--autostart=false', '--color=never', '--server', self.url(), *argv)
        if code and not may_fail:
            raise NotTested(f'rex {argv}: {code} {out}')
        return None if code else out.rstrip('\n')

    def block(self, session='work', command=('/bin/sh', '-i'), cwd=None):
        have = self.rex('ls', '--json')
        if f'"{session}"' not in have:
            out = self.rex('new', session, '--cwd', cwd or self.work, '--shell=none', '--json', '--', *command)
        else:
            out = self.rex('run', '-s', session, '--focus=false', '--cwd', cwd or self.work, '--shell=none', '--json', '--', *command)
        b = re.search(r'block:[0-9a-f-]+', out)
        if not b: raise NotTested(out)
        time.sleep(.5)
        return b.group(0)

    def rtype(self, block, line, enter=True):
        if line: self.rex('send', '-b', block, line)  # Rex refuses an empty one.
        if enter: self.rex('send-key', '-b', block, 'enter')

    def rscreen(self, block):
        return self.rex('capture', '-b', block, '--trim', '--unwrap', may_fail=True) or ''

    def rask(self, block, command, timeout=30):
        self.asked = getattr(self, 'asked', 0) + 1
        path = f'{self.root}/ask-{self.asked}'
        self.rtype(block, f'{{ {command}; }} >{path} 2>&1; echo $? >{path}.rc')
        until(command, lambda: os.path.exists(path + '.rc') and open(path + '.rc').read().strip(), timeout, Failed)
        return int(open(path + '.rc').read()), open(path).read()

    def rprivate(self):
        """No Rex pane may lead to the person's Rex or tmux."""
        code, out = self.rask(self.block('guard'), 'env')
        got = dict(l.split('=', 1) for l in out.splitlines() if '=' in l)
        if got.get('REX_SERVER') not in (None, self.url()) or got.get('HOME') != self.home or got.get('TMUX') or got.get('TMT_HOME') != self.home + '/tmt' \
                or got.get('TMT_GO_TEST_TMUX_GUARD') != self.guard:
            raise NotTested('the Rex pane is not private:\n' + out)
        wrong = W.strangers(self.rask(self.block('guard'), W.RESOLVE)[1], self.bin)
        if wrong:
            raise NotTested(f'a Rex pane reaches programs of the person: {wrong}')
        self.rex('kill', 'guard')

    def end_everything(self):
        for s in getattr(self, 'rexes', []):
            if s.poll() is None:
                s.send_signal(signal.SIGINT)
                try: s.wait(8)
                except subprocess.TimeoutExpired: s.kill(); s.wait()
        super().end_everything()
