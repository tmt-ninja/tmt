import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';

const script = fileURLToPath(new URL('../../../scripts/ci-wake.sh', import.meta.url));
const HEAD = 'a'.repeat(40);
const UUID = '8a52db56-081f-42cb-b47c-31e4a1b1b2a9';

let root: string;
let bin: string;

/**
 * The fake tools keep their state and switches under $HOME, one of the few
 * variables the script's anonymous send keeps, so each case is a private HOME.
 */
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'ci-wake-'));
  bin = path.join(root, 'bin');
  mkdirSync(bin);
  const tool = (name: string, body: string) => {
    writeExecutable(path.join(bin, name), `#!/bin/sh\n${body}\n`, 0o755);
  };
  // The PR read answers line N of $HOME/pulls on its Nth call, then repeats the
  // last line; workflow runs, check runs and statuses answer $HOME/workflows,
  // $HOME/runs and $HOME/statuses.
  tool(
    'gh',
    `echo "$*" >> "$HOME/gh.log"
case $* in
  */pulls/*)
    if [ -f "$HOME/gh-fails" ]; then echo 'fixture GH failure' >&2; exit 7; fi
    echo x >> "$HOME/pull-count"
    n=$(wc -l < "$HOME/pull-count" | tr -d ' ')
    total=$(wc -l < "$HOME/pulls" | tr -d ' ')
    [ "$n" -le "$total" ] || n=$total
    sed -n "\${n}p" "$HOME/pulls" ;;
  */actions/runs*) cat "$HOME/workflows" 2>/dev/null ;;
  */check-runs*)
    n=$(wc -l < "$HOME/pull-count" | tr -d ' ')
    if [ -f "$HOME/runs-$n" ]; then cat "$HOME/runs-$n"; else cat "$HOME/runs" 2>/dev/null; fi ;;
  */status*) cat "$HOME/statuses" 2>/dev/null ;;
esac`
  );
  // Records each send with whether a caller identity could be inferred.
  tool(
    'tmt',
    `case $1 in
  identity)
    [ ! -f "$HOME/no-identity" ] || exit 3
    printf '%s\\n' "$*" >> "$HOME/identity.log"
    if [ ! -f "$HOME/pull-count" ] && [ -f "$HOME/start-identity-json" ]; then
      cat "$HOME/start-identity-json"
    elif [ -f "$HOME/pull-count" ] && [ -f "$HOME/identity-json" ]; then
      cat "$HOME/identity-json"
    else
      printf '%s\\n' '{"identity":{"id":"${UUID}","name":"core-ops","canonicalName":"core-ops","lifetime":"saved"},"resume":null}'
    fi ;;
  orch)
    if [ -f "$HOME/orch" ]; then cat "$HOME/orch"; else echo '{"members":[]}'; fi ;;
  talk)
    printf '%s|pane=%s|tmux=%s\\n' "$*" "\${TMUX_PANE-unset}" "\${TMUX-unset}" >> "$HOME/talk.log"
    case " $* " in
      *' --expect-name '*) printf '%s\\n' '--expect-name needs --remote' >&2; exit 2 ;;
    esac
    if [ "$2" = "${UUID}" ]; then
      printf '%s\\n' 'Local talk needs a name' >&2
      exit 3
    fi
    if [ -f "$HOME/talk-fails" ]; then
      printf '%s\\n' 'fixture delivery failure' 'second diagnostic line' >&2
      exit 1
    fi
    if [ -f "$HOME/receipt" ]; then cat "$HOME/receipt"; else echo '{"requestId":"req_1","status":"sent"}'; fi ;;
esac`
  );
  // A fake clock that only a nap advances, so the cap is reached by naps, never by how
  // long a slow runner takes to poll.
  tool('tick', 'cat "$HOME/clock" 2>/dev/null || echo 0');
  tool(
    'nap',
    'if [ -f "$HOME/terminate-waiter" ]; then kill -"$(cat "$HOME/terminate-waiter")" "$PPID"; exit 0; fi; echo "$*" >> "$HOME/sleeps.log"; echo $(($(cat "$HOME/clock" 2>/dev/null || echo 0) + $1)) > "$HOME/clock"'
  );
});

afterAll(() => rmSync(root, { recursive: true, force: true }));

function newCase(pulls: string[], files: Record<string, string> = {}) {
  const home = mkdtempSync(path.join(root, 'case-'));
  writeFileSync(path.join(home, 'pulls'), `${pulls.join('\n')}\n`);
  // One completed workflow run unless a case says otherwise.
  writeFileSync(path.join(home, 'workflows'), 'completed\n');
  for (const [name, text] of Object.entries(files)) writeFileSync(path.join(home, name), text);
  const lines = (name: string) => {
    const file = path.join(home, name);
    return existsSync(file) ? readFileSync(file, 'utf8').split('\n').slice(0, -1) : [];
  };
  const run = (args: string[], environment: Record<string, string> = {}) => {
    const result = spawnSync('/bin/sh', [script, ...args], {
      env: {
        PATH: `${bin}${path.delimiter}/usr/bin:/bin`,
        HOME: home,
        TMPDIR: `${home}/`,
        CI_WAKE_SLEEP: 'nap',
        CI_WAKE_CLOCK: 'tick',
        TMUX: '/tmp/tmux-501/default,1,0',
        TMUX_PANE: '%1',
        ...environment,
      },
      encoding: 'utf8',
      timeout: 10_000,
    });
    return { status: result.status, stdout: result.stdout, stderr: result.stderr };
  };
  // The waiting process, run in the foreground with a log it may remove.
  const wait = (extra: string[] = [], environment: Record<string, string> = {}) => {
    const log = path.join(home, 'wait.log');
    writeFileSync(log, '');
    const result = run(['__run', '42', '--identity', 'core-ops', ...extra], {
      CI_WAKE_LOG: log,
      ...environment,
    });
    return { ...result, log };
  };
  return { home, lines, run, wait };
}

const open = `open false ${HEAD}`;
const tsv = (...rows: string[][]) => rows.map((row) => `${row.join('\t')}\n`).join('');
let nextId = 1;
/** A check run as the API's `--jq` projection prints it: name, ID, status, conclusion. */
const check = (status: string, conclusion: string, name: string, id = nextId++) => [
  name,
  String(id),
  status,
  conclusion,
];

describe('scripts/ci-wake.sh', () => {
  it('wakes the seat once, anonymously and urgently, when every check is green', () => {
    const c = newCase([open, open, open], {
      runs: tsv(check('completed', 'success', 'rust'), check('completed', 'skipped', 'docs')),
      statuses: tsv(['success', 'ci/legacy']),
    });
    const result = c.wait();
    expect(result.status).toBe(0);
    const talks = c.lines('talk.log');
    expect(talks).toHaveLength(1);
    expect(talks[0]).toBe(
      'talk core-ops ci-wake #42 aaaaaaaaaaaa: green (3 checks) --no-reply --urgent --kind fyi --json|pane=unset|tmux=unset'
    );
    expect(talks[0]).not.toContain('--identity');
    // Delivered, so nothing is left behind, and GitHub was read only by REST.
    expect(existsSync(result.log)).toBe(false);
    expect(c.lines('gh.log').every((line) => line.startsWith('api '))).toBe(true);
    expect(c.lines('gh.log').join('\n')).not.toContain('graphql');
    expect(c.lines('sleeps.log')).toEqual([]);
  });

  it('names the failed checks once the last one completes', () => {
    const c = newCase([open], {
      runs: tsv(
        check('completed', 'failure', 'rust (linux)'),
        check('completed', 'success', 'docs'),
        check('completed', 'timed_out', 'e2e')
      ),
      statuses: tsv(['error', 'ci/legacy']),
    });
    expect(c.wait().status).toBe(0);
    expect(c.lines('talk.log')[0]).toContain(': failed: ci/legacy, e2e, rust (linux) --no-reply');
    expect(c.lines('sleeps.log')).toEqual([]);
  });

  it('counts only the newest run of a check that was rerun', () => {
    const c = newCase([open], {
      runs: tsv(
        check('completed', 'success', 'title', 30),
        check('completed', 'cancelled', 'title', 10),
        check('completed', 'success', 'rust', 20)
      ),
    });
    expect(c.wait().status).toBe(0);
    expect(c.lines('talk.log')[0]).toContain(': green (2 checks) --no-reply');
  });

  it.each(['failure', 'cancelled', 'timed_out', 'action_required'])(
    'wakes once on the second observation of a %s check while work is pending',
    (conclusion) => {
      const c = newCase([open], {
        runs: tsv(check('completed', conclusion, 'rust'), check('queued', '', 'docs')),
        statuses: tsv(['pending', 'ci/legacy'], ['error', 'ci/failing']),
        workflows: 'in_progress\nin_progress\n',
      });
      expect(c.wait().status).toBe(0);
      expect(c.lines('talk.log')).toEqual([
        expect.stringContaining(
          ': failed so far: ci/failing, rust; 2 checks still running --no-reply'
        ),
      ]);
      expect(c.lines('sleeps.log')).toHaveLength(1);
    }
  );

  it.each(['failure', 'cancelled'])(
    'ignores a transient %s replaced before the next poll',
    (conclusion) => {
      const old = check('completed', conclusion, 'rust', 10);
      const c = newCase([open], {
        runs: tsv(old, check('queued', '', 'docs', 20)),
        'runs-3': tsv(old, check('queued', '', 'rust', 30), check('queued', '', 'docs', 20)),
        'runs-4': tsv(
          old,
          check('completed', 'success', 'rust', 30),
          check('completed', 'success', 'docs', 20)
        ),
      });
      expect(c.wait().status).toBe(0);
      expect(c.lines('talk.log')).toEqual([
        expect.stringContaining(': green (2 checks) --no-reply'),
      ]);
      expect(c.lines('sleeps.log')).toHaveLength(2);
    }
  );

  it('starts confirmation over when the same check name fails with a newer ID', () => {
    const pending = check('queued', '', 'docs', 20);
    const c = newCase([open], {
      runs: tsv(check('completed', 'failure', 'rust', 10), pending),
      'runs-3': tsv(check('completed', 'failure', 'rust', 30), pending),
      'runs-4': tsv(check('completed', 'failure', 'rust', 30), pending),
    });
    expect(c.wait().status).toBe(0);
    expect(c.lines('talk.log')).toEqual([
      expect.stringContaining(': failed so far: rust; 1 checks still running --no-reply'),
    ]);
    expect(c.lines('sleeps.log')).toHaveLength(2);
  });

  it('wakes on a repeated failed commit status before any workflow has appeared', () => {
    const c = newCase([open], {
      statuses: tsv(['failure', 'ci/legacy'], ['pending', 'ci/new']),
      workflows: '',
    });
    expect(c.wait().status).toBe(0);
    expect(c.lines('talk.log')).toEqual([
      expect.stringContaining(': failed so far: ci/legacy; 1 checks still running --no-reply'),
    ]);
    expect(c.lines('sleeps.log')).toHaveLength(1);
  });

  it('keeps polling at the interval plus jitter while a check is pending', () => {
    const c = newCase([open], {
      runs: tsv(check('in_progress', '', 'rust'), check('completed', 'success', 'docs')),
    });
    // The pending poll naps once at the interval plus jitter; that nap passes the cap.
    const result = c.wait(['--interval', '200', '--cap', '1']);
    expect(result.status).toBe(0);
    const sleeps = c.lines('sleeps.log').map(Number);
    expect(sleeps).toHaveLength(1);
    for (const sleep of sleeps) {
      expect(sleep).toBeGreaterThanOrEqual(200);
      expect(sleep).toBeLessThanOrEqual(230);
    }
    expect(c.lines('talk.log')).toHaveLength(1);
    expect(c.lines('talk.log')[0]).toContain(': no final state after 0 min; this wait ended');
  });

  it('waits while a workflow run is still going, though every check so far is green', () => {
    const c = newCase([open], {
      runs: tsv(check('completed', 'success', 'early')),
      workflows: 'completed\nin_progress\n',
    });
    const result = c.wait(['--cap', '1']);
    expect(result.status).toBe(0);
    expect(c.lines('talk.log')).toEqual([expect.stringContaining(': no final state after 0 min')]);
    expect(c.lines('gh.log').join('\n')).toContain(`actions/runs?head_sha=${HEAD}&per_page=100`);
  });

  it('does not report green before any workflow run exists for the head', () => {
    const c = newCase([open], { runs: tsv(check('completed', 'success', 'early')), workflows: '' });
    const result = c.wait(['--cap', '1']);
    expect(result.status).toBe(0);
    expect(c.lines('talk.log')[0]).toContain('no final state');
  });

  it('does not report green before any check has started', () => {
    const c = newCase([open]);
    const result = c.wait(['--cap', '1']);
    expect(result.status).toBe(0);
    expect(c.lines('talk.log')[0]).toContain('no final state');
  });

  it('ends the wait when the PR merges, closes or gets a new head', () => {
    const merged = newCase([open, `closed true ${HEAD}`]);
    expect(merged.wait(['--until', 'merged']).status).toBe(0);
    expect(merged.lines('talk.log')[0]).toContain(': merged --no-reply');

    const closed = newCase([open, `closed false ${HEAD}`]);
    expect(closed.wait().status).toBe(0);
    expect(closed.lines('talk.log')[0]).toContain(': closed without merging');

    const pushed = newCase([open, `open false ${'b'.repeat(40)}`]);
    expect(pushed.wait().status).toBe(0);
    expect(pushed.lines('talk.log')[0]).toContain(
      ': head changed to bbbbbbbbbbbb; this wait ended'
    );
  });

  it('waits for the merge, not the checks, with --until merged', () => {
    const c = newCase([open, open, `closed true ${HEAD}`], {
      runs: tsv(check('completed', 'success', 'rust')),
    });
    expect(c.wait(['--until', 'merged']).status).toBe(0);
    expect(c.lines('talk.log')).toEqual([expect.stringContaining(': merged --no-reply')]);
    expect(c.lines('gh.log').join('\n')).not.toContain('check-runs');
    expect(c.lines('sleeps.log')).toHaveLength(1);
  });

  it('keeps the log and exits 3, without a retry, when the wake cannot be sent', () => {
    const c = newCase([open], {
      runs: tsv(check('completed', 'success', 'rust')),
      'talk-fails': '',
    });
    const result = c.wait();
    expect(result.status).toBe(3);
    expect(c.lines('talk.log')).toHaveLength(1);
    // The starter points the waiting process's output at this log.
    expect(existsSync(result.log)).toBe(true);
    expect(result.stdout).toContain('wake could not be sent to core-ops; not retried');
  });

  it.each([
    { identity: 'core-ops', target: 'core-ops' },
    { identity: UUID, target: 'core-ops' },
    { identity: UUID, target: 'renamed-ops' },
  ])('delivers $identity by the current local name $target without jq', ({ identity, target }) => {
    const c = newCase([open, 'closed true ' + HEAD], {
      'identity-json': JSON.stringify({ identity: { id: UUID, name: target } }),
    });
    const posixBin = path.join(c.home, 'posix-bin');
    mkdirSync(posixBin);
    // The ambient system may ship jq, including under /usr/bin.
    for (const tool of [
      'awk',
      'cat',
      'chmod',
      'date',
      'env',
      'grep',
      'mkdir',
      'rm',
      'sed',
      'tr',
      'wc',
    ]) {
      const source = ['/usr/bin', '/bin'].map((dir) => path.join(dir, tool)).find(existsSync);
      if (!source) throw new Error(`Missing POSIX fixture tool: ${tool}`);
      symlinkSync(source, path.join(posixBin, tool));
    }
    const result = c.run(['42', '--identity', identity, '--foreground', '--until', 'merged'], {
      PATH: `${bin}${path.delimiter}${posixBin}`,
    });
    expect(result.status).toBe(0);
    const lookup = 'identity show ' + identity + ' --json';
    expect(c.lines('identity.log')).toEqual(identity === UUID ? [lookup, lookup] : [lookup]);
    expect(c.lines('talk.log')).toEqual([
      `talk ${target} ci-wake #42 aaaaaaaaaaaa: merged --no-reply --urgent --kind fyi --json|pane=unset|tmux=unset`,
    ]);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    expect(existsSync(log)).toBe(false);
  });

  it.each([
    { id: '11111111-1111-4111-8111-111111111111', name: 'core-ops' },
    { id: UUID, name: 'name with spaces' },
  ])('refuses UUID delivery with mismatched or unsafe identity JSON ($name)', ({ id, name }) => {
    const c = newCase(['closed true ' + HEAD], {
      'identity-json': JSON.stringify({
        identity: { id, name },
        resume: { id: UUID, name: 'core-ops' },
      }),
    });
    const result = c.run(['42', '--identity', UUID, '--foreground']);
    expect(result.status).toBe(3);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    expect(readFileSync(log, 'utf8')).toContain('to a safe local name; not sent');
    expect(c.lines('talk.log')).toEqual([]);
  });

  it('refuses a UUID with an unusable startup name before creating any waiter', () => {
    const c = newCase([open], {
      'start-identity-json': JSON.stringify({ identity: { id: UUID, name: 'name with spaces' } }),
    });
    const result = c.run(['42', '--identity', UUID, '--foreground']);
    expect(result.status).toBe(3);
    expect(result.stderr).toContain('has no usable local name; nothing started');
    expect(c.lines('gh.log')).toEqual([]);
    expect(c.lines('talk.log')).toEqual([]);
    expect(existsSync(path.join(c.home, 'ci-wake'))).toBe(false);
  });

  it('starts one detached wait with an owner-only log and returns at once', () => {
    const c = newCase([open, `closed true ${HEAD}`]);
    const result = c.run(['42', '--identity', 'core-ops', '--until', 'merged']);
    expect(result.status).toBe(0);
    const match = /^ci-wake: pid \d+ waiting on #42 \(merged\); log (\S+)\n$/.exec(result.stdout);
    expect(match).not.toBeNull();
    const logs = path.join(c.home, 'ci-wake');
    expect(match![1]).toBe(path.join(logs, path.basename(match![1])));
    expect(statSync(logs).mode & 0o777).toBe(0o700);
    const deadline = Date.now() + 8_000;
    while (c.lines('talk.log').length === 0 && Date.now() < deadline) {
      spawnSync('/bin/sleep', ['0.1']);
    }
    expect(c.lines('talk.log')).toEqual([expect.stringContaining(': merged --no-reply --urgent')]);
    while (existsSync(match![1]) && Date.now() < deadline) spawnSync('/bin/sleep', ['0.1']);
    expect(existsSync(match![1])).toBe(false);
  });

  it('keeps an owner-only log of a detached wait whose wake failed', () => {
    const c = newCase([open, `closed true ${HEAD}`], { 'talk-fails': '' });
    const result = c.run(['42', '--identity', 'core-ops', '--until', 'merged']);
    expect(result.status).toBe(0);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    const deadline = Date.now() + 8_000;
    while (!readFileSync(log, 'utf8').includes('not retried') && Date.now() < deadline) {
      spawnSync('/bin/sleep', ['0.1']);
    }
    expect(readFileSync(log, 'utf8')).toContain('wake could not be sent to core-ops; not retried');
    expect(statSync(log).mode & 0o777).toBe(0o600);
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it('refuses an unsafe detached start from a Codex or agy tool call before claiming success', () => {
    for (const [label, env] of [
      ['Codex', { CODEX_TOOL_CALL_ID: 'fixture-call' }],
      ['agy', { ANTIGRAVITY_AGENT: '1' }],
    ] as const) {
      const c = newCase([open]);
      const result = c.run(['42', '--identity', 'core-ops'], env);
      expect(result.status).toBe(3);
      expect(result.stdout).toBe('');
      expect(result.stderr).toContain(`detached launch is unsafe in ${label} tool calls`);
      expect(result.stderr).toContain('--foreground');
      expect(c.lines('gh.log')).toEqual([]);
      expect(c.lines('talk.log')).toEqual([]);
      expect(existsSync(path.join(c.home, 'ci-wake'))).toBe(false);
    }
  });

  it('runs foreground mode to completion for a native retained Codex task', () => {
    const c = newCase([open], { runs: tsv(check('in_progress', '', 'rust')) });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground', '--cap', '1'], {
      CODEX_TOOL_CALL_ID: 'fixture-call',
    });
    expect(result.status).toBe(0);
    expect(result.stdout).toContain('ci-wake: foreground pid');
    expect(c.lines('sleeps.log')).toHaveLength(1);
    expect(c.lines('talk.log')).toEqual([expect.stringContaining(': no final state after 0 min')]);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    expect(existsSync(log)).toBe(false);
  });

  it.each<{ seat: string; env: Record<string, string>; talks: number }>([
    { seat: 'Claude', env: { CLAUDECODE: '1' }, talks: 0 },
    { seat: 'Codex', env: { CODEX_TOOL_CALL_ID: 'fixture-call' }, talks: 1 },
    { seat: 'Codex inside Claude', env: { CLAUDECODE: '1', CODEX_TOOL_CALL_ID: 'x' }, talks: 1 },
    { seat: 'agy', env: { ANTIGRAVITY_AGENT: '1' }, talks: 1 },
    { seat: 'another shell', env: {}, talks: 1 },
  ])('prints the outcome for $seat and sends $talks messages', ({ env, talks }) => {
    const c = newCase([open], { runs: tsv(check('completed', 'success', 'rust')) });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground'], env);
    expect(result.status).toBe(0);
    const [start, ...outcome] = result.stdout.split('\n');
    expect(outcome).toEqual(['ci-wake #42 aaaaaaaaaaaa: green (1 checks)', '']);
    expect(c.lines('talk.log')).toHaveLength(talks);
    expect(existsSync(/; log (\S+)$/.exec(start)![1])).toBe(false);
  });

  it('still messages a Claude seat when the wait is detached', () => {
    const c = newCase([open], { runs: tsv(check('completed', 'success', 'rust')) });
    expect(c.wait([], { CLAUDECODE: '1' }).status).toBe(0);
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it('warns the active Codex seat about Sleep and preserves its held green wake', () => {
    const c = newCase([open], {
      runs: tsv(check('completed', 'success', 'go')),
      orch: JSON.stringify({
        members: [{ identityId: UUID, effective: { receiving: { value: { mode: 'hold' } } } }],
      }),
      receipt: JSON.stringify({
        status: 'queued',
        requestId: 'req_42',
        notification: 'held',
        waitingFor: 'digest_checklist',
        digest: true,
      }),
    });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground'], {
      CODEX_TOOL_CALL_ID: 'codex',
    });
    expect(result.stderr).toContain('currently holds even urgent messages');
    expect(result.status).toBe(3);
    expect(result.stdout).toContain('green (1 checks)');
    expect(result.stdout).toContain('held by Digest (request req_42)');
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    expect(statSync(log).mode & 0o777).toBe(0o600);
    const evidence = readFileSync(log, 'utf8');
    expect(evidence).toContain('held by Digest (request req_42)');
    expect(evidence).toContain('phase=notification reason=blocked');
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it.each([true, false])('reports a direct checklist handoff (blocked=%s)', (blocked) => {
    const c = newCase(['closed true ' + HEAD], {
      receipt:
        (blocked ? 'Could not wake the seat\n' : '') +
        JSON.stringify({
          requestId: 'req_1',
          status: 'queued',
          notification: 'held',
          waitingFor: 'digest_checklist',
        }),
    });
    const result = c.wait();
    expect(result.status).toBe(blocked ? 3 : 0);
    expect(existsSync(result.log)).toBe(blocked);
    if (blocked)
      expect(result.stdout).toContain('blocked during checklist handoff (request req_1)');
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it('accepts a direct checklist handoff with reordered and separated keys', () => {
    const c = newCase(['closed true ' + HEAD], {
      receipt: JSON.stringify({
        waitingFor: 'digest_checklist',
        requestId: 'req_1',
        notification: 'held',
        target: 'core-ops',
        status: 'queued',
      }),
    });
    const result = c.wait();
    expect(result.status).toBe(0);
    expect(existsSync(result.log)).toBe(false);
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it.each([
    ['held', { notification: 'held', waitingFor: 'digest_checklist' }],
    ['held', { status: 'queued', notification: 'held' }],
    ['unconfirmed delivery', { status: 'queued', waitingFor: 'digest_checklist' }],
    ['held for a person', { status: 'held', notification: 'held', waitingFor: 'person' }],
    ['inbox only', { status: 'queued', offline: true, notification: 'not_attempted' }],
    ['uncertain delivery', { status: 'sent', deliveryState: 'uncertain' }],
    ['unconfirmed delivery', {}],
  ] as const)('keeps a successful command with %s visible', (reason, fields) => {
    const c = newCase(['closed true ' + HEAD], {
      receipt: JSON.stringify({ requestId: 'req_2', ...fields }),
    });
    const result = c.wait();
    expect(result.status).toBe(3);
    expect(result.stdout).toContain(reason);
    expect(existsSync(result.log)).toBe(true);
    expect(c.lines('talk.log')).toHaveLength(1);
  });

  it('retains startup and exit evidence when a foreground notification fails', () => {
    const c = newCase([open], {
      runs: tsv(check('completed', 'success', 'rust')),
      'talk-fails': '',
    });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground']);
    expect(result.status).toBe(3);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    const evidence = readFileSync(log, 'utf8');
    expect(evidence).toContain('requested foreground mode');
    expect(evidence).toContain('waiter started pid=');
    expect(evidence).toContain('wake delivery error: fixture delivery failure');
    expect(evidence).not.toContain('second diagnostic line');
    expect(evidence).toContain('waiter exit status=3 phase=notification reason=exit');
    expect(statSync(log).mode & 0o777).toBe(0o600);
  });

  it.each([
    { signal: 'HUP', status: 129 },
    { signal: 'INT', status: 130 },
    { signal: 'TERM', status: 143 },
  ])('records $signal from its own fixture child', ({ signal, status }) => {
    const c = newCase([open], {
      runs: tsv(check('in_progress', '', 'rust')),
      'terminate-waiter': signal,
    });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground']);
    expect(result.status).toBe(status);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    expect(readFileSync(log, 'utf8')).toContain(
      `waiter exit status=${status} phase=interval reason=signal:${signal}`
    );
    expect(c.lines('talk.log')).toEqual([]);
  });

  it('keeps the initial read cause and exit phase instead of an empty log', () => {
    const c = newCase([open], { 'gh-fails': '' });
    const result = c.run(['42', '--identity', 'core-ops', '--foreground']);
    expect(result.status).toBe(3);
    const log = /; log (\S+)\n/.exec(result.stdout)![1];
    const evidence = readFileSync(log, 'utf8');
    expect(evidence).toContain('fixture GH failure');
    expect(evidence).toContain('cannot read #42');
    expect(evidence).toContain('waiter exit status=3 phase=initial-read reason=exit');
    expect(c.lines('talk.log')).toEqual([]);
  });

  it('refuses to start when the seat cannot be resolved', () => {
    const c = newCase([open], { 'no-identity': '' });
    const result = c.run(['42', '--identity', 'nobody']);
    expect(result.status).toBe(3);
    expect(result.stderr).toContain('identity nobody cannot be resolved; nothing started.');
    expect(existsSync(path.join(c.home, 'ci-wake'))).toBe(false);
    expect(c.lines('gh.log')).toEqual([]);
  });

  it('rejects malformed invocations and bounds the interval and cap', () => {
    const c = newCase([open]);
    for (const args of [
      [],
      ['x', '--identity', 'core-ops'],
      ['42'],
      ['42', '--identity'],
      ['42', '--identity', 'core-ops', '--until', 'green'],
      ['42', '--identity', 'core-ops', '--interval', '60'],
      ['42', '--identity', 'core-ops', '--cap', '7201'],
      ['42', '--identity', 'core-ops', '--cap', '0'],
      ['42', '--identity', 'core-ops', '--bogus', '1'],
    ]) {
      expect(c.run(args).status, args.join(' ')).toBe(2);
    }
    expect(c.lines('gh.log')).toEqual([]);
    expect(c.lines('talk.log')).toEqual([]);
  });
});
