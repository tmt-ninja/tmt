import { spawn, spawnSync, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { once } from 'node:events';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';

const script = fileURLToPath(new URL('../../../scripts/browser-slot.sh', import.meta.url));

/** A command that reports its start, then runs until the test closes its stdin. */
const HELD = [
  'sh',
  '-c',
  'echo "start $1" >>"$2"; echo started; cat >/dev/null; echo "end $1" >>"$2"',
  'held',
];

let root: string;
let env: NodeJS.ProcessEnv;
let runs: Run[] = [];
let strays: number[] = [];

interface Run {
  child: ChildProcessWithoutNullStreams;
  out(): string;
  saw(text: string): Promise<void>;
  exit: Promise<number | null>;
}

function slot(seat: string, command: string[], extra: string[] = [], cwd = root): Run {
  const options = ['--identity', seat, '--tests', '1', '--minutes', '1', ...extra];
  return start(seat, script, [...options, '--', ...command], cwd);
}

function start(seat: string, file: string, args: string[], cwd = root): Run {
  const child = spawn(file, args, { cwd, env });
  let output = '';
  const listeners = new Set<() => void>();
  for (const stream of [child.stdout, child.stderr]) {
    stream.on('data', (chunk) => {
      output += String(chunk);
      listeners.forEach((listener) => listener());
    });
  }
  const exit = once(child, 'close').then(([code]) => code as number | null);
  const run: Run = {
    child,
    exit,
    out: () => output,
    saw: (text) =>
      new Promise((resolve, reject) => {
        const look = () => {
          if (!output.includes(text)) return;
          listeners.delete(look);
          resolve();
        };
        listeners.add(look);
        look();
        void exit.then(() => {
          look();
          reject(new Error(`${seat} ended without "${text}":\n${output}`));
        });
      }),
  };
  runs.push(run);
  return run;
}

const held = (seat: string) => slot(seat, [...HELD, seat, path.join(root, 'order')]);
const finish = (run: Run) => {
  run.child.stdin.end();
  return run.exit;
};
const order = () => readFileSync(path.join(root, 'order'), 'utf8').trim().split('\n');
/** The Mac's readings, faked: no test may turn a real display off. */
const mac = (now: { minutes: number; idleSeconds: number; held: number }) =>
  writeFileSync(
    path.join(root, 'mac', 'values'),
    `${now.minutes} ${now.idleSeconds} ${now.held}\n`
  );
/** The host's load, memory pressure level and GiB free on /, faked, on a host of 8 cores. */
const reading = (load: number, level: number, free: number | string = 500) =>
  writeFileSync(path.join(root, 'reading'), `${load} 8 ${level} ${free}`);
const executable = (file: string, body: string) =>
  writeExecutable(path.join(root, file), `#!/bin/sh\n${body}\n`, 0o755);

/**
 * The default tools, published once and read-only. Every case links to them, and a tool finds
 * its case's folder by the path of that link. `executable` replaces the link with the case's own file.
 */
let tools: string;
const defaults = ['mac/pmset', 'mac/ioreg', 'gate', 'ps', 'tmt'];
beforeAll(() => {
  tools = mkdtempSync(path.join(os.tmpdir(), 'browser-slot-tools-'));
  mkdirSync(path.join(tools, 'mac'));
  const tool = (file: string, body: string) =>
    writeExecutable(path.join(tools, file), `#!/bin/sh\nroot=\${0%/*}\n${body}\n`, 0o555);
  const values = 'read -r minutes idle held <"$root/values"';
  tool(
    'mac/pmset',
    `${values}
case "$*" in
  -g) echo ' sleep 0'; echo " displaysleep         $minutes" ;;
  '-g assertions') echo "   PreventUserIdleDisplaySleep    $held" ;;
  *) echo "$*" >>"\${root%/mac}/pmset.log" ;;
esac`
  );
  tool('mac/ioreg', `${values}\necho "      \\"HIDIdleTime\\" = \${idle}000000000"`);
  tool('gate', `[ ! -f "$root/busy" ] || { echo 'WAIT load1 99'; exit 1; }\necho GO`);
  // Real processes, but only this test's: the host's own browsers stay out of it.
  tool('ps', `ps "$@" | awk -v own="$root/" -v self="$PPID" 'index($0, own) || $1 == self'`);
  tool('tmt', `echo "$*" >>"$root/talk.log"`);
});
afterAll(() => rmSync(tools, { recursive: true, force: true }));

beforeEach(() => {
  root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'browser-slot-')));
  mkdirSync(path.join(root, 'go', 'bin'), { recursive: true });
  mkdirSync(path.join(root, 'mac'));
  for (const tool of defaults) symlinkSync(path.join(tools, tool), path.join(root, tool));
  mac({ minutes: 10, idleSeconds: 0, held: 0 });
  env = {
    ...process.env,
    PATH: `${path.join(root, 'mac')}${path.delimiter}${process.env.PATH}`,
    CLAUDECODE: '1',
    CODEX_TOOL_CALL_ID: '',
    ANTIGRAVITY_AGENT: '',
    TMT: path.join(root, 'tmt'),
    TMT_HOST_HEALTH: path.join(root, 'gate'),
    TMT_BROWSER_SLOT_DIR: path.join(root, 'state'),
    TMT_HEAVY_SLOT_DIR: path.join(root, 'heavy'),
    TMT_BROWSER_SLOT_PS: path.join(root, 'ps'),
    TMT_BROWSER_SLOT_GATE_WAIT: '0',
    TMT_BROWSER_SLOT_BROWSER_WAIT: '0',
    TMT_BROWSER_SLOT_TURN: '0',
    TMT_BROWSER_SLOT_POLL: '0',
    // No room for an extra place unless a test says so: the real host's load stays out.
    TMT_HOST_READING: path.join(root, 'reading'),
  };
  // Full, but not above the load at which a failed browser run may be repeated.
  reading(8, 1);
});

afterEach(async () => {
  for (const run of runs) {
    run.child.stdin.end();
    run.child.kill('SIGTERM');
    // A process a failed case left behind may still hold these pipes.
    run.child.stdout.destroy();
    run.child.stderr.destroy();
    await run.exit;
  }
  for (const pid of strays) {
    try {
      process.kill(pid, 'SIGKILL');
    } catch {
      // already gone
    }
  }
  runs = [];
  strays = [];
  rmSync(root, { recursive: true, force: true });
});

/**
 * Runs a command that starts `argv` detached, as `executable`, and leaves it
 * running. Returns the pid the slot must report.
 */
async function leak(executable: string, argv: string[]): Promise<number> {
  const run = slot('leaker', [
    'python3',
    '-c',
    'import subprocess,sys; p = subprocess.Popen(sys.argv[2:], executable=sys.argv[1], start_new_session=True, stdin=-3, stdout=-3, stderr=-3); print("left", p.pid, flush=True)',
    executable,
    ...argv,
  ]);
  const code = await run.exit;
  const pid = Number(/left (\d+)/.exec(run.out())?.[1]);
  strays.push(pid);
  expect(code, run.out()).toBe(70);
  expect(run.out()).toContain('LEFTOVER PROCESSES');
  expect(run.out()).toContain(`pid ${pid}:`);
  return pid;
}

const heavy = (seat: string, command: string[], extra: string[] = []) =>
  start(seat, script, ['--heavy', ...extra, '--', ...command]);
const heavyHeld = (seat: string, extra: string[] = []) =>
  heavy(seat, [...HELD, seat, path.join(root, 'order')], extra);

/**
 * A holder as the private script is one: `zsystem flock` takes an fcntl record
 * lock on a place file and writes `<pid> <directory>` beside it. The lock and
 * the command live in this one process.
 */
const OUTSIDE = `
import fcntl, os, subprocess, sys
place = os.path.join(sys.argv[1], sys.argv[2])
os.makedirs(sys.argv[1], exist_ok=True)
handle = open(place, "a")
try:
    fcntl.lockf(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
except OSError:
    sys.exit(75)
open(place + ".holder", "w").write(f"{os.getpid()} {os.getcwd()}")
print("started", flush=True)
if sys.argv[3:]:
    sys.exit(subprocess.call(sys.argv[3:]))
sys.stdin.read()
`;
const outside = (place: string, command: string[] = []) =>
  start(`outside-${place}`, 'python3', [
    '-c',
    OUTSIDE,
    path.join(root, 'heavy'),
    place,
    ...command,
  ]);

describe('heavy slots', () => {
  beforeEach(() => {
    env.TMT_BROWSER_SLOT_POLL = '0.05';
    // The real process list: nesting is read from this process's own parents.
    delete env.TMT_BROWSER_SLOT_PS;
    delete env.TMT_HEAVY_SLOT;
  });

  it('holds two at most and serves waiters in the order they came', async () => {
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const c = heavyHeld('c');
    await c.saw('no heavy place free');
    const d = heavyHeld('d');
    await d.saw('waiting, 1 ahead');
    expect(order()).toEqual(['start a', 'start b']);
    await finish(b);
    await c.saw('started');
    expect(order()).toEqual(['start a', 'start b', 'end b', 'start c']);
    await finish(a);
    await d.saw('started');
    expect(await finish(c)).toBe(0);
    expect(await finish(d)).toBe(0);
  });

  it.each([
    ['--heavy', ['start a', 'start b', 'end a', 'end b']],
    ['--quick', ['start a', 'end a']],
  ])('serves %s by rank, and in arrival order within a rank', async (kind, before) => {
    const job = (name: string, ...rank: string[]) =>
      start(name, script, [kind, ...rank, '--', ...HELD, name, path.join(root, 'order')]);
    const holders = [];
    for (const name of kind === '--heavy' ? ['a', 'b'] : ['a']) {
      holders.push(job(name));
      await holders.at(-1)!.saw('started');
    }
    // `plain` is the head of the line and already asks for a place when the others come.
    const plain = job('plain');
    await plain.saw(`no ${kind.slice(2)} place free`);
    const second = job('second', '--rank', '2');
    await second.saw('waiting');
    const first = job('first', '--rank', '1');
    await first.saw('waiting');
    const late = job('late', '--rank', '1');
    await late.saw('waiting');
    for (const run of holders) expect(run.out()).not.toContain('stopped');
    // One place at a time, so that the order of the starts is the order of the line.
    const keep = kind === '--heavy' ? holders.pop() : undefined;
    await finish(holders[0]);
    for (const run of [first, late, second, plain]) {
      await run.saw('started');
      expect(await finish(run)).toBe(0);
    }
    if (keep) await finish(keep);
    expect(
      order()
        .filter((line) => line.startsWith('start'))
        .slice(-4)
    ).toEqual(['start first', 'start late', 'start second', 'start plain']);
    expect(order()).toEqual(expect.arrayContaining(before));
    const log = readFileSync(path.join(root, 'heavy', 'jobs.log'), 'utf8')
      .trim()
      .split('\n');
    expect(log.map((line) => JSON.parse(line).rank).filter(Boolean)).toEqual([1, 1, 2]);
  });

  it('frees the place of a killed holder', async () => {
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const c = heavyHeld('c');
    await c.saw('no heavy place free');
    a.child.kill('SIGKILL');
    await c.saw('started');
    expect(await finish(c)).toBe(0);
  });

  it('exits 75 without running the command, at the head of the line or behind it', async () => {
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const alone = heavyHeld('c', ['--wait-min', '0']);
    expect(await alone.exit, alone.out()).toBe(75);
    const head = heavyHeld('head');
    await head.saw('no heavy place free');
    const behind = heavyHeld('d', ['--wait-min', '0']);
    expect(await behind.exit, behind.out()).toBe(75);
    expect(order()).toEqual(['start a', 'start b']);
    head.child.kill('SIGKILL');
  });

  it('passes the command its exit code and a default GOMAXPROCS', async () => {
    delete env.GOMAXPROCS;
    const run = heavy('a', ['sh', '-c', 'echo "procs $GOMAXPROCS"; exit 9']);
    expect(await run.exit).toBe(9);
    expect(run.out()).toContain('procs 3\n');
    env.GOMAXPROCS = '7';
    const set = heavy('b', ['sh', '-c', 'echo "procs $GOMAXPROCS"']);
    expect(await set.exit).toBe(0);
    expect(set.out()).toContain('procs 7\n');
  });

  it('lets a call below a holder through, and nobody for an inherited variable', async () => {
    const a = heavyHeld('a');
    await a.saw('started');
    const nest = heavy('b', [script, '--heavy', '--wait-min', '0', '--', 'echo', 'nested ran']);
    expect(await nest.exit, nest.out()).toBe(0);
    expect(nest.out()).toContain('nested ran');
    const b = heavyHeld('c');
    await b.saw('started');
    env.TMT_HEAVY_SLOT = '1';
    const stranger = heavy('d', ['echo', 'ran'], ['--wait-min', '0']);
    expect(await stranger.exit, stranger.out()).toBe(75);
  });

  it('does not let a call through for a holder record whose place is free', async () => {
    mkdirSync(path.join(root, 'heavy'));
    // Names this process, which is above the call, but holds no lock.
    writeFileSync(path.join(root, 'heavy', '1.holder'), `${process.pid} ${root}`);
    const run = heavy('a', ['true']);
    expect(await run.exit).toBe(0);
    expect(run.out()).toContain('got heavy place 1');
  });

  it('counts the same two places as a script that locks the files itself', async () => {
    const old = outside('1');
    await old.saw('started');
    const a = heavyHeld('a');
    await a.saw('started');
    expect(a.out()).toContain('got heavy place 2');
    const b = heavyHeld('b');
    await b.saw('no heavy place free');
    // The other way round: the outside script cannot take a place held here.
    expect(await outside('2').exit).toBe(75);
    expect(order()).toEqual(['start a']);
    await finish(old);
    await b.saw('started');
    expect(await outside('1').exit).toBe(75);
    await finish(a);
    await finish(b);
    // Below such a holder a call passes too.
    const nest = outside('1', [script, '--heavy', '--wait-min', '0', '--', 'echo', 'nested ran']);
    expect(await nest.exit, nest.out()).toBe(0);
    expect(nest.out()).toContain('nested ran');
    expect(nest.out()).not.toContain('got heavy place');
  });

  it('gives no new place while a browser run waits at the host gate', async () => {
    env.TMT_BROWSER_SLOT_GATE_WAIT = '600';
    writeFileSync(path.join(root, 'busy'), '');
    /** Holds the browser slot and waits at the gate; only it gets the faked process list. */
    const waiting = async (seat: string) => {
      env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
      const run = held(seat);
      delete env.TMT_BROWSER_SLOT_PS;
      await run.saw('host busy, keeping the place');
      return run;
    };
    const running = heavyHeld('running');
    await running.saw('started');

    const killed = await waiting('killed');
    const a = heavyHeld('a');
    await a.saw('a browser run waits for a calm host');
    const b = heavyHeld('b');
    await b.saw('waiting, 1 ahead');
    // A place is free, the running job goes on, and a caller's own deadline still counts.
    const late = heavyHeld('late', ['--wait-min', '0']);
    expect(await late.exit, late.out()).toBe(75);
    expect(order()).toEqual(['start running']);
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain('heavy 2: free');
    expect(status.out()).toContain('heavy: no new place while a browser run waits');
    // A killed holder holds nothing back.
    killed.child.kill('SIGKILL');
    await a.saw('started');
    expect(order()).toEqual(['start running', 'start a']);
    expect(await finish(a)).toBe(0);
    await b.saw('started');
    expect(await finish(b)).toBe(0);

    // Nor does one that the gate let through, while its command runs.
    const web = await waiting('web');
    const c = heavyHeld('c');
    await c.saw('a browser run waits for a calm host');
    rmSync(path.join(root, 'busy'));
    await web.saw('started');
    await c.saw('started');
    expect(await finish(c)).toBe(0);
    expect(await finish(web)).toBe(0);
    expect(await finish(running)).toBe(0);
  });

  const jobs = () =>
    readFileSync(path.join(root, 'heavy', 'jobs.log'), 'utf8')
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line) as Record<string, unknown>);

  const twoHeld = async () => {
    const runs = [heavyHeld('a'), heavyHeld('b')];
    for (const run of runs) await run.saw('started');
    return runs;
  };

  it.each([
    ['load1 at the number of cores', 8, 1, 500, 'load1 8.0 is not below 8 cores'],
    ['memory pressure that is not normal', 1, 2, 500, 'memory pressure is not normal'],
    ['60 GiB free on /', 1, 1, 60, '60 GiB free on /, more than 60 needed'],
    ['free space that cannot be read', 1, 1, '?', 'the free space on / cannot be read'],
  ])('gives no extra place with %s', async (_name, load, level, free, why) => {
    env.TMT_HEAVY_EXTRA_SETTLE = '0';
    reading(load, level, free);
    const two = await twoHeld();
    const full = heavy('full', ['true'], ['--wait-min', '0']);
    expect(await full.exit, full.out()).toBe(75);
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain(`heavy 3: free (not given now: ${why})`);
    // Places 1 and 2 and the quick place do not ask.
    const quick = start('quick', script, ['--quick', '--wait-min', '0', '--', 'true']);
    expect(await quick.exit, quick.out()).toBe(0);
    for (const run of two) expect(await finish(run)).toBe(0);
  });

  it('gives places 3 and 4 while the host has room, and no fifth', async () => {
    env.TMT_HEAVY_EXTRA_SETTLE = '0';
    reading(7.9, 1, 101);
    const two = await twoHeld();
    const c = heavyHeld('c');
    await c.saw('got heavy place 3');
    const d = heavyHeld('d');
    await d.saw('got heavy place 4');
    const e = heavy('e', ['true'], ['--wait-min', '0']);
    expect(await e.exit, e.out()).toBe(75);
    for (const run of [...two, c, d]) expect(await finish(run)).toBe(0);
  });

  it('passes a call below the holder of an extra place', async () => {
    reading(1, 1);
    const two = await twoHeld();
    const nest = heavy('n', [script, '--heavy', '--wait-min', '0', '--', 'echo', 'nested ran']);
    expect(await nest.exit, nest.out()).toBe(0);
    expect(nest.out()).toContain('got heavy place 3');
    expect(nest.out()).toContain('nested ran');
    expect(nest.out().match(/got heavy place/g)).toHaveLength(1);
    for (const run of two) expect(await finish(run)).toBe(0);
  });

  it('gives one extra place and then waits for the load to show it', async () => {
    reading(1, 1);
    env.TMT_HEAVY_EXTRA_SETTLE = '600';
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const c = heavyHeld('c');
    await c.saw('got heavy place 3');
    const d = heavy('d', ['true'], ['--wait-min', '0']);
    expect(await d.exit, d.out()).toBe(75);
    for (const run of [a, b, c]) expect(await finish(run)).toBe(0);
  });

  const quickHeld = (seat: string) =>
    start(seat, script, ['--quick', '--', ...HELD, seat, path.join(root, 'order')]);

  it('gives quick jobs one place of their own, in their own line', async () => {
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const first = quickHeld('first');
    await first.saw('got the quick place');
    await first.saw('started');
    const second = quickHeld('second');
    await second.saw('no quick place free');
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain(`quick holds: pid ${first.child.pid} ${root}`);
    expect(status.out()).toContain(`quick waits: pid ${second.child.pid} ${root}`);
    expect(await finish(first)).toBe(0);
    await second.saw('started');
    expect(await finish(second)).toBe(0);
    for (const run of [a, b]) expect(await finish(run)).toBe(0);
  });

  it('stops the whole group of a quick job that runs too long', async () => {
    env.TMT_QUICK_SECONDS = '1';
    const pidFile = path.join(root, 'pid');
    // The grandchild ignores TERM, so only the group's KILL ends it.
    const run = start('slow', script, [
      '--quick',
      '--',
      'sh',
      '-c',
      `sh -c 'trap "" TERM; echo $$ >"$1"; exec sleep 600' stubborn "$1" & wait`,
      'slow',
      pidFile,
    ]);
    expect(await run.exit, run.out()).toBe(76);
    expect(run.out()).toContain('too long for --quick: run it with --heavy');
    const pid = Number(readFileSync(pidFile, 'utf8'));
    strays.push(pid);
    // Its pipes are closed, so it is dead; init may not have reaped it yet.
    const state = spawnSync('ps', ['-o', 'stat=', '-p', String(pid)], { encoding: 'utf8' });
    expect(state.stdout.trim()).toMatch(/^(Z.*)?$/);
    expect(jobs()).toMatchObject([{ place: 'quick', exit: 76 }]);
    const next = start('next', script, ['--quick', '--wait-min', '0', '--', 'true']);
    expect(await next.exit, next.out()).toBe(0);
  });

  it('starts a quick job while a browser run waits at the host gate', async () => {
    env.TMT_BROWSER_SLOT_GATE_WAIT = '600';
    writeFileSync(path.join(root, 'busy'), '');
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    const web = held('web');
    delete env.TMT_BROWSER_SLOT_PS;
    await web.saw('host busy, keeping the place');
    const quick = start('quick', script, ['--quick', '--wait-min', '0', '--', 'echo', 'ran']);
    expect(await quick.exit, quick.out()).toBe(0);
    expect(quick.out()).toContain('ran');
    expect(web.out()).not.toContain('started');
    rmSync(path.join(root, 'busy'));
    await web.saw('started');
    expect(await finish(web)).toBe(0);
  });

  it('goes back to places 1 and 2 alone on the switch, and forth again', async () => {
    env.TMT_HEAVY_EXTRA_SETTLE = '0';
    reading(1, 1);
    const set = (args: string[]) => start('switch', script, args).exit;
    const two = await twoHeld();
    const quick = quickHeld('first');
    await quick.saw('got the quick place');
    const waiter = quickHeld('second');
    await waiter.saw('no quick place free');
    expect(await set(['--two-places', 'trial stopped'])).toBe(0);
    // A waiter for the quick place is told at once; its command did not run.
    expect(await waiter.exit, waiter.out()).toBe(75);
    expect(waiter.out()).toContain('switched off while waiting');
    // No extra place, and --quick queues for places 1 and 2 as a heavy job.
    const extra = heavy('extra', ['true'], ['--wait-min', '0']);
    expect(await extra.exit, extra.out()).toBe(75);
    const asHeavy = start('asHeavy', script, ['--quick', '--wait-min', '0', '--', 'true']);
    expect(await asHeavy.exit, asHeavy.out()).toBe(75);
    expect(asHeavy.out()).toContain('--quick runs as a heavy job');
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain('only places 1 and 2 are given: trial stopped');
    expect(await set(['--all-places'])).toBe(0);
    const third = heavy('third', ['true'], ['--wait-min', '0']);
    expect(await third.exit, third.out()).toBe(0);
    expect(third.out()).toContain('got heavy place 3');
    for (const run of [...two, quick]) expect(await finish(run)).toBe(0);
  });

  it('logs each job with its place, times, exit code and load at the start', async () => {
    reading(3.26, 1);
    expect(await heavy('a', ['sh', '-c', 'exit 9']).exit).toBe(9);
    const b = heavyHeld('b');
    await b.saw('started');
    const c = heavyHeld('c');
    await c.saw('started');
    reading(9, 1);
    expect(await heavy('d', ['true'], ['--wait-min', '0']).exit).toBe(75);
    for (const run of [b, c]) await finish(run);
    expect(jobs().slice(0, 2)).toMatchObject([
      {
        place: '1',
        waitedSeconds: 0,
        ranSeconds: 0,
        exit: 9,
        load1: 3.3,
        worktree: root,
        command: 'sh -c exit 9',
      },
      { place: null, exit: 75, load1: 9 },
    ]);
    expect(jobs()).toHaveLength(4);
  });

  /** A browser run at a busy gate; only it gets the faked process list. */
  const atGate = (seat: string) => {
    writeFileSync(path.join(root, 'busy'), '');
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    const run = held(seat);
    delete env.TMT_BROWSER_SLOT_PS;
    return run;
  };

  it('gives the heavy line a turn when the gate does not pass, then holds it back again', async () => {
    env.TMT_BROWSER_SLOT_GATE_WAIT = '2';
    env.TMT_BROWSER_SLOT_TURN = '600';
    const web = atGate('web');
    await web.saw('host busy, keeping the place');
    const a = heavyHeld('a');
    await a.saw('a browser run waits for a calm host');
    await web.saw('the heavy line gets a turn (round 1 of 3)');
    await a.saw('started');
    // Nothing waits any more, so the turn ends long before its 600 s.
    await web.saw('the heavy line gets a turn (round 2 of 3)');
    rmSync(path.join(root, 'busy'));
    await web.saw('started');
    expect(await finish(web)).toBe(0);
    expect(await finish(a)).toBe(0);
  });

  it.each([
    ['behind the last waiter', [], ['b', 'c', 'a']],
    ['behind the next one when it is alone in its rank', ['--rank', '1'], ['b', 'a', 'c']],
  ])('a run that does not get a calm host steps back %s', async (_name, rank, served) => {
    executable('gate', `[ "$2" != --calm ] || [ ! -f "${root}/busy" ] || exit 1\necho GO`);
    writeFileSync(path.join(root, 'busy'), '');
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    env.TMT_BROWSER_SLOT_GATE_WAIT = '0.2';
    // All three stand in line before the first of them asks the gate.
    const first = held('first');
    await first.saw('started');
    const log = path.join(root, 'order');
    const calm = slot('a', ['sh', '-c', `echo a >>"${log}"`], ['--calm', ...rank]);
    await calm.saw('waiting, 1 ahead');
    // Whoever is let pass makes the host calm.
    const next = (seat: string) =>
      slot(seat, ['sh', '-c', `echo ${seat} >>"${log}"; rm -f "${root}/busy"`]);
    const b = next('b');
    await b.saw('waiting, 2 ahead');
    const c = next('c');
    await c.saw('waiting, 3 ahead');
    expect(await finish(first)).toBe(0);
    for (const run of [calm, b, c]) expect(await run.exit, run.out()).toBe(0);
    expect(calm.out()).toContain('letting the next run pass');
    expect(order()).toEqual(['start first', 'end first', ...served]);
  });

  it('lets others pass a calm run at once during a turn of the heavy line', async () => {
    executable('gate', `[ "$2" != --calm ] || [ ! -f "${root}/busy" ] || exit 1\necho GO`);
    const two = await twoHeld();
    const waiter = heavyHeld('waiter');
    await waiter.saw('no heavy place free');
    writeFileSync(path.join(root, 'busy'), '');
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    env.TMT_BROWSER_SLOT_GATE_WAIT = '1';
    env.TMT_BROWSER_SLOT_TURN = '600';
    const calm = slot('calm', ['true'], ['--calm']);
    await calm.saw('the heavy line gets a turn (round 1 of 3)');
    const other = slot('other', ['true']);
    // The turn lasts 600 s, so only stepping back lets this one run.
    expect(await other.exit, other.out()).toBe(0);
    expect(calm.out()).not.toContain('round 2 of 3');
    rmSync(path.join(root, 'busy'));
    expect(await calm.exit, calm.out()).toBe(0);
    for (const run of two) expect(await finish(run)).toBe(0);
    await waiter.saw('started');
    expect(await finish(waiter)).toBe(0);
  });

  it('gives a benchmark a heavy place only when no other job waits', async () => {
    const [a, b] = await twoHeld();
    const tree = path.join(root, 'bb5-opus-med', 'go');
    mkdirSync(tree, { recursive: true });
    const args = ['--heavy', '--', ...HELD, 'bench', path.join(root, 'order')];
    const bench = start('bench', script, args, tree);
    await bench.saw('no heavy place free');
    const later = heavyHeld('later');
    await later.saw('no heavy place free');
    expect(await finish(a)).toBe(0);
    await later.saw('started');
    expect(bench.out()).not.toContain('started');
    expect(await finish(b)).toBe(0);
    await bench.saw('started');
    for (const run of [later, bench]) expect(await finish(run)).toBe(0);
  });

  it('refuses a browser run after the third wait, and logs no run', async () => {
    env.TMT_BROWSER_SLOT_GATE_WAIT = '0';
    const two = await twoHeld();
    const waiter = heavyHeld('waiter');
    await waiter.saw('no heavy place free');
    // The line never empties: each turn ends on its own time.
    env.TMT_BROWSER_SLOT_TURN = '0.2';
    const web = atGate('web');
    expect(await web.exit, web.out()).toBe(3);
    expect(web.out().match(/gets a turn/g)).toHaveLength(2);
    expect(web.out()).toContain('the host-health gate refused');
    waiter.child.kill('SIGKILL');
    for (const run of two) expect(await finish(run)).toBe(0);
  });

  it('writes the load at the start of a browser run into its log', async () => {
    reading(4.46, 1);
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    const run = slot('a', ['true']);
    expect(await run.exit, run.out()).toBe(0);
    const log = readFileSync(path.join(root, 'state', 'runs.log'), 'utf8');
    expect(JSON.parse(log.trim())).toMatchObject({ result: 'passed', load1: 4.5 });
  });

  it('shows holders and waiters of both kinds', async () => {
    // Only the browser run gets the faked list: the host's browsers stay out of it.
    env.TMT_BROWSER_SLOT_PS = path.join(root, 'ps');
    const browser = held('web');
    delete env.TMT_BROWSER_SLOT_PS;
    await browser.saw('started');
    const a = heavyHeld('a');
    await a.saw('started');
    const b = heavyHeld('b');
    await b.saw('started');
    const c = heavyHeld('c');
    await c.saw('no heavy place free');
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain(`holds: web pid ${browser.child.pid}`);
    expect(status.out()).toContain(`heavy 1 holds: pid ${a.child.pid} ${root}`);
    expect(status.out()).toContain(`heavy 2 holds: pid ${b.child.pid} ${root}`);
    expect(status.out()).toContain(`heavy waits: pid ${c.child.pid} ${root}`);
    c.child.kill('SIGKILL');
  });
});

describe('browser slot', () => {
  it('runs a second holder only after the first ends', async () => {
    const first = held('a');
    await first.saw('started');
    const second = held('b');
    await second.saw('holds the slot, 0 of 1 min');
    expect(order()).toEqual(['start a']);
    expect(await finish(first)).toBe(0);
    await second.saw('started');
    expect(await finish(second)).toBe(0);
    expect(order()).toEqual(['start a', 'end a', 'start b', 'end b']);
  });

  it.each([
    ['turns it off once the person was away longer', { minutes: 10, idleSeconds: 601, held: 0 }, 1],
    ['leaves it on for a person at the Mac', { minutes: 10, idleSeconds: 600, held: 0 }, 0],
    ['leaves it on when it is set to never', { minutes: 0, idleSeconds: 9999, held: 0 }, 0],
    ['leaves it on while another app holds it', { minutes: 10, idleSeconds: 9999, held: 1 }, 0],
  ])('at release, the display: %s', async (_name, now, times) => {
    mac(now);
    const run = slot('a', ['true']);
    expect(await run.exit, run.out()).toBe(0);
    const log = path.join(root, 'pmset.log');
    expect(existsSync(log) ? readFileSync(log, 'utf8') : '').toBe(
      'displaysleepnow\n'.repeat(times)
    );
  });

  it('runs a ranked call next, never beside the run that has the slot', async () => {
    const first = held('a');
    await first.saw('started');
    const second = held('b');
    await second.saw('waiting, 1 ahead');
    const ranked = slot('c', [...HELD, 'c', path.join(root, 'order')], ['--rank', '1']);
    await ranked.saw('waiting, 1 ahead; a (pid');
    const status = start('status', script, ['--status']);
    expect(await status.exit).toBe(0);
    expect(status.out()).toContain(`holds: a pid ${first.child.pid}`);
    expect(status.out()).toContain(`waits: c pid ${ranked.child.pid}`);
    expect(order()).toEqual(['start a']);
    await finish(first);
    await ranked.saw('started');
    expect(await finish(ranked)).toBe(0);
    await second.saw('started');
    expect(await finish(second)).toBe(0);
    expect(order()).toEqual(['start a', 'end a', 'start c', 'end c', 'start b', 'end b']);
  });

  it('keeps first come, first served past a waiter that dies', async () => {
    const first = held('a');
    await first.saw('started');
    const second = held('b');
    await second.saw('waiting, 1 ahead');
    const third = held('c');
    await third.saw('waiting, 2 ahead');
    second.child.kill('SIGKILL');
    await second.exit;
    expect(order()).toEqual(['start a']);
    await finish(first);
    await third.saw('started');
    expect(await finish(third)).toBe(0);
    expect(order()).toEqual(['start a', 'end a', 'start c', 'end c']);
  });

  it('frees a killed holder at once, and names the command it left running', async () => {
    // Held by a FIFO, not stdin: Node closes a child's stdin when that child dies.
    const fifo = path.join(root, 'hold');
    expect(spawnSync('mkfifo', [fifo]).status).toBe(0);
    const first = slot('a', ['sh', '-c', 'echo started; read -r _ <"$1"', 'orphan', fifo]);
    await first.saw('started');
    const second = held('b');
    await second.saw('waiting, 1 ahead');
    first.child.kill('SIGKILL');
    expect(await second.exit).toBe(3);
    expect(second.out()).toContain('still running after the last run');
    expect(second.out()).toContain('orphan');
    // Releasing the orphan closes its pipes; only then is the host clean.
    writeFileSync(fifo, '\n');
    await first.exit;
    const third = held('c');
    await third.saw('started');
    expect(await finish(third)).toBe(0);
  });

  it('fails a run that leaves a door behind and keeps the slot closed until it is gone', async () => {
    // Named only by its argv: a detached door of this worktree.
    const pid = await leak('sleep', [path.join(root, 'go', 'bin', 'tmt-remote'), '600']);
    const blocked = held('next');
    expect(await blocked.exit).toBe(3);
    expect(blocked.out()).toContain(`pid ${pid}:`);
    expect(existsSync(path.join(root, 'order'))).toBe(false);
    process.kill(pid, 'SIGKILL');
    strays = [];
    const after = held('after');
    await after.saw('started');
    expect(await finish(after)).toBe(0);
  });

  it('leaves a door that ran before the run alone, but not one the run started', async () => {
    const file = path.join(root, 'go', 'bin', 'tmt-page');
    const standing = spawn('sleep', ['600'], { argv0: file, cwd: root, stdio: 'ignore' });
    await once(standing, 'spawn');
    strays.push(standing.pid!);
    expect(await slot('clean', ['true']).exit).toBe(0);
    const pid = await leak('sleep', [path.join(root, 'go', 'bin', 'tmt-remote'), '600']);
    const blocked = held('next');
    expect(await blocked.exit).toBe(3);
    expect(blocked.out()).toContain(`pid ${pid}:`);
    expect(blocked.out()).not.toContain(`pid ${standing.pid}:`);
  });

  it('takes an installed door for a leftover only when the run started it', async () => {
    env.HOME = path.join(root, 'home');
    const release = path.join(env.HOME, '.local', 'lib', 'tmt-page', 'releases', 'r1');
    mkdirSync(release, { recursive: true });
    const file = path.join(release, 'tmt-page');
    writeExecutable(file, '', 0o755);
    const fifo = path.join(root, 'hold');
    expect(spawnSync('mkfifo', [fifo]).status).toBe(0);
    const run = slot('a', ['sh', '-c', 'echo started; read -r _ <"$1"', 'held', fifo]);
    await run.saw('started');
    // Restarted by somebody else during the run: no marker, another group.
    const service = spawn('sleep', ['600'], { argv0: file, cwd: root, stdio: 'ignore' });
    await once(service, 'spawn');
    strays.push(service.pid!);
    writeFileSync(fifo, '\n');
    expect(await run.exit, run.out()).toBe(0);
    // The same installed door, started by the run. Not `sleep`: macOS hides a
    // system binary's environment, and the run's marker is all this one has.
    const pid = await leak(process.execPath, [file, '-e', 'setInterval(() => {}, 1000)']);
    const blocked = held('next');
    expect(await blocked.exit).toBe(3);
    expect(blocked.out()).toContain(`pid ${pid}:`);
    expect(blocked.out()).not.toContain(`pid ${service.pid}:`);
  });

  it('takes a change to an untracked file as a new tree', async () => {
    const repo = path.join(root, 'repo');
    mkdirSync(repo);
    expect(spawnSync('git', ['init', '-q', repo]).status).toBe(0);
    const spec = path.join(repo, 'new.spec');
    writeFileSync(spec, 'one');
    expect(await slot('a', ['false'], [], repo).exit).toBe(1);
    expect(await slot('a', ['false'], [], repo).exit).toBe(2);
    writeFileSync(spec, 'two');
    expect(await slot('a', ['false'], [], repo).exit).toBe(1);
  });

  it('fails a run whose detached descendant survives, whatever it is called', async () => {
    await leak(process.execPath, ['node', '-e', 'setInterval(() => {}, 1000)', `${root}/server`]);
  });

  it('starts nothing when the host gate refuses or is missing', async () => {
    writeFileSync(path.join(root, 'busy'), '');
    const busy = held('a');
    expect(await busy.exit).toBe(3);
    expect(busy.out()).toContain('WAIT load1 99');
    env.TMT_HOST_HEALTH = path.join(root, 'nowhere');
    const missing = held('a');
    expect(await missing.exit).toBe(3);
    expect(missing.out()).toContain('no executable host-health gate');
    expect(existsSync(path.join(root, 'order'))).toBe(false);
  });

  it('keeps its place and asks the gate again while the host is busy', async () => {
    env.TMT_BROWSER_SLOT_GATE_WAIT = '600';
    executable('gate', `[ -f "${root}/asked" ] && exit 0\n: >"${root}/asked"\necho WAIT; exit 1`);
    const run = held('a');
    await run.saw('started');
    expect(run.out()).toContain('host busy, keeping the place: WAIT');
    expect(await finish(run)).toBe(0);
  });

  it('refuses while another browser runs, and names it', async () => {
    executable(
      'ps',
      'echo "4242 1 4242 /x/ms-playwright/chromium-1/chrome-linux/chrome --headless"'
    );
    const run = held('a');
    expect(await run.exit).toBe(3);
    expect(run.out()).toContain('pid 4242:');
    expect(existsSync(path.join(root, 'order'))).toBe(false);
  });

  describe('beside a live window that a person keeps open (#9611)', () => {
    const chrome = '/x/ms-playwright/chromium-1/chrome-mac/Chromium';
    /** Each command with its parent, 1 unless one is named. */
    const showing = (...commands: (string | [string, number])[]) => {
      env.HOME = root;
      const rows = commands.map((entry, n) => {
        const [command, parent] = typeof entry === 'string' ? [entry, 1] : entry;
        return `${4242 + n} ${parent} 4242 ${command}`;
      });
      writeFileSync(path.join(root, 'rows'), ['1 0 1 init', ...rows, ''].join('\n'));
      executable('ps', `cat "${root}/rows"`);
    };
    const live = () => `${chrome} --user-data-dir=${root}/.tmt-live-ui/browser --no-first-run`;
    // As Chromium starts it: without the profile.
    const helper = `${chrome} Helper --type=renderer --lang=en`;

    it('runs, and does not take the window for a leftover', async () => {
      showing(live(), [helper, 4242]);
      for (const seat of ['a', 'b']) expect(await slot(seat, ['true']).exit).toBe(0);
    });

    it('takes a window that a run itself left behind for its leftover', async () => {
      env.HOME = root;
      const profile = `--user-data-dir=${root}/.tmt-live-ui/browser`;
      // Found by the environment it inherited, which macOS hides only for its own binaries.
      const wait = 'setTimeout(() => {}, 600_000)';
      const pid = await leak(process.execPath, [chrome, '-e', wait, '--', profile]);
      const blocked = held('next');
      expect(await blocked.exit).toBe(3);
      expect(blocked.out()).toContain(`pid ${pid}:`);
    });

    it('refuses while any other browser runs beside it', async () => {
      const another = `${chrome} --headless`;
      showing(live(), another, [helper, 4243], helper, [another, 4242]);
      const run = held('a');
      expect(await run.exit).toBe(3);
      expect(run.out()).not.toContain('pid 4242:');
      for (const pid of [4243, 4244, 4245, 4246]) expect(run.out()).toContain(`pid ${pid}:`);
    });

    it('refuses while a browser with a look-alike profile runs', async () => {
      const home = `${root}/.tmt-live-ui`;
      const others = [
        ...[home, `${home}/`, `${home}-copy/browser`, `${home}/../browser`, `/tmp${home}/browser`]
          .concat('~/.tmt-live-ui/browser')
          .map((profile) => `${chrome} --user-data-dir=${profile}`),
        `${live()} --user-data-dir=/tmp/other`,
        `${chrome} --note=--user-data-dir=${home}/browser`,
        `${chrome} ${home}/browser`,
      ];
      showing(...others);
      const run = held('a');
      expect(await run.exit).toBe(3);
      others.forEach((command, n) => expect(run.out(), command).toContain(`pid ${4242 + n}:`));
    });
  });

  describe('beside a browser of another program (#9793)', () => {
    /** Stand-ins, never a real browser. Node, because macOS hides a system binary's environment. */
    const CHROME = 'ms-playwright/chromium-1/chrome-linux/chrome';
    const oneLine = (code: string) => code.trim().replace(/\s+/g, ' ');
    /** Says its helper's pid. Neither outlives a broken test by more than a minute. */
    const BROWSER = oneLine(`
      const helper = require('node:child_process').spawn(process.execPath,
        ['-e', 'setTimeout(() => {}, 60_000)', '--', '--type=renderer'],
        { argv0: process.argv0, stdio: 'ignore' });
      helper.once('spawn', () => console.log(helper.pid));
      setTimeout(() => {}, 60_000);`);
    /**
     * Starts one browser in a group of its own for each message, which holds more environment, or
     * the system's `sleep` under the name `sleeper`. Sends a pid only once its whole line is there.
     * What it starts is no argument: a command line that names a browser is taken for one.
     */
    const PROGRAM = oneLine(`
      const { STAND_IN: argv0, STAND_IN_CODE: code, ...env } = process.env;
      const { spawn } = require('node:child_process');
      process.on('message', ({ extra, sleeper }) => {
        const options = { detached: true, env: { ...env, ...extra } };
        if (sleeper) {
          const child = spawn('/bin/sleep', ['60'], { ...options, argv0: sleeper, stdio: 'ignore' });
          child.once('spawn', () => process.send([child.pid]));
          return;
        }
        const stdio = ['ignore', 'pipe', 'ignore'];
        const child = spawn(process.execPath, ['-e', code], { ...options, argv0, stdio });
        let helper = '';
        child.stdout.on('data', (chunk) => {
          helper += chunk;
          if (helper.endsWith('\\n')) process.send([child.pid, Number(helper)]);
        });
      });
      process.on('disconnect', () => process.exit());`);

    const HOLD = ['sh', '-c', 'echo started; cat >/dev/null; exit "$1"', 'held'];
    const chrome = () => path.join(root, CHROME);
    const holder = () => path.join(root, 'state', 'holder.json');
    const token = () => JSON.parse(readFileSync(holder(), 'utf8')).token as string;
    /** An ended process gives its pid back, so the cleanup must not kill it again. */
    const forget = (pids: number[]) => {
      strays = strays.filter((pid) => !pids.includes(pid));
    };
    const kill = (pids: number[]) => {
      pids.forEach((pid) => process.kill(pid, 'SIGKILL'));
      forget(pids);
    };

    /** Another program, which runs below this test and not below the slot. */
    async function program() {
      const child = spawn(process.execPath, ['-e', PROGRAM], {
        argv0: path.join(root, 'another-program'),
        cwd: root,
        env: { ...env, STAND_IN: chrome(), STAND_IN_CODE: BROWSER },
        stdio: ['ignore', 'ignore', 'inherit', 'ipc'],
      });
      await once(child, 'spawn');
      strays.push(child.pid!);
      /** The pids of a new browser and of its helper. */
      const browser = async (extra: NodeJS.ProcessEnv = {}, sleeper?: string) => {
        child.send({ extra, sleeper });
        const [pids] = (await once(child, 'message')) as [number[]];
        strays.push(...pids);
        return pids;
      };
      return { pid: child.pid!, child, browser };
    }

    /**
     * This test's processes and all that stand above them, as the real `ps` lists them; `edit` is
     * awk that changes one thing in that list. The host's own browsers stay out of it.
     */
    const listing = (edit = '') =>
      executable(
        'ps',
        `ps "$@" | awk -v own="${root}/" -v self="$PPID" '
  { row[$1] = $0; up[$1] = $2 }
  index($0, own) || $1 == self { mine[$1] }
  END { for (pid in mine) for (at = pid; at in row && !(at in shown); at = up[at]) { shown[at]; print row[at] } }
' | awk '${edit} { print }'`
      );
    beforeEach(() => listing());

    /** The processes that the slot names after `title`, up to its next message. */
    const named = (run: Run, title: string) =>
      [
        ...(run.out().split(title)[1] ?? '')
          .split('\nbrowser-slot: ')[0]
          .matchAll(/^ {2}pid (\d+):/gm),
      ]
        .map(([, pid]) => Number(pid))
        .sort((a, b) => a - b);
    const LEFT = 'LEFTOVER PROCESSES';
    const FOREIGN = "another program's browser";
    const sorted = (...pids: number[]) => pids.sort((a, b) => a - b);

    it('names it with its live parent, and keeps the exit code of the run', async () => {
      const run = slot('a', [...HOLD, '7']);
      await run.saw('started');
      const secret = token();
      const other = await program();
      const pids = await other.browser({ PRIVATE_VALUE: 'not-for-the-log' });
      expect(await finish(run), run.out()).toBe(7);
      expect(run.out()).not.toContain(LEFT);
      expect(named(run, FOREIGN)).toEqual(sorted(...pids));
      expect(
        run.out().match(new RegExp(`below pid ${other.pid}: ${root}/another-program`, 'g'))
      ).toHaveLength(2);
      for (const hidden of [secret, 'not-for-the-log']) expect(run.out()).not.toContain(hidden);
      expect(run.out()).toContain('failed (7); start load');
      expect(existsSync(holder())).toBe(false);
      // No run starts beside a browser, but not for the record of the last run.
      const beside = slot('b', ['true']);
      expect(await beside.exit).toBe(3);
      expect(beside.out()).toContain('another browser is running');
      expect(beside.out()).not.toContain('still running after the last run');
      kill(pids);
      const next = slot('c', ['true']);
      expect(await next.exit, next.out()).toBe(0);
    });

    it('names a bounded number of them, browsers before their helpers', async () => {
      const run = slot('a', [...HOLD, '0']);
      await run.saw('started');
      const other = await program();
      const browsers = [];
      for (let n = 0; n < 6; n++) browsers.push(await other.browser());
      expect(await finish(run), run.out()).toBe(0);
      const shown = named(run, FOREIGN);
      expect(shown).toHaveLength(10);
      expect(shown).toEqual(expect.arrayContaining(browsers.map(([browser]) => browser)));
      expect(run.out()).toContain('\n  and 2 more\n');
    });

    it("takes one that carries the run's marker for a leftover, whatever its parent", async () => {
      const run = slot('a', [...HOLD, '0']);
      await run.saw('started');
      const other = await program();
      // Real marker lookup: only the environment tells these two apart.
      const marked = await other.browser({ TMT_BROWSER_SLOT_RUN: token() });
      const unmarked = await other.browser({ TMT_BROWSER_SLOT_RUN: `${token()}0`.slice(1) });
      expect(await finish(run)).toBe(70);
      expect(named(run, LEFT)).toEqual(sorted(...marked));
      expect(named(run, FOREIGN)).toEqual(sorted(...unmarked));
    });

    it('takes one whose environment the system hides for a leftover', async () => {
      const run = slot('a', [...HOLD, '0']);
      await run.saw('started');
      const other = await program();
      // macOS hides the marker of a system binary; Linux shows it. The argument is no environment.
      const name = path.join(root, 'chrome-headless-shell ARG=value');
      const pids = await other.browser({ TMT_BROWSER_SLOT_RUN: token() }, name);
      expect(await finish(run)).toBe(70);
      expect(named(run, LEFT)).toEqual(pids);
      expect(run.out()).not.toContain(FOREIGN);
    });

    describe('as the `ps` of macOS shows environments', () => {
      const OTHER = '/Applications/Other.app/Other';
      const MAIN = `/x/${CHROME} --user-data-dir=/x/profile`;
      const HELPER = `/x/${CHROME} --type=renderer`;
      const SHOWN = ' PATH=/bin HOME=/x';
      const MARK = ' TMT_BROWSER_SLOT_RUN=token';
      /** Asks the script itself, on any system, for what is left over and what is foreign. */
      const ASK = `
import importlib.util, json, os, re, sys
spec = importlib.util.spec_from_file_location("slot", sys.argv[1])
slot = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(slot)
isdir = os.path.isdir
os.path.isdir = lambda path: path != "/proc/self" and isdir(path)
found, foreign = slot.leftovers({"token": "token", "group": 77, "worktree": sys.argv[2]})
print(json.dumps([sorted(found), [int(re.match(r"  pid (\\d+):", line)[1]) for line in foreign]]))`;

      /** `main` runs below another live program and `helper` below `main`; both name a browser. */
      it.each<
        [string, { main?: string; helper?: string; shown: (string | null)[] }, number[], number[]]
      >([
        ['both readable', { shown: [MAIN + SHOWN, HELPER + SHOWN] }, [], [20, 21]],
        ['the marker on the helper', { shown: [MAIN + SHOWN, HELPER + SHOWN + MARK] }, [21], [20]],
        ['the marker on the browser', { shown: [MAIN + MARK, HELPER + SHOWN] }, [20, 21], []],
        ['the helper hidden', { shown: [MAIN + SHOWN, HELPER] }, [21], [20]],
        ['the browser hidden', { shown: [MAIN, HELPER + SHOWN] }, [20, 21], []],
        [
          'both hidden, with arguments that look like an environment',
          {
            main: `${MAIN} ARG=value`,
            helper: `${HELPER} A=b C=d`,
            shown: [`${MAIN} ARG=value`, `${HELPER} A=b C=d`],
          },
          [20, 21],
          [],
        ],
        [
          'readable behind arguments that look like an environment',
          { main: `${MAIN} ARG=value`, shown: [`${MAIN} ARG=value${SHOWN}`, HELPER + SHOWN] },
          [],
          [20, 21],
        ],
        [
          'another command than before',
          { shown: [MAIN + SHOWN, `/y${HELPER}${SHOWN}`] },
          [21],
          [20],
        ],
        [
          'more arguments than before',
          { shown: [MAIN + SHOWN, `${HELPER} --x${SHOWN}`] },
          [21],
          [20],
        ],
        ['a longer word than before', { shown: [MAIN + SHOWN, `${HELPER}X=1`] }, [21], [20]],
        ['one that is gone', { shown: [MAIN + SHOWN, null] }, [21], [20]],
        ['nothing', { shown: [null, null] }, [20, 21], []],
      ])('%s', (_name, { main = MAIN, helper = HELPER, shown }, left, foreign) => {
        const list = (name: string, lines: string[]) =>
          writeFileSync(path.join(root, name), lines.map((line) => `${line}\n`).join(''));
        list('plain', [
          '    1     0     1 /sbin/launchd',
          `   10     1    10 ${OTHER}`,
          `   20    10    20 ${main}`,
          `   21    20    20 ${helper}`,
        ]);
        list('shown', [
          '    1 /sbin/launchd',
          `   10 ${OTHER}`,
          ...shown.flatMap((line, at) => (line === null ? [] : [`   ${20 + at} ${line}`])),
        ]);
        mkdirSync(path.join(root, 'bin'));
        executable(
          'bin/ps',
          `case "$1" in -axEww) cat "${root}/shown" ;; -axww) cat "${root}/plain" ;; *) exit 9 ;; esac`
        );
        const file = script.replace(/\.sh$/, '.py');
        const { stdout, stderr } = spawnSync('python3', ['-I', '-c', ASK, file, root], {
          env: {
            ...env,
            PATH: `${path.join(root, 'bin')}${path.delimiter}${process.env.PATH}`,
            TMT_BROWSER_SLOT_PS: path.join(root, 'bin', 'ps'),
          },
          encoding: 'utf8',
        });
        expect(stderr).toBe('');
        expect(JSON.parse(stdout)).toEqual([left, foreign]);
      });
    });

    it('takes a browser that the run detached for a leftover', async () => {
      const pid = await leak(process.execPath, [chrome(), '-e', 'setTimeout(() => {}, 60_000)']);
      const blocked = held('next');
      expect(await blocked.exit).toBe(3);
      expect(blocked.out()).toContain('still running after the last run');
      expect(blocked.out()).toContain(`pid ${pid}:`);
    });

    it('takes a browser without a marker below pid 1, and its helper, for leftovers', async () => {
      const run = slot('a', [...HOLD, '0']);
      await run.saw('started');
      const other = await program();
      const pids = await other.browser();
      const gone = once(other.child, 'exit');
      other.child.disconnect();
      await gone;
      forget([other.pid]);
      expect(await finish(run)).toBe(70);
      expect(named(run, LEFT)).toEqual(sorted(...pids));
      expect(run.out()).not.toContain(FOREIGN);
      const blocked = held('next');
      expect(await blocked.exit).toBe(3);
      expect(blocked.out()).toContain('still running after the last run');
    });

    it('counts only its own browser when a run leaves one behind beside another', async () => {
      const START = `
import subprocess, sys
p = subprocess.Popen(sys.argv[2:], executable=sys.argv[1], start_new_session=True, stdin=-3, stdout=-3, stderr=-3)
print(f"left {p.pid}\\nstarted", flush=True)
sys.stdin.read()`;
      const wait = 'setTimeout(() => {}, 60_000)';
      const run = slot('a', ['python3', '-c', START, process.execPath, chrome(), '-e', wait]);
      // Printed after the pid, so the pid is complete.
      await run.saw('started');
      const own = Number(/left (\d+)/.exec(run.out())?.[1]);
      strays.push(own);
      const other = await program();
      const pids = await other.browser();
      expect(await finish(run)).toBe(70);
      expect(named(run, LEFT)).toEqual([own]);
      expect(named(run, FOREIGN)).toEqual(sorted(...pids));
      // The record stays for its own browser only.
      const blocked = held('next');
      expect(await blocked.exit).toBe(3);
      expect(named(blocked, 'still running after the last run')).toEqual([own]);
      kill([own, ...pids]);
      const after = slot('after', ['true']);
      expect(await after.exit, after.out()).toBe(0);
    });

    /** Each case changes one thing in a list that proves the browser foreign, as the first one shows. */
    it.each<
      [string, (at: Record<'browser' | 'parent' | 'slot' | 'group', number>) => string, number]
    >([
      ['nothing is changed', () => '', 0],
      ['it is in the group of the run', (at) => `$1 == ${at.browser} { $3 = ${at.group} }`, 70],
      [
        'its parent is in the group of the run',
        (at) => `$1 == ${at.parent} { $3 = ${at.group} }`,
        70,
      ],
      ['its parent runs below the slot', (at) => `$1 == ${at.parent} { $2 = ${at.slot} }`, 70],
      ['its parent is not in the list', (at) => `$1 == ${at.parent} { next }`, 70],
      ['a process further up is not in the list', () => `$1 == ${process.pid} { next }`, 70],
      ['its chain is a circle', (at) => `$1 == ${at.parent} { $2 = ${at.browser} }`, 70],
      ['its chain ends at pid 0', (at) => `$1 == ${at.parent} { $2 = 0 }`, 70],
      // An orphan can come to a process above the slot instead of pid 1.
      ['its parent is above the slot', (at) => `$1 == ${at.browser} { $2 = ${process.pid} }`, 70],
      [
        'the browser at the top of its chain was detached',
        (at) =>
          `$1 == ${at.parent} { $2 = 99999999; print "99999999 1 99999999 ${root}/${CHROME}" }`,
        70,
      ],
      // Listed, but gone before its environment was asked for.
      [
        'its environment cannot be read',
        (at) => `$1 == ${at.browser} { $1 = 99999999 } $2 == ${at.browser} { $2 = 99999999 }`,
        70,
      ],
    ])('decides by the whole chain: %s', async (_name, edit, code) => {
      const run = slot('a', [...HOLD, '0']);
      await run.saw('started');
      const other = await program();
      const [browser] = await other.browser();
      const { pid: slotPid, group } = JSON.parse(readFileSync(holder(), 'utf8'));
      listing(edit({ browser, parent: other.pid, slot: slotPid, group }));
      expect(await finish(run), run.out()).toBe(code);
      expect(run.out().includes(LEFT)).toBe(code === 70);
      expect(run.out().includes(FOREIGN)).toBe(code === 0);
      expect(existsSync(holder())).toBe(code === 70);
    });
  });

  it('keeps its place while another browser runs, and starts when that one has ended', async () => {
    env.TMT_BROWSER_SLOT_BROWSER_WAIT = '600';
    executable(
      'ps',
      `[ -f "${root}/browser-ended" ] || echo "4242 1 4242 /x/ms-playwright/chromium-1/chrome-linux/chrome --headless"
echo "1 0 1 init"`
    );
    const first = held('a');
    await first.saw('keeping the place');
    expect(first.out()).toContain('pid 4242:');
    const second = held('b');
    await second.saw('waiting, 1 ahead');
    writeFileSync(path.join(root, 'browser-ended'), '');
    await first.saw('started');
    expect(await finish(first)).toBe(0);
    await second.saw('started');
    expect(await finish(second)).toBe(0);
    expect(order()).toEqual(['start a', 'end a', 'start b', 'end b']);
  });

  it('needs the lead OK for a long run and for a repeat of a failed one', async () => {
    const long = slot('a', ['true'], ['--minutes', '7']);
    expect(await long.exit).toBe(2);
    expect(await slot('a', ['true'], ['--minutes', '7', '--lead-ok', 'talk']).exit).toBe(0);
    expect(await slot('a', ['false']).exit).toBe(1);
    const repeat = slot('a', ['false']);
    expect(await repeat.exit).toBe(2);
    expect(repeat.out()).toContain('repeat of a failed run');
    expect(await slot('a', ['false'], ['--lead-ok', 'talk']).exit).toBe(1);
  });

  it('asks the gate for a calm host only with --calm', async () => {
    executable('gate', `echo "$*" >>"${root}/asked"`);
    expect(await slot('a', ['true']).exit).toBe(0);
    expect(await slot('a', ['true'], ['--calm']).exit).toBe(0);
    expect(readFileSync(path.join(root, 'asked'), 'utf8')).toBe('--gate\n--gate --calm\n');
  });

  it('lets one repeat of a run that failed above load 8 through, and no second', async () => {
    reading(8, 1);
    expect(await slot('a', ['false']).exit).toBe(1);
    expect(await slot('a', ['false']).exit).toBe(2);
    reading(8.5, 1);
    expect(await slot('b', ['sh', '-c', 'exit 1']).exit).toBe(1);
    const again = slot('b', ['sh', '-c', 'exit 1']);
    expect(await again.exit, again.out()).toBe(1);
    expect(again.out()).toContain('start load 8.5');
    expect(await slot('b', ['sh', '-c', 'exit 1']).exit).toBe(2);
  });

  it('messages a Codex seat once with the result, and a Claude seat not at all', async () => {
    expect(await slot('a', ['true']).exit).toBe(0);
    expect(existsSync(path.join(root, 'talk.log'))).toBe(false);
    env.CODEX_TOOL_CALL_ID = 'call';
    expect(await slot('codex', ['true']).exit).toBe(0);
    expect(readFileSync(path.join(root, 'talk.log'), 'utf8')).toMatch(
      /^talk codex browser-slot: passed after \d+ s --no-reply --urgent --kind fyi\n$/
    );
  });
});
