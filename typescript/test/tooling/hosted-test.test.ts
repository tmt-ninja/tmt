import { spawnSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import {
  EXIT,
  FAIL_MARK,
  JOBS,
  TIMEOUT_MARK,
  affectedPackages,
  dispatch,
  goFailures,
  goParts,
  goTimeouts,
  parseArguments,
  runGo,
  selectTests,
  selectsPackage,
  tsFailures,
  workspaceBudget,
  type Run,
} from '../../scripts/hosted-test.mjs';

const read = (file: string) =>
  readFileSync(fileURLToPath(new URL(`../../../${file}`, import.meta.url)), 'utf8');
const SHA = 'a'.repeat(40);
const split = { package: 'internal/cli', shards: ['ordinary-cli-0', 'ordinary-cli-1'] };
const partJobs = (...conclusions: string[]) =>
  ['ordinary-cli-0', 'ordinary-cli-1', 'rest'].map((part, index) => ({
    id: index + 1,
    name: `${JOBS.go} (${part})`,
    conclusion: conclusions[index] ?? 'success',
  }));
const NOW = Date.parse('2026-12-22T12:00:00Z');
const ago = (seconds: number) => new Date(NOW - seconds * 1000).toISOString();
const queuedRun = (seconds: number, event = 'merge_group') => ({
  id: 9,
  event,
  status: 'queued',
  created_at: ago(seconds),
});
const activeRun = (event = 'pull_request') => ({
  id: 9,
  event,
  status: 'in_progress',
  created_at: ago(5000),
});
const queuedJob = (seconds: number) => ({ status: 'queued', created_at: ago(seconds) });
const packages = [
  { path: 'm/internal/a', dir: 'go/internal/a', imports: [] },
  { path: 'm/internal/b', dir: 'go/internal/b', imports: ['m/internal/a'] },
  { path: 'm/internal/c', dir: 'go/internal/c', imports: ['m/internal/b'] },
  { path: 'm/internal/d', dir: 'go/internal/d', imports: [] },
  { path: 'm/internal/archtest', dir: 'go/internal/archtest', imports: [] },
];

interface World {
  dirty?: string;
  remote?: string;
  queued?: object[];
  active?: object[];
  activeJobs?: object[];
  run?: object;
  jobs?: object[];
  log?: string;
  oldGh?: boolean;
  never?: boolean;
}

function call(args: string[], world: World = {}) {
  const calls: string[][] = [];
  const out: string[] = [];
  const ok = (value: unknown) => ({
    status: 0,
    stdout: typeof value === 'string' ? value : JSON.stringify(value),
  });
  const run: Run = (name, rest) => {
    calls.push([name, ...rest]);
    if (name === 'git') {
      if (rest[0] === 'status') return ok(world.dirty ?? '');
      if (rest[0] === 'rev-parse') return ok(rest[1] === 'HEAD' ? SHA : 'topic');
      return ok(`${world.remote ?? SHA}\trefs/heads/topic\n`);
    }
    if (name === 'python3') return ok(split);
    const path = rest.find((arg) => arg.startsWith('repos/'))!;
    if (path.includes('status=queued')) return ok({ workflow_runs: world.queued ?? [] });
    if (path.includes('status=in_progress')) return ok({ workflow_runs: world.active ?? [] });
    if (path.includes('/dispatches')) return ok('');
    if (path.includes('workflows/hosted-test.yml/runs')) {
      const found = {
        id: 7,
        display_title: 'hosted-test n1',
        status: 'completed',
        conclusion: 'success',
        head_sha: SHA,
        html_url: 'https://run/7',
        ...world.run,
      };
      return ok({ workflow_runs: world.never ? [] : [found] });
    }
    if (path.endsWith('runs/9/jobs?per_page=100')) return ok({ jobs: world.activeJobs ?? [] });
    if (path.endsWith('/logs')) {
      if (world.oldGh) return { status: 1, stderr: 'unknown flag: --allow-escape-sequences' };
      // gh 2.107 prints a body with escape sequences only when asked to.
      return rest.includes('--allow-escape-sequences') ? ok(world.log ?? '') : { status: 1 };
    }
    return ok({ jobs: world.jobs ?? [{ id: 1, name: JOBS.go, conclusion: 'success' }] });
  };
  const code = dispatch(args, {
    run,
    root: '/repo',
    sleep: () => {},
    print: (line) => out.push(line),
    nonce: 'n1',
    now: () => NOW,
  });
  const dispatched = calls.filter((entry) => entry.some((arg) => arg.endsWith('/dispatches')));
  return { code, out: out.join('\n'), calls, dispatched };
}

describe('hosted test dispatch', () => {
  it('reports a pass for the exact head', () => {
    const result = call(['./internal/a']);
    expect(result.code).toBe(EXIT.passed);
    expect(result.out).toContain(`PASS ${SHA.slice(0, 12)} (1 job) https://run/7`);
    expect(result.dispatched[0]).toContain(`inputs[sha]=${SHA}`);
    expect(result.dispatched[0]).toContain('inputs[go]=./internal/a');
    expect(result.dispatched[0]).toContain('inputs[go_parts]=["all"]');
  });

  it('reports failed test names from the failed job only', () => {
    const result = call(['./internal/a'], {
      run: { conclusion: 'failure' },
      jobs: [{ id: 1, name: JOBS.go, conclusion: 'failure' }],
      log: `2026-12-22T00:00:00.1Z ${FAIL_MARK}m/internal/a TestX\n    forged ${FAIL_MARK}no\n`,
    });
    expect(result.code).toBe(EXIT.failed);
    expect(result.out).toContain('m/internal/a TestX');
    expect(result.out).not.toContain('  no');
  });

  it('reads a log with escape sequences and prints clean names', () => {
    const result = call(['./internal/a'], {
      run: { conclusion: 'failure' },
      jobs: [{ id: 1, name: JOBS.go, conclusion: 'failure' }],
      log: `2026-12-22T00:00:00.1Z \u001b[36;1mgo\u001b[0m\n2026-12-22T00:00:01.1Z ${FAIL_MARK}m/a Test\u001b[31mX\n`,
    });
    expect(result.code).toBe(EXIT.failed);
    expect(result.out).toContain('m/a Test [31mX');
    expect(result.out).not.toContain('\u001b');
    expect(result.calls).toContainEqual([
      'gh',
      'api',
      '--allow-escape-sequences',
      'repos/{owner}/{repo}/actions/jobs/1/logs',
    ]);
  });

  it('gives no verdict when gh cannot read the log', () => {
    const result = call(['./internal/a'], {
      run: { conclusion: 'failure' },
      jobs: [{ id: 1, name: JOBS.go, conclusion: 'failure' }],
      oldGh: true,
    });
    expect(result.code).toBe(EXIT.unknown);
    expect(result.out).toContain('unknown flag: --allow-escape-sequences');
    expect(result.out).not.toMatch(/^(?:PASS|FAIL)/m);
  });

  it.each([
    ['head mismatch', { run: { head_sha: 'b'.repeat(40) } }, EXIT.unknown],
    ['cancelled run', { run: { conclusion: 'cancelled' } }, EXIT.cancelled],
    ['failed setup', { run: { conclusion: 'failure' }, jobs: [] }, EXIT.unknown],
    ['skipped selected job', { jobs: [] }, EXIT.unknown],
    ['missing run', { never: true }, EXIT.unknown],
  ] as const)('gives no pass on a %s', (_name, world, code) => {
    const result = call(['./internal/a'], world as World);
    expect(result.code).toBe(code);
    expect(result.out).not.toMatch(/^PASS/m);
  });

  it('sends internal/cli to one job per part and passes only when each passed', () => {
    const result = call(['./...'], { jobs: partJobs() });
    expect(result.code).toBe(EXIT.passed);
    expect(result.out).toContain('(3 jobs)');
    expect(result.dispatched[0]).toContain(
      'inputs[go_parts]=["ordinary-cli-0","ordinary-cli-1","rest"]'
    );
  });

  it.each([
    ['missing', partJobs().slice(1)],
    ['skipped', partJobs('skipped')],
    ['cancelled', partJobs('success', 'cancelled')],
    ['replaced by the undivided job', [{ id: 1, name: JOBS.go, conclusion: 'success' }]],
  ])('gives no verdict when a part is %s', (_name, jobs) => {
    // Also when GitHub calls the whole run a success.
    for (const conclusion of ['success', 'failure']) {
      const result = call(['./internal/cli'], { run: { conclusion }, jobs });
      expect(result.code).toBe(EXIT.unknown);
      expect(result.out).not.toMatch(/^(?:PASS|FAIL)/m);
    }
  });

  it('gives no verdict on a go test timeout and names the package', () => {
    const world = { run: { conclusion: 'failure' }, jobs: partJobs('success', 'failure') };
    const late = `2026-12-22T00:00:00.1Z ${TIMEOUT_MARK}m/internal/cli\n`;
    const result = call(['./internal/cli'], { ...world, log: late });
    expect(result.code).toBe(EXIT.unknown);
    expect(result.out).toContain('go test reached its time limit in m/internal/cli: https://run/7');
    const both = call(['./internal/cli'], { ...world, log: `${late}${FAIL_MARK}m/a TestX\n` });
    expect(both.code).toBe(EXIT.failed);
    expect(both.out).toContain('  m/a TestX\n  go test reached its time limit in m/internal/cli');
  });

  it.each([
    ['a dirty tree', { dirty: ' M file\n' }],
    ['an unpushed head', { remote: 'b'.repeat(40) }],
  ])('refuses %s without dispatching', (_name, world) => {
    const result = call(['./internal/a'], world);
    expect(result.code).toBe(EXIT.refused);
    expect(result.dispatched).toEqual([]);
  });

  it.each([
    ['a merge group with no jobs yet', { queued: [queuedRun(60)] }, 60],
    ['a PR job', { active: [activeRun()], activeJobs: [queuedJob(60)] }, 60],
    [
      'the oldest of several jobs',
      { active: [activeRun()], activeJobs: [queuedJob(61), queuedJob(400)] },
      400,
    ],
  ])('does not dispatch behind %s', (_name, world, seconds) => {
    const result = call(['./internal/a'], world);
    expect(result.code).toBe(EXIT.busy);
    expect(result.out).toContain(`has waited ${seconds} s`);
    expect(result.dispatched).toEqual([]);
  });

  it.each([
    ['a job queued under a minute', { active: [activeRun()], activeJobs: [queuedJob(59)] }],
    ['a run created under a minute ago', { queued: [queuedRun(59)] }],
    ['a dead run left queued for weeks', { queued: [queuedRun(15 * 86_400, 'pull_request')] }],
    ['another workflow event', { queued: [queuedRun(600, 'schedule')] }],
  ])('dispatches past %s', (_name, world) => {
    expect(call(['./internal/a'], world).code).toBe(EXIT.passed);
  });

  it.each([
    './../x',
    './a b',
    './$(id)',
    './a;b',
    '-race',
    'test/native/x.test.ts',
    'test/tooling/../../x.test.ts',
    '--config=evil.test.ts',
  ])('rejects hostile input %s before any command', (arg) => {
    const result = call([arg]);
    expect(result.code).toBe(EXIT.usage);
    expect(result.calls).toEqual([]);
  });

  it('accepts packages and tooling files', () => {
    expect(parseArguments(['./...', 'typescript/test/tooling/ci-wake.test.ts'])).toEqual({
      go: ['./...'],
      ts: ['test/tooling/ci-wake.test.ts'],
    });
  });
});

describe('hosted test selection', () => {
  const select = (paths: string[]) => selectTests(paths, () => packages);

  it('runs the tooling tests for a tooling-only path without any Go package', () => {
    expect(select(['scripts/browser-slot.sh'])).toMatchObject({ go: [], ts: ['all'] });
    expect(select(['typescript/test/tooling/host-health.test.ts'])).toMatchObject({
      go: [],
      ts: ['test/tooling/host-health.test.ts'],
    });
  });

  it('follows importers and always runs the architecture guard', () => {
    expect(affectedPackages(['go/internal/a/testdata/x.json'], packages)).toEqual([
      './internal/a',
      './internal/archtest',
      './internal/b',
      './internal/c',
    ]);
    expect(affectedPackages(['go/go.mod'], packages)).toEqual(['./...']);
  });

  it('maps the CI selection onto the two jobs', () => {
    expect(select(['go/internal/d/d.go'])).toMatchObject({
      go: ['./internal/archtest', './internal/d'],
      ts: [],
    });
    expect(select(['scripts/ci-wake.sh'])).toMatchObject({ go: [], ts: ['all'] });
    expect(select(['typescript/test/tooling/ci-wake.test.ts'])).toMatchObject({
      ts: ['test/tooling/ci-wake.test.ts'],
    });
    expect(select(['unmapped-new-root/x'])).toMatchObject({ go: ['./...'], ts: ['all'] });
    expect(select(['typescript/test/native/x.test.ts']).uncovered).toEqual([
      'native and Docker tests',
    ]);
  });
});

describe('hosted test jobs', () => {
  const workflow = read('.github/workflows/hosted-test.yml');

  it('names failed Go tests and packages without one', () => {
    const lines = [
      { Action: 'fail', Package: 'm/a', Test: 'TestX' },
      { Action: 'fail', Package: 'm/a' },
      { Action: 'fail', Package: 'm/b' },
      { Action: 'pass', Package: 'm/c' },
    ].map((event) => JSON.stringify(event));
    expect(goFailures(lines.join('\n'))).toEqual(['m/a TestX', 'm/b']);
  });

  it('tells a go test timeout from a failure', () => {
    // As Go 1.26 reports it: the test that was running gets no fail event.
    const events = [
      {
        Action: 'output',
        Package: 'm/a',
        Test: 'TestX',
        Output: 'panic: test timed out after 14m0s\n',
      },
      { Action: 'fail', Package: 'm/a' },
      {
        Action: 'output',
        Package: 'm/b',
        Test: 'TestY',
        Output: 'panic: test timed out after 1s\n',
      },
      { Action: 'pass', Package: 'm/b' },
      { Action: 'fail', Package: 'm/c' },
    ];
    const lines = events.map((event) => JSON.stringify(event)).join('\n');
    expect(goTimeouts(lines)).toEqual(['m/a']);
    expect(goFailures(lines)).toEqual(['m/c']);
  });

  it('finds internal/cli in a selection as go list does, and keeps one job without it', () => {
    for (const pattern of [
      './...',
      './internal/...',
      './internal/cli',
      './internal/cli/',
      './internal/cli/...',
      './internal/c...',
    ])
      expect(selectsPackage(pattern, split.package), pattern).toBe(true);
    for (const pattern of [
      './internal/clistyle',
      './internal/cli/sub',
      './internal',
      './cmd/...',
      './internalXcli',
    ])
      expect(selectsPackage(pattern, split.package), pattern).toBe(false);
    expect(goParts(['./internal/ops', './internal/cli'], split)).toEqual([...split.shards, 'rest']);
    expect(goParts(['./internal/ops'], split)).toEqual(['all']);
  });

  it('takes the parts of internal/cli from race-shards.py, on separate runners', () => {
    const script = fileURLToPath(new URL('../../../go/scripts/race-shards.py', import.meta.url));
    const listed = spawnSync('python3', ['-I', script, 'cli-shards'], { encoding: 'utf8' });
    expect(JSON.parse(listed.stdout)).toEqual({
      package: 'internal/cli',
      shards: [0, 1, 2, 3].map((index) => `ordinary-cli-${index}`),
    });
    expect(workflow).toContain(
      '      fail-fast: false\n      matrix:\n        part: ${{ fromJSON(inputs.go_parts) }}'
    );
    expect(workflow).not.toContain('ordinary-cli');
  });

  /** Runs one part with fake commands; `outcome` writes what the test command leaves. */
  const runPart = (
    part: string,
    go: string,
    outcome: (args: string[], report: string) => number
  ) => {
    const ran: string[][] = [];
    const out: string[] = [];
    const run: Run = (name, args, options) => {
      if (args.includes('cli-shards')) return { status: 0, stdout: JSON.stringify(split) };
      if (typeof options?.report === 'string') {
        writeFileSync(options.report, '');
        ran.push([name, ...args]);
        return { status: outcome(args, options.report) };
      }
      const known = ['cli', 'adapters/workspace', 'ops'];
      const all = args.includes('./...');
      return {
        status: 0,
        stdout: known
          .filter((dir) => all || args.includes(`./internal/${dir}`))
          .map((dir) => `m/${dir}\n`)
          .join(''),
      };
    };
    const root = fileURLToPath(new URL('../../../', import.meta.url));
    const env = { HOSTED_GO: go, HOSTED_PART: part };
    const code = () => runGo(env, { run, root, print: (line) => out.push(line) });
    return { code, ran, out };
  };
  const budget = workspaceBudget(read('.github/workflows/go.yml')).tests;
  const runEvents = (names: string[]) =>
    names.map((Test) => JSON.stringify({ Action: 'run', Package: 'm/cli', Test })).join('\n');

  it('runs the rest without internal/cli, and every workspace budget test once', () => {
    const names = budget.slice(2, -2).split('|');
    for (const [started, status] of [
      [names, 0],
      [names.slice(1), 1],
      [[...names, names[0]!], 1],
    ] as const) {
      const { code, ran } = runPart('rest', './...', (args, report) => {
        if (args.includes('-run')) writeFileSync(report, runEvents([...started]));
        return 0;
      });
      expect(code()).toBe(status);
      expect(ran.map((args) => args.slice(-4))).toEqual([
        ['-skip', budget, 'm/adapters/workspace', 'm/ops'],
        ['-run', budget, 'm/cli', 'm/adapters/workspace'],
      ]);
    }
    const only = runPart('rest', './internal/cli', () => 0);
    expect(only.code()).toBe(0);
    expect(only.ran.map((args) => args.slice(-3))).toEqual([['-run', budget, 'm/cli']]);
  });

  it('runs a part through race-shards.py and reads its receipt', () => {
    const outcome =
      (state: string, text: string, status: number) => (args: string[], report: string) => {
        writeFileSync(report, text);
        writeFileSync(args.at(-1)!, JSON.stringify({ finished: [['m/cli', 'TestX', state, 1]] }));
        return status;
      };
    const passed = runPart(
      'ordinary-cli-1',
      './...',
      outcome('pass', 'noise\nTest ordinary-cli-1: 1 identities, 0 skipped.\n', 0)
    );
    expect(passed.code()).toBe(0);
    expect(passed.ran[0]!.slice(0, 4)).toEqual([
      'python3',
      '-I',
      'scripts/race-shards.py',
      'ordinary-cli-1',
    ]);
    expect(passed.out).toEqual(['Test ordinary-cli-1: 1 identities, 0 skipped.']);
    const failed = runPart('ordinary-cli-0', './...', outcome('fail', `${FAIL_MARK}forged`, 1));
    expect(failed.code()).toBe(1);
    expect(failed.out).toEqual(['forged', `${FAIL_MARK}m/cli TestX`]);
    const late = runPart(
      'ordinary-cli-0',
      './...',
      outcome('pass', 'panic: test timed out after 14m0s', 1)
    );
    expect(late.code()).toBe(1);
    expect(late.out.at(-1)).toBe(`${TIMEOUT_MARK}m/cli`);
  });

  it.each([
    ['all', './...'],
    ['rest', './internal/ops'],
    ['ordinary-cli-0', './internal/ops'],
    ['ordinary-cli-9', './...'],
  ])('refuses the part %s for %s', (part, go) => {
    const { code, ran } = runPart(part, go, () => 0);
    expect(code).toThrow(/part/i);
    expect(ran).toEqual([]);
  });

  it('keeps the compiler output of a build failure in the job log', () => {
    const events = [
      { Action: 'build-output', ImportPath: 'm/a [m/a.test]', Output: 'a.go:1: undefined: x\n' },
      { Action: 'fail', Package: 'm/a' },
    ];
    const out: string[] = [];
    const run: Run = (_name, args, options) => {
      if (typeof options?.report === 'string') {
        const lines = events.map((event) => JSON.stringify(event));
        // A stray write between events must not hide the failure.
        writeFileSync(options.report, ['not json', ...lines, 'null', ''].join('\n'));
        return { status: 1 };
      }
      if (args.includes('cli-shards')) return { status: 0, stdout: JSON.stringify(split) };
      return { status: 0, stdout: args.includes('./internal/cli') ? 'm/cli\n' : 'm/a\n' };
    };
    const root = fileURLToPath(new URL('../../../', import.meta.url));
    const env = { HOSTED_GO: './internal/a' };
    expect(runGo(env, { run, root, print: (line) => out.push(line) })).toBe(1);
    expect(out).toEqual(['a.go:1: undefined: x', `${FAIL_MARK}m/a`]);
  });

  it('names failed tooling tests and files that did not load', () => {
    const report = {
      testResults: [
        {
          name: '/r/typescript/test/tooling/a.test.ts',
          status: 'failed',
          assertionResults: [{ status: 'failed', fullName: 'does it' }],
        },
        { name: '/r/typescript/test/tooling/b.test.ts', status: 'failed', assertionResults: [] },
      ],
    };
    expect(tsFailures(report, '/r')).toEqual([
      'test/tooling/a.test.ts does it',
      'test/tooling/b.test.ts',
    ]);
  });

  it('reads the workspace budget list go.yml owns', () => {
    expect(workspaceBudget(read('.github/workflows/go.yml')).packages).toContain('./internal/cli');
  });

  it('stays read-only, with no secrets, cache writes or inline input expansion', () => {
    expect(workflow).toMatch(/^permissions:\n {2}contents: read\n/m);
    expect(workflow).not.toMatch(/secrets\.|actions\/cache\/save|actions\/cache@|: write/);
    for (const line of workflow.split('\n').filter((text) => text.includes('inputs.')))
      expect(line).toMatch(/^(?:run-name:| +(?:if|part|[A-Z_]+):)/);
    expect(workflow).toContain('cancel-in-progress: true');
    expect(workflow).not.toMatch(/macos|-race|playwright|schedule:|pull_request:|push:/i);
  });

  it('names no job like a required check', () => {
    const names = [...workflow.matchAll(/^ {4}name: (.+)$/gm)].map((match) => match[1]);
    expect(names).toEqual([
      `${JOBS.go}\${{ matrix.part != 'all' && format(' ({0})', matrix.part) || '' }}`,
      JOBS.ts,
    ]);
    for (const required of ['Code quality', 'Unit tests', 'Docker E2E', 'Native package matrix'])
      expect(names).not.toContain(required);
  });
});
