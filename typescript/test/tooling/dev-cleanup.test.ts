import { execFileSync } from 'node:child_process';
import { mkdtempSync, realpathSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';

const script = fileURLToPath(new URL('../../../scripts/dev-cleanup.py', import.meta.url));

// Import the helper without running its CLI. No production flag redirects deletion.
function exercise(scenario: string) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'dev-cleanup-')));
  try {
    return execFileSync(
      'python3',
      [
        '-IB',
        '-c',
        `
import importlib.util, json, os, re, subprocess, sys, time
from pathlib import Path
from unittest.mock import patch
spec = importlib.util.spec_from_file_location('cleanup', sys.argv[1])
c = importlib.util.module_from_spec(spec)
spec.loader.exec_module(c)
root = Path.cwd()
c.ROOT = root / 'managed'
c.CACHE = root / 'cache'
real_temporary = c.temporary
c.temporary = lambda: root / 'temp'
now = int(time.time()) + 10
day = c.DAY
def run(*args):
    sys.argv = ['dev-cleanup.py', *map(str, args)]
    c.main()
def task(kind='scratch', released=True):
    parent = c.ROOT / 'worker'
    before = set(parent.glob(kind + '-*'))
    run('new', 'worker', kind)
    path, = set(parent.glob(kind + '-*')) - before
    if released:
        run('release', 'worker', path)
    return path
def cache(letter, age):
    p = c.CACHE / (letter * 2) / (letter * 64 + '-d')
    p.parent.mkdir(parents=True)
    p.write_bytes(os.urandom(4096))
    os.utime(p, (now-age, now-age))
    return p
def clean(command, **kwargs):
    assert kwargs['timeout'] > 0
    return subprocess.CompletedProcess(command, 1, b'', b'')
subprocess.run = clean
${scenario}
`,
        script,
      ],
      { cwd: root, encoding: 'utf8', timeout: 6000 }
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
}

describe('managed developer cleanup', () => {
  it('previews the first local day even on redelivery, then applies on subsequent days', () => {
    const output = exercise(`
scratch = task()
c.CAP = 0
old = cache('f', 2*day)
with patch.object(time, 'time', return_value=now+3*day):
    run('daily')
    assert not (c.ROOT / '.first-preview').exists()
    run('daily', '--apply')
    run('daily', '--apply')
    assert scratch.exists() and old.exists()
with patch.object(time, 'time', return_value=now+5*day):
    run('daily', '--apply')
    assert not scratch.exists() and not old.exists()
    another = task()
with patch.object(time, 'time', return_value=now+8*day):
    run('daily', '--apply')
    assert not another.exists()
`);
    expect(output.match(/"action": "preview"/g)).toHaveLength(2);
  });

  it('keeps active and legacy roots and starts both retention windows at release', () => {
    const output = exercise(`
scratch, evidence, active = task(), task('evidence'), task(released=False)
legacy = root / 'worker-old'
legacy.mkdir()
(scratch / 'child').mkdir()
(scratch / 'child/data').write_text('fixture')
try:
    run('release', 'other', active)
    raise AssertionError('cross-seat release')
except (ValueError, OSError):
    pass
with patch.object(time, 'time', return_value=now+day):
    run('sweep', '--apply')
    assert scratch.exists() and evidence.exists()
with patch.object(time, 'time', return_value=now+2*day):
    run('sweep')
    assert scratch.exists()
    run('sweep', '--apply')
    assert not scratch.exists() and evidence.exists()
c.sweep_seats(now+3*day, True)
assert not evidence.exists() and active.exists() and legacy.exists()
`);
    expect(output).toContain('"action": "eligible"');
    expect(output).toContain('"action": "removed"');
  });

  it('refuses Git trees, links, sockets, changed identities, fresh nested files and busy paths', () => {
    exercise(`
import socket
git, linked, special, changed, fresh, busy = [task() for _ in range(6)]
(git / '.git').write_text('gitdir: elsewhere')
outside = root / 'keep'
outside.write_text('outside')
(linked / 'alias').symlink_to(outside)
with socket.socket(socket.AF_UNIX) as sock:
    sock.bind(str(special / 's').removeprefix(str(root) + '/'))
changed.rename(root / 'previous')
changed.mkdir(mode=0o700)
(fresh / 'nested').mkdir()
new = fresh / 'nested/file'
new.touch()
os.utime(new, (now+3*day, now+3*day))
def held(cmd, **kw):
    if cmd[0].endswith('lsof') and cmd[-1] == str(busy):
        return subprocess.CompletedProcess(cmd, 0, b'open', b'')
    return clean(cmd, **kw)
subprocess.run = held
c.sweep_seats(now+3*day, True)
assert all(p.exists() for p in [git, linked, special, changed, new, busy])
assert outside.read_text() == 'outside'
`);
  });

  it.runIf(process.platform === 'darwin')('finds the temporary folder of the user', () => {
    const folder = execFileSync('getconf', ['DARWIN_USER_TEMP_DIR'], { encoding: 'utf8' }).trim();
    expect(exercise('print(real_temporary())').trim()).toBe(realpathSync(folder));
  });

  it('removes day-old leftovers of test runs and nothing that is in use, recent or a store', () => {
    const output = exercise(String.raw`
temp = root / 'temp'
temp.mkdir()
def put(name, *files, age=2 * day):
    for file in files:
        item = temp / name / file
        item.parent.mkdir(parents=True, exist_ok=True)
        item.write_bytes(b'x')
    (temp / name).mkdir(exist_ok=True)
    for item in [*(temp / name).rglob('*'), temp / name]:
        os.utime(item, (now - age, now - age))
    return temp / name
hashed = 'ssr/' + 'a' * 40
gone = [
    put('V1StGXR8_Z5jdHi6B-myT', hashed),
    put('go-build123', 'b001/exe/cli.test'),
    put('tmt-core-test-process-77', 'home/config'),
    put('TestRestartKeeps123', '001/global/tmt.db'),
]
(gone[3] / 'link').symlink_to(root)
os.utime(gone[3], (now - 2 * day, now - 2 * day))
busy = put('go-build456', 'b001/exe/cli.test')
kept = [
    busy,
    put('W1StGXR8_Z5jdHi6B-myT', hashed, 'notes.txt'),
    put('AudioConverterService'),
    put('TestColab9', '001/spaces/pages.db'),
    put('TestRecent9', 'a', age=day / 2),
    put('somebody-elses-1', 'a'),
]
late = put('TestLate9', 'deep/a')
os.utime(late / 'deep' / 'a', (now, now))
(temp / 'go-build789').symlink_to(root)
def used(command, **kwargs):
    if busy.name in command[-1]:
        return subprocess.CompletedProcess(command, 0, b'77', b'')
    return clean(command, **kwargs)
c.subprocess.run = used
c.sweep_leftovers(now, False)
assert all(p.exists() for p in gone)
c.sweep_leftovers(now, True)
assert not any(p.exists() for p in gone)
assert all(p.exists() for p in [*kept, late, root])
assert (temp / 'go-build789').is_symlink()
`);
    expect(output.match(/"action": "removed"/g)).toHaveLength(4);
    expect(output).toContain('busy or unknown');
    expect(output).toContain('Colab store');
    expect(output).toContain('not only a vitest cache');
  });

  it('plans oldest first by allocated bytes, stops at the cap and protects the last six hours', () => {
    const output = exercise(`
assert c.CAP == 40_000_000_000
assert c.GO_IDLE == 6 * 3600
recent, oldest, second = cache('a', c.GO_IDLE), cache('f', 3*day), cache('b', c.GO_IDLE+1)
for name in ['README', 'trim.txt', 'aa/other']:
    (c.CACHE / name).write_text('keep')
(c.CACHE / 'aa' / ('a'*64 + '-a')).symlink_to(oldest)
c.CAP = sum(p.stat().st_blocks * 512 for p in (recent, second))
c.sweep_go(now, False)
assert oldest.exists()
c.sweep_go(now, True)
assert not oldest.exists() and second.exists()
c.CAP = 0
c.sweep_go(now, True)
assert not second.exists() and recent.exists()
for name in ['README', 'trim.txt', 'aa/other']:
    assert (c.CACHE / name).read_text() == 'keep'
`);
    const rows = output
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    expect(rows.map((row) => row.action)).toEqual([
      'inventory',
      'eligible',
      'inventory',
      'eligible',
      'removed',
      'inventory',
      'eligible',
      'removed',
    ]);
    expect(rows[1].path).toBe(rows[4].path);
  });

  it('trims beside running Go and keeps an entry used since the scan', () => {
    const output = exercise(`
c.CAP = 0
used, gone, old = cache('d', 3*day), cache('b', 2*day), cache('f', day)
def refuse(*args, **kwargs):
    raise AssertionError('the trim must not depend on running processes')
subprocess.run = refuse
report = c.report
def race(path, action, reason, size=0):
    report(path, action, reason, size)
    if action == 'eligible' and path == used:
        os.utime(used)
    if action == 'eligible' and path == gone:
        gone.unlink()
c.report = race
c.sweep_go(now, True)
assert used.exists() and not gone.exists() and not old.exists()
`);
    expect(output).toContain('used since the scan');
  });
});
