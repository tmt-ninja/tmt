import { spawn, spawnSync, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { once } from 'node:events';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vite-plus/test';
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
  const child = spawn(
    script,
    ['--identity', seat, '--tests', '1', '--minutes', '1', ...extra, '--', ...command],
    { cwd, env }
  );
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
const mac = (now: { minutes: number; idleSeconds: number; held: number }) => {
  executable(
    path.join('mac', 'pmset'),
    `case "$*" in
  -g) echo ' sleep 0'; echo ' displaysleep         ${now.minutes}' ;;
  '-g assertions') echo '   PreventUserIdleDisplaySleep    ${now.held}' ;;
  *) echo "$*" >>"${root}/pmset.log" ;;
esac`
  );
  executable(path.join('mac', 'ioreg'), `echo '      "HIDIdleTime" = ${now.idleSeconds}000000000'`);
};
const executable = (file: string, body: string) =>
  writeExecutable(path.join(root, file), `#!/bin/sh\n${body}\n`, 0o755);

beforeEach(() => {
  root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'browser-slot-')));
  mkdirSync(path.join(root, 'go', 'bin'), { recursive: true });
  mkdirSync(path.join(root, 'mac'));
  executable('gate', `[ ! -f "${root}/busy" ] || { echo 'WAIT load1 99'; exit 1; }\necho GO`);
  // Real processes, but only this test's: the host's own browsers stay out of it.
  executable(
    'ps',
    `ps "$@" | awk -v own="${root}/" -v self="$PPID" 'index($0, own) || $1 == self'`
  );
  executable('tmt', `echo "$*" >>"${root}/talk.log"`);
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
    TMT_BROWSER_SLOT_PS: path.join(root, 'ps'),
    TMT_BROWSER_SLOT_GATE_WAIT: '0',
    TMT_BROWSER_SLOT_POLL: '0',
  };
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
    const file = path.join(root, 'go', 'bin', 'tmt-colab');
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
    writeExecutable(path.join(root, 'busy'), '', 0o644);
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
