import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  readdirSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import ts from 'typescript';
import { runInNewContext } from 'node:vm';
import { imports } from '../support/source-imports.js';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  afterAll,
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from 'vite-plus/test';
import { listE2eFiles } from '../../scripts/e2e-shards.mjs';
import { COMPONENT_SHARDS } from '../../scripts/colab-acceptance-shards.mjs';
import { UNIT_CONSUMER_NAMES } from '../../scripts/unit-test-consumers.mjs';
import {
  PROCESS_JOBS,
  MAIN_FULL_JOBS,
  QUEUE_JOB_NAMES,
  GO_TEST_SHARDS,
  mainFullGatePasses,
  notifyMainFullFailure,
  ciGatePasses,
  colabAppLockfilesDiffer,
  e2eGatePasses,
  processGatePasses,
  explainCiSelection,
  globToRegExp,
  isReleased,
  nativeGatePasses,
  ownerOf,
  parseComponentMap,
  releasedComponentsForPath,
  releasedComponentNamesOfPath,
  readChangedCiAreas,
  renderSelectionEvidence,
  runCiScope,
  scopedChecks,
  selectCiAreas,
  selectNativeScope,
  browserUiWorkflowChanged,
  checkE2eImageSources,
  colabSpecGraph,
  colabSpecsForPath,
  e2eImageCommands,
  listE2eImagePackages,
  readColabAcceptanceSources,
  readE2eImageSources,
  selectDockerE2e,
  selectColabApp,
  splitColabSpecChanges,
  unaffectedColabSpecs,
  selectColabHarness,
  selectColabChrome,
  selectColabContainer,
  selectColabPowerCut,
  selectColabWorker,
  selectBrowserUi,
  selectWireContracts,
  selectColabServed,
  selectColabSmoke,
  COLAB_CORE_ONLY_GO,
  selectColabAcceptance,
  selectsColabFull,
  componentMap,
  colabSharedInputs,
  readGoTmtSources,
  goTmtSourcesInclude,
  selectNativeNotices,
} from '../../scripts/ci-scope.mjs';

const { runPackedCommand } = await import(
  new URL('../../scripts/packed-command.mjs', import.meta.url).href
);
const { isComponentRetired } = (await import(
  new URL('../../scripts/native-release-policy.mjs', import.meta.url).href
)) as { isComponentRetired: (name: string) => boolean };

// JSON is a YAML subset. Model an app linked to a workspace package with a
// registry transitive dependency, alongside an unrelated root importer.
const lockFixture = (unrelated = '1.0.0', transitiveIntegrity = 'sha512-fixture') =>
  JSON.stringify({
    lockfileVersion: '9.0',
    settings: { autoInstallPeers: true },
    importers: {
      '.': { devDependencies: { unused: { specifier: unrelated, version: unrelated } } },
      '../extensions/tmt-page/typescript/app': {
        dependencies: {
          '@tmt/browser-ui': {
            specifier: 'workspace:*',
            version: 'link:../../../../design/browser-ui',
          },
        },
      },
      '../design/browser-ui': {
        dependencies: { direct: { specifier: '1.0.0', version: '1.0.0' } },
      },
    },
    packages: {
      'direct@1.0.0': {},
      'transitive@1.0.0': { resolution: { integrity: transitiveIntegrity } },
      [`unused@${unrelated}`]: {},
    },
    snapshots: {
      'direct@1.0.0': { dependencies: { transitive: '1.0.0' } },
      'transitive@1.0.0': {},
      [`unused@${unrelated}`]: {},
    },
  });

it('checks the frozen terminal frames in code quality independently of Rust', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/ci.yml', import.meta.url),
    'utf8'
  );
  const quality = workflow.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
  const app = quality
    .split('      - name: Verify colab app on every pull request\n')[1]
    .split('\n      - ')[0];
  // The whole app suite, without a file or name filter, so the frames cannot be left out.
  expect(app).toContain('\n          pnpm --filter @tmt/colab-app --fail-if-no-match test\n');
  // A light merge group runs the same commands in `queue-app`.
  expect(app.match(/^\s+if: .*$/gm)).toEqual([
    "        if: ${{ !startsWith(needs.changes.outputs.native_scope, 'queue') }}",
  ]);
  const root = '../../../extensions/tmt-page/typescript/app/';
  const read = (file: string) => readFileSync(new URL(root + file, import.meta.url), 'utf8');
  expect(JSON.parse(read('package.json')).scripts.test).toBe(
    'vp test run --config vitest.config.ts'
  );
  const config = read('vitest.config.ts');
  expect(config).toContain("include: ['test/**/*.test.ts']");
  expect(config).toContain('passWithNoTests: false');
  expect(config).not.toContain('exclude');
  expect(read('test/terminal-frame.test.ts')).toContain(
    '../terminal-frame-assets/terminal-frame.json'
  );
  expect(workflow).not.toContain('wasm-bindgen');
});

it('selects the wire contract checks for their inputs and CI wiring only', () => {
  for (const file of [
    'contracts/proto/tmt/identity/v1/identity.proto',
    'contracts/proto/vectors/wire-info.json',
    'go/internal/wire/gen/tmt/wire/v1/wire.pb.go',
    'go/tools/proto/go.sum',
    'go/scripts/proto.sh',
    'go/go.mod',
    'go/go.sum',
    'typescript/packages/wire/test/vectors.test.ts',
    'typescript/pnpm-lock.yaml',
    '.github/workflows/ci.yml',
  ])
    expect(selectWireContracts([file]), file).toBe(true);
  expect(selectWireContracts([])).toBe(false);
  for (const file of [
    'contracts/extension-api.md',
    'go/internal/cli/cli.go',
    'typescript/packages/wired/x.ts',
  ])
    expect(selectWireContracts([file]), file).toBe(false);
  const workflow = readFileSync(
    new URL('../../../.github/workflows/ci.yml', import.meta.url),
    'utf8'
  );
  expect(workflow).toContain(
    "if: needs.changes.outputs.wire_contracts == 'true' || (github.event_name == 'push' && github.ref == 'refs/heads/main')"
  );
});

it('requires successful assembly including any extension declaration before rehearsal proofs', () => {
  const prepare = readFileSync(
    new URL('../../../.github/workflows/native-release-prepare.yml', import.meta.url),
    'utf8'
  );
  for (const [name, needs, condition] of [
    [
      'gates-dry',
      'assemble',
      "!cancelled() && needs.assemble.result == 'success' && inputs.upgrade",
    ],
    [
      'upgrade-fetch',
      '[assemble, verify]',
      "!cancelled() && needs.assemble.result == 'success' && needs.verify.result == 'success' && inputs.upgrade",
    ],
  ]) {
    const section = prepare.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    expect(section).toContain(`    needs: ${needs}\n`);
    expect(section).toContain(`    if: \${{ ${condition} }}\n`);
  }
  expect(prepare).toContain("if: inputs.product != 'cli' && inputs.product != 'driver-herdr'");
});

it('keeps the adapter environment runner on full native verification', () => {
  expect(selectNativeScope(['typescript/scripts/e2e-adapter-tests.mjs'])).toBe('full');
});

describe('complete trusted-main verification', () => {
  const context = {
    repository: 'tmt-ninja/tmt',
    eventName: 'push',
    ref: 'refs/heads/main',
    sha: 'a'.repeat(40),
    runId: '42',
    runAttempt: '1',
  };
  const capture = () => {
    let text = '';
    return { write: (value: string) => (text += value), text: () => text };
  };
  const completeNeeds = () => {
    const stdout = capture();
    runCiScope(['main-full'], { cwd: '/unused', stdout, stderr: capture() });
    const needs: Record<string, { result: string; outputs?: Record<string, string> }> =
      Object.fromEntries(MAIN_FULL_JOBS.map((job) => [job, { result: 'success' }]));
    needs.changes.outputs = {
      ...Object.fromEntries(
        stdout
          .text()
          .trim()
          .split('\n')
          .map((line) => line.split('='))
      ),
      verify: 'true',
      macos: 'true',
      main_full_admitted: 'true',
    };
    return needs;
  };
  const job = (id: number, conclusion = 'success') => ({ id, name: `worker ${id}`, conclusion });

  it('selects native work and notices on trusted main', () => {
    let output = '';
    runCiScope(['main-full'], {
      cwd: '/no-diff-required',
      stdout: { write: (text: string) => (output += text) },
      stderr: { write: () => {} },
    });
    const selected = Object.fromEntries(
      output
        .trim()
        .split('\n')
        .map((line) => line.split('='))
    );
    expect(selected).toMatchObject({
      native: 'true',
      native_scope: 'full',
      native_notices: 'true',
    });
  });

  // Run `count` main pushes' admissions; the ref is never read, so how far main moved cannot matter.
  const admit = (changed: Partial<typeof context> = {}) => {
    const used = { ...context, ...changed };
    const output = capture();
    const routes: string[] = [];
    runCiScope(['main-admit'], {
      cwd: '/unused',
      env: {
        GITHUB_REPOSITORY: used.repository,
        GITHUB_EVENT_NAME: used.eventName,
        GITHUB_REF: used.ref,
        GITHUB_SHA: used.sha,
      },
      stdout: output,
      stderr: capture(),
      request: (route) => {
        routes.push(route);
        return { total_count: 0, workflow_runs: [] };
      },
    });
    return { output: output.text(), routes };
  };

  it('admits every main push that starts, behind the head too, under its own SHA (#9007)', () => {
    for (const sha of ['1', '2', '3'].map((digit) => digit.repeat(40))) {
      const { output, routes } = admit({ sha });
      expect(output).toBe('admitted=true\nverify=true\nmacos=true\nreused=\n');
      expect(routes).toEqual([
        `actions/workflows/ci.yml/runs?event=merge_group&head_sha=${sha}&per_page=2`,
      ]);
    }
  });

  it.each([
    { eventName: 'pull_request' },
    { eventName: 'merge_group' },
    { eventName: 'workflow_dispatch' },
    { eventName: 'schedule' },
    { ref: 'refs/heads/feature' },
    { repository: 'someone/tmt' },
    { sha: 'main' },
  ])('rejects non-authoritative context before any API access: %j', (changed) => {
    let reads = 0;
    const bad = { ...context, ...changed };
    expect(() => admit(changed)).toThrow('trusted main push');
    expect(mainFullGatePasses(bad, completeNeeds())).toBe(false);
    expect(() =>
      notifyMainFullFailure(bad, () => {
        reads += 1;
        return null;
      })
    ).toThrow('trusted main push');
    expect(reads).toBe(0);
  });

  it('requires all full flags, complete disjoint shards and the exact worker inventory', () => {
    expect(mainFullGatePasses(context, completeNeeds())).toBe(true);
    for (const key of [
      'verify',
      'macos',
      'main_full_admitted',
      'native',
      'native_notices',
      'colab_chrome',
      'colab_container',
      'colab_power_cut',
      'colab_worker',
      'browser_ui',
      'docker_e2e',
    ]) {
      const needs = completeNeeds();
      needs.changes.outputs![key] = 'false';
      expect(mainFullGatePasses(context, needs), key).toBe(false);
    }
    for (const key of ['native_scope', 'e2e_shard_1', 'e2e_shard_2', 'e2e_shard_3']) {
      const needs = completeNeeds();
      needs.changes.outputs![key] = '';
      expect(mainFullGatePasses(context, needs), key).toBe(false);
    }
    const repeated = completeNeeds();
    repeated.changes.outputs!.e2e_shard_3 = repeated.changes.outputs!.e2e_shard_1;
    expect(mainFullGatePasses(context, repeated)).toBe(false);
    const extra = completeNeeds();
    extra.unclassified = { result: 'success' };
    expect(mainFullGatePasses(context, extra)).toBe(false);
    expect(mainFullGatePasses(context, null)).toBe(false);
  });

  it.each(MAIN_FULL_JOBS)('cannot omit or skip any complete obligation: %s', (name) => {
    const needs = completeNeeds();
    delete needs[name];
    expect(mainFullGatePasses(context, needs)).toBe(false);
    for (const result of ['skipped', 'failure', 'cancelled', 'timed_out', '']) {
      needs[name] = { result };
      expect(mainFullGatePasses(context, needs), `${name}: ${result}`).toBe(false);
    }
  });

  it('reuses only complete successful merge-group jobs bound to this main SHA', () => {
    const run = {
      id: 100,
      event: 'merge_group',
      path: '.github/workflows/ci.yml',
      head_branch: 'gh-readonly-queue/main/pr-12-base',
      head_sha: context.sha,
      run_attempt: 1,
      status: 'completed',
      conclusion: 'success',
    };
    const wireStep = 'Lint, breaking-check and drift-check the wire contracts';
    const goTests = GO_TEST_SHARDS.map((shard) => `Go tests (nativecompat, ${shard})`);
    const gallery = [
      'Design gallery audits (Chromium, shard 1/3)',
      'Design gallery audits (Chromium, shard 2/3)',
      'Design gallery audits (Chromium, shard 3/3)',
      'Design gallery audits (Chromium, TUI docs 1/2)',
      'Design gallery audits (Chromium, TUI docs 2/2)',
    ];
    // Jobs every selected merge group runs with the same work whatever its scope.
    const anyScope = [
      'Native dependency notices',
      'Code quality',
      'Pages chrome spec (Chromium)',
      ...gallery,
      ...goTests,
      'Go race',
      'Unit tests',
      'Retained tooling tests',
      'Shell and release subprocess tests',
      'Native process shard 1/3',
      'Docker E2E',
      'Docker E2E shard 1/3',
      'Build native runtime (x86_64-unknown-linux-musl)',
      'Build native runtime (aarch64-unknown-linux-musl)',
    ];
    // Jobs that only a full-scope merge group runs.
    const fullOnly = [
      'Go checks',
      'Native process shard 2/3',
      'Native process shard 3/3',
      'Packed install (Linux glibc + musl arm64)',
      'Packed install (Linux glibc + musl x64)',
      'Docker E2E shard 2/3',
      'Docker E2E shard 3/3',
    ];
    type JobRow = {
      name: string;
      run_id: number;
      head_sha: string;
      status: string;
      conclusion: string;
      steps?: unknown;
    };
    const row = (name: string): JobRow => ({
      name,
      run_id: 100,
      head_sha: context.sha,
      status: 'completed',
      conclusion: 'success',
      steps:
        name === 'Code quality'
          ? [
              { name: 'Check out repository', conclusion: 'success' },
              { name: wireStep, conclusion: 'skipped' },
            ]
          : [],
    });
    const rows = [...fullOnly, ...anyScope].map(row);
    const routes: string[] = [];
    function read(candidate = run, jobs = rows, count = jobs.length) {
      const output = capture();
      runCiScope(['main-admit'], {
        cwd: '/unused',
        env: {
          GITHUB_REPOSITORY: context.repository,
          GITHUB_EVENT_NAME: 'push',
          GITHUB_REF: context.ref,
          GITHUB_SHA: context.sha,
        },
        stdout: output,
        stderr: capture(),
        request(route) {
          routes.push(route);
          if (route === 'git/ref/heads/main') return { object: { sha: context.sha } };
          if (
            route ===
            `actions/workflows/ci.yml/runs?event=merge_group&head_sha=${context.sha}&per_page=2`
          )
            return { total_count: 1, workflow_runs: [candidate] };
          if (route === 'actions/runs/100/attempts/1/jobs?per_page=100')
            return { total_count: count, jobs };
          throw new Error('no evidence');
        },
      });
      return /^reused=(.*)$/m.exec(output.text())![1];
    }
    const tokens = (reused: string) => reused.split('|').filter(Boolean).sort();
    // A light group ran less inside jobs that passed, so main reuses nothing from it.
    for (const name of QUEUE_JOB_NAMES) {
      expect(read(run, [...rows, row(name)])).toBe('');
      expect(read(run, [...rows, { ...row(name), conclusion: 'skipped' }])).not.toBe('');
    }
    routes.length = 0;
    const reused = read();
    // Two reads at most: the exact-SHA merge-group run and its attempt's jobs.
    expect(routes.filter((route) => route.startsWith('actions/'))).toHaveLength(2);
    // Partial tokens reuse the nativecompat half of a job that main still runs.
    const partial = ['go-tests-nativecompat', 'go-race-nativecompat'];
    const scopedIds = [
      'native-notices',
      'code-quality',
      'colab-chrome',
      'browser-ui',
      ...partial,
      'unit-tooling',
      'unit-release',
    ];
    const ids = [
      ...scopedIds,
      'go-checks',
      'packed-native-install',
      'native-runtime-build',
      'native-process-shard-1',
      'native-process-shard-2',
      'native-process-shard-3',
      'docker-e2e',
      'docker-e2e-shard-1',
      'docker-e2e-shard-2',
      'docker-e2e-shard-3',
    ];
    const jobIds = ids.filter((id) => !partial.includes(id));
    expect(jobIds.every((id) => MAIN_FULL_JOBS.includes(id))).toBe(true);
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const jobOf = (id: string) => workflow.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
    for (const id of MAIN_FULL_JOBS) {
      const condition = /^    if: (.*)$/m.exec(jobOf(id))?.[1] ?? '';
      expect(condition.includes('outputs.reused'), id).toBe(jobIds.includes(id));
      if (jobIds.includes(id)) {
        expect(condition).toContain(`!contains(needs.changes.outputs.reused, '|${id}|')`);
        // Code quality and the Docker E2E aggregate have no consumer besides complete-main.
        if (!['docker-e2e', 'code-quality'].includes(id))
          expect(workflow).toContain(
            `needs.${id}.result == 'skipped' && contains(needs.changes.outputs.reused, '|${id}|') && 'success' || needs.${id}.result`
          );
      }
    }
    // Main runs standalone Go tests alone when every nativecompat shard is reused.
    const goTestsJob = jobOf('go-tests');
    expect(goTestsJob).toContain(
      `contains(needs.changes.outputs.reused, '|go-tests-nativecompat|') && '["standalone"]' || '["standalone","nativecompat"]'`
    );
    expect(/^ {8}shard:\n((?: {10}- [\w-]+\n)+)/m.exec(goTestsJob)![1]!.match(/[\w-]+$/gm)).toEqual(
      GO_TEST_SHARDS
    );
    expect(jobOf('go-race')).toMatch(
      /- name: Check shipped concurrency\n {8}if: \$\{\{ !contains\(needs\.changes\.outputs\.reused, '\|go-race-nativecompat\|'\) \}\}\n/
    );
    expect(jobOf('go-race')).toMatch(
      /- name: Check standalone concurrency on main\n {8}if: github\.event_name != 'pull_request' && github\.event_name != 'merge_group'\n/
    );
    expect(tokens(reused)).toEqual([...ids].sort());

    // A scoped merge group (no Go checks) proves only the jobs whose work ignores scope:
    // its first native and Docker shards ran the scope's files, not the full inventory.
    const scoped = anyScope.map(row);
    expect(tokens(read(run, scoped))).toEqual([...scopedIds].sort());
    expect(tokens(read(run, rows.slice(1)))).toEqual([...scopedIds].sort());
    // Ops runs no Chromium, notices or wire work: what is left still counts.
    expect(
      tokens(
        read(
          run,
          [
            'Code quality',
            ...goTests,
            'Go race',
            'Unit tests',
            'Retained tooling tests',
            'Shell and release subprocess tests',
            'Native process shard 1/3',
            'Docker E2E shard 1/3',
            'Docker E2E',
          ].map(row)
        )
      )
    ).toEqual([
      'code-quality',
      'go-race-nativecompat',
      'go-tests-nativecompat',
      'unit-release',
      'unit-tooling',
    ]);

    for (const change of [
      { head_sha: 'b'.repeat(40) },
      { event: 'push' },
      { path: 'another.yml' },
      { conclusion: 'failure' },
      { status: 'in_progress' },
      { head_branch: 'main' },
      { run_attempt: 2 },
    ])
      expect(read({ ...run, ...change })).toBe('');
    expect(read(run, rows, 101)).toBe('');
    expect(
      read(run, [...rows, rows[fullOnly.length + anyScope.indexOf('Native process shard 1/3')]!])
    ).not.toContain('|native-process-shard-1|');
    // The Linux runtime feeds the packed installs and unit consumers: it stays on main
    // whenever any one of them does.
    for (const consumer of [
      'Packed install (Linux glibc + musl arm64)',
      'Packed install (Linux glibc + musl x64)',
      'Retained tooling tests',
    ]) {
      const kept = read(
        run,
        rows.map((job) => (job.name === consumer ? { ...job, conclusion: 'failure' } : job))
      );
      expect(kept, consumer).not.toContain('|native-runtime-build|');
    }
    // One missing nativecompat shard or gallery entry keeps the whole job on main.
    expect(
      read(
        run,
        rows.filter((job) => job.name !== goTests[5])
      )
    ).not.toContain('go-tests');
    expect(
      read(
        run,
        rows.filter((job) => job.name !== gallery[3])
      )
    ).not.toContain('browser-ui');
    // Main runs the wire step unconditionally: a merge group that ran it, or whose step
    // evidence is missing or ambiguous, leaves Code quality to main.
    const codeQuality = (steps: unknown) =>
      read(
        run,
        rows.map((job) => (job.name === 'Code quality' ? { ...job, steps } : job))
      );
    for (const steps of [
      [{ name: wireStep, conclusion: 'success' }],
      [{ name: wireStep, conclusion: 'failure' }],
      [],
      undefined,
      [
        { name: wireStep, conclusion: 'skipped' },
        { name: wireStep, conclusion: 'skipped' },
      ],
    ])
      expect(codeQuality(steps), JSON.stringify(steps)).not.toContain('code-quality');
    for (const change of [
      { head_sha: 'b'.repeat(40) },
      { run_id: 101 },
      { conclusion: 'failure' },
      { conclusion: 'cancelled' },
      { conclusion: 'skipped' },
      { status: 'queued' },
    ]) {
      const partialRows = read(
        run,
        rows.map((job) => ({
          ...job,
          ...(job.name === 'Unit tests' || job.name.endsWith('arm64)') || job.name.endsWith('2/3')
            ? change
            : {}),
        }))
      );
      expect(partialRows).not.toMatch(/unit-|packed-|docker-|native-runtime-build/);
      expect(partialRows).toContain('|go-tests-nativecompat|');
    }

    const needs = completeNeeds();
    needs.changes.outputs!.reused = reused;
    for (const id of jobIds) needs[id].result = 'skipped';
    expect(mainFullGatePasses(context, needs)).toBe(true);
    for (const id of MAIN_FULL_JOBS) {
      for (const result of ['failure', 'cancelled', jobIds.includes(id) ? 'success' : 'skipped'])
        expect(mainFullGatePasses(context, { ...needs, [id]: { ...needs[id], result } }), id).toBe(
          false
        );
    }
    // A partial token never excuses its job: Go tests and Go race still run on main.
    const partialOnly = completeNeeds();
    partialOnly.changes.outputs!.reused = '|go-tests-nativecompat||go-race-nativecompat|';
    expect(mainFullGatePasses(context, partialOnly)).toBe(true);
    partialOnly['go-tests'].result = 'skipped';
    expect(mainFullGatePasses(context, partialOnly)).toBe(false);
    needs.changes.outputs!.reused += '|go-tests|';
    needs['go-tests'].result = 'skipped';
    expect(mainFullGatePasses(context, needs)).toBe(false);
  });

  it('wires main admission and aggregate through injected reads and explicit outputs', () => {
    const env = {
      GITHUB_REPOSITORY: context.repository,
      GITHUB_EVENT_NAME: context.eventName,
      GITHUB_REF: context.ref,
      GITHUB_SHA: context.sha,
    };
    const passed = capture();
    runCiScope(['gate-main'], {
      cwd: '/unused',
      env: { ...env, MAIN_FULL_NEEDS: JSON.stringify(completeNeeds()) },
      stdout: passed,
      stderr: capture(),
      request: () => {
        throw new Error('must not read');
      },
    });
    expect(passed.text()).toContain(`succeeded at ${context.sha}`);
    expect(() =>
      runCiScope(['gate-main'], {
        cwd: '/unused',
        env: { ...env, MAIN_FULL_NEEDS: '{}' },
        stdout: capture(),
        stderr: capture(),
      })
    ).toThrow('missing, unexpected or unsuccessful obligations');
  });

  it('posts one bounded failure notification with real job IDs, and never retries a write', () => {
    const calls: { route: string; method?: string; body?: string }[] = [];
    const request = (route: string, method?: string, body?: string) => {
      calls.push({ route, method, body });
      if (route.startsWith('actions/'))
        return { total_count: 2, jobs: [job(7, 'failure'), job(8)] };
      if (method === 'POST') return { id: 99 };
      return [];
    };
    expect(notifyMainFullFailure(context, request)).toEqual({ created: true, commentId: 99 });
    expect(calls.map(({ route }) => route)).toEqual([
      'actions/runs/42/attempts/1/jobs?per_page=100&page=1',
      'issues/3054/comments?per_page=100&page=1',
      'actions/workflows/ci.yml/runs?event=push&branch=main&status=success&per_page=20',
      `commits?sha=${context.sha}&per_page=100`,
      'issues/3054/comments',
    ]);
    const post = calls[4];
    // Unreadable history never stops the notice.
    expect(post.body).toContain('since the last green full run could not be read');
    expect(post.method).toBe('POST');
    expect(post.body).toContain(`failed at ${context.sha}, attempt 1`);
    expect(post.body).toContain('[job 7](https://github.com/tmt-ninja/tmt/actions/runs/42/job/7)');
    expect(post.body).not.toContain('job 8');
    let writes = 0;
    const uncertain = new Error('POST response lost');
    expect(() =>
      notifyMainFullFailure(context, (route, method) => {
        if (method === 'POST') {
          writes += 1;
          throw uncertain;
        }
        return request(route, method);
      })
    ).toThrow(uncertain);
    expect(writes).toBe(1);
  });

  it('names the pull requests merged since the last green full run', () => {
    const green = 'b'.repeat(40);
    const commit = (sha: string, message: string) => ({ sha, commit: { message } });
    const notice = (runs: unknown[]) => {
      let body = '';
      notifyMainFullFailure(context, (route, method, sent) => {
        if (method === 'POST') {
          body = sent!;
          return { id: 99 };
        }
        if (route.startsWith('actions/runs/')) return { total_count: 1, jobs: [job(7, 'failure')] };
        if (route.startsWith('actions/workflows/')) return { workflow_runs: runs };
        if (route.startsWith('commits?'))
          return [
            commit(context.sha, 'fix(a): newest (#12)\n\nMentions (#99)'),
            commit('c'.repeat(40), 'fix(b): older (#11)'),
            commit(green, 'fix(c): green (#10)'),
            commit('d'.repeat(40), 'fix(d): before (#9)'),
          ];
        return [];
      });
      return body;
    };
    const push = { event: 'push', head_branch: 'main', head_sha: green };
    const found = notice([push]);
    expect(found).toContain(`Last green full run: ${green}. Merged since, newest first: #12, #11.`);
    expect(found).toContain('revert the pull request that broke main first');
    expect(found).toContain('run only the failed tests');
    const missing = notice([{ ...push, event: 'workflow_dispatch' }]);
    expect(missing).toContain(
      'No green full run in the last 4 commits. Merged since, newest first: #12, #11, #10, #9.'
    );
  });

  it('retries a timed-out jobs read inside the visibility budget but never retries a POST', () => {
    let reads = 0;
    let writes = 0;
    const timeout = Object.assign(new Error('gh timeout'), { code: 'ETIMEDOUT' });
    expect(() =>
      notifyMainFullFailure(
        context,
        (route, method) => {
          if (route.startsWith('actions/runs/')) {
            if (++reads === 1) throw timeout;
            return { total_count: 1, jobs: [job(1, 'failure')] };
          }
          if (method === 'POST') {
            writes++;
            throw timeout;
          }
          return [];
        },
        { sleep: () => {} }
      )
    ).toThrow('gh timeout');
    expect([reads, writes]).toEqual([2, 1]);
  });

  it('recovers an initially empty attempt-2 inventory and names the unacquired cancelled job (#6071)', () => {
    const routes: string[] = [];
    const delays: number[] = [];
    let reads = 0;
    let posted = '';
    const result = notifyMainFullFailure(
      { ...context, runId: '41849351882', runAttempt: '2' },
      (route, method, body) => {
        routes.push(route);
        if (route.startsWith('actions/')) {
          reads += 1;
          return reads === 1
            ? { total_count: 0, jobs: [] }
            : {
                total_count: 1,
                jobs: [
                  {
                    id: 126686798102,
                    name: 'Packed install (macOS arm64)',
                    conclusion: 'cancelled',
                    status: 'completed',
                    run_attempt: 2,
                    runner_id: 0,
                    runner_name: '',
                  },
                ],
              };
        }
        if (method === 'POST') {
          posted = body!;
          return { id: 99 };
        }
        return [];
      },
      {
        sleep: (delay) => {
          delays.push(delay);
        },
      }
    );
    expect(result).toEqual({ created: true, commentId: 99 });
    expect(routes.slice(0, 2)).toEqual(
      Array(2).fill('actions/runs/41849351882/attempts/2/jobs?per_page=100&page=1')
    );
    expect(delays).toEqual([1000]);
    expect(posted).toContain('Packed install (macOS arm64): cancelled');
    expect(posted).toContain('job/126686798102');
  });

  it.each([{ jobs: [] }, { jobs: [job(1)] }])(
    'posts one deduplicated fallback with failed needs when failed job rows stay invisible',
    ({ jobs }) => {
      let reads = 0;
      let writes = 0;
      const comments: { id: number; user: { login: string }; body: string }[] = [];
      const request = (route: string, method?: string, body?: string) => {
        if (route.startsWith('actions/runs/')) {
          reads += 1;
          return { total_count: jobs.length, jobs };
        }
        if (method === 'POST') {
          writes += 1;
          comments.push({ id: 99, user: { login: 'github-actions[bot]' }, body: body! });
          return { id: 99 };
        }
        return comments;
      };
      const failedContext = {
        ...context,
        needs: { changes: { result: 'success' }, 'complete-main': { result: 'failure' } },
      };
      const sleep = () => {};
      expect(notifyMainFullFailure(failedContext, request, { sleep })).toEqual({
        created: true,
        commentId: 99,
      });
      expect(notifyMainFullFailure(failedContext, request, { sleep })).toEqual({
        created: false,
        commentId: 99,
      });
      expect(reads).toBe(6);
      expect(writes).toBe(1);
      expect(comments[0].body).toContain('<!-- main-full:42:1 -->');
      expect(comments[0].body).toContain(context.sha);
      expect(comments[0].body).toContain('actions/runs/42');
      expect(comments[0].body).toContain(
        'Failed job rows were not visible in the jobs API at notification time'
      );
      expect(comments[0].body).toContain('Gate dependency changes: success');
      expect(comments[0].body).toContain('Gate dependency complete-main: failure');
    }
  );

  it('refuses fallback writes without failed gate needs evidence', () => {
    let writes = 0;
    expect(() =>
      notifyMainFullFailure(
        context,
        (route, method) => {
          if (method === 'POST') writes += 1;
          return route.startsWith('actions/') ? { total_count: 0, jobs: [] } : [];
        },
        { sleep: () => {} }
      )
    ).toThrow('requires failed gate needs evidence');
    expect(writes).toBe(0);
  });

  it('retains a prior bot notification but does not trust an operator-controlled marker', () => {
    for (const login of ['github-actions[bot]', 'someone']) {
      let writes = 0;
      const result = notifyMainFullFailure(context, (route, method) => {
        if (route.startsWith('actions/')) return { total_count: 1, jobs: [job(7, 'failure')] };
        if (method === 'POST') {
          writes += 1;
          return { id: 99 };
        }
        return [{ id: 77, user: { login }, body: '<!-- main-full:42:1 -->' }];
      });
      expect(result).toEqual(
        login === 'github-actions[bot]'
          ? { created: false, commentId: 77 }
          : { created: true, commentId: 99 }
      );
      expect(writes).toBe(login === 'github-actions[bot]' ? 0 : 1);
    }
  });

  it('finishes bounded pagination before notifying and refuses incomplete or oversized evidence', () => {
    const routes: string[] = [];
    notifyMainFullFailure(context, (route, method) => {
      routes.push(route);
      if (route.startsWith('actions/'))
        return {
          total_count: 101,
          jobs: route.endsWith('page=1')
            ? Array.from({ length: 100 }, (_, i) => job(i + 1))
            : [job(101, 'failure')],
        };
      return method === 'POST' ? { id: 99 } : [];
    });
    expect(routes).toHaveLength(6);
    expect(routes[1]).toContain('page=2');
    for (const response of [
      { total_count: 2, jobs: [job(1, 'failure')] },
      { total_count: 501, jobs: [] },
    ]) {
      let writes = 0;
      expect(() =>
        notifyMainFullFailure(context, (_route, method) => {
          if (method === 'POST') writes += 1;
          return response;
        })
      ).toThrow();
      expect(writes).toBe(0);
    }
  });

  it('keeps every full worker in the aggregate and only the notifier can write', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    expect(workflow.split('\n  notify-main-failure:\n')[1]).toContain(
      'MAIN_FULL_NEEDS: ${{ toJSON(needs) }}'
    );
    const job = (name: string) =>
      workflow.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    const ids = [...workflow.split('\njobs:\n')[1].matchAll(/^  ([a-z][a-z0-9-]+):\n/gm)].map(
      (match) => match[1]
    );
    // The light queue's own jobs never run on main.
    expect(ids.sort()).toEqual(
      [
        ...MAIN_FULL_JOBS,
        'complete-main',
        'notify-main-failure',
        'queue-app',
        'queue-guards',
        'queue-workspace',
      ].sort()
    );
    const complete = job('complete-main');
    const needs = complete.split('    needs:\n')[1].split('    if:')[0];
    expect([...needs.matchAll(/^      - (.+)$/gm)].map((match) => match[1]).sort()).toEqual(
      [...MAIN_FULL_JOBS].sort()
    );
    for (const id of [
      'code-quality',
      'unit-tests',
      'docker-e2e',
      'native-install-gate',
      'complete-main',
      'notify-main-failure',
    ]) {
      expect(job(id), id).toMatch(/^    if: \$\{\{ !cancelled\(\) && /m);
    }
    expect(complete).toContain("github.event_name == 'push'");
    expect(complete).toContain("github.ref == 'refs/heads/main'");
    expect(complete).toContain("needs.changes.outputs.main_full_admitted == 'true'");
    expect(complete).toContain('MAIN_FULL_NEEDS: ${{ toJSON(needs) }}');
    expect(complete).toContain('ci-scope.mjs gate-main');
    expect(workflow.split('\npermissions:\n')[1].split('\nconcurrency:')[0].trim()).toBe(
      'contents: read'
    );
    for (const name of ids.filter((name) => name !== 'notify-main-failure')) {
      expect(job(name), name).not.toMatch(
        /^      (?:issues|contents|actions|pull-requests): write$/m
      );
    }
    const notify = job('notify-main-failure');
    expect(notify).toContain('needs: [changes, complete-main]');
    expect(notify).toContain(
      "needs.changes.result == 'failure' || needs.complete-main.result == 'failure'"
    );
    expect(notify).toContain("github.repository == 'tmt-ninja/tmt'");
    expect(notify).toContain("github.event_name == 'push'");
    expect(notify).toContain("github.ref == 'refs/heads/main'");
    expect(notify).toContain('issues: write');
    expect(notify).toContain('GH_TOKEN: ${{ github.token }}');
    expect(notify).toContain('persist-credentials: false');
    expect(notify).toContain('ci-scope.mjs notify-main-failure');
    expect(workflow).toContain('name: Code quality');
    expect(workflow).toContain('name: Unit tests');
    expect(workflow).toContain('name: Docker E2E\n');
    expect(workflow).toContain('name: Native package matrix');
  });

  it('admits all main pushes without cancelling useful work or falling back to seed', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const push = workflow.split('  push:\n')[1].split('  schedule:')[0];
    expect(push).toContain('branches: [main]');
    expect(push).not.toContain('paths:');
    expect(workflow).toContain(
      "'ci-main-verification' || format('ci-{0}', github.event.pull_request.number || github.ref)"
    );
    expect(workflow).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n");
    expect(workflow).toContain(
      "if: steps.event.outputs.verify != 'true' && github.event_name != 'push'"
    );
    expect(workflow).toContain("if: steps.main.outputs.admitted == 'true'");
    expect(workflow).toContain('ci-scope.mjs main-admit >> "$GITHUB_OUTPUT"');
    expect(workflow).toContain('ci-scope.mjs main-full >> "$GITHUB_OUTPUT"');
    for (const name of ['Check conventional PR titles', 'Check current PR Agent attribution']) {
      const step = workflow.split(`      - name: ${name}\n`)[1].split('\n      - ')[0];
      expect(step).toContain(
        "if: github.event_name == 'pull_request' || github.event_name == 'merge_group'"
      );
    }
    const block = (name: string) =>
      workflow.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    const targets = (name: string) =>
      [...block(name).matchAll(/target: ([a-z0-9_-]+)/g)].map((match) => match[1]).sort();
    expect(targets('native-runtime-build')).toEqual([
      'aarch64-unknown-linux-musl',
      'x86_64-unknown-linux-musl',
    ]);
    expect(targets('native-runtime-build-macos')).toEqual(['aarch64-apple-darwin']);
    expect(targets('packed-native-install')).toEqual([
      'aarch64-unknown-linux-musl',
      'x86_64-unknown-linux-musl',
    ]);
    expect(targets('packed-native-install-macos')).toEqual(['aarch64-apple-darwin']);
  });
});

describe('native dependency notices selection', () => {
  it.each([
    'typescript/scripts/bundled-license-policy.toml',
    'go/go.mod',
    'go/go.sum',
    'go/cmd/tmt-driver-herdr/VERSION',
    'dist-workspace.toml',
    '.github/components.json',
    '.github/workflows/ci.yml',
    'scripts/build-native-artifact.sh',
    'typescript/scripts/verify-native-notices.mjs',
    'typescript/scripts/native-artifact-policy.mjs',
    'typescript/scripts/packed-command.mjs',
  ])('selects notice generation for %s', (file) => {
    expect(selectNativeNotices([file])).toBe(true);
  });

  it.each([
    'rust/Cargo.lock',
    'rust/rust-toolchain.toml',
    'rust/about.toml',
    'rust/about.hbs',
    'rust/licenses/yrs-0.28.0/LICENSE',
    'rust/Cargo.toml',
    'extensions/tmt-page/rust/tmt-colab/Cargo.toml',
    'typescript/test/fixtures/cargo/rust-toolchain.toml',
    'typescript/scripts/bundled-license-policy.toml.backup',
    'rust/about.toml.backup',
    'rust/licenses-other/LICENSE',
    'extensions/tmt-page/rust/tmt-colab/Cargo.toml.backup',
    'rust/crates/tmt-core/src/request.rs',
    'typescript/scripts/verify-native-notices.mjs.backup',
    'site/src/chapters/start.mdx',
    '.agents/skills/tmt-dev/references/development.md',
    'typescript/pnpm-lock.yaml',
  ])('does not select unrelated or prefix-similar %s', (file) => {
    expect(selectNativeNotices([file])).toBe(false);
  });

  it('retains notice verification on an empty conservative diff', () => {
    expect(selectNativeNotices([])).toBe(true);
  });

  it('routes the selected job result into the native gate without delaying Code quality', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const job = (name: string) => {
      const block = ci.split(`\n  ${name}:\n`)[1];
      expect(block).toBeDefined();
      return block.split(/\n {2}[a-z0-9-]+:\n/)[0];
    };
    const quality = job('code-quality');
    const native = job('native-install-gate');
    const notices = job('native-notices');
    expect(quality).toContain('needs: changes');
    expect(quality).not.toContain('native-notices');
    expect(native).toMatch(/needs:[\s\S]*native-notices,/);
    expect(native).toContain('NOTICES_SELECTED: ${{ needs.changes.outputs.native_notices }}');
    expect(native).toContain(
      "NOTICES_RESULT: ${{ needs.native-notices.result == 'skipped' && contains(needs.changes.outputs.reused, '|native-notices|') && 'success' || needs.native-notices.result }}"
    );
    expect(native).toContain('gate "$NOTICES_SELECTED" "$NOTICES_RESULT"');
    expect(notices).toContain(
      "needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_notices == 'true'"
    );
    expect(notices).toContain('uses: ./.github/actions/setup-go-toolchain');
    expect(notices).not.toMatch(/cargo fetch|cargo-about/);
    expect(notices).toContain('node typescript/scripts/verify-native-notices.mjs');
    expect(notices).not.toMatch(
      /cargo-dist|cargo build|dist build|pnpm|corepack|setup-tooling|continue-on-error|: write|environment:/
    );
    expect(ciGatePasses('true', ['success'])).toBe(true);
    for (const result of ['skipped', 'failure', 'cancelled', ''])
      expect(ciGatePasses('true', [result])).toBe(false);
    expect(ciGatePasses('false', ['skipped'])).toBe(true);
    expect(ciGatePasses('', ['skipped'])).toBe(false);
  });

  it.each(['.github/workflows/ci.yml', '.github/actions/setup-go-toolchain/action.yml'])(
    'runs the power-cut proof when only %s changes',
    (file) => {
      expect(selectColabPowerCut([file])).toBe(true);
    }
  );

  it('keeps the power-cut proof scoped to page persistence and its build inputs', () => {
    for (const file of [
      'go/internal/adapters/storage/spacestore/pagestore/key.go',
      'go/internal/adapters/storage/spacestore/log_test.go',
      'go/internal/adapters/pages/page/power_cut_test.go',
      'go/internal/adapters/pages/pageowner/nested/removed.go',
      'go/scripts/power-cut.sh',
      'go/go.mod',
      'go/go.sum',
    ])
      expect(selectColabPowerCut(['README.md', file]), file).toBe(true);
    expect(
      selectColabPowerCut([
        '.github/workflows/ci.yml.bak',
        '.github/actions/setup-go-toolchain-extra/action.yml',
        'go/internal/adapters/storage/colabstore2/store.go',
        'go/internal/adapters/pages/pages/page.go',
        'go/internal/adapters/pages/pageowners/owner.go',
        'go/scripts/power-cut.sh.bak',
        'go/go.mod.old',
        'go/internal/adapters/pages/serve/serve.go',
      ])
    ).toBe(false);
  });

  it('requires fresh Linux power-cut recovery even if selection fails', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const job = (name: string) => ci.split(`\n  ${name}:\n`)[1].split(/\n  [a-z0-9-]+:\n/)[0];
    expect(job('changes')).toContain(
      'colab_power_cut: ${{ steps.mainfull.outputs.colab_power_cut || steps.scope.outputs.colab_power_cut || steps.queue.outputs.colab_power_cut }}'
    );
    const proof = job('colab-power-cut');
    expect(proof).toContain('needs: changes');
    expect(proof).toContain(
      "if: ${{ !cancelled() && (needs.changes.result == 'failure' || (needs.changes.outputs.verify == 'true' && needs.changes.outputs.colab_power_cut != 'false')) }}"
    );
    expect(proof).toContain(
      'runs-on: ubuntu-24.04\n    timeout-minutes: 15\n    permissions:\n      contents: read\n'
    );
    expect(proof).toContain('persist-credentials: false');
    expect(proof).toContain(
      'uses: ./.github/actions/setup-go-toolchain\n        with:\n          go-mod: go/go.mod'
    );
    expect(proof).toContain('sudo -n true\n          go/scripts/power-cut.sh\n');
    expect(proof).not.toMatch(/reused|continue-on-error|secrets|: write|strategy:/);
    const gate = job('native-install-gate');
    expect(gate).toContain('colab-power-cut,');
    expect(gate).toContain('POWER_CUT_SELECTED: ${{ needs.changes.outputs.colab_power_cut }}');
    expect(gate).toContain('POWER_CUT_RESULT: ${{ needs.colab-power-cut.result }}');
    expect(gate).toContain('gate "$POWER_CUT_SELECTED" "$POWER_CUT_RESULT"');
    expect(MAIN_FULL_JOBS).toContain('colab-power-cut');
    expect(job('complete-main')).toContain('- colab-power-cut\n');
  });

  it('selects the hosted share suite for the service, its Go packages and the suite', () => {
    for (const file of [
      '.github/workflows/ci.yml',
      'extensions/tmt-page/worker/worker.mjs',
      'extensions/tmt-page/qa/worker/serve.mjs',
      'go/cmd/tmt-page/worker/main.go',
      'go/internal/adapters/pages/shares/hosted.go',
      'go/internal/adapters/storage/spacestore/objectstore/store.go',
      'go/test/colabpages/ownerline/ownerline.go',
      'go/scripts/colab-worker-suite.sh',
      'go/go.sum',
    ])
      expect(selectColabWorker(['README.md', file]), file).toBe(true);
    expect(
      selectColabWorker([
        'extensions/tmt-page/app/src/main.tsx',
        'extensions/tmt-page/worker-notes.md',
        'go/internal/adapters/pagedecoder/decoder.go',
        'go/internal/core/x.go',
      ])
    ).toBe(false);
  });

  it('requires the hosted share suite with the pinned runtime even if selection fails', () => {
    const read = (file: string) =>
      readFileSync(new URL('../../../' + file, import.meta.url), 'utf8');
    const ci = read('.github/workflows/ci.yml');
    const job = (name: string) => ci.split(`\n  ${name}:\n`)[1].split(/\n  [a-z0-9-]+:\n/)[0];
    const suite = job('colab-worker');
    expect(suite).toContain(
      "if: ${{ !cancelled() && (needs.changes.result == 'failure' || (needs.changes.outputs.verify == 'true' && needs.changes.outputs.colab_worker != 'false')) }}"
    );
    expect(suite).toMatch(/sha256: [0-9a-f]{64}\n/);
    expect(suite).toContain('go/scripts/colab-worker-suite.sh\n');
    expect(suite).not.toMatch(/reused|continue-on-error|secrets|: write|strategy:/);
    // A skipped or missing case fails the suite: go test itself reports it as passed.
    const script = read('go/scripts/colab-worker-suite.sh');
    expect(script).toContain("grep -q -- '--- SKIP'");
    expect(script).toContain('--- PASS: $name ');
    // So do the Worker's own checks, when they fail or end without their last case.
    expect(script).toContain(
      "own smoke.mjs\nsays '^Hosted sharing smoke passed$'\nown comments.mjs\nsays '^comments of what the page shows: ok$'\nown sign-in.mjs\n"
    );
    const gate = job('native-install-gate');
    expect(gate).toContain('colab-worker,');
    expect(gate).toContain('WORKER_RESULT: ${{ needs.colab-worker.result }}');
    expect(gate).toContain('gate "$WORKER_SELECTED" "$WORKER_RESULT"');
    expect(MAIN_FULL_JOBS).toContain('colab-worker');
    expect(job('complete-main')).toContain('- colab-worker\n');
  });

  it('requires a fresh hosted Pages recovery on selected diffs and every admitted main push', () => {
    const read = (file: string) =>
      readFileSync(new URL('../../../' + file, import.meta.url), 'utf8');
    const ci = read('.github/workflows/ci.yml');
    const job = (name: string) => ci.split(`\n  ${name}:\n`)[1].split(/\n  [a-z0-9-]+:\n/)[0];
    const recovery = job('colab-container');
    expect(job('changes')).toContain(
      'colab_container: ${{ steps.mainfull.outputs.colab_container || steps.scope.outputs.colab_container || steps.queue.outputs.colab_container }}'
    );
    expect(recovery).toContain('name: Pages container recovery');
    expect(recovery).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.colab_container == 'true'\n"
    );
    expect(recovery).toContain('runs-on: ubuntu-24.04');
    expect(recovery).toContain('timeout-minutes: 15');
    expect(recovery).toContain('persist-credentials: false');
    expect(recovery).toContain(
      'uses: ./.github/actions/setup-go-toolchain\n        with:\n          go-mod: go/go.mod'
    );
    expect(recovery).toContain('uses: ./.github/actions/setup-tooling');
    expect(recovery).toContain(
      'working-directory: typescript\n        run: pnpm install --frozen-lockfile\n'
    );
    expect(recovery).toContain('run: node extensions/tmt-page/scripts/container-recovery.mjs\n');
    expect(recovery).not.toMatch(/reused|continue-on-error|secrets|docker (login|push)|: write/);
    const gate = job('native-install-gate');
    expect(gate).toContain('colab-container,');
    expect(gate).toContain('CONTAINER_SELECTED: ${{ needs.changes.outputs.colab_container }}');
    expect(gate).toContain('CONTAINER_RESULT: ${{ needs.colab-container.result }}');
    expect(gate).toContain('gate "$CONTAINER_SELECTED" "$CONTAINER_RESULT"');
    expect(MAIN_FULL_JOBS).toContain('colab-container');
    expect(read('extensions/tmt-page/Dockerfile')).toMatch(/^FROM \S+@sha256:[a-f0-9]{64}$/m);
    expect(read('extensions/tmt-page/scripts/container-recovery.mjs')).toMatch(
      /'node:[^']+@sha256:[a-f0-9]{64}'/
    );
  });

  it('follows container builders, embedded files, three Go commands and the app workspace', () => {
    for (const file of [
      'extensions/tmt-page/Dockerfile',
      'extensions/tmt-page/scripts/build-container.sh',
      'extensions/tmt-page/scripts/container-recovery.mjs',
      'extensions/tmt-page/skills/tmt-page/SKILL.md',
      'extensions/tmt-page/typescript/app/src/main.tsx',
      'extensions/tmt-page/typescript/colab-client/src/index.ts',
      'extensions/tmt-remote/typescript/remote-client/src/registered-doors.ts',
      'design/browser-ui/generated/static.css',
      'design/systems/tmt-gui/generated/bundle.json',
      'typescript/pnpm-lock.yaml',
      'go/go.mod',
      'go/go.sum',
      'go/VERSION',
      'go/internal/pagecmd/VERSION',
      'go/scripts/build-cli.sh',
      'go/scripts/build-colab.sh',
      'go/cmd/tmt/main.go',
      'go/cmd/tmt-page/main.go',
      'go/cmd/tmt-remote/main.go',
      'go/internal/cli/help_native.json',
      'go/internal/remoteprotocol/bip39-english.txt',
      'go/internal/adapters/pages/serve/ipc.go',
      'go/internal/adapters/storage/schema/new.sql',
      '.github/workflows/ci.yml',
      '.github/actions/fill-tool-cache/action.yml',
    ])
      expect(selectColabContainer([file]), file).toBe(true);
    for (const file of [
      'ARCHITECTURE.md',
      'extensions/tmt-page/contracts/colab-v1.md',
      'extensions/tmt-remote/typescript/browser-addon/package.json',
      'go/internal/cli/help_test.go',
      'go/cmd/tmt-digest/main.go',
      'go/test/rehearsalkey/main.go',
    ])
      expect(selectColabContainer([file]), file).toBe(false);
    expect(selectColabContainer(['go/internal/cli/help.go'], '/missing')).toBe(true);
  });

  it('gates the Pages chrome spec through the native gate with a required fixture', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const job = (name: string) => {
      const block = ci.split(`\n  ${name}:\n`)[1];
      expect(block).toBeDefined();
      return block.split(/\n {2}[a-z0-9-]+:\n/)[0];
    };
    const chrome = job('colab-chrome');
    const native = job('native-install-gate');
    expect(chrome).toContain('needs: changes');
    expect(chrome).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.colab_chrome == 'true' && !contains(needs.changes.outputs.reused, '|colab-chrome|')"
    );
    expect(chrome).toContain('permissions:\n      contents: read');
    expect(chrome).toContain('persist-credentials: false');
    // Every run builds the shipped executable from this commit, in the order of these steps.
    const steps = [
      '      - name: Set up Go for the shipped executable\n        uses: ./.github/actions/setup-go-toolchain\n        with:\n          go-mod: go/go.mod\n',
      '      - name: Restore Go modules and trimpath build cache\n',
      '      - name: Build the native chrome fixture\n        id: fixture\n        shell: bash\n        run: |\n          set -euo pipefail\n',
      '      - name: Reserve root disk headroom for chrome artifacts\n',
      'node scripts/colab-native-spec-report.mjs',
    ].map((step) => chrome.indexOf(step));
    expect(steps[0]).toBeGreaterThan(0);
    expect(steps).toEqual([...steps].sort((left, right) => left - right));
    const [, restore, build, built] = steps;
    // The writer's cache, read only: the job never saves it.
    const cache = chrome.slice(restore, build);
    expect(cache).toContain(
      "uses: actions/cache/restore@v4\n        continue-on-error: true\n        env:\n          SEGMENT_DOWNLOAD_TIMEOUT_MINS: '2'\n        with:\n"
    );
    const shared = job('native-process-build')
      .split(' - &go-native-cache-restore\n')[1]
      .split('        with:\n')[1]
      .split('\n      - ')[0];
    expect(shared).toContain('key: go-native-ci-v1-');
    expect(cache).toContain(`        with:\n${shared}\n`);
    expect(cache).not.toContain('restore-keys');
    expect(chrome.match(/actions\/cache\/save@/g)).toHaveLength(1);
    const fixture = chrome.slice(build, built);
    const producers = [
      '(cd typescript && pnpm --filter @tmt/colab-app --fail-if-no-match build:bundles)\n',
      'executable="$RUNNER_TEMP/colab-chrome-native/tmt-page"\n',
      'sh go/scripts/build-colab.sh extensions/tmt-page/typescript/app/dist "$executable" "$(cat go/internal/pagecmd/VERSION)"\n',
      'test -x "$executable"\n',
      'echo "executable=$executable" >> "$GITHUB_OUTPUT"\n',
    ].map((line) => fixture.indexOf(line));
    expect(producers[0]).toBeGreaterThan(0);
    expect(producers).toEqual([...producers].sort((left, right) => left - right));
    expect(chrome).toContain(
      'key: colab-chrome-chromium-${{ runner.os }}-${{ runner.arch }}-${{ steps.playwright.outputs.version }}'
    );
    expect(chrome).toContain('uses: actions/cache/restore@v4');
    expect(chrome).toContain('PLAYWRIGHT_BROWSERS_PATH=$RUNNER_TEMP/colab-chrome-browsers');
    expect(chrome).toContain(
      "if: github.ref == 'refs/heads/main' && steps.browsers.outputs.cache-hit != 'true'"
    );
    expect(chrome).toContain('retention-days: 7');
    expect(chrome).not.toContain('--with-deps');
    expect(chrome).toContain('runs-on: ubuntu-24.04');
    expect(chrome).toContain('timeout-minutes: 10');
    expect(chrome).toContain('uses: ./.github/actions/install-chromium-deps');
    expect(chrome).not.toContain('packages: >-');
    expect(chrome).toContain(
      'run: pnpm --filter @tmt/colab-app exec playwright install chromium\n'
    );
    expect(chrome.indexOf('actions/install-chromium-deps')).toBeLessThan(
      chrome.indexOf('playwright install chromium')
    );
    expect(chrome).toContain("COLAB_CHROME_REQUIRED: '1'");
    expect(chrome).toContain(
      'COLAB_CHROME_FIXTURE_EXECUTABLE: ${{ steps.fixture.outputs.executable }}'
    );
    expect(chrome).toContain('e2e/chrome.spec.ts --list --reporter=json');
    expect(chrome).toContain('e2e/chrome.spec.ts --workers=1 --reporter=list,json');
    // Only the Go cache restore can fail without failing the job.
    expect(chrome.match(/continue-on-error/g)).toHaveLength(1);
    expect(chrome).not.toMatch(/--retries|sleep /);
    expect(ci).toContain(
      "      colab_chrome: ${{ steps.mainfull.outputs.colab_chrome || steps.scope.outputs.colab_chrome || steps.queue.outputs.colab_chrome || 'false' }}"
    );
    expect(native).toMatch(/needs:[\s\S]*colab-chrome,/);
    expect(native).toContain('CHROME_SELECTED: ${{ needs.changes.outputs.colab_chrome }}');
    expect(native).toContain(
      "CHROME_RESULT: ${{ needs.colab-chrome.result == 'skipped' && contains(needs.changes.outputs.reused, '|colab-chrome|') && 'success' || needs.colab-chrome.result }}"
    );
    expect(native).toContain('gate "$CHROME_SELECTED" "$CHROME_RESULT"');
    expect(job('code-quality')).not.toContain('colab-chrome');
    expect(job('complete-main')).toContain('      - colab-chrome\n');
    expect(MAIN_FULL_JOBS).toContain('colab-chrome');
    const spec = readFileSync(
      new URL('../../../extensions/tmt-page/typescript/app/e2e/chrome.spec.ts', import.meta.url),
      'utf8'
    );
    expect(spec).toContain("process.env.COLAB_CHROME_REQUIRED === '1'");
  });
  it('pins Chromium system packages once through the shared bounded apt action', () => {
    const helper = readFileSync(
      new URL('../../../.github/actions/install-chromium-deps/action.yml', import.meta.url),
      'utf8'
    );
    // One list for Playwright's pinned ubuntu24.04-x64 tools and Chromium dependencies.
    const playwright = JSON.parse(
      readFileSync(
        new URL('../../../extensions/tmt-page/typescript/app/package.json', import.meta.url),
        'utf8'
      )
    ).devDependencies['@playwright/test'];
    expect(playwright).toBe('1.63.0');
    for (const [manifest, dependency] of [
      ['extensions/tmt-page/typescript/colab-client/package.json', 'playwright'],
      ['extensions/tmt-remote/typescript/remote-client/package.json', '@playwright/test'],
      ['extensions/tmt-remote/typescript/browser-addon/package.json', '@playwright/test'],
    ]) {
      const consumer = JSON.parse(
        readFileSync(new URL(`../../../${manifest}`, import.meta.url), 'utf8')
      );
      expect(consumer.devDependencies[dependency], manifest).toBe(playwright);
    }

    expect(helper).toContain('using: composite');
    const packages = (helper.match(/\n {8}packages: >-\n((?: {10}.+\n)+)/)?.[1] ?? '')
      .trim()
      .split(/\s+/);
    expect(packages).toEqual([
      ...['xvfb', 'fonts-noto-color-emoji', 'fonts-unifont', 'libfontconfig1', 'libfreetype6'],
      ...['xfonts-cyrillic', 'xfonts-scalable', 'fonts-liberation', 'fonts-ipafont-gothic'],
      ...['fonts-wqy-zenhei', 'fonts-tlwg-loma-otf', 'fonts-freefont-ttf'],
      ...['libasound2t64', 'libatk-bridge2.0-0t64', 'libatk1.0-0t64', 'libatspi2.0-0t64'],
      ...['libcairo2', 'libcups2t64', 'libdbus-1-3', 'libdrm2', 'libgbm1', 'libglib2.0-0t64'],
      ...['libnspr4', 'libnss3', 'libpango-1.0-0', 'libx11-6', 'libxcb1', 'libxcomposite1'],
      ...['libxdamage1', 'libxext6', 'libxfixes3', 'libxkbcommon0', 'libxrandr2'],
    ]);
    expect(helper).toContain(
      "uses: ./.github/actions/apt-install/cached\n      with:\n        family: chromium\n        save: 'true'"
    );
    const cached = readFileSync(
      new URL('../../../.github/actions/apt-install/cached/action.yml', import.meta.url),
      'utf8'
    );
    expect(cached.match(/uses: \.\/\.github\/actions\/apt-install/g)).toHaveLength(1);
    expect(cached).toContain('packages: ${{ steps.debs.outputs.packages }}');
    expect(cached).toMatch(/\n  save:\n    description: [^\n]+\n    default: 'false'/);
    expect(cached).toContain(
      "CACHE_WRITER: ${{ github.ref == 'refs/heads/main' && inputs.save == 'true' }}"
    );
    expect(cached).toContain('uses: actions/cache/restore@v4');
    expect(cached).toContain('uses: actions/cache/save@v4');
    expect(cached).not.toContain('restore-keys:');
  });
  it('bounds Chromium-only installs while retaining the three-engine safety net', () => {
    const workflows = fileURLToPath(new URL('../../../.github/workflows/', import.meta.url));
    for (const file of readdirSync(workflows).filter((name) => /\.ya?ml$/.test(name))) {
      const source = readFileSync(path.join(workflows, file), 'utf8');
      expect(source, file).not.toContain('--with-deps');
    }
    for (const [file, names] of [
      ['remote-pairing.yml', ['remote-pairing']],
      ['browser-addon.yml', ['browser-addon']],
      ['page-browser.yml', ['colab-browser', 'colab-app', 'colab-served', 'colab-acceptance']],
    ] as const) {
      const source = readFileSync(path.join(workflows, file), 'utf8');
      if (file !== 'page-browser.yml')
        for (const input of [
          '.github/actions/install-chromium-deps/**',
          '.github/actions/apt-install/**',
          'scripts/retry-command.sh',
        ])
          expect(source, file).toContain(`      - '${input}'`);
      for (const name of names) {
        const body = source.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
        expect(
          body.match(/uses: \.\/\.github\/actions\/install-chromium-deps/g),
          name
        ).toHaveLength(1);
        expect(body.indexOf('actions/install-chromium-deps'), name).toBeLessThan(
          body.indexOf('playwright install chromium')
        );
      }
    }
    const colab = readFileSync(path.join(workflows, 'page-browser.yml'), 'utf8');
    expect(colab).toContain(
      "      - name: Install Linux dependencies for PRs\n        if: github.event_name == 'pull_request'\n        uses: ./.github/actions/install-chromium-deps\n"
    );
  });
});

describe('CI area selection', () => {
  it('attributes Digest releases to its own component while retaining full native checks', () => {
    const paths = [
      'extensions/tmt-digest/contracts/digest-v1.md',
      'extensions/tmt-digest/pricing/pricing-v2.json',
      'extensions/tmt-digest/skills/tmt-digest/SKILL.md',
    ];
    const map = parseComponentMap(
      readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
    );
    expect(isReleased(map, 'digest')).toBe(true);
    for (const file of paths) {
      expect(ownerOf(file, map)).toBe('digest');
      expect(releasedComponentsForPath(file, map).map(({ name }) => name)).toEqual(['digest']);
      expect(selectNativeScope([file], map)).toBe('full');
      expect(selectCiAreas([file], map)).toEqual({
        native: true,
      });
    }
    expect(ownerOf('extensions/tmt-digest-other/src/main.rs', map)).toBe('cli');
  });

  it('keeps all shared Go leaves in full verification', () => {
    for (const leaf of ['extstate', 'adapters/extserve', 'extobjects', 'invoke', 'clistyle']) {
      const file = `go/internal/${leaf}/doc.go`;
      expect(selectNativeScope([file]), file).toBe('full');
    }
  });
  it('runs full verification for Pages contract vectors', () => {
    const vectors = [
      'extensions/tmt-page/contracts/vectors/attachment-v1.json',
      'extensions/tmt-page/contracts/vectors/authority-v1.json',
    ];
    for (const file of vectors) {
      expect(existsSync(new URL(`../../../${file}`, import.meta.url)), file).toBe(true);
    }
    for (const row of explainCiSelection(vectors)) {
      expect(row.owner).toBe('tmt-page');
      expect(row.rule).toBe('unmapped');
      expect(row.native).toBe(true);
    }
    expect(selectNativeScope(vectors)).toBe('full');
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    expect(ci).toContain('go test -c -o "$RUNNER_TEMP/clistyle.wasm" ./internal/clistyle');
  });

  it('rejects a misspelled private-release declaration', () => {
    expect(() =>
      parseComponentMap(
        JSON.stringify({ components: { addon: { owns: ['addon'], release: 'false' } } })
      )
    ).toThrow('release must be boolean');
  });

  it('owns colab-client privately while frozen Office stays unselected', () => {
    const file = 'extensions/tmt-page/typescript/colab-client/src/object.ts';
    expect(ownerOf(file)).toBe('colab-client');
    const map = parseComponentMap(
      readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
    );
    expect(isReleased(map, 'colab-client')).toBe(false);
    expect(selectCiAreas([file])).toEqual({ native: true });
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toContain(
      'pnpm --filter @tmt/colab-client install --frozen-lockfile --ignore-scripts'
    );
    for (const command of ['check', 'test'])
      expect(workflow).toContain(`pnpm --filter @tmt/colab-client --fail-if-no-match ${command}`);
  });

  it('owns the private colab app and checks it without selecting frozen Office', () => {
    const file = 'extensions/tmt-page/typescript/app/src/renderer.ts';
    expect(ownerOf(file)).toBe('colab-app');
    const map = parseComponentMap(
      readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
    );
    expect(isReleased(map, 'colab-app')).toBe(false);
    expect(selectCiAreas([file])).toEqual({ native: false });
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toContain(
      'pnpm --filter @tmt/colab-app install --frozen-lockfile --ignore-scripts'
    );
    for (const command of ['check', 'test', 'build'])
      expect(workflow).toContain(`pnpm --filter @tmt/colab-app --fail-if-no-match ${command}`);
  });

  it('verifies the browser presentation leaf without narrowing native or activating Office', () => {
    for (const file of [
      'design/browser-ui/package.json',
      'design/browser-ui/src/static.ts',
      'design/browser-ui/src/header.tsx',
      'design/browser-ui/scripts/generate-static-css.mjs',
      'design/browser-ui/generated/static.css',
    ]) {
      expect(ownerOf(file)).toBe('browser-ui');
      expect(selectCiAreas([file])).toEqual({ native: true });
      expect(selectNativeScope([file])).toBe('full');
    }
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const quality = ci.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    const leaf = quality
      .split('      - name: Verify isolated browser presentation leaf\n')[1]
      .split('      - name:')[0];
    expect(leaf).toContain('working-directory: typescript');
    expect(leaf).toContain(
      'pnpm --filter @tmt/browser-ui install --frozen-lockfile --ignore-scripts'
    );
    for (const command of ['check', 'test'])
      expect(leaf).toContain(`pnpm --filter @tmt/browser-ui --fail-if-no-match ${command}`);
    expect(leaf).toContain('test/tooling/browser-ui-boundary.test.ts');
    expect(leaf).not.toMatch(/continue-on-error|\n\s+if:/);
    const unit = ci.split('\n  unit-tooling:\n')[1].split('\n  unit-release:\n')[0];
    const install = 'pnpm --filter @tmt/browser-ui install --frozen-lockfile --ignore-scripts';
    const admitsGuardInputs = (text: string): boolean => {
      const step = text
        .split('      - name: Install locked browser presentation guard inputs\n')[1]
        ?.split('      - name:')[0];
      const installAt = text.indexOf(install);
      const testsAt = text.indexOf('pnpm test:run');
      return (
        !!step?.includes('working-directory: typescript') &&
        step.includes(`run: ${install}`) &&
        !/continue-on-error|\n\s+if:/.test(step) &&
        installAt >= 0 &&
        testsAt > installAt
      );
    };
    expect(admitsGuardInputs(unit)).toBe(true);
    const withoutInstall = unit.replace(install, 'pnpm --filter tmt install --frozen-lockfile');
    expect(admitsGuardInputs(withoutInstall)).toBe(false);
    const installStep =
      '      - name: Install locked browser presentation guard inputs\n' +
      unit
        .split('      - name: Install locked browser presentation guard inputs\n')[1]
        .split('      - name:')[0];
    expect(admitsGuardInputs(unit.replace(installStep, '') + installStep)).toBe(false);
  });

  it('selects the add-on workflow only for shell/tool inputs without narrowing look-alikes', () => {
    expect(selectCiAreas(['extensions/tmt-remote/typescript/browser-addon/src/popup.ts'])).toEqual({
      native: false,
    });
    for (const file of [
      'extensions/tmt-remote/typescript/browser-addon-other/src/popup.ts',
      'extensions/tmt-remote/assets/pair.js',
      '.github/workflows/browser-addon.yml.orig',
    ]) {
      expect(selectCiAreas([file])).toMatchObject({ native: true });
    }
    expect(ownerOf('extensions/tmt-remote/typescript/browser-addon/src/popup.ts')).toBe(
      'browser-addon'
    );
    const workflow = readFileSync(
      new URL('../../../.github/workflows/browser-addon.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toMatch(/^on:\n  pull_request:\n    paths:/m);
    expect(workflow).toMatch(/^  workflow_dispatch:/m);
    expect(workflow).not.toContain('continue-on-error');
    const filters = [...workflow.matchAll(/^      - '([^']+)'$/gm)].map((m) => globToRegExp(m[1]));
    const selected = (file: string) => filters.some((filter) => filter.test(file));
    for (const file of [
      'extensions/tmt-remote/typescript/browser-addon/src/popup.ts',
      '.github/workflows/browser-addon.yml',
      '.github/actions/setup-tooling/action.yml',
      '.github/actions/fetch-pinned-archive/action.yml',
      '.github/actions/fetch-pinned-archive/download.sh',
      '.github/actions/fill-tool-cache/action.yml',
      '.github/actions/setup-node-toolchain/action.yml',
      'scripts/retry-command.sh',
      'typescript/package.json',
      'typescript/pnpm-workspace.yaml',
      'typescript/pnpm-lock.yaml',
    ])
      expect(selected(file), file).toBe(true);
    for (const file of [
      'rust/crates/tmt-core/src/lib.rs',
      'extensions/tmt-remote/typescript/browser-addon-other/src/popup.ts',
      '.github/workflows/browser-addon.yml.orig',
      'ARCHITECTURE.md',
    ])
      expect(selected(file), file).toBe(false);
    expect(workflow).toContain('--fail-if-no-match');
    expect(workflow).toContain('test:browser');
  });

  it('pairs the Go Remote door and builds process fixtures without Rust', () => {
    const workflow = (name: string) =>
      readFileSync(new URL(`../../../.github/workflows/${name}.yml`, import.meta.url), 'utf8');
    const pairing = workflow('remote-pairing');
    expect(pairing).not.toMatch(/cargo|rustup|rust-cache|remote-reference/);
    const ci = workflow('ci');
    const process = ci
      .split('\n  native-process-build:\n')[1]!
      .split('\n  native-process-shard-1:')[0]!;
    expect(process).not.toMatch(/cargo|rustup|rust-cache|install-ci-rust|remote-reference/);
    expect(pairing).toContain('.Action == "pass" and .Test == $row');
    const restore = process.indexOf('Restore the reviewed development source before process tests');
    expect(restore).toBeGreaterThanOrEqual(0);
    expect(process.indexOf('Pack the process-test executables')).toBeGreaterThan(restore);
    expect(pairing).toContain('--fail-if-no-match test:browser');
    expect(pairing).toContain('TestFullRefusalQueueClosesOverflowAndStopsBeforeResponseDeadline');
  });

  it('pins the Remote pairing workflow paths to owners and consumed inputs', () => {
    const map = parseComponentMap(
      readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
    );
    const workflow = readFileSync(
      new URL('../../../.github/workflows/remote-pairing.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toMatch(/^on:\n  pull_request:\n    paths:/m);
    // The smoke builds the door and drives the remote-client page, so it follows both owners.
    const owned = ['tmt-remote', 'remote-client'].flatMap(
      (name) => map.components.find((component) => component.name === name)?.owns ?? []
    );
    expect(owned).toHaveLength(10);
    const digestInputs = [
      'extensions/tmt-digest/pricing/**',
      'extensions/tmt-digest/contracts/**',
      'contracts/owner-reads-v1.json',
    ];
    // The browser spec puts this stand-in for tailscale serve in front of the door.
    const proxyInputs = ['go/test/serveproxy/**', 'go/test/fixtures/serve-proxy-fixture/**'];
    const shared = [
      'go/go.mod',
      'go/go.sum',
      '.github/workflows/remote-pairing.yml',
      '.github/actions/setup-tooling/**',
      '.github/actions/fetch-pinned-archive/**',
      '.github/actions/fill-tool-cache/**',
      '.github/actions/setup-node-toolchain/**',
      '.github/actions/install-chromium-deps/**',
      '.github/actions/apt-install/**',
      'scripts/retry-command.sh',
      'typescript/package.json',
      'typescript/pnpm-workspace.yaml',
      'typescript/pnpm-lock.yaml',
    ];
    const paths = [...workflow.matchAll(/^      - '([^']+)'$/gm)].map((m) => m[1]);
    expect(paths.sort()).toEqual(
      [...owned.map((root) => `${root}/**`), ...digestInputs, ...proxyInputs, ...shared].sort()
    );
    const filters = paths.map((glob) => globToRegExp(glob));
    const selected = (file: string) => filters.some((filter) => filter.test(file));
    for (const root of owned) {
      expect(selected(`${root}/src/lib.rs`), root).toBe(true);
      expect(selected(`${root}-other/src/lib.rs`), root).toBe(false);
    }
    for (const file of [
      'extensions/tmt-digest/pricing/pricing-v2.json',
      'extensions/tmt-digest/contracts/vectors/usage-report-v1.json',
      'contracts/owner-reads-v1.json',
    ])
      expect(selected(file), file).toBe(true);
    for (const file of [
      'extensions/tmt-digest/pricing-other/pricing-v2.json',
      'extensions/tmt-digest/contracts-other/usage-v1.md',
      'contracts/owner-reads-v1.json.orig',
    ])
      expect(selected(file), file).toBe(false);
  });

  it('selects native checks for shared design tokens without narrowing look-alikes', () => {
    const map = parseComponentMap(
      readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
    );
    for (const name of ['tokens.json', 'tokens-plugin.ts', 'package.json']) {
      const file = `design/tokens/${name}`;
      expect(explainCiSelection([file])[0].rule).toBe('design-tokens');
      expect([...releasedComponentNamesOfPath(file, map)].sort()).toEqual([
        'cli',
        'tmt-page',
        'tmt-remote',
      ]);
      expect(selectCiAreas([file])).toEqual({ native: true });
      expect(selectNativeScope([file])).toBe('full');
    }
    const lookalike = 'design/tokens-other/tokens.json';
    expect(explainCiSelection([lookalike])[0].rule).toBe('unmapped');
    expect(selectCiAreas([lookalike])).toEqual({
      native: true,
    });
  });

  it.each(['colab-header.css', 'reader-style.css', 'notice-card.css'])(
    'retains full native verification for embedded Pages %s',
    (name) => {
      const file = `extensions/tmt-page/typescript/app/src/${name}`;
      expect(explainCiSelection([file])[0].rule).toBe('colab-native-chrome');
      expect(selectCiAreas([file])).toEqual({ native: true });
      expect(selectNativeScope([file])).toBe('full');
      expect(explainCiSelection([`${file}.backup`])[0].rule).toBe('unmapped');
    }
  );

  it.each([
    'rust/Cargo.toml',
    'rust/Cargo.lock',
    'rust/rust-toolchain.toml',
    'rust/crates/tmt-core/src/room.rs',
    'rust/crates/tmt-adapters/src/api.rs',
    'rust/crates/tmt-adapters/src/setup/providers.rs',
    'rust/crates/tmt-cli/src/office_facade.rs',
    'rust/crates/tmt-cli/src/api_command.rs',
    'rust/crates/tmt-cli/src/extension_install_command.rs',
    'skills/tmt/SKILL.md',
    'typescript/package.json',
    'typescript/pnpm-lock.yaml',
    'typescript/pnpm-workspace.yaml',
    '.github/workflows/ci.yml',
    '.github/components.json',
    'typescript/scripts/ci-scope.mjs',
    'typescript/test/support/cli-process.ts',
    'typescript/test/e2e/harness.ts',
    'typescript/test/e2e/Dockerfile',
    'typescript/test/native/api.test.ts',
    'typescript/test/tooling/ci-scope.test.ts',
    'typescript/test/e2e/ops.e2e.test.ts',
    'new-owner/file.ts',
    'extensions/tmt-ops-other/file.rs',
    'typescript/apps/office/src/main.tsx',
    'contracts/office/request.json',
    'docs/office.md.orig',
    'go/scripts/archive/NATIVE-INSTALL.md',
  ])('keeps native verification without frozen Office work for %s', (file) => {
    expect(selectCiAreas([file])).toEqual({ native: true });
  });

  it.each([
    'extensions/tmt-office/rust/tmt-office/src/main.rs',
    'extensions/tmt-office/contracts/request.json',
    'extensions/tmt-office/skills/tmt-office/SKILL.md',
    'typescript/test/native/office-board.test.ts',
    'typescript/test/e2e/office-command.e2e.test.ts',
    'typescript/test/stress/office-native-installation-capacity.test.ts',
    'typescript/test/support/office-world.ts',
    'extensions/tmt-office/typescript/services/office/firestore.rules',
    'extensions/tmt-office/typescript/apps/office-other/file.ts',
    'extensions/tmt-office/rusty/file.rs',
    '.github/workflows/office-browser.yml',
    '.dockerignore',
    'typescript/scripts/verify-office-emulators.mjs',
  ])('retires Office product checks while retaining native inputs for %s', (file) => {
    expect(selectCiAreas([file])).toEqual({ native: true });
  });

  it.each([
    'ARCHITECTURE.md',
    '.agents/skills/tmt-dev/references/development.md',
    'contracts/request-response-v1.md',
    '.agents/skills/tmt-dev/SKILL.md',
    '.github/pull_request_template.md',
    'site/src/chapters/ops.mdx',
    'site/pnpm-lock.yaml',
    'site/src/blog/build.mjs',
    'site/src/posts/agent-conversations/article.html',
    '.github/workflows/site.yml',
    'extensions/tmt-remote/typescript/browser-addon/src/popup.ts',
  ])('selects nothing beyond Code quality for %s', (file) => {
    expect(selectCiAreas([file])).toEqual({ native: false });
  });

  it('selects native verification for the contract whose example a Go test loads', () => {
    expect(selectCiAreas(['contracts/extension-api.md'])).toEqual({ native: true });
  });

  it('keeps empty diffs conservative for native work without inventing Office ownership', () => {
    expect(selectCiAreas([])).toEqual({ native: true });
  });

  it('unions ownership across mixed paths and both sides of a no-renames diff', () => {
    expect(
      selectCiAreas(['extensions/tmt-office/typescript/apps/office/removed.ts', 'rust/new.rs'])
    ).toEqual({ native: true });
    expect(selectCiAreas(['ARCHITECTURE.md', 'typescript/package.json'])).toEqual({
      native: true,
    });
  });
});

describe('component map', () => {
  const repository = fileURLToPath(new URL('../../../', import.meta.url));
  const mapText = readFileSync(path.join(repository, '.github/components.json'), 'utf8');
  const map = parseComponentMap(mapText);
  const tracked = (): string[] =>
    runPackedCommand('git', ['ls-files', '-z'], { cwd: repository, env: process.env })
      .split('\0')
      .filter(Boolean);
  const invalid = (change: (value: Record<string, any>) => void) => {
    const value = JSON.parse(mapText);
    change(value);
    return () => parseComponentMap(JSON.stringify(value));
  };

  it('attributes the Go Pages packager instead of a Cargo generator', () => {
    const component = map.components.find((c) => c.name === 'tmt-page')!;
    expect(component.generatedInputs).toEqual([]);
    expect(component.go?.files).toContain('go/scripts/build-colab.sh');
    expect(component.go?.commands).toEqual(['./cmd/tmt-page']);
  });

  it.each(['reversed', 'variable', 'generator', 'includeSite', 'third'])(
    'rejects %s generated-input drift in a historical two-generator map',
    (drift) => {
      expect(
        invalid((value) => {
          const entries = (value.components['tmt-page'].generatedInputs = [
            {
              includeSite: 'go/internal/adapters/pages/serve/assets.go',
              expression: 'concat!(env!("OUT_DIR"), "/colab_assets.rs")',
              generator: 'extensions/tmt-page/rust/tmt-colab/build/assets.rs',
              generatorBlob: '8a934c2344d9d0be29bee61d4a054213c2c8b109',
              buildScript: 'extensions/tmt-page/rust/tmt-colab/build.rs',
              variable: 'TMT_COLAB_APP_DIR',
              inputDirectory: 'extensions/tmt-page/typescript/app/dist',
              packageRoot: 'extensions/tmt-page/typescript/app',
              releaseScript: 'scripts/build-native-artifact.sh',
              reason:
                'The canonical release script builds the app and pins this directory before Cargo generates immutable asset snapshots.',
            },
          ] as Record<string, string>[]);
          entries.push({
            ...entries[0],
            variable: 'TMT_COLAB_HOSTING_DIR',
            generator: 'extensions/tmt-page/rust/tmt-colab/build/hosting.rs',
            includeSite: 'extensions/tmt-page/rust/tmt-colab/src/hosting.rs',
          });
          if (drift === 'reversed') entries.reverse();
          else if (drift === 'third')
            entries.push({
              ...entries[1],
              variable: 'TMT_COLAB_Z_DIR',
              generator: 'extensions/extra/build.rs',
              includeSite: 'extensions/extra/src.rs',
            });
          else entries[1][drift] = entries[0][drift];
        })
      ).toThrow('permits at most two canonical generators in ascending variable order');
    }
  );

  it('every workflow Node version-file input names a tracked repository file', () => {
    const files = tracked();
    for (const workflow of files.filter((file) =>
      /^\.github\/workflows\/[^/]+\.ya?ml$/.test(file)
    )) {
      const text = readFileSync(path.join(repository, workflow), 'utf8');
      for (const match of text.matchAll(/^\s*node-version-file:\s*([^\n]+)$/gm)) {
        const versionFile = match[1].trim().replace(/^['"]|['"]$/g, '');
        expect(files, `${workflow}: node-version-file ${versionFile} is not tracked`).toContain(
          versionFile
        );
      }
    }
  });

  it('says which components are released: all but the ones that declare release: false', () => {
    expect(isReleased(map, 'cli')).toBe(true);
    expect(isReleased(map, 'ops')).toBe(true);
    expect(() => isReleased(map, 'squad')).toThrow('Unknown component squad.');
    // Office is parked, as the private browser add-on is.
    expect(() => isReleased(map, 'office')).toThrow('Unknown component office.');
    expect(isReleased(map, 'browser-addon')).toBe(false);
    const parked = parseComponentMap(
      JSON.stringify({ components: { office: { owns: ['office'], release: false } } })
    );
    expect(isReleased(parked, 'office')).toBe(false);
    expect(() => isReleased(map, 'nothing')).toThrow('Unknown component nothing.');
  });

  it.each([
    ['rust/crates/tmt-cli-style', ['cli']],
    ['rust/crates/tmt-cli-style/src/lib.rs', ['cli']],
    ['rust/crates/tmt-invoke/src/lib.rs', ['cli']],
    ['rust/crates/tmt-tui/src/lib.rs', ['cli']],
    ['rust/crates/tmt-tui-other/src/lib.rs', ['cli']],
    ['extensions/tmt-ops/rust/src/lib.rs', ['ops']],
    ['extensions/tmt-ops-other/rust/src/lib.rs', ['cli']],
    ['extensions/tmt-office/src/lib.rs', ['cli']],
    ['extensions/tmt-page/rust/src/lib.rs', ['tmt-page']],
    ['go/test/fixtures/recording-cli-fixture/main.go', ['cli']],
    ['typescript/test/native/ops.test.ts', ['cli']],
  ])('finds released root membership independently of CI ownership for %s', (file, names) => {
    expect(releasedComponentsForPath(file, map).map((component) => component.name)).toEqual(names);
    expect(releasedComponentsForPath(file).map((component) => component.name)).toEqual(names);
  });

  it('matches globs by whole path, with ** across directories and newlines', () => {
    expect(globToRegExp('rust/**').test('rust/crates/tmt-core/src/lib.rs')).toBe(true);
    expect(globToRegExp('rust/**').test('rustic/lib.rs')).toBe(false);
    expect(globToRegExp('apps/office/**').test('apps/office/name with\nnewline.ts')).toBe(true);
    expect(globToRegExp('docs/*.md').test('docs/guide.md')).toBe(true);
    expect(globToRegExp('docs/*.md').test('docs/nested/guide.md')).toBe(false);
    expect(globToRegExp('docs/*.md').test('docs/guide.mdx')).toBe(false);
    expect(globToRegExp('a?c').test('abc')).toBe(true);
    expect(globToRegExp('a?c').test('a/c')).toBe(false);
    expect(globToRegExp('a.b+c').test('aXb+c')).toBe(false);
  });

  it('rejects a malformed map instead of selecting the wrong work', () => {
    expect(invalid((value) => (value.rules[0].consumers = ['native', 'browser']))).toThrow(
      'unknown consumer'
    );
    expect(invalid((value) => (value.rules[1].id = value.rules[0].id))).toThrow('repeated');
    expect(invalid((value) => (value.queueRules[0].tests = ['colab']))).toThrow('unknown tests');
    expect(invalid((value) => (value.queueRules[1].id = value.queueRules[0].id))).toThrow(
      'repeated'
    );
    expect(invalid((value) => (value.rules[0].paths = []))).toThrow('non-empty list');
    expect(invalid((value) => delete value.rules[0].why)).toThrow('needs a reason');
    expect(invalid((value) => (value.components = {}))).toThrow('no components');
    expect(invalid((value) => (value.components.cli.owns = 'rust'))).toThrow('non-empty list');
  });

  it('resolves one owner per path: a selectedBy glob wins, look-alike prefixes do not match', () => {
    const owner = (file: string) => ownerOf(file, map);
    expect(owner('rust/crates/tmt-core/src/lib.rs')).toBe('cli');
    expect(owner('typescript/test/native/api.test.ts')).toBe('cli');
    expect(owner('extensions/tmt-office/rust/tmt-office/src/main.rs')).toBe('cli');
    expect(owner('extensions/tmt-ops/rust/tmt-ops/src/main.rs')).toBe('ops');
    expect(owner('typescript/test/native/office-board.test.ts')).toBe('cli');
    expect(owner('typescript/test/e2e/ops.e2e.test.ts')).toBe('ops');
    expect(owner('typescript/test/e2e/ops-reminder.e2e.test.ts')).toBe('ops');
    expect(owner('extensions/tmt-ops-other/file.rs')).toBe('cli');
    expect(owner('extensions/tmt-officer/file.rs')).toBe('cli');
  });

  it('explains every changed path with its owner, rule and consumers', () => {
    const rows = explainCiSelection(
      ['ARCHITECTURE.md', 'extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'new-owner/file.ts'],
      map
    );
    expect(rows.map(({ path: file, owner, rule }) => [file, owner, rule])).toEqual([
      ['ARCHITECTURE.md', 'cli', 'prose'],
      ['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'ops', 'native-source'],
      ['new-owner/file.ts', 'cli', 'unmapped'],
    ]);
    expect(rows[0]).toMatchObject({ native: false });
    expect(rows[2]).toMatchObject({ native: true });
  });

  it('renders the evidence table with the map digest, and bounds a large diff', () => {
    const rows = explainCiSelection(['ARCHITECTURE.md', 'skills/tmt/SKILL.md'], map);
    const text = renderSelectionEvidence({
      base: 'a'.repeat(40),
      head: 'b'.repeat(40),
      rows,
      areas: selectCiAreas(['ARCHITECTURE.md', 'skills/tmt/SKILL.md'], map),
      digest: map.digest,
    });
    expect(text).toContain('Diff `aaaaaaaaaaaa...bbbbbbbbbbbb`, 2 changed path(s)');
    expect(text).toContain(`sha256:${map.digest}`);
    expect(text).toContain('Selected: native=true.');
    expect(text).toContain('| `ARCHITECTURE.md` | cli | prose | nothing |');
    expect(text).toContain('| `skills/tmt/SKILL.md` | cli | native-source | native |');
    const many = explainCiSelection(
      Array.from({ length: 130 }, (_, index) => `.agents/file-${index}.md`),
      map
    );
    const bounded = renderSelectionEvidence({
      base: 'a'.repeat(40),
      head: 'b'.repeat(40),
      rows: many,
      areas: { native: false },
      digest: map.digest,
    });
    expect(bounded.match(/^\| `\.agents\//gm)).toHaveLength(100);
    expect(bounded).toContain('30 more path(s) not listed: prose 30.');
  });

  it.each([
    [['extensions/tmt-ops/rust/tmt-ops/src/main.rs'], 'ops'],
    [['extensions/tmt-ops/skills/tmt-ops/SKILL.md', 'ARCHITECTURE.md'], 'ops'],
    [['typescript/test/e2e/ops.e2e.test.ts', 'typescript/test/native/ops.test.ts'], 'ops'],
    [['typescript/test/e2e/ops-reminder.e2e.test.ts'], 'ops'],
    [['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'rust/Cargo.lock'], 'full'],
    [
      ['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'rust/crates/tmt-cli-style/src/lib.rs'],
      'full',
    ],
    [['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'design/cli-style.md'], 'full'],
    [['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'typescript/test/native/api.test.ts'], 'full'],
    [['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'new-owner/file.ts'], 'full'],
    [['extensions/tmt-ops-other/file.rs'], 'full'],
    [['rust/crates/tmt-core/src/lib.rs'], 'full'],
    [['rust/crates/tmt-cli-style/src/lib.rs'], 'full'],
    [['rust/crates/tmt-invoke/src/lib.rs'], 'full'],
    [['extensions/tmt-office/rust/tmt-office/src/main.rs'], 'full'],
    [['ARCHITECTURE.md', '.agents/skills/tmt-dev/references/development.md'], 'none'],
    [['extensions/tmt-office/typescript/apps/office/src/main.tsx'], 'full'],
    [[], 'full'],
  ] as const)('selects the native scope for %j: %s', (paths, scope) => {
    expect(selectNativeScope([...paths], map)).toBe(scope);
  });

  it('names the checks a scoped component runs and none for the other scopes', () => {
    expect(scopedChecks('ops', map)).toEqual({
      nativeTests: [
        'ops.test.ts',
        'extension-install.test.ts',
        'extension-upgrade-proof.test.ts',
        'native-installation.test.ts',
        'uninstall.test.ts',
      ],
      e2eFiles: [
        'ops.e2e.test.ts',
        'ops-chat.e2e.test.ts',
        'ops-reminder.e2e.test.ts',
        'claude-channel.e2e.test.ts',
      ],
      unitTests: true,
    });
    const none = { nativeTests: [], e2eFiles: [], unitTests: false };
    expect(scopedChecks('full', map)).toEqual(none);
    expect(scopedChecks('none', map)).toEqual(none);
    expect(scopedChecks('office', map)).toEqual(none);
  });

  it('rejects scoped checks that are not plain file names', () => {
    for (const bad of ['../ops.test.ts', 'a b.test.ts', 'ops.test.ts;rm', '$HOME']) {
      expect(invalid((value) => (value.components.ops.scopedChecks.nativeTests = [bad]))).toThrow(
        'plain file names'
      );
    }
    expect(invalid((value) => (value.components.ops.scopedChecks.nativeTests = []))).toThrow(
      'non-empty list'
    );
    expect(invalid((value) => delete value.components.ops.scopedChecks.nativeTests)).toThrow(
      'non-empty list'
    );
    expect(invalid((value) => delete value.components.ops.scopedChecks.e2eFiles)).toThrow(
      'list of plain file names'
    );
    expect(invalid((value) => (value.components.ops.scopedChecks.e2eFiles = ['']))).toThrow(
      'plain file names'
    );
    // Skipping Unit tests is never inferred: a missing or non-boolean value rejects the map.
    expect(invalid((value) => delete value.components.ops.scopedChecks.unitTests)).toThrow(
      'components.ops.scopedChecks.unitTests must be true or false.'
    );
    for (const bad of ['false', 0, null, []])
      expect(invalid((value) => (value.components.ops.scopedChecks.unitTests = bad))).toThrow(
        'must be true or false'
      );
  });

  it('keeps the runtime builds and Unit tests for a scoped component that declares unitTests', () => {
    const value = JSON.parse(mapText);
    value.components.ops.scopedChecks.unitTests = false;
    const withoutUnit = parseComponentMap(JSON.stringify(value));
    const run = {
      nativeProcess: 'success',
      unitTests: 'success',
      e2eShard1: 'success',
      e2eShard2: 'skipped',
      e2eShard3: 'skipped',
      runtimeBuild: 'success',
      packedInstall: 'skipped',
      macosRuntimeBuild: 'skipped',
      macosPackedInstall: 'skipped',
    };
    expect(nativeGatePasses('ops', run, 'true', map)).toBe(true);
    for (const job of ['unitTests', 'runtimeBuild'])
      expect(nativeGatePasses('ops', { ...run, [job]: 'skipped' }, 'true', map), job).toBe(false);
    // A scope without Unit tests must skip both jobs.
    expect(nativeGatePasses('ops', run, 'true', withoutUnit)).toBe(false);
  });

  it('keeps full scope for a path no rule maps, even inside a scoped component', () => {
    const value = JSON.parse(mapText);
    value.components['tmt-page'].scopedChecks = {
      nativeTests: ['extension-install.test.ts'],
      e2eFiles: [],
      unitTests: true,
    };
    const colab = parseComponentMap(JSON.stringify(value));
    const rust = 'go/cmd/tmt-page/main.go';
    expect(explainCiSelection([rust], colab)[0].rule).toBe('native-source');
    expect(selectNativeScope([rust], colab)).toBe('tmt-page');
    for (const unmapped of [
      'extensions/tmt-page/skills/tmt-page/SKILL.md',
      'extensions/tmt-page/contracts/vectors/authority-v1.json',
    ]) {
      expect(explainCiSelection([unmapped], colab)[0], unmapped).toMatchObject({
        owner: 'tmt-page',
        rule: 'unmapped',
        native: true,
      });
      expect(selectNativeScope([unmapped], colab), unmapped).toBe('full');
      expect(selectNativeScope([rust, unmapped], colab), unmapped).toBe('full');
    }
    // Every Ops path is mapped, so Ops keeps its scope.
    for (const row of explainCiSelection(
      tracked().filter((file) => ownerOf(file, map) === 'ops'),
      map
    ))
      expect(row.rule, row.path).not.toBe('unmapped');
  });

  it('rejects skipping Unit tests for a scoped component whose sources tooling tests read', () => {
    const qualityCommand = qualityTests('none');
    const tooling = tracked().filter(
      (file) =>
        /^typescript\/test\/tooling\/[^/]+\.ts$/.test(file) &&
        !qualityCommand.includes(file.replace('typescript/', ''))
    );
    const readers = (component: { readonly owns: readonly string[] }) =>
      tooling.filter((file) => {
        const text = readFileSync(path.join(repository, file), 'utf8');
        return component.owns.some((root) => text.includes(`${root}/`));
      });
    const skipping = (checked: ReturnType<typeof parseComponentMap>) =>
      checked.components.filter(
        (component) => component.scopedChecks && !component.scopedChecks.unitTests
      );
    for (const component of skipping(map)) expect(readers(component), component.name).toEqual([]);
    // A Pages scope that skipped Unit tests would skip the tooling tests that read Pages.
    const value = JSON.parse(mapText);
    value.components['tmt-page'].scopedChecks = {
      nativeTests: ['extension-install.test.ts'],
      e2eFiles: [],
      unitTests: false,
    };
    const colab = skipping(parseComponentMap(JSON.stringify(value))).find(
      (component) => component.name === 'tmt-page'
    )!;
    expect(readers(colab).length).toBeGreaterThan(0);
  });

  it('admits a scoped component that names no E2E files, so neither Docker shard runs', () => {
    const value = JSON.parse(mapText);
    value.components.ops.scopedChecks.e2eFiles = [];
    const noE2e = parseComponentMap(JSON.stringify(value));
    expect(scopedChecks('ops', noE2e).e2eFiles).toEqual([]);
    const skipped = { e2eShard1: 'skipped', e2eShard2: 'skipped', e2eShard3: 'skipped' };
    expect(e2eGatePasses('ops', skipped, noE2e)).toBe(true);
    expect(e2eGatePasses('ops', { ...skipped, e2eShard1: 'success' }, noE2e)).toBe(false);
    // Ops itself still names its files, so its first shard must run.
    expect(e2eGatePasses('ops', skipped, map)).toBe(false);
    expect(e2eGatePasses('ops', { ...skipped, e2eShard1: 'success' }, map)).toBe(true);
  });

  it('lists every test that runs the Ops binary or reads Ops, so the scoped run cannot miss one', () => {
    const files = tracked();
    const checks = scopedChecks('ops', map);
    for (const file of checks.nativeTests) {
      expect(files, file).toContain(`typescript/test/native/${file}`);
    }
    for (const file of checks.e2eFiles) {
      expect(files, file).toContain(`typescript/test/e2e/${file}`);
    }
    // Tests that name Ops without exercising its executable or sources.
    const namesOnly: Record<string, string> = {
      'typescript/test/e2e/check-routing.e2e.test.ts':
        'host-driver protocol ops operation names, no Ops executable or source',
      'typescript/test/e2e/driver-consent.e2e.test.ts':
        'host-driver protocol ops operation names, no Ops executable or source',
      'typescript/test/e2e/hand-resume.e2e.test.ts':
        'host-driver protocol ops operation names, no Ops executable or source',
      'typescript/test/native/api.test.ts':
        'a synthetic owned skill named tmt-ops; no Ops executable or source',
      'typescript/test/native/office-freeze.test.ts':
        'the remaining installable catalog name after Office removal, without Ops execution or sources',
      'typescript/test/native/setup-guided.test.ts': 'the install hint text',
    };
    const mention = /\bops\b|tmt-ops/i;
    const undeclared = files.filter(
      (file) =>
        /^typescript\/test\/(native\/[^/]+\.test\.ts|e2e\/[^/]+\.e2e\.test\.ts)$/.test(file) &&
        mention.test(readFileSync(path.join(repository, file), 'utf8')) &&
        !checks.nativeTests.includes(path.basename(file)) &&
        !checks.e2eFiles.includes(path.basename(file)) &&
        !(file in namesOnly)
    );
    expect(
      undeclared,
      'these tests mention Ops: add them to scopedChecks or to the names-only list'
    ).toEqual([]);
  });

  it('requires the tooling tests that read Ops sources even without Unit tests', () => {
    const files = tracked().filter((file) =>
      /^typescript\/test\/(tooling|support)\/[^/]+\.ts$/.test(file)
    );
    // Ops selects Unit today. Even if it stops doing so, these readers must still run.
    const alwaysRun = [
      'typescript/test/tooling/markdown-links.test.ts',
      'typescript/test/tooling/ci-scope.test.ts',
      'typescript/test/tooling/component-skills.test.ts',
      'typescript/test/tooling/release-cut.test.ts',
      'typescript/test/tooling/release-cut-live.test.ts',
      'typescript/test/tooling/release-rehearsal.test.ts',
      'typescript/test/tooling/release-version-injection.test.ts',
      'typescript/test/tooling/release-workflow.test.ts',
    ];
    const fallback = qualityTests('ops', { SCOPED_UNIT: 'false' });
    for (const file of alwaysRun)
      expect(fallback, file).toContain(file.slice('typescript/'.length));
    const readers = files.filter(
      (file) =>
        !alwaysRun.includes(file) &&
        /extensions\/tmt-ops|rust\/target\/debug\/tmt-ops/.test(
          readFileSync(path.join(repository, file), 'utf8')
        )
    );
    // support/native-artifact.ts packages the built Ops binary for the native tests
    // (not run by Unit tests); it is not a tooling test.
    expect(readers.filter((file) => file.startsWith('typescript/test/tooling/'))).toEqual([]);
  });

  it('every rule and selectedBy glob still matches a tracked file', () => {
    const files = tracked();
    expect(files.length).toBeGreaterThan(100);
    const globs = [
      ...map.rules.flatMap((rule) => rule.globs.map((glob) => [`rule ${rule.id}`, glob])),
      ...map.components.flatMap((component) =>
        component.selectedBy.map(({ glob }) => [`component ${component.name}`, glob])
      ),
    ];
    for (const [owner, glob] of globs) {
      const pattern = globToRegExp(glob);
      expect(
        files.some((file) => pattern.test(file)),
        `${owner}: ${glob} matches no tracked file`
      ).toBe(true);
    }
    for (const component of map.components) {
      if (isComponentRetired(component.name)) continue;
      for (const root of [...component.owns, ...component.excludes]) {
        expect(
          root === '.' || files.some((file) => file === root || file.startsWith(`${root}/`)),
          `${component.name}: root ${root} has no tracked file`
        ).toBe(true);
      }
    }
    for (const file of files) expect(ownerOf(file, map), file).not.toBe('unowned');
  });

  // A blog story is published text: no test or build reads a repository file because a story
  // names it. An entry here would be a tooling path, which turns a story PR into a full run (#8804).
  const proseReaders = (files: string[], inert: string[], read: (file: string) => string) => {
    const readers: string[] = [];
    for (const file of files) {
      if (file.startsWith('site/src/posts/')) continue;
      const references = new Set(read(file).match(/[A-Za-z0-9_./-]+\.md\b/g) ?? []);
      for (const reference of references) {
        if (
          inert.some(
            (prose) =>
              reference === prose ||
              (prose.includes('/')
                ? reference.endsWith(`/${prose}`)
                : /^(\.\.?\/)+/.test(reference) && reference.replace(/^(\.\.?\/)+/, '') === prose)
          )
        ) {
          readers.push(`${file} -> ${reference}`);
        }
      }
    }
    return readers;
  };

  it('lets a story name a guide, and keeps the rest of site/ guarded', () => {
    const files = [
      'site/src/posts/a-story/article.html',
      'site/src/posts/a-story/ja/meta.json',
      'site/src/blog/post.js',
      'site/src/posts.mjs',
    ];
    expect(proseReaders(files, ['AGENTS.md'], () => 'see AGENTS.md')).toEqual([
      'site/src/blog/post.js -> AGENTS.md',
      'site/src/posts.mjs -> AGENTS.md',
    ]);
  });

  it('selects no native, Go, E2E or Pages job for a story alone', () => {
    const story = ['article.html', 'meta.json', 'approval.json'].map(
      (name) => `site/src/posts/a-story/${name}`
    );
    expect(selectNativeScope(story, map)).toBe('none');
    expect(selectCiAreas(story, map)).toEqual({ native: false });
    expect(selectDockerE2e(story, map)).toBe(false);
    expect(selectNativeNotices(story)).toBe(false);
    expect(selectWireContracts(story)).toBe(false);
    expect(selectBrowserUi(story)).toBe(false);
    for (const colab of [
      selectColabHarness(story, map),
      selectColabApp(story, map),
      selectColabServed(story),
      selectColabAcceptance(story, map),
      selectColabChrome(story, map),
      selectColabPowerCut(story),
      selectColabContainer(story),
    ])
      expect(colab).toBe(false);
  });

  it('keeps prose inert only while no test or build input reads it', () => {
    const files = tracked();
    const inert = explainCiSelection(files, map)
      .filter((row) => row.rule === 'prose')
      .map((row) => row.path);
    expect(inert).toContain('ARCHITECTURE.md');
    // Files that name inert prose without reading it in a job that inert paths would skip:
    // formatter file lists run in Code quality on every change, and the rest only mention
    // a name.
    const mentions: Record<string, string> = {
      'typescript/scripts/format-workspace.mjs':
        'formatter file lists, run by Code quality on every change',
      'typescript/test/tooling/format-workspace.test.ts':
        'selection path fixtures only; never reads prose contents',
      'typescript/test/tooling/ci-scope.test.ts': 'path fixtures for the selector tests',
      'typescript/test/tooling/release-rehearsal.test.ts':
        'path fixtures for the selection tests; never reads prose contents',
      'typescript/test/fixtures/release-cut-history.json':
        'immutable historical path/map data; cut tests compare strings without reading the named prose',
      'scripts/dev-disk-check.sh':
        'names .agents/skills/tmt-dev/references/development.md in a message',
      'typescript/scripts/host-tmux-guard.mjs':
        'names AGENTS.md in a refusal message; never reads it',
      'typescript/test/tooling/guide-budget.test.ts':
        'counts .agents/skills/tmt-dev/references/development.md and ARCHITECTURE.md lines; Code quality runs it on every change',
      'typescript/scripts/guide-budgets.json':
        'guide-budget limits, enforced by Code quality on every change',
      'typescript/scripts/infra-tick-summary.mjs':
        'manual Infra report reads guide sizes; CI tests inject contents and never run the live report',
      'typescript/test/tooling/infra-tick-summary.test.ts':
        'injected guide-name fixtures only; never reads the named prose contents',
      'typescript/test/tooling/markdown-links.test.ts':
        'reads inert tracked Markdown link destinations; Code quality runs it on every change',
      'typescript/test/fixtures/previous-repository-links.json':
        'per-file old-organization link counts for tracked prose; Code quality runs its test on every change',
      'typescript/test/tooling/release-workflow.test.ts':
        'reads the install command and allowed hosts of the repository README; Code quality runs it on every change',
      'typescript/test/tooling/pr-agent-check.test.ts':
        'reads the preset table of native-release.md; Code quality runs it on every change',
      '.github/components.json': 'the map names the prose in its own rules',
      '.github/repository-layout.json':
        'top-level names only; the layout guard never reads listed prose',
      'rust/crates/tmt-adapters/src/skill_installation/owned_tests.rs':
        'a fixture file name, not the repository README',
      'go/internal/adapters/profile/providers.go':
        'names the instruction file inside a Codex profile; never reads repository prose',
      'go/internal/adapters/drivers/codex/evaluate_proof_test.go':
        'writes an instruction file into a private Codex home; never reads repository prose',
      'site/src/chapters/dev-extension.mdx': 'the handbook site links to the contract on GitHub',
      'site/src/posts/we-merged-84-percent-more-pull-requests/article.html':
        'the story tells readers about AGENTS.md and ARCHITECTURE.md; never reads them',
      'typescript/scripts/bundled-license-clarification.mjs':
        'names the README.md of the npm package fastdom@1.0.12 as its licence source; never reads repository prose',
    };
    const layout = JSON.parse(
      readFileSync(path.join(repository, '.github/repository-layout.json'), 'utf8')
    ) as { languageExceptions: Record<string, string> };
    // The handbook site links to the contract on GitHub in each listed translation too.
    const translatedDevExtensionMentions = new Set(
      Object.keys(layout.languageExceptions).map((directory) => `${directory}/dev-extension.mdx`)
    );
    // Only files that contain ".md" at all can name prose.
    const candidates = runPackedCommand('git', ['grep', '-l', '-z', '-I', '-F', '.md', '--', '.'], {
      cwd: repository,
      env: process.env,
    })
      .split('\0')
      .filter(
        (file: string) =>
          file &&
          !file.endsWith('.md') &&
          !(file in mentions) &&
          !translatedDevExtensionMentions.has(file)
      );
    expect(candidates.length).toBeGreaterThan(20);
    const readers = proseReaders(candidates, inert, (file) =>
      readFileSync(path.join(repository, file), 'utf8')
    );
    expect(readers, 'these files read or name inert prose; map the prose to its consumer').toEqual(
      []
    );
  });
});

describe('developer tooling scope', () => {
  const repository = fileURLToPath(new URL('../../../', import.meta.url));
  const map = componentMap();
  const tracked = (): string[] =>
    runPackedCommand('git', ['ls-files', '-z'], { cwd: repository, env: process.env })
      .split('\0')
      .filter(Boolean);
  const toolingPaths = () =>
    tracked().filter((file) => explainCiSelection([file], map)[0]?.tooling);

  it('runs the tooling tests and nothing else, and fails closed beside other paths', () => {
    const files = toolingPaths();
    expect(files).toEqual(
      expect.arrayContaining([
        'scripts/browser-slot.py',
        'scripts/dev-worktree-remove.sh',
        'scripts/hosted-test.sh',
        'scripts/qa/qa.py',
        'scripts/qa/cases/QA-102-upgrade-under-an-open-terminal.json',
        'typescript/test/tooling/dev-worktree-remove.test.ts',
        'typescript/test/tooling/host-health.test.ts',
      ])
    );
    for (const file of files) {
      expect(selectNativeScope([file, 'ARCHITECTURE.md'], map), file).toBe('tooling');
      expect(selectCiAreas([file], map), file).toEqual({ native: false });
      expect(selectsColabFull(file), file).toBe(false);
    }
    const script = 'scripts/browser-slot.py';
    expect(scopedChecks('tooling', map)).toEqual({
      nativeTests: [],
      e2eFiles: [],
      unitTests: true,
    });
    for (const other of [
      'go/internal/cli/root.go',
      'typescript/test/e2e/ops.e2e.test.ts.new',
      'typescript/scripts/ci-scope.mjs',
      'scripts/retry-command.sh',
      `${script}.bak`,
      'scripts/new-tool.sh',
    ]) {
      expect(selectNativeScope([script, other], map), other).toBe('full');
    }
    expect(selectNativeScope([script, 'typescript/test/native/ops.test.ts'], map)).toBe('ops');
  });

  it('passes the gates only when the tooling tests ran and every other native job skipped', () => {
    const results = {
      nativeProcess: 'success',
      unitTests: 'success',
      e2eShard1: 'skipped',
      e2eShard2: 'skipped',
      e2eShard3: 'skipped',
      runtimeBuild: 'success',
      packedInstall: 'skipped',
      macosRuntimeBuild: 'skipped',
      macosPackedInstall: 'skipped',
    };
    expect(nativeGatePasses('tooling', results, 'false', map, 'false')).toBe(true);
    expect(e2eGatePasses('tooling', results, map, 'false')).toBe(true);
    expect(processGatePasses('tooling', ['skipped', 'skipped', 'skipped', 'skipped'], map)).toBe(
      true
    );
    for (const job of ['unitTests', 'runtimeBuild'] as const) {
      const skipped = { ...results, [job]: 'skipped' };
      expect(nativeGatePasses('tooling', skipped, 'false', map, 'false'), job).toBe(false);
    }
  });

  // What makes the narrow scope safe: no job it drops reads one of these paths. A new mention
  // from product, native, E2E, Pages browser or workflow code fails here.
  it('keeps every tooling path unread outside the jobs its scope runs', () => {
    const files = toolingPaths();
    const mentions: Record<string, string> = {
      '.github/components.json': 'the map names the paths in its own rule',
      'typescript/scripts/infra-tick-summary.mjs':
        'manual Infra report; its tests run with the tooling tests and no job runs it',
      'typescript/scripts/infra-tick-summary.d.mts': 'types of the same manual report',
      'typescript/test/fixtures/previous-repository-links.json':
        'per-file link counts; Code quality runs its test on every change',
      'typescript/test/fixtures/release-cut-history.json':
        'immutable historical path data; cut tests compare strings',
      '.gitignore': 'names the folder of the QA cases to ignore their bytecode',
      '.github/workflows/ci.yml': 'Code quality compiles the fake agent of the QA cases',
    };
    const qaReaders = ['.gitignore', '.github/workflows/ci.yml'];
    // The QA cases are one folder with generic file names, so a reader has to name the folder.
    const names = new Set(
      files.map((file) =>
        file.startsWith('scripts/qa/') ? 'scripts/qa' : path.posix.basename(file)
      )
    );
    const readers: string[] = [];
    for (const name of names) {
      const found = runPackedCommand('git', ['grep', '-l', '-z', '-I', '-F', name, '--', '.'], {
        cwd: repository,
        env: process.env,
      }).split('\0');
      for (const reader of found) {
        if (
          reader &&
          !files.includes(reader) &&
          !reader.endsWith('.md') &&
          !reader.startsWith('typescript/test/tooling/') &&
          !(reader in mentions && (name === 'scripts/qa' || !qaReaders.includes(reader)))
        ) {
          readers.push(`${reader} -> ${name}`);
        }
      }
    }
    expect(readers, 'these files read or name a tooling-only path').toEqual([]);
  });

  it('keeps the Go guard that walks the script directories on a tooling-only change', () => {
    const ci = readFileSync(path.join(repository, '.github/workflows/ci.yml'), 'utf8');
    const job = ci.split('\n  unit-release:\n')[1].split(/\n {2}[a-z0-9-]+:\n|\n {2}#/)[0];
    expect(job).toMatch(
      /if: needs\.changes\.outputs\.native_scope == 'tooling'\n\s+working-directory: go\n\s+run: env -u TMUX -u TMUX_PANE go test -tags nativecompat -count=1 \.\/internal\/archtest/
    );
    expect(ci).toContain('tooling:false) checks=skipped; tests=skipped ;;');
  });
});

describe('Pages browser-only native scope', () => {
  const app = 'extensions/tmt-page/typescript/app/';

  it.each([
    'src/style.css',
    'src/reader.ts',
    'test/reader-editor-browser.tsx',
    'e2e/reader-editor.spec.ts',
  ])('retains the browser consumer without full native work for %s', (relative) => {
    const file = app + relative;
    expect(selectNativeScope([file])).toBe('none');
    expect(selectColabApp([file])).toBe(true);
    expect(selectNativeScope(['README.md', file])).toBe('none');
  });

  it('keeps the generator checked by unconditional app quality/build commands', () => {
    const file = 'extensions/tmt-page/scripts/generate-renderer-style.mjs';
    expect(selectNativeScope([file])).toBe('none');
    const scripts = JSON.parse(
      readFileSync(new URL('../../../' + app + 'package.json', import.meta.url), 'utf8')
    ).scripts;
    for (const command of ['check', 'build'])
      expect(scripts[command]).toContain('generate-renderer-style.mjs --check');
  });

  it.each([
    'src/colab-header.css',
    'src/reader-style.css',
    'src/notice-card.css',
    'src/app-build.ts',
    'src/main.tsx',
    'src/reader-main.tsx',
    'src/new.config.ts',
    'public/renderer.html',
    'index.html',
    'package.json',
    'vite.config.ts',
  ])('keeps native/build/entry/config input %s full', (relative) => {
    expect(selectNativeScope([app + relative])).toBe('full');
  });

  it.each([
    'rust/crates/tmt-core/src/lib.rs',
    'go/internal/adapters/pages/serve/assets.go',
    'extensions/tmt-page/skills/tmt-page/SKILL.md',
    'extensions/tmt-page/guides/editing.md',
    'extensions/tmt-page/contracts/vectors/authority-v1.json',
    'extensions/tmt-page/typescript/colab-client/src/link.ts',
    'extensions/tmt-remote/typescript/remote-client/test/vectors.json',
    'typescript/scripts/ci-scope.mjs',
    'typescript/test/e2e/mock-claude-channel.mjs',
    '.github/workflows/ci.yml',
    'extensions/tmt-page/typescript/app-other/src/reader.ts',
    'extensions/tmt-page/typescript/app/src-other/reader.ts',
    'extensions/tmt-page/typescript/app/src/new.input',
    'extensions/tmt-page/scripts/generate-renderer-style.mjs.backup',
    'unknown/new-input',
  ])('retains full native coverage for %s, alone or mixed with browser input', (file) => {
    expect(selectNativeScope([file])).toBe('full');
    expect(selectNativeScope([app + 'src/style.css', file])).toBe('full');
  });

  it('keeps tracked native served inputs in their declared scope', () => {
    const root = fileURLToPath(new URL('../../../', import.meta.url));
    const inventory: string = runPackedCommand('git', ['ls-files', '-z'], {
      cwd: root,
      env: process.env,
    });
    const files = inventory
      .split('\0')
      .filter((file) => file && selectColabServed([file], () => false));
    expect(files).toContain(app + 'e2e/served.spec.ts');
    const browserOnly = new Set([
      app + 'src/reader-link.ts',
      app + 'src/reader.ts',
      app + 'e2e/served.spec.ts',
    ]);
    for (const file of files)
      expect(selectNativeScope([file]), file).toBe(browserOnly.has(file) ? 'none' : 'full');
  });
});

it('keeps Go Pages chrome inputs in full verification', () => {
  const script = readFileSync(
    new URL('../../../go/scripts/build-colab.sh', import.meta.url),
    'utf8'
  );
  const inputs = /for file in ([a-z -]+); do/.exec(script)![1].split(' ');
  expect(inputs).toEqual(['colab-header', 'reader-style', 'notice-card']);
  for (const input of inputs)
    expect(selectNativeScope([`extensions/tmt-page/typescript/app/src/${input}.css`])).toBe('full');
});

// Record the three workflow scripts' arguments without starting another suite.
function qualityTests(scope: string, overrides: Record<string, string> = {}) {
  const quality = readFileSync(
    new URL('../../../.github/workflows/ci.yml', import.meta.url),
    'utf8'
  )
    .split('\n  code-quality:\n')[1]
    .split(/\n {2}[a-z0-9-]+:\n/)[0];
  expect(quality.split('    steps:\n')[0]).not.toContain('native_scope');
  const steps = quality
    .split('      - name: ')
    .filter((step) =>
      /^(Run code quality checks|Check the rules|Verify isolated browser presentation leaf)/.test(
        step
      )
    );
  expect(steps).toHaveLength(3);
  for (const step of steps) expect(step).not.toMatch(/^ +(?:if|continue-on-error):/m);
  expect(steps[0]).toContain('id: rules');
  for (const step of steps.slice(1))
    expect(step).toContain('UNIT_COVERAGE: ${{ steps.rules.outputs.unit_coverage }}');
  const [checks, rules, leaf] = steps.map((step) => step.split('run: |')[1]);
  const directory = mkdtempSync(path.join(tmpdir(), 'tmt-quality-'));
  try {
    const result = spawnSync(
      'bash',
      [
        '-ec',
        `
    pnpm() {
      if [[ "$*" == check:tooling ]]; then return; fi
      if [[ "$1 $2" == '--filter @tmt/browser-ui' ]]; then
        printf '%s\\n' "$*"
        return
      fi
      [[ "$1 $2 $3 $4 $5 $6" == 'exec vp test run --config vitest.config.ts' ]]
      shift 6
      printf '%s\\n' "$@"
    }
    (${checks})
    UNIT_COVERAGE=
    if [[ -f "$GITHUB_OUTPUT" ]] && grep -qx 'unit_coverage=true' "$GITHUB_OUTPUT"; then UNIT_COVERAGE=true; fi
    (${rules})
    ${leaf}
  `,
      ],
      {
        encoding: 'utf8',
        env: {
          SELECTION: 'success',
          GITHUB_OUTPUT: path.join(directory, 'output'),
          VERIFY: 'true',
          SCOPE: scope,
          SCOPED_UNIT: String(scopedChecks(scope).unitTests),
          REUSED: '',
          ...overrides,
        },
      }
    );
    expect(result.status, result.stderr).toBe(0);
    const args = result.stdout.trim().split('\n');
    const browser = [
      '--filter @tmt/browser-ui install --frozen-lockfile --ignore-scripts',
      '--filter @tmt/browser-ui --fail-if-no-match check',
      '--filter @tmt/browser-ui --fail-if-no-match test',
    ];
    expect(args.filter((arg) => arg.startsWith('--filter'))).toEqual(browser);
    const guard = args.indexOf('test/tooling/browser-ui-boundary.test.ts');
    if (guard >= 0) expect(guard).toBeGreaterThan(args.indexOf(browser[2]));
    return args.filter((arg) => !arg.startsWith('--filter')).sort();
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

it('runs every rule that reads files without a job of their own in Code quality (#9389)', () => {
  const read = (file: string) => readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
  const step = read('.github/workflows/ci.yml')
    .split('      - name: Run code quality checks')[1]
    .split('      - name: ')[0];
  for (const [name, source] of Object.entries({
    SELECTION: 'result',
    VERIFY: 'outputs.verify',
    SCOPE: 'outputs.native_scope',
    SCOPED_UNIT: 'outputs.scoped_unit_tests',
    REUSED: 'outputs.reused',
  })) {
    expect(step).toContain(name + ': ${{ needs.changes.' + source + ' }}');
  }
  const guards = [
    ['colab-acceptance-shards', 'extensions/tmt-page/typescript/app/acceptance/ask.spec.ts'],
    ['fill-tool-cache', '.github/workflows/site.yml'],
    ['go-toolchain-pin', '.github/workflows/browser-addon.yml'],
    ['repository-layout', 'extensions/tmt-page/qa/cases.md'],
    ['tmux-server-boundary', 'extensions/tmt-page/scripts/generate-renderer-style.mjs'],
    ['xcrun-warmup', '.github/workflows/site.yml'],
  ];
  const paired = [
    'ci-scope',
    'release-cut-live',
    'release-workflow',
    'architecture',
    'browser-ui-boundary',
  ];
  const paths = (names: string[]) => names.map((name) => `test/tooling/${name}.test.ts`);
  const complete = qualityTests('none');
  for (const file of paths([...guards.map(([name]) => name), ...paired])) {
    expect(complete, file).toContain(file);
  }
  const always = complete.filter((file) => !paths(paired).includes(file));
  expect(complete.length - always.length).toBe(paired.length);
  for (const input of [
    ...guards.map(([, input]) => input),
    'extensions/tmt-page/typescript/app/src/reader.ts',
    'README.md',
  ]) {
    expect(selectNativeScope([input]), input).toBe('none');
  }
  for (const scope of ['full', 'tooling', 'ops', 'queue-release']) {
    expect(qualityTests(scope), scope).toEqual(always);
  }
  for (const scope of ['tooling', 'ops', 'queue-release']) {
    expect(qualityTests(scope, { SCOPED_UNIT: 'false' })).toEqual(complete);
  }
  for (const scope of ['queue', '', 'unknown']) expect(qualityTests(scope)).toEqual(complete);
  const fallbacks: Record<string, string>[] = [
    { VERIFY: 'false' },
    { SELECTION: 'failure' },
    { REUSED: '|unit-release|' },
    { REUSED: '|unit-tooling|' },
    { REUSED: '|native-runtime-build|' },
    { SCOPED_UNIT: '' },
  ];
  for (const overrides of fallbacks) {
    expect(qualityTests('full', overrides)).toEqual(complete);
  }
  // The layout test runs the check, and qa.py reads Pages’ list by a path joined from parts.
  expect(read('typescript/test/tooling/repository-layout.test.ts')).toContain(
    "'scripts/qa/qa.py', 'check'"
  );
  expect(read('scripts/qa/qa.py')).toContain("'extensions', 'tmt-page', 'qa', 'cases.md')");
});

describe('Pages QA outlines', () => {
  const noGo = () => ({ packages: [], embedded: [] });

  it.each(['extensions/tmt-page/qa/outline.md', 'extensions/tmt-page/qa/editor/links.md'])(
    'treats %s as a document that selects no job',
    (file) => {
      expect(explainCiSelection([file])[0].rule).toBe('colab-qa-docs');
      expect(selectNativeScope([file])).toBe('none');
      expect(selectColabAcceptance([file], undefined, noGo)).toBe(false);
      expect(selectColabApp([file])).toBe(false);
      expect(selectsColabFull(file)).toBe(false);
    }
  );

  it.each([
    'extensions/tmt-page/qa/run.mjs',
    'extensions/tmt-page/qa/editor/page.html',
    'extensions/tmt-page/qa/outline.md.json',
    'extensions/tmt-page/qa-other/outline.md',
    'extensions/tmt-page/outline.md',
  ])('keeps native and Pages browser verification for %s, alone or beside an outline', (file) => {
    for (const paths of [[file], ['extensions/tmt-page/qa/outline.md', file]]) {
      expect(selectNativeScope(paths)).toBe('full');
      expect(selectColabAcceptance(paths, undefined, noGo)).toBe(true);
    }
    expect(selectsColabFull(file)).toBe(true);
  });

  it('stays inert only while no code names the folder', () => {
    const repository = fileURLToPath(new URL('../../../', import.meta.url));
    const readers = runPackedCommand('git', ['ls-files', '-z'], {
      cwd: repository,
      env: process.env,
    })
      .split('\0')
      .filter((file: string) => /\.(?:ts|tsx|mjs|js|go|py|sh|ya?ml|json)$|Dockerfile$/.test(file))
      .filter((file: string) =>
        // qa/worker holds programs, which stay unmapped and select everything.
        /tmt-page\/qa(?!\/worker\b)/.test(readFileSync(path.join(repository, file), 'utf8'))
      );
    expect(readers).toEqual([
      '.github/components.json',
      'typescript/test/tooling/ci-scope.test.ts',
    ]);
  });
});

describe('Pages contract prose native scope', () => {
  const contract = 'extensions/tmt-page/contracts/colab-v1.md';

  it('scopes only the exact prose path out of native verification', () => {
    expect(selectNativeScope([contract])).toBe('none');
    expect(selectNativeScope(['README.md', contract])).toBe('none');
    expect(explainCiSelection([contract])[0].rule).toBe('colab-contract-prose');
  });

  it.each([
    'extensions/tmt-page/contracts/vectors/authority-v1.json',
    'extensions/tmt-page/contracts/vectors/README.md',
    'extensions/tmt-page/contracts/colab-v1.md.backup',
    'extensions/tmt-page/contracts/colab-v2.md',
    'extensions/tmt-page/contracts-other/colab-v1.md',
    'extensions/tmt-page-other/contracts/colab-v1.md',
    'go/internal/adapters/pages/serve/assets.go',
    'extensions/tmt-page/skills/tmt-page/SKILL.md',
    'rust/crates/tmt-core/src/lib.rs',
    'unknown/new-input',
  ])('keeps %s full, alone or mixed with contract prose', (file) => {
    expect(selectNativeScope([file])).toBe('full');
    expect(selectNativeScope([contract, file])).toBe('full');
  });
});

describe('Remote inputs retain full CI coverage', () => {
  const remote = 'extensions/tmt-remote/';
  const all = { native: true };

  it.each(['assets/pair.js', 'assets/remote-v1.js', 'tests/fixtures/mac-vectors.json'])(
    'explicitly selects full workspace checks for %s despite private release ownership',
    (suffix) => {
      const files = [remote + suffix];
      expect(explainCiSelection(files)).toMatchObject([
        { owner: 'tmt-remote', rule: 'remote-inputs', ...all },
      ]);
      expect(selectCiAreas(files)).toEqual(all);
      expect(selectNativeScope(files)).toBe('full');
      expect(scopedChecks(selectNativeScope(files))).toEqual({
        nativeTests: [],
        e2eFiles: [],
        unitTests: false,
      });
    }
  );

  it.each([
    'rust/Cargo.toml',
    'rust/Cargo.lock',
    'rust/crates/tmt-cli-style/src/lib.rs',
    'rust/crates/tmt-test-support/tests/architecture.rs',
    'extensions/tmt-ops/rust/tmt-ops/src/main.rs',
    'unknown/new-file',
  ])('retains all consumers and full scope with %s', (other) => {
    expect(selectNativeScope([remote + 'assets/pair.js', other])).toBe('full');
    expect(selectCiAreas([remote + 'assets/pair.js', other])).toEqual(all);
  });

  it.each([
    'extensions/tmt-remote/assets-other/src/main.rs',
    'extensions/tmt-remote-other/assets/src/main.rs',
    'extensions/tmt-remote/typescript/remote-client/src/canonical.ts',
  ])('does not swallow %s into the Remote rule', (file) => {
    expect(explainCiSelection([file])[0].rule).toBe('unmapped');
    expect(selectCiAreas([file])).toEqual(all);
    expect(selectNativeScope([file])).toBe('full');
  });

  it('keeps the browser separate and rejects every missing selected job', () => {
    const browser = 'extensions/tmt-remote/typescript/browser-addon/src/popup.ts';
    expect(explainCiSelection([browser])[0].rule).toBe('browser-addon');
    expect(selectNativeScope([browser])).toBe('none');
    const scope = selectNativeScope([remote + 'tests/fixtures/mac-vectors.json']);
    const results = {
      nativeProcess: 'success',
      unitTests: 'success',
      e2eShard1: 'success',
      e2eShard2: 'success',
      e2eShard3: 'success',
      runtimeBuild: 'success',
      packedInstall: 'success',
      macosRuntimeBuild: 'success',
      macosPackedInstall: 'success',
    };
    expect(nativeGatePasses(scope, results, 'true')).toBe(true);
    for (const job of Object.keys(results)) {
      for (const result of ['skipped', 'failure', 'cancelled', undefined]) {
        expect(nativeGatePasses(scope, { ...results, [job]: result }, 'true')).toBe(false);
      }
    }
    expect(nativeGatePasses('remote', results, 'true')).toBe(false);
  });
});

describe('Pages real-binary acceptance selection', () => {
  // A stand-in Go tmt closure: one package with a directly embedded file and an embedded tree.
  const closure = {
    packages: [
      'go/cmd/tmt',
      'go/internal/cli',
      'go/internal/adapters/skills',
      'go/cmd/tmt-remote',
      'go/internal/remotecmd',
    ],
    embedded: [
      'go/internal/pagecmd/templates/starter.html',
      'go/internal/cli/help_native.json',
      'go/internal/adapters/skills/guides/tmt',
      'go/internal/adapters/remote/door/assets',
    ],
  };
  const select = (path: string, sources: () => typeof closure | null = () => closure) =>
    selectColabAcceptance([path], undefined, sources);

  it.each([
    ['.github/workflows/page-browser.yml', 'Pages workflow'],
    ['.github/actions/install-chromium-deps/action.yml', 'composite action a Pages job uses'],
    ['.github/actions/apt-install/cached/action.yml', 'nested archive action'],
    ['.github/actions/apt-install/action.yml', 'action used by a used action'],
    ['.github/actions/setup-go-toolchain/action.yml', 'Go setup action'],
    ['.github/actions/fill-tool-cache/action.yml', 'action the Go and Node setups use'],
    ['.github/actions/fetch-pinned-archive/download.sh', 'script beside a used action'],
    ['.github/workflows/report-scheduled-failure.yml', 'reusable workflow it calls'],
    ['typescript/scripts/colab-acceptance-shards.mjs', 'shard script'],
    ['typescript/scripts/colab-acceptance-report.mjs', 'report script'],
    ['scripts/retry-command.sh', 'script an action runs'],
    ['typescript/test/support/executable-fixture.mjs', 'fixture a Pages spec imports'],
    ['contracts/colab-origins-v1.json', 'contract Pages sources read'],
    [
      'extensions/tmt-remote/typescript/remote-client/e2e/core-fixture.mjs',
      'Remote file Pages specs import',
    ],
    ['typescript/scripts/bundled-license-output.mjs', 'script the Pages app build config reads'],
    ['typescript/scripts/bundled-license-clarification.mjs', 'import of a script Pages reads'],
    ['rust/Cargo.lock', 'Cargo lockfile'],
    ['go/go.sum', 'Go module sums'],
    ['go/go.mod', 'Go module'],
    ['typescript/package.json', 'workspace manifest'],
    ['docs/unmapped.md', 'unmapped path'],
    ['extensions/tmt-page/unmapped/new.txt', 'unmapped Pages file'],
  ])('fails safe to the whole Pages browser suite for %s (%s)', (path) => {
    expect(selectsColabFull(path)).toBe(true);
    expect(select(path)).toBe(true);
  });

  // #8028: these shared trees selected every Pages browser job; no Pages job reads these paths.
  it.each([
    ['.github/workflows/ci.yml', 'other workflow'],
    ['.github/components.json', 'component map'],
    ['.github/release-parity.json', 'release parity manifest'],
    ['.github/actions/warm-xcrun/action.yml', 'action no Pages job uses'],
    ['contracts/discovery-v1.json', 'shared contract'],
    ['scripts/ci-wake.sh', 'repository script no Pages job runs'],
    ['contracts/remote-channel-v1.md', 'contract prose'],
    ['typescript/scripts/ci-scope.mjs', "the selector, which only the selector's job runs"],
    ['typescript/scripts/anything-new.mjs', 'tooling script'],
    ['typescript/test/support/go-migrations.ts', 'native test support'],
    ['typescript/test/e2e/Dockerfile', 'Dockerfile'],
    ['typescript/test/native/artifact.Dockerfile', 'named Dockerfile'],
    ['dist-workspace.toml', 'release distribution configuration'],
  ])('does not select the whole suite for %s (%s)', (path) => {
    expect(selectsColabFull(path)).toBe(false);
    expect(select(path)).toBe(false);
  });

  it('classifies go/ schemas through the Go closure and other extensions by acceptance root', () => {
    const schema = 'go/internal/adapters/storage/schema/104.sql';
    expect(selectsColabFull(schema)).toBe(false);
    expect(
      select(schema, () => ({ ...closure, embedded: ['go/internal/adapters/storage/schema'] }))
    ).toBe(true);
    expect(select(schema)).toBe(false);
    for (const path of [
      'extensions/tmt-digest/contracts/vectors/savings-v1.json',
      'extensions/tmt-remote/unmapped/new.txt',
    ]) {
      expect(selectsColabFull(path)).toBe(false);
      expect(select(path)).toBe(true);
    }
  });

  it('leaves prose no executable or acceptance spec reads out of acceptance', () => {
    const prose = [
      'extensions/tmt-page/contracts/colab-v1.md',
      'extensions/tmt-digest/contracts/digest-v1.md',
      'extensions/tmt-digest/contracts/usage-v1.md',
      'design/browser-ui/README.md',
      'design/browser-ui/docs/tui/README.md',
    ];
    for (const path of prose) expect(select(path), path).toBe(false);
    // Skills are embedded by build-colab.sh, so they stay selected.
    for (const path of [
      'extensions/tmt-page/skills/tmt-page/SKILL.md',
      'extensions/tmt-digest/skills/tmt-digest/SKILL.md',
    ])
      expect(select(path), path).toBe(true);
    const repository = fileURLToPath(new URL('../../../', import.meta.url));
    const read = runPackedCommand(
      'git',
      [
        'ls-files',
        '-z',
        '--',
        'extensions/tmt-page/typescript/app/acceptance',
        'go/scripts/build-colab.sh',
        '.github/workflows/page-browser.yml',
      ],
      { cwd: repository, env: process.env }
    )
      .split('\0')
      .filter(Boolean);
    for (const file of read) {
      const text = readFileSync(path.join(repository, file), 'utf8');
      for (const name of ['colab-v1.md', 'digest-v1.md', 'usage-v1.md', 'browser-ui/README.md'])
        expect(text.includes(name), `${file} reads ${name}`).toBe(false);
    }
  });

  // The PRs #8028 found selecting every Pages browser job without touching a Pages file. Acceptance
  // stays selected only through its own roots, such as the archive note (#8011).
  const studyPullRequests: Record<string, { paths: string[]; acceptance: boolean }> = {
    '8000': {
      acceptance: false,
      paths: [
        '.agents/skills/tmt-release/references/ci-selection.md',
        '.github/release-parity.json',
        '.github/workflows/ci.yml',
        'typescript/scripts/release-parity.mjs',
        'typescript/test/tooling/release-parity.test.ts',
      ],
    },
    '7986': {
      acceptance: false,
      paths: [
        '.agents/skills/tmt-release/references/ci-selection.md',
        '.github/workflows/ci.yml',
        'typescript/test/tooling/ci-scope.test.ts',
      ],
    },
    '7891': {
      acceptance: false,
      paths: [
        '.agents/skills/tmt-ops-dev/references/board-home.md',
        '.github/workflows/go.yml',
        'ARCHITECTURE.md',
        'contracts/extension-api.md',
        'contracts/request-response-v1.md',
        'extensions/tmt-digest/contracts/digest-v1.md',
        'go/README.md',
        'go/internal/adapters/api/ops_kept_replies.go',
        'go/internal/adapters/api/ops_kept_replies_test.go',
        'go/internal/adapters/install/native_rust_rollback_test.go',
        'go/internal/adapters/release/native_archive.go',
        'go/internal/adapters/storage/dispatch_policy.go',
        'go/internal/adapters/storage/kept_replies.go',
        'go/internal/adapters/storage/kept_replies_test.go',
        'go/internal/adapters/storage/migration_names.go',
        'go/internal/adapters/storage/migrations_test.go',
        'go/internal/adapters/storage/schema.go',
        'go/internal/adapters/storage/schema/104.sql',
        'go/internal/adapters/storage/trial_schema_pin_test.go',
        'go/internal/adapters/storage/trial_storage_test.go',
        'go/internal/core/kept_replies.go',
        'go/internal/ops/board_conversation.go',
        'go/internal/ops/board_conversation_timeline.go',
        'go/internal/ops/board_kept_replies.go',
        'go/internal/ops/board_kept_replies_test.go',
        'go/internal/ops/board_kept_scene_test.go',
        'go/internal/ops/board_mouse.go',
        'go/internal/ops/board_row_actions.go',
        'go/internal/ops/board_selection.go',
        'go/internal/ops/board_selection_anchored.go',
        'go/internal/ops/board_session.go',
        'go/internal/ops/run/loop.go',
        'go/internal/ops/run/loop_test.go',
        'go/internal/ops/run/session.go',
        'go/internal/ops/run/session_test.go',
        'go/internal/ops/testdata/board/home/tests/oracle.json',
        'go/scripts/pairs-shards.py',
        'go/test/parity/native-release.pins',
        'go/test/parity/rollback_test.go',
        'typescript/test/native/response.test.ts',
        'typescript/test/native/storage-fixture.ts',
        'typescript/test/native/storage.test.ts',
        'typescript/test/support/go-migrations.ts',
        'typescript/test/tooling/native-application-schema.test.ts',
        'typescript/test/tooling/publication-gates.test.ts',
      ],
    },
    '7992': {
      acceptance: false,
      paths: [
        '.github/release-parity.json',
        '.github/workflows/native-release-smoke.yml',
        'typescript/test/tooling/release-publish.test.ts',
        'typescript/test/tooling/release-workflow.test.ts',
      ],
    },
    '7996': {
      acceptance: false,
      paths: [
        '.agents/skills/tmt-release/references/main-cuts.md',
        'typescript/scripts/publication-gates.d.mts',
        'typescript/scripts/publication-gates.mjs',
        'typescript/scripts/release-cut-live.d.mts',
        'typescript/scripts/release-cut-live.mjs',
        'typescript/test/tooling/release-cut-live.test.ts',
      ],
    },
    '8012': {
      acceptance: false,
      paths: [
        '.agents/skills/tmt-core-runtime/references/requests-storage.md',
        'go/internal/adapters/storage/baseline/core.sql',
        'go/internal/adapters/storage/migration_baseline.go',
        'go/internal/adapters/storage/migrations.go',
        'go/internal/adapters/storage/migrations_test.go',
        'go/internal/adapters/storage/schema.go',
        'go/internal/adapters/storage/store_baseline_test.go',
        'typescript/scripts/native-application-schema.mjs',
        'typescript/test/tooling/native-application-schema.test.ts',
      ],
    },
    '8011': {
      acceptance: true,
      paths: [
        '.agents/skills/tmt-release/references/ci-selection.md',
        '.agents/skills/tmt-release/references/native-release.md',
        '.github/components.json',
        '.github/repository-layout.json',
        '.github/workflows/ci.yml',
        '.github/workflows/e2e-dependency-cache.yml',
        '.github/workflows/remote-pairing.yml',
        'ARCHITECTURE.md',
        'dist-workspace.toml',
        'go/scripts/archive/NATIVE-INSTALL.md',
        'go/scripts/go-native-artifact.sh',
        'typescript/scripts/bundled-license-policy.mjs',
        'typescript/scripts/bundled-license-policy.toml',
        'typescript/scripts/ci-scope.mjs',
        'typescript/scripts/e2e-dependency-cache.d.mts',
        'typescript/scripts/e2e-dependency-cache.mjs',
        'typescript/scripts/format-workspace.mjs',
        'typescript/scripts/release-rehearsal.mjs',
        'typescript/test/fixtures/cargo/rust-toolchain.toml',
        'typescript/test/fixtures/previous-repository-links.json',
        'typescript/test/native/artifact.Dockerfile',
        'typescript/test/tooling/bundled-license-policy.test.ts',
        'typescript/test/tooling/ci-scope.test.ts',
        'typescript/test/tooling/docker-workspace.test.ts',
        'typescript/test/tooling/onboarding.test.ts',
        'typescript/test/tooling/publication-gates-script.test.ts',
        'typescript/test/tooling/release-attribution.test.ts',
        'typescript/test/tooling/release-rehearsal.test.ts',
        'typescript/test/tooling/release-workflow.test.ts',
      ],
    },
    '8010': {
      acceptance: false,
      paths: [
        'contracts/remote-channel-v1.md',
        'go/internal/adapters/remote/door/reads_test.go',
        'go/internal/adapters/remote/door/site.go',
        'go/internal/adapters/remote/mount/mount.go',
        'go/internal/adapters/remote/mount/refusal_test.go',
      ],
    },
  };

  it.each(Object.entries(studyPullRequests))(
    'no longer selects the Pages browser suite for #%s',
    (_, { paths, acceptance }) => {
      expect(paths.filter((path) => selectsColabFull(path))).toEqual([]);
      expect(selectColabHarness(paths)).toBe(false);
      expect(selectColabApp(paths)).toBe(false);
      expect(selectColabServed(paths)).toBe(false);
      expect(selectColabAcceptance(paths, undefined, () => closure)).toBe(acceptance);
    }
  );

  describe('component specs by import graph (#8089)', () => {
    const app = 'extensions/tmt-page/typescript/app';
    const graph = colabSpecGraph();

    it('reaches helpers, page fixtures, fixture directories and skill text through the real specs', () => {
      const spec = (name: string) => [...(graph.specs.get(`${name}.spec.ts`) ?? [])];
      expect(spec('large-page-idle')).toEqual(
        expect.arrayContaining([
          `${app}/test/ask-page-browser.tsx`,
          `${app}/test/ask-browser-attempt.ts`,
        ])
      );
      expect(spec('design-scenes')).toEqual(
        expect.arrayContaining([
          `${app}/e2e/page-runtime.ts`,
          `${app}/test/design-scenes-browser.tsx`,
          `${app}/src/renderer.ts`,
        ])
      );
      expect(colabSpecsForPath('extensions/tmt-page/guides/layout.md')).toEqual([
        'skill-samples.spec.ts',
      ]);
      expect(colabSpecsForPath('extensions/tmt-page/guides/runtime.md')).toContain(
        'served.spec.ts'
      );
      const template = readdirSync(
        new URL(`../../../${app}/test/fixtures/page-templates/`, import.meta.url)
      )[0];
      expect(colabSpecsForPath(`${app}/test/fixtures/page-templates/${template}`)).toContain(
        'skill-samples.spec.ts'
      );
      // inline-slots imports `/test/${name}.tsx`, so it depends on the whole directory.
      expect(colabSpecsForPath(`${app}/test/ask-page-browser.tsx`)).toContain(
        'inline-slots.spec.ts'
      );
      expect(colabSpecsForPath(`${app}/acceptance/harness/ask.ts`)).toContain(
        'draft-retention.spec.ts'
      );
    });

    const vectors = 'extensions/tmt-page/contracts/vectors';
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');

    it('gives every contract vector the specs that read it', () => {
      const names = readdirSync(new URL(`../../../${vectors}`, import.meta.url));
      expect(names.length).toBeGreaterThan(20);
      let owned = 0;
      for (const name of names) {
        const specs = colabSpecsForPath(`${vectors}/${name}`);
        // An independent reading of the specs: one that names the file is never left out.
        for (const [spec, files] of graph.specs) {
          const reads = [...files].some(
            (file) =>
              file.startsWith(`${app}/e2e/`) && file.endsWith('.ts') && read(file).includes(name)
          );
          if (reads && specs) expect(specs, `${spec} reads ${name}`).toContain(spec);
        }
        if (specs) owned += 1;
        // Acceptance and the client harness still take every vector.
        expect(selectColabAcceptance([`${vectors}/${name}`]), name).toBe(true);
        expect(selectColabHarness([`${vectors}/${name}`]), name).toBe(true);
      }
      expect(owned).toBeGreaterThan(20);
      expect(colabSpecsForPath(`${vectors}/edit-lock-v1.json`)).toEqual(
        expect.arrayContaining(['block-locks.spec.ts', 'edit-locks.spec.ts'])
      );
      // A vector the app imports is part of the build, so every spec runs.
      for (const name of ['page-elements-v1.json', 'page-runtime-chunks-v1.json'])
        expect(colabSpecsForPath(`${vectors}/${name}`), name).toBeNull();
      expect(colabSpecsForPath(`${vectors}/deleted-v1.json`)).toBeNull();
    });

    it('gives the runtime pin and the app README explicit owners', () => {
      const pin = `${app}/runtime-pin.json`;
      expect(selectsColabFull(pin)).toBe(false);
      expect(selectColabApp([pin])).toBe(true);
      expect(selectColabServed([pin])).toBe(true);
      expect(selectColabAcceptance([pin])).toBe(true);
      expect(selectColabHarness([pin])).toBe(false);
      const readme = `${app}/README.md`;
      expect(selectsColabFull(readme)).toBe(false);
      for (const selects of [
        selectColabApp,
        selectColabServed,
        selectColabAcceptance,
        selectColabHarness,
      ])
        expect(selects([readme]), selects.name).toBe(false);
    });

    it('keeps a test/ file selected while a spec or the acceptance suite loads it', () => {
      const all = readdirSync(new URL(`../../../${app}/test`, import.meta.url), {
        recursive: true,
        encoding: 'utf8',
      }).filter((name) => /\.[cm]?[jt]sx?$/.test(name) && !/\.(?:spec|test)\.tsx?$/.test(name));
      expect(all.length).toBeGreaterThan(10);
      let skipped = 0;
      for (const name of all) {
        const file = `${app}/test/${name}`;
        const specs = colabSpecsForPath(file);
        const loadedBy = [...graph.specs].filter(([, files]) => files.has(file)).map(([n]) => n);
        for (const spec of loadedBy)
          if (specs) expect(specs, `${spec} loads ${name}`).toContain(spec);
        if (graph.acceptance.has(file) && loadedBy.length === 0)
          expect(specs, `acceptance loads ${name}`).toBeNull();
        if (specs?.length === 0) {
          skipped += 1;
          expect(loadedBy, name).toEqual([]);
          expect(graph.acceptance.has(file), name).toBe(false);
          expect(graph.shared.has(file), name).toBe(false);
        }
      }
      expect(skipped).toBeGreaterThan(0);
    });

    it.each([
      ['e2e/live.spec.ts', ['live.spec.ts']],
      ['e2e/deleted.spec.ts', []],
      ['test/live.test.ts', []],
      ['acceptance/ask.spec.ts', []],
      ['stress/connection-soak.spec.ts', []],
    ])('selects only the specs that load %s', (file, specs) => {
      expect(colabSpecsForPath(`${app}/${file}`)).toEqual(specs);
    });

    it.each([
      ['src/chat-panel.tsx', 'app source'],
      ['package.json', 'app manifest'],
      ['playwright.config.ts', 'runner configuration'],
      ['test/document-policy.ts', 'helper the build configuration loads'],
      ['e2e/shard-weights.json', 'file no spec names'],
      ['test/new-helper.ts', 'missing or deleted helper'],
    ])('keeps the ordinary whole-suite rules for %s (%s)', (file) => {
      expect(colabSpecsForPath(`${app}/${file}`)).toBeNull();
      expect(selectColabApp([`${app}/${file}`]) || selectsColabFull(`${app}/${file}`)).toBe(true);
    });

    it('keeps every ordinary rule when the graph cannot be read', () => {
      const paths = [`${app}/e2e/live.spec.ts`, `${app}/src/live.ts`];
      expect(splitColabSpecChanges(paths, null)).toEqual({ specs: [], rest: paths });
      expect(unaffectedColabSpecs(paths, undefined, null)).toEqual([]);
    });

    it('leaves design-scenes out only for app TypeScript outside its graph', () => {
      const skips = (...files: string[]) =>
        unaffectedColabSpecs(
          files.map((file) => (file.includes('/') ? file : `${app}/src/${file}`))
        );
      expect(skips('chat-panel.tsx')).toEqual(['design-scenes.spec.ts']);
      expect(skips('chat-panel.tsx', 'AGENTS.md/unrelated')).toEqual(['design-scenes.spec.ts']);
      for (const file of [
        'renderer.ts',
        'style.css',
        'about-drawer.css',
        'deleted-module.ts',
        `${app}/src/runtime/entry.ts`,
        `${app}/vite.config.ts`,
        'design/browser-ui/src/shell.ts',
        'extensions/tmt-page/typescript/colab-client/src/index.ts',
        'typescript/pnpm-lock.yaml',
      ])
        expect(skips('chat-panel.tsx', file), file).toEqual([]);
    });

    it('names the native served specs the workflow runs', () => {
      const workflow = readFileSync(
        new URL('../../../.github/workflows/page-browser.yml', import.meta.url),
        'utf8'
      );
      const source = readFileSync(
        new URL('../../scripts/ci-scope.mjs', import.meta.url),
        'utf8'
      ).match(/const COLAB_SERVED_SPECS = \[(.+)\];/)![1];
      const listed = [...source.matchAll(/'([^']+)'/g)].map(([, name]) => `e2e/${name}`);
      expect(workflow).toContain(`native_specs=(${listed.join(' ')}\n`);
    });

    it('emits the selected specs and keeps unrelated Pages jobs off', () => {
      const root = mkdtempSync(path.join(tmpdir(), 'colab-spec-scope-'));
      try {
        const git = (...args: string[]) =>
          runPackedCommand('git', args, { cwd: root, env: process.env }).trim();
        git('init', '-q');
        git('config', 'user.email', 'ci@example.invalid');
        git('config', 'user.name', 'CI');
        git('config', 'commit.gpgsign', 'false');
        const commit = (...files: string[]) => {
          for (const file of files) {
            mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
            writeFileSync(path.join(root, file), `${file} ${Math.random()}`);
          }
          git('add', '-A');
          git('commit', '-q', '--allow-empty', '-m', 'change');
          return git('rev-parse', 'HEAD');
        };
        let lastHead = commit();
        const select = (...files: string[]) => {
          const base = lastHead;
          const head = commit(...files);
          lastHead = head;
          let out = '';
          runCiScope([base, head], {
            cwd: root,
            stdout: { write: (text: string) => (out += text) },
            stderr: { write: () => true },
            readTmtSources: () => ({ packages: [], embedded: [] }),
          } as never);
          const rows = out
            .trim()
            .split('\n')
            .map((line) => line.split(/=(.*)/s).slice(0, 2));
          const all = Object.fromEntries(rows) as Record<string, string>;
          return [
            all.colab_harness,
            all.colab_app,
            all.colab_served,
            all.colab_acceptance,
            all.colab_component_specs,
          ];
        };
        const skill = 'extensions/tmt-page/guides';
        expect(select(`${app}/e2e/live.spec.ts`)).toEqual([
          'false',
          'true',
          'false',
          'true',
          'live.spec.ts',
        ]);
        expect(select(`${app}/stress/connection-soak.spec.ts`)).toEqual([
          'false',
          'false',
          'false',
          'true',
          '',
        ]);
        expect(select(`${skill}/layout.md`).slice(1)).toEqual([
          'true',
          'false',
          'true',
          'skill-samples.spec.ts',
        ]);
        expect(select(`${skill}/runtime.md`)[2]).toBe('true');
        // A whole-suite input names no subset, whatever else changed.
        expect(select(`${app}/src/renderer.ts`, `${app}/e2e/live.spec.ts`)).toEqual([
          'false',
          'true',
          'true',
          'true',
          '',
        ]);
        const scoped = select(`${app}/src/chat-panel.tsx`)[4].split(' ');
        expect(scoped).toHaveLength(graph.specs.size - 1);
        expect(scoped).not.toContain('design-scenes.spec.ts');
        expect(select(`${app}/src/chat-panel.tsx`, `${app}/e2e/design-scenes.spec.ts`)[4]).toBe('');
        // The renderer generator has no suite rule of its own, so it names the spec that guards it.
        const generator = 'extensions/tmt-page/scripts/generate-renderer-style.mjs';
        expect(select(generator)[4]).toBe('design-scenes.spec.ts');
        for (const guarded of [
          generator,
          `${app}/public/renderer.html`,
          `${app}/public/mockup-renderer.html`,
          `${app}/runtime-pin.json`,
          `${app}/vite.config.ts`,
          'design/systems/compile.mjs',
          'design/systems/tmt-gui/generated/bundle.json',
        ])
          expect(
            select(`${app}/src/chat-panel.tsx`, guarded).filter((_, at) => at === 1 || at === 4),
            guarded
          ).toEqual(['true', '']);
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    });
  });

  it('derives the shared inputs from the Pages workflow, its actions, scripts and source reads', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'colab-inputs-'));
    try {
      const files: Record<string, string> = {
        '.github/workflows/page-browser.yml': [
          'on: pull_request',
          'jobs:',
          '  changes:',
          '    steps:',
          '      - uses: ./.github/actions/selector-only',
          '      - run: node typescript/scripts/ci-scope.mjs',
          '  browser:',
          '    steps:',
          '      - uses: ./.github/actions/outer',
          '      - name: Shards',
          '        working-directory: typescript',
          '        run: node scripts/shards.mjs 1 8',
          '',
        ].join('\n'),
        '.github/actions/selector-only/action.yml': 'runs:\n  using: composite\n  steps: []\n',
        '.github/actions/outer/action.yml': [
          'runs:',
          '  using: composite',
          '  steps:',
          '    - uses: ./.github/actions/inner',
          '    - shell: bash',
          '      run: \'"$GITHUB_WORKSPACE/scripts/retry.sh" 3 5 true\'',
          '',
        ].join('\n'),
        '.github/actions/inner/action.yml': 'runs:\n  using: composite\n  steps: []\n',
        'typescript/scripts/ci-scope.mjs': "import './selector-helper.mjs';\n",
        'typescript/scripts/selector-helper.mjs': '',
        'typescript/scripts/shards.mjs': "import { x } from './helper.mjs';\n",
        'typescript/scripts/helper.mjs': 'export const x = 1;\n',
        'typescript/scripts/unused.mjs': '',
        'scripts/retry.sh': '',
        'typescript/test/support/fixture.mjs': '',
        'extensions/tmt-page/typescript/app/e2e/a.spec.ts': [
          "import '../../../../../typescript/test/support/fixture.mjs';",
          "import '../src/b';",
          "const built = new URL('../../../../../go/bin/tmt', import.meta.url);",
          '',
        ].join('\n'),
        'extensions/tmt-page/typescript/app/src/b.ts': '',
        'extensions/tmt-page/typescript/app/node_modules/dep/index.js':
          "import '../../../../../../../contracts/skipped.json';\n",
        'contracts/skipped.json': '{}',
        'extensions/tmt-page/typescript/colab-client/src/c.ts': '',
      };
      for (const [file, text] of Object.entries(files)) {
        mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
        writeFileSync(path.join(root, file), text);
      }
      expect([...colabSharedInputs(root)].sort()).toEqual([
        '.github/actions/inner',
        '.github/actions/outer',
        '.github/workflows/page-browser.yml',
        'scripts/retry.sh',
        'typescript/scripts/helper.mjs',
        'typescript/scripts/shards.mjs',
        'typescript/test/support/fixture.mjs',
      ]);
      rmSync(path.join(root, '.github/actions/inner'), { recursive: true });
      expect(() => colabSharedInputs(root)).toThrow('uses missing .github/actions/inner');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('keeps dist-workspace.toml a release input that no Pages workflow input reads', () => {
    const repository = fileURLToPath(new URL('../../../', import.meta.url));
    const files = [...colabSharedInputs()].flatMap((input) => {
      const absolute = path.join(repository, input);
      return statSync(absolute).isDirectory()
        ? readdirSync(absolute, { recursive: true, withFileTypes: true })
            .filter((entry) => !entry.isDirectory())
            .map((entry) => path.join(entry.parentPath, entry.name))
        : [absolute];
    });
    expect(files.length).toBeGreaterThan(10);
    expect(files).toContain(path.join(repository, '.github/actions/apt-install/cached/action.yml'));
    expect(files.filter((file) => readFileSync(file, 'utf8').includes('dist-workspace'))).toEqual(
      []
    );
    expect(explainCiSelection(['dist-workspace.toml'])[0]).toMatchObject({
      rule: 'release-config',
      native: true,
    });
  });

  it('fails safe in the shared trees when the Pages inputs cannot be read', () => {
    for (const path of ['.github/workflows/ci.yml', 'typescript/scripts/x.mjs', 'contracts/a.md'])
      expect(selectsColabFull(path, undefined, null)).toBe(true);
  });

  it.each([
    ['extensions/tmt-page/typescript/app/src/page.tsx', 'Pages app'],
    ['extensions/tmt-page/rust/tmt-colab/src/serve.rs', 'Pages server'],
    ['extensions/tmt-remote/assets/pair.js', 'Remote browser asset'],
    ['extensions/tmt-remote/typescript/remote-client/src/main.ts', 'Remote client'],
    ['extensions/tmt-digest/pricing/pricing-v2.json', 'Digest pricing'],
    ['design/browser-ui/src/shell.tsx', 'browser UI and shared shell'],
    ['design/tokens/tokens.json', 'design tokens'],
    ['design/systems/tmt-gui/generated/bundle.json', 'embedded Pages design bundle'],
    ['go/internal/pagecmd/templates/starter.html', 'embedded Pages template'],
    ['go/scripts/archive/NATIVE-INSTALL.md', 'archive note'],
    ['go/test/fixtures/provider-script-fixture/main.go', 'provider fixture'],
    ['go/scripts/build-cli.sh', 'Go tmt build script'],
    ['typescript/pnpm-lock.yaml', 'pnpm lockfile'],
    ['go/internal/cli/root.go', 'Go tmt package source'],
    ['go/internal/remotecmd/run.go', 'Go Remote package source'],
    ['go/internal/adapters/remote/door/assets/remote-v1.js', 'Go Remote embedded client'],
    ['go/internal/cli/help_native.json', 'Go tmt embedded file'],
    ['go/internal/adapters/skills/guides/tmt/new-guide.md', 'file added to an embedded tree'],
  ])('selects acceptance for %s (%s)', (path) => {
    expect(select(path)).toBe(true);
  });

  it.each([
    ['go/internal/cli/root_test.go', 'Go test file'],
    ['go/internal/cli/testdata/golden.txt', 'Go testdata'],
    ['go/test/parity/pairs_test.go', 'parity row'],
    ['go/internal/unrelated/tool.go', 'package outside the tmt build'],
    ['extensions/tmt-remote/typescript/browser-addon/src/a.ts', 'browser add-on'],
    ['typescript/test/native/cli.test.ts', 'native test'],
    ['site/blog/post.md', 'site'],
    ['AGENTS.md', 'prose'],
    ['.agents/skills/tmt-dev/SKILL.md', 'skills prose'],
    ['skills/tmt/SKILL.md', 'skills source'],
    ['extensions/tmt-ops/rust/tmt-ops/src/main.rs', 'Ops'],
  ])('skips acceptance for %s (%s), which cannot reach a served page', (path) => {
    expect(selectsColabFull(path)).toBe(false);
    expect(select(path)).toBe(false);
  });

  it('reads the Go closure only for Go paths and keeps acceptance when it is unreadable', () => {
    let reads = 0;
    const counted = () => {
      reads++;
      return closure;
    };
    expect(selectColabAcceptance(['AGENTS.md', 'site/a.md'], undefined, counted)).toBe(false);
    expect(reads).toBe(0);
    expect(
      selectColabAcceptance(
        ['go/internal/cli/a_test.go', 'go/internal/cli/b_test.go'],
        undefined,
        counted
      )
    ).toBe(false);
    expect(reads).toBe(1);
    expect(select('go/internal/unrelated/tool.go', () => null)).toBe(true);
  });

  it('reads the closure from go list as module directories and embedded paths', () => {
    const root = '/repo';
    const listed = [
      { Dir: '/repo/go/cmd/tmt', Module: { Path: 'github.com/tmt-ninja/tmt/go' } },
      { Dir: '/usr/lib/go/src/fmt', Standard: true },
      { Dir: '/mod/cache/x', Module: { Path: 'example.com/x' } },
      {
        Dir: '/repo/go/internal/cli',
        Module: { Path: 'github.com/tmt-ninja/tmt/go' },
        EmbedFiles: ['help_native.json', 'guides/tmt/SKILL.md', 'guides/tmt/references/a.md'],
      },
    ];
    const calls: unknown[] = [];
    const sources = readGoTmtSources(root, (command, args, options) => {
      calls.push([command, args, options.cwd]);
      return listed.map((entry) => JSON.stringify(entry, null, '\t')).join('\n');
    });
    expect(calls).toEqual([
      [
        'go',
        [
          'list',
          '-deps',
          '-tags',
          'nativecompat',
          '-json=Dir,Standard,Module,EmbedFiles',
          './cmd/tmt',
        ],
        '/repo/go',
      ],
    ]);
    expect(sources).toEqual({
      packages: ['go/cmd/tmt', 'go/internal/cli'],
      embedded: [
        'go/internal/cli/help_native.json',
        'go/internal/cli/guides/tmt',
        'go/internal/cli/guides/tmt/references',
      ],
    });
    expect(() =>
      readGoTmtSources(root, () =>
        JSON.stringify({ Dir: '/elsewhere', Module: { Path: 'github.com/tmt-ninja/tmt/go' } })
      )
    ).toThrow('outside the module');
    expect(() => readGoTmtSources(root, () => JSON.stringify(listed[1]))).toThrow(
      'did not report ./cmd/tmt'
    );
  });
});

describe('CI diff and command integration', () => {
  const capture = () => {
    let text = '';
    return { write: (chunk: string) => void (text += chunk), text: () => text };
  };
  const outputs = (text: string) =>
    Object.fromEntries(
      text
        .trim()
        .split('\n')
        .map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)])
    );

  function fixtureGit(root: string) {
    const git = (args: string[]): string =>
      runPackedCommand('git', args, {
        cwd: root,
        env: { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' },
      });
    const commit = (): string => {
      git(['add', '.']);
      git([
        '-c',
        'user.name=TMT Test',
        '-c',
        'user.email=test@example.invalid',
        '-c',
        'commit.gpgsign=false',
        'commit',
        '--quiet',
        '-m',
        'Test fixture\n\nCo-authored-by: Codex <codex@openai.com>',
      ]);
      return git(['rev-parse', 'HEAD']).trim();
    };
    return { git, commit };
  }

  it('reads actual additions, cross-owner renames and deletions with whitespace-safe paths', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-scope-'));
    const { git, commit } = fixtureGit(root);
    try {
      git(['init', '--quiet']);
      writeFileSync(path.join(root, 'README.md'), 'fixture\n');
      const base = commit();
      mkdirSync(path.join(root, 'extensions/tmt-remote/typescript/browser-addon/docs'), {
        recursive: true,
      });
      const historicalSource = path.join(
        root,
        'extensions/tmt-remote/typescript/browser-addon/docs/name with\nnewline.ts'
      );
      writeFileSync(historicalSource, 'export const fixture = true;\n');
      const historical = commit();
      expect(readChangedCiAreas(base, historical, root)).toEqual({
        native: false,
      });
      mkdirSync(path.join(root, 'extensions/tmt-remote/typescript/browser-addon/app'), {
        recursive: true,
      });
      const source = path.join(
        root,
        'extensions/tmt-remote/typescript/browser-addon/app/name with\nnewline.ts'
      );
      renameSync(historicalSource, source);
      const added = commit();
      expect(readChangedCiAreas(historical, added, root)).toEqual({
        native: false,
      });
      mkdirSync(path.join(root, 'skills'));
      const target = path.join(root, 'skills/fixture.md');
      renameSync(source, target);
      const moved = commit();
      expect(readChangedCiAreas(added, moved, root)).toEqual({
        native: true,
      });
      rmSync(target);
      const deleted = commit();
      // Removing a core workspace input does not select frozen Office verification.
      expect(readChangedCiAreas(moved, deleted, root)).toEqual({
        native: true,
      });
      expect(() => readChangedCiAreas('--help', deleted, root)).toThrow('exact base and head');
      expect(() => readChangedCiAreas('0'.repeat(40), deleted, root)).toThrow(
        'Packed command failed'
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }, 5000);

  it('selects the Pages runtime proof for a change to its shipped skills alone', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-scope-skills-'));
    const { git, commit } = fixtureGit(root);
    try {
      git(['init', '--quiet']);
      writeFileSync(path.join(root, 'README.md'), 'fixture\n');
      const base = commit();
      const skill = path.join(root, 'extensions/tmt-page/skills/tmt-design-system/SKILL.md');
      mkdirSync(path.dirname(skill), { recursive: true });
      writeFileSync(skill, 'Pages skill fixture\n');
      const skillHead = commit();
      const skillOutput = capture();
      runCiScope([base, skillHead], { cwd: root, stdout: skillOutput, stderr: capture() });
      expect(outputs(skillOutput.text())).toMatchObject({
        colab_runtime_proof: 'true',
        remote_runtime_proof: 'false',
      });
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }, 5000);

  it('writes only the step outputs to stdout and the evidence to stderr and the summary', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-scope-run-'));
    const { git, commit } = fixtureGit(root);
    try {
      git(['init', '--quiet']);
      writeFileSync(path.join(root, 'ARCHITECTURE.md'), 'fixture\n');
      const base = commit();
      mkdirSync(path.join(root, 'skills'));
      writeFileSync(path.join(root, 'skills/fixture.md'), '// fixture\n');
      writeFileSync(path.join(root, 'ARCHITECTURE.md'), 'changed\n');
      const head = commit();
      // Outside the fixture repository, which commits everything it finds.
      const summaryFile = `${root}-summary.md`;
      const stdout = capture();
      const stderr = capture();
      runCiScope([base, head], { cwd: root, stdout, stderr, summaryFile });
      const full = outputs(stdout.text());
      expect(full).toMatchObject({
        native: 'true',
        colab_harness: 'false',
        colab_app: 'false',
        colab_served: 'false',
        native_scope: 'full',
        scoped_native_tests: '',
      });
      // Every retained scenario file is in exactly one of the two shards.
      const shardFiles = [full.e2e_shard_1, full.e2e_shard_2, full.e2e_shard_3].flatMap((files) =>
        files.split(' ')
      );
      expect(shardFiles.sort()).toEqual(listE2eFiles());
      expect(stderr.text()).toContain('### CI selection');
      expect(stderr.text()).toContain('native scope full.');
      expect(stderr.text()).toContain('| `skills/fixture.md` | cli | native-source | native |');
      expect(stderr.text()).toContain('| `ARCHITECTURE.md` | cli | prose | nothing |');
      expect(readFileSync(summaryFile, 'utf8')).toBe(stderr.text());
      // Without a summary file nothing is written there, and a second run appends.
      const quiet = capture();
      runCiScope([base, head], { cwd: root, stdout: capture(), stderr: quiet });
      expect(quiet.text()).toBe(stderr.text());
      runCiScope([base, head], { cwd: root, stdout: capture(), stderr: capture(), summaryFile });
      expect(readFileSync(summaryFile, 'utf8')).toBe(stderr.text() + stderr.text());
      // An Ops-only change is scoped and names the checks its component runs.
      mkdirSync(path.join(root, 'extensions/tmt-ops/rust/tmt-ops/src'), { recursive: true });
      writeFileSync(path.join(root, 'extensions/tmt-ops/rust/tmt-ops/src/main.rs'), '// x\n');
      const opsHead = commit();
      const scoped = capture();
      const scopedLog = capture();
      runCiScope([head, opsHead], { cwd: root, stdout: scoped, stderr: scopedLog });
      expect(outputs(scoped.text())).toEqual({
        native: 'true',
        colab_harness: 'false',
        colab_app: 'false',
        colab_component_specs: '',
        colab_served: 'false',
        colab_acceptance: 'false',
        colab_smoke: 'false',
        colab_chrome: 'false',
        colab_container: 'false',
        colab_power_cut: 'false',
        colab_worker: 'false',
        browser_ui: 'false',
        native_scope: 'ops',
        go_tests: 'false',
        queue_workspace: 'false',
        wire_contracts: 'false',
        native_notices: 'false',
        remote_runtime_proof: 'false',
        colab_runtime_proof: 'false',
        scoped_native_tests:
          'ops.test.ts extension-install.test.ts extension-upgrade-proof.test.ts native-installation.test.ts uninstall.test.ts',
        scoped_unit_tests: 'true',
        docker_e2e: 'true',
        e2e_shard_1:
          'ops.e2e.test.ts ops-chat.e2e.test.ts ops-reminder.e2e.test.ts claude-channel.e2e.test.ts',
        e2e_shard_2: '',
        e2e_shard_3: '',
      });
      expect(scopedLog.text()).toContain('native scope ops.');
      // A real remote-only git diff must drive the full output consumed by the workflow.
      mkdirSync(path.join(root, 'extensions/tmt-remote/assets'), { recursive: true });
      writeFileSync(path.join(root, 'extensions/tmt-remote/assets/pair.js'), '// x\n');
      const remoteHead = commit();
      const remoteOutput = capture();
      const remoteLog = capture();
      runCiScope([opsHead, remoteHead], { cwd: root, stdout: remoteOutput, stderr: remoteLog });
      expect(outputs(remoteOutput.text())).toEqual({
        ...full,
        colab_acceptance: 'true',
        remote_runtime_proof: 'true',
      });
      expect(remoteLog.text()).toContain('| tmt-remote | remote-inputs | native |');

      mkdirSync(path.join(root, 'go/internal/remotecmd'), { recursive: true });
      writeFileSync(path.join(root, 'go/internal/remotecmd/run.go'), 'package remotecmd\n');
      const goHead = commit();
      const goOutput = capture();
      runCiScope([remoteHead, goHead], { cwd: root, stdout: goOutput, stderr: capture() });
      expect(outputs(goOutput.text())).toMatchObject({
        native_scope: 'full',
        remote_runtime_proof: 'true',
      });

      const officePath = path.join(root, 'extensions/tmt-office/docs/fixture.md');
      mkdirSync(path.dirname(officePath), { recursive: true });
      writeFileSync(officePath, 'Office fixture\n');
      const officeHead = commit();
      const browserSelected = (baseHead: string, nextHead: string) => {
        const output = capture();
        runCiScope([baseHead, nextHead], { cwd: root, stdout: output, stderr: capture() });
        return Object.hasOwn(outputs(output.text()), 'office_browser');
      };
      expect(browserSelected(remoteHead, officeHead)).toBe(false);
      mkdirSync(path.join(root, 'docs'), { recursive: true });
      renameSync(officePath, path.join(root, 'docs/moved.md'));
      const movedHead = commit();
      expect(browserSelected(officeHead, movedHead)).toBe(false);
      writeFileSync(officePath, 'Office fixture\n');
      const restoredHead = commit();
      rmSync(officePath);
      const deletedHead = commit();
      expect(browserSelected(restoredHead, deletedHead)).toBe(false);

      // Additions, both rename endpoints and deletions drive the advisory output.
      const colabPath = path.join(root, 'extensions/tmt-page/contracts/vectors/fixture.json');
      mkdirSync(path.dirname(colabPath), { recursive: true });
      writeFileSync(colabPath, '{}\n');
      const colabHead = commit();
      const colabSelected = (baseHead: string, nextHead: string) => {
        const output = capture();
        runCiScope([baseHead, nextHead], { cwd: root, stdout: output, stderr: capture() });
        return outputs(output.text()).colab_harness;
      };
      expect(colabSelected(deletedHead, colabHead)).toBe('true');
      const movedColab = path.join(root, 'docs/colab-fixture.json');
      renameSync(colabPath, movedColab);
      const movedColabHead = commit();
      expect(colabSelected(colabHead, movedColabHead)).toBe('true');
      renameSync(movedColab, colabPath);
      const restoredColabHead = commit();
      expect(colabSelected(movedColabHead, restoredColabHead)).toBe('true');
      rmSync(colabPath);
      const deletedColabHead = commit();
      expect(colabSelected(restoredColabHead, deletedColabHead)).toBe('true');
      mkdirSync(path.join(root, 'site'), { recursive: true });
      writeFileSync(path.join(root, 'site/unrelated.md'), 'Unrelated\n');
      const unrelatedHead = commit();
      expect(colabSelected(deletedColabHead, unrelatedHead)).toBe('false');
      // A path no component rule maps fails safe to the whole Pages browser suite.
      writeFileSync(path.join(root, 'docs/unmapped.md'), 'Unmapped\n');
      const unmappedHead = commit();
      expect(colabSelected(unrelatedHead, unmappedHead)).toBe('true');

      expect(() => runCiScope(['only-one'], { cwd: root, stdout, stderr })).toThrow(
        'exact base and head'
      );
      runCiScope(['gate', 'true', 'success'], { cwd: root, stdout, stderr });
      expect(() => runCiScope(['gate', 'true', 'failure'], { cwd: root, stdout, stderr })).toThrow(
        'did not complete successfully'
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
      rmSync(`${root}-summary.md`, { force: true });
    }
  }, 5000);

  function withLockfileDiff(
    before: string,
    after: string,
    inspect: (root: string, base: string, head: string) => void
  ) {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-scope-lock-'));
    const { git, commit } = fixtureGit(root);
    try {
      git(['init', '--quiet']);
      mkdirSync(path.join(root, 'typescript'));
      const lockPath = path.join(root, 'typescript/pnpm-lock.yaml');
      writeFileSync(lockPath, before);
      const base = commit();
      writeFileSync(lockPath, after);
      inspect(root, base, commit());
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }

  it.each([
    ['false', 'an unrelated importer changes', lockFixture(), lockFixture('2.0.0')],
    [
      'true',
      'a transitive package integrity changes',
      lockFixture('2.0.0'),
      lockFixture('2.0.0', 'sha512-changed'),
    ],
  ])(
    'sets colab_app=%s when %s in a Git lockfile diff',
    (expected, _change, before, after) => {
      withLockfileDiff(before, after, (root, base, head) => {
        const stdout = capture();
        const stderr = capture();
        runCiScope([base, head], { cwd: root, stdout, stderr });
        const fallback = stderr
          .text()
          .split('\n')
          .find((line) => line.startsWith('Pages app lockfile fallback'));
        expect(fallback, fallback ?? 'Expected a real lockfile comparison').toBeUndefined();
        expect(outputs(stdout.text())).toMatchObject({
          colab_app: expected,
          colab_served: expected,
          colab_chrome: 'true',
          colab_harness: 'true',
        });
      });
    },
    5000
  );

  it('starts Ruby once before every hosted run of the lockfile tests (#9501)', () => {
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
    const flags = "'ruby', ['-rpsych', '-rjson',";
    expect(read('typescript/scripts/ci-scope.mjs')).toContain(flags);
    const runs =
      /ci-scope\.test\.ts|--project=tooling|hosted-test\.mjs run-ts|repeat-runs\.mjs run$/m;
    const found: string[] = [];
    for (const name of readdirSync(new URL('../../../.github/workflows', import.meta.url))) {
      for (const job of read(`.github/workflows/${name}`).split(/\n {2}(?=[\w-]+:\n)/)) {
        const steps = job.split('\n      - ');
        const test = steps.findIndex((step) => runs.test(step.replace(/^ *#.*$/gm, '')));
        if (test < 0) continue;
        found.push(`${name}:${job.split(':')[0]}`);
        const prepare = steps.findIndex((step) => /^ +run: ruby -rpsych -rjson -e /m.test(step));
        expect(prepare, found.at(-1)).toBeGreaterThan(0);
        expect(prepare, found.at(-1)).toBeLessThan(test);
      }
    }
    expect(found.sort()).toEqual([
      'ci.yml:code-quality',
      'ci.yml:unit-tooling',
      'hosted-test.yml:typescript',
      'repeat-runs.yml:repeat',
    ]);
  });

  it.each([
    [
      'timeout',
      { status: null, signal: 'SIGKILL', error: Object.assign(new Error(), { code: 'ETIMEDOUT' }) },
      /Ruby parser timed out \(ETIMEDOUT\) after \d+ ms \(status none, signal SIGKILL\)/,
    ],
    [
      'spawn error',
      { status: null, error: Object.assign(new Error(), { code: 'ENOENT' }) },
      /Ruby parser spawn error ENOENT after \d+ ms \(status none, signal none\)/,
    ],
    [
      'exit status',
      { status: 1, stderr: 'Psych parse error' },
      /Ruby parser did not exit successfully after \d+ ms \(status 1, signal none\); stderr: Psych parse error/,
    ],
    [
      'untrusted stderr',
      { stderr: '\u001b[31m::warning::\u001b[0m\n<script>' + 'x'.repeat(350) },
      /Ruby parser wrote stderr after \d+ ms \(status 0, signal none\); stderr: &#58;&#58;warning&#58;&#58; &#60;script&#62;x+\.\.\./,
    ],
    [
      'closure error',
      { stdout: '[{},{}]' },
      /Lockfile parse or closure failed: Expected a lockfile scalar/,
    ],
  ] as const)(
    'records the %s lockfile fallback without changing stdout',
    (_kind, result, reason) => {
      withLockfileDiff(lockFixture(), lockFixture('2.0.0'), (root, base, head) => {
        const stdout = capture();
        const stderr = capture();
        const summaryFile = path.join(root, 'summary.md');
        let calls = 0;
        runCiScope([base, head], {
          cwd: root,
          stdout,
          stderr,
          summaryFile,
          parseLockfiles: () => {
            calls += 1;
            return { status: 0, signal: null, stdout: '', stderr: '', ...result };
          },
        });
        expect(calls).toBe(1);
        expect(outputs(stdout.text())).toMatchObject({
          colab_app: 'true',
          colab_chrome: 'true',
          colab_harness: 'true',
        });
        expect(stdout.text()).not.toContain('fallback');
        const diagnostic = stderr
          .text()
          .split('\n')
          .filter((line) => line.startsWith('Pages app lockfile fallback'));
        expect(diagnostic).toHaveLength(1);
        expect(diagnostic[0]).toMatch(reason);
        expect(diagnostic[0].length).toBeLessThan(400);
        expect(diagnostic[0]).not.toContain('::warning::');
        expect(diagnostic[0]).not.toContain('<script>');
        expect(readFileSync(summaryFile, 'utf8')).toBe(stderr.text());
      });
    }
  );

  it.each([
    'extensions/tmt-page/typescript/colab-client/src/index.ts',
    'extensions/tmt-page/typescript/colab-client/test/differential.mjs',
    'extensions/tmt-page/typescript/colab-client/package.json',
    'go/internal/pagemodel/browser_test.go',
    'go/internal/pagemodel/object.go',
    'go/go.mod',
    'go/go.sum',
    'extensions/tmt-page/contracts/vectors/ed25519-829.jsonl',
    '.github/workflows/page-browser.yml',
    'typescript/pnpm-lock.yaml',
  ])('selects the advisory Pages harness for %s', (file) => {
    expect(selectColabHarness([file])).toBe(true);
    expect(selectColabHarness(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-page/typescript/colab-client-other/src/index.ts',
    'extensions/tmt-page/rust/tmt-colab-model-other/src/lib.rs',
    'go/internal/pagemodel-other/browser_test.go',
    'extensions/tmt-page/contracts/vectors-other/model.json',
    'extensions/tmt-page/rust/tmt-colab/src/main.rs',
    'extensions/tmt-page/contracts/colab-v1.md',
    'extensions/tmt-remote/typescript/remote-client/src/index.ts',
    'extensions/tmt-office/typescript/apps/office/src/main.tsx',
    'typescript/scripts/ci-scope.mjs',
    'typescript/pnpm-lock.yaml.backup',
    'rust/Cargo.lock',
    'rust/Cargo.toml',
    '.github/workflows/ci.yml',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select advisory Pages work for %s', (file) => {
    expect(selectColabHarness([file])).toBe(false);
  });

  it.each([
    'extensions/tmt-page/typescript/app/src/annotation-input.tsx',
    'extensions/tmt-page/typescript/app/e2e/fold.spec.ts',
    'extensions/tmt-page/typescript/app/vite.config.ts',
    'extensions/tmt-page/typescript/colab-client/src/index.ts',
    'design/browser-ui/src/static.css',
    'design/browser-ui/docs/tui/catalog.ts',
    '.github/workflows/page-browser.yml',
    '.github/actions/apt-install/cached/action.yml',
    '.github/actions/install-chromium-deps/action.yml',
    'typescript/pnpm-lock.yaml',
    'go/internal/adapters/pages/serve/assets.go',
    'go/internal/adapters/pages/pagecheck/catalog.json',
    'go/internal/clistyle/theme.go',
    'go/internal/pagecmd/settings.go',
    'extensions/tmt-page/scripts/page-ui-names.json',
  ])('selects the advisory Pages app component suite for %s', (file) => {
    expect(selectColabApp([file])).toBe(true);
    expect(selectColabChrome([file])).toBe(true);
    expect(selectColabApp(['.agents/skills/tmt-dev/references/development.md', file])).toBe(true);
  });

  it.each([
    'design/browser-ui/docs/tui/README.md',
    'design/browser-ui/docs/tui/browser.spec.ts',
    'design/browser-ui/docs/tui/playwright.config.ts',
  ])('leaves standalone TUI docs inputs with the existing required selectors: %s', (file) => {
    expect(selectColabApp([file])).toBe(false);
    expect(selectColabChrome([file])).toBe(true);
    expect(selectBrowserUi([file])).toBe(true);
  });

  // #7354: the Pages bundle compiles remote-client's `registered-doors` and every file it imports.
  // Each of them selects the Pages app and chrome suites; the rest of remote-client does not.
  it('selects the Pages app suites for every remote-client file the Pages bundle compiles', () => {
    const base = 'extensions/tmt-remote/typescript/remote-client/src';
    const compiled = new Set<string>();
    const visit = (file: string) => {
      if (compiled.has(file)) return;
      compiled.add(file);
      const text = readFileSync(new URL(`../../../${base}/${file}`, import.meta.url), 'utf8');
      for (const specifier of imports(file, text))
        if (specifier.startsWith('./')) visit(specifier.slice(2).replace(/\.js$/, '.ts'));
    };
    visit('registered-doors.ts');
    expect([...compiled].sort()).toEqual([
      'browser-store.ts',
      'registered-doors.ts',
      'registry-catalog.ts',
    ]);
    for (const file of compiled) {
      expect(selectColabApp([`${base}/${file}`]), file).toBe(true);
      expect(selectColabChrome([`${base}/${file}`]), file).toBe(true);
    }
    for (const file of [
      `${base}/browser.ts`,
      'extensions/tmt-remote/typescript/remote-client/test/registered-doors.test.ts',
      'extensions/tmt-remote/typescript/remote-client/e2e/digest-page.spec.ts',
    ]) {
      expect(selectColabApp([file]), file).toBe(false);
      expect(selectColabChrome([file]), file).toBe(false);
    }
  });

  const lock = lockFixture();
  it.each([
    [
      'a linked workspace specifier change',
      lock.replace('"direct":{"specifier":"1.0.0"', '"direct":{"specifier":"^1.0.0"'),
    ],
    ['a settings change', lock.replace('"autoInstallPeers":true', '"autoInstallPeers":false')],
    ['new overrides', lock.replace('"settings":', '"overrides":{"unused":"1.0.0"},"settings":')],
    [
      'new patches',
      lock.replace('"settings":', '"patchedDependencies":{"unused":"unused.patch"},"settings":'),
    ],
    ['a duplicate key', lock.replace('"settings":{', '"settings":{},"settings":{')],
    ['an absent app importer', lock.replace('../extensions/tmt-page/typescript/app', '../unknown')],
    ['an absent linked importer', lock.replace('"../design/browser-ui"', '"../unknown"')],
    ['malformed YAML', 'not: [yaml'],
  ])(
    'keeps Pages selected for %s',
    (_change, variant) => {
      expect(colabAppLockfilesDiffer(lock, variant)).toBe(true);
    },
    5000
  );

  it('recognizes an unchanged app closure in the repository lockfile', () => {
    const current = readFileSync(new URL('../../pnpm-lock.yaml', import.meta.url), 'utf8');
    expect(colabAppLockfilesDiffer(current, current)).toBe(false);
  }, 5000);

  it('keeps Chrome selected and honors direct Pages and resolution inputs', () => {
    const paths = ['typescript/pnpm-lock.yaml'];
    expect(selectColabChrome(paths)).toBe(true);
    expect(
      selectColabApp([...paths, 'typescript/pnpm-workspace.yaml'], undefined, () => false)
    ).toBe(true);
    expect(
      selectColabApp([...paths, 'design/browser-ui/docs/tui/catalog.ts'], undefined, () => false)
    ).toBe(true);
  });

  it.each([
    'extensions/tmt-page/typescript/app-other/src/index.ts',
    'extensions/tmt-page/rust/tmt-colab/src/main.rs',
    'extensions/tmt-page/rust/tmt-colab-model/src/lib.rs',
    'extensions/tmt-page/contracts/colab-v1.md',
    'extensions/tmt-remote/typescript/remote-client/src/index.ts',
    'typescript/pnpm-lock.yaml.backup',
    '.github/workflows/ci.yml',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select the advisory Pages app component suite for %s', (file) => {
    expect(selectColabApp([file])).toBe(false);
  });

  it('runs the component shard-model guard before merge when a Pages spec change skips Unit tests', () => {
    // #4128: a new component spec can push the modeled shard wall past its guard. Pages
    // spec changes are not full scope, so Unit tests skip; Code quality must run it.
    const spec = 'extensions/tmt-page/typescript/app/e2e/brand-new.spec.ts';
    expect(selectColabApp([spec])).toBe(true);
    expect(selectNativeScope([spec])).not.toBe('full');
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const quality = ci.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    expect(quality.split('    steps:\n')[0]).not.toContain('native_scope');
    const checks = quality
      .split('      - name: Run code quality checks\n')[1]
      .split('      - name:')[0];
    expect(checks).not.toMatch(/continue-on-error|\n\s+if:/);
    expect(checks).toContain('test/tooling/colab-component-shards.test.ts');
  });

  it.each([
    '.github/workflows/page-browser.yml',
    'extensions/tmt-page/typescript/app/package.json',
    'extensions/tmt-page/typescript/app/vite.config.ts',
    'go/scripts/build-colab.sh',
    'go/cmd/tmt-page/main.go',
    'go/internal/pagecmd/serve.go',
    'go/internal/adapters/pages/serve/assets.go',
    'go/internal/adapters/pages/serve/server.go',
    'go/internal/adapters/pages/serve/ipc.go',
    'go/internal/adapters/pages/serve/door.go',
    'go/internal/adapters/pages/serve/assets.go',
    'go/internal/adapters/pages/serve/readers.go',
    'extensions/tmt-page/typescript/app/public/reader.html',
    'extensions/tmt-page/typescript/app/src/reader-link.ts',
    'extensions/tmt-page/typescript/app/src/reader-main.tsx',
    'extensions/tmt-page/typescript/app/src/reader.ts',
    'extensions/tmt-page/typescript/app/e2e/served.spec.ts',
    'extensions/tmt-page/typescript/app/src/index.tsx',
    'extensions/tmt-page/typescript/app/acceptance/page-save.spec.ts',
    'design/browser-ui/src/browser-shell.tsx',
  ])('selects the native served job for %s', (file) => {
    expect(selectColabServed([file])).toBe(true);
    expect(selectColabServed(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-remote/typescript/remote-client/package.json',
    'go/internal/adapters/pages/serve/readers_test.go',
    'design/browser-ui/docs/tui/browser.spec.ts',
    'design/browser-ui/docs/tui/playwright.config.ts',
    'design/browser-ui/docs/tui/README.md',
    '.github/workflows/ci.yml',
    '.agents/skills/tmt-dev/references/development.md',
  ])('does not select the native served job for %s', (file) => {
    expect(selectColabServed([file])).toBe(false);
  });

  it('does not select the native served job for an empty diff', () => {
    expect(selectColabServed([])).toBe(false);
  });

  // The chrome fixture mounts the real router and pages, so any app input selects the gating job,
  // alongside the four native files that build, serve and check the fallback chrome.
  it.each([
    'go/scripts/build-colab.sh',
    'go/internal/adapters/pages/serve/ipc.go',
    'go/internal/adapters/pages/serve/assets.go',
    'go/internal/adapters/pages/serve/assets_test.go',
    'extensions/tmt-page/typescript/app/e2e/chrome.spec.ts',
    'extensions/tmt-page/typescript/app/src/colab-header.tsx',
    'extensions/tmt-page/typescript/app/src/home.tsx',
    'design/browser-ui/src/list.tsx',
    'typescript/pnpm-lock.yaml',
    '.github/workflows/ci.yml',
    '.github/workflows/page-browser.yml',
  ])('selects the gating Pages chrome spec for %s', (file) => {
    expect(selectColabChrome([file])).toBe(true);
    expect(selectColabChrome(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-page/rust/tmt-colab/src/sync.rs',
    'extensions/tmt-page/rust/tmt-colab/src/serve_release.rs',
    'extensions/tmt-page/rust/tmt-colab/src/deploy_declaration.rs',
    'extensions/tmt-page/rust/tmt-colab/tests/state.rs',
    'extensions/tmt-remote/typescript/remote-client/src/browser.ts',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select the Pages chrome spec for %s', (file) => {
    expect(selectColabChrome([file])).toBe(false);
  });

  it('does not select the Pages chrome spec for an empty diff', () => {
    expect(selectColabChrome([])).toBe(false);
  });

  it('requires mapped ownership and does not expand empty Pages app scope', () => {
    expect(selectColabApp([])).toBe(false);
    const map = parseComponentMap(
      JSON.stringify({ components: { cli: { owns: ['.'] } }, rules: [] })
    );
    expect(selectColabApp(['extensions/tmt-page/typescript/app/src/index.ts'], map)).toBe(false);
  });

  it('requires mapped Pages ownership and does not expand empty advisory scope', () => {
    expect(selectColabHarness([])).toBe(false);
    const map = parseComponentMap(
      JSON.stringify({
        components: { cli: { owns: ['.'] } },
        rules: [],
      })
    );
    expect(
      selectColabHarness(['extensions/tmt-page/typescript/colab-client/src/index.ts'], map)
    ).toBe(false);
  });

  describe('selection history from a one-commit checkout', () => {
    let root: string;
    let origin: string;
    let fork: string;
    let base: string;
    let head: string;
    let lockHead: string;
    let unrelated: string;
    const gitConfig = {
      GIT_CONFIG_GLOBAL: '/dev/null',
      GIT_CONFIG_SYSTEM: '/dev/null',
      GIT_ALLOW_PROTOCOL: 'file',
    };
    const env = { ...process.env, ...gitConfig };
    const git = (cwd: string, ...args: string[]) =>
      runPackedCommand('git', args, { cwd, env }).trim();
    const commit = (files: Record<string, string>) => {
      for (const [file, text] of Object.entries(files)) {
        mkdirSync(path.dirname(path.join(origin, file)), { recursive: true });
        writeFileSync(path.join(origin, file), text);
      }
      git(origin, 'add', '.');
      git(origin, 'commit', '--quiet', '-m', 'fixture');
      return git(origin, 'rev-parse', 'HEAD');
    };
    const checkout = (name: string, source: string, sha: string) => {
      const clone = path.join(root, name);
      git(root, 'init', '--quiet', clone);
      git(clone, 'remote', 'add', 'origin', `file://${source}`);
      git(clone, 'fetch', '--quiet', '--no-tags', '--depth=1', 'origin', sha);
      git(clone, '-c', 'advice.detachedHead=false', 'checkout', '--quiet', 'FETCH_HEAD');
      return clone;
    };
    const run = (args: string[], cwd: string) => {
      let output = '';
      let evidence = '';
      runCiScope(args, {
        cwd,
        stdout: { write: (text) => void (output += text) },
        stderr: { write: (text) => void (evidence += text) },
      });
      return { output, evidence };
    };
    const ci = '.github/workflows/ci.yml';
    const lock = 'typescript/pnpm-lock.yaml';
    // Only the gallery and selector jobs participate in this comparison. Keep the
    // changing bytes in a third job, independent of the real workflow's size.
    const workflow =
      'on: push\njobs:\n  changes:\n    steps: []\n  browser-ui:\n    steps: []\n  other:\n    name: ';
    // Build the six-commit local remote once. Each scenario fetches into its own shallow repo.
    beforeAll(() => {
      root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-history-'));
      origin = path.join(root, 'origin');
      git(root, 'init', '--quiet', '--initial-branch=main', origin);
      git(origin, 'config', 'user.name', 'TMT Test');
      git(origin, 'config', 'user.email', 'test@example.invalid');
      git(origin, 'config', 'uploadpack.allowFilter', 'true');
      git(origin, 'config', 'uploadpack.allowAnySHA1InWant', 'true');
      fork = commit({
        [ci]: `${workflow}fork\n`,
        [lock]: lockFixture('1.0.0'),
        'old.txt': 'old fork\n',
      });
      base = commit({
        [ci]: `${workflow}base\n`,
        [lock]: lockFixture('1.1.0'),
        'old.txt': 'old base\n',
      });
      git(origin, 'checkout', '--quiet', '-b', 'topic', fork);
      commit({ [ci]: `${workflow}topic\n`, 'old.txt': 'old topic\n' });
      head = commit({ 'README.md': 'head\n' });
      git(origin, 'checkout', '--quiet', '-b', 'lockfile', fork);
      lockHead = commit({ [lock]: lockFixture('2.0.0') });
      git(origin, 'checkout', '--quiet', '-b', 'unrelated', fork);
      unrelated = commit({ 'unrelated.txt': 'unrelated\n' });
      git(origin, 'tag', 'unrelated-tag');

      git(origin, 'update-ref', 'refs/remotes/origin/main', base);
    });
    afterAll(() => rmSync(root, { recursive: true, force: true }));
    beforeEach(() => {
      for (const [key, value] of Object.entries(gitConfig)) vi.stubEnv(key, value);
      vi.stubEnv('GIT_NO_LAZY_FETCH', undefined);
    });
    afterEach(() => {
      vi.unstubAllEnvs();
    });

    it.each(['pull-request', 'merge-group'])('hydrates only the compared files for %s', (mode) => {
      const args = [mode === 'merge-group' ? mode : base, head];
      const clone = checkout(mode, origin, head);
      expect(run(['fetch-history', ...args], clone)).toEqual({ output: '', evidence: '' });
      expect(git(clone, 'rev-parse', '--is-shallow-repository')).toBe('false');
      expect(git(clone, 'rev-parse', 'refs/remotes/origin/main')).toBe(base);
      expect(git(clone, 'merge-base', '--all', base, head)).toBe(fork);
      // Inspect all objects in one Git process without fetching any missing blobs.
      const compared = [fork, base, head].flatMap((rev) => [rev + ':' + ci, rev + ':' + lock]);
      const missing = [fork + ':old.txt', unrelated];
      const types = runPackedCommand('git', ['cat-file', '--batch-check=%(objecttype)'], {
        cwd: clone,
        env: { ...env, GIT_NO_LAZY_FETCH: '1' },
        input: [...compared, ...missing].join('\n') + '\n',
      });
      expect(types.trim().split('\n')).toEqual([
        ...compared.map(() => 'blob'),
        ...missing.map((object) => object + ' missing'),
      ]);
      expect(git(clone, 'tag')).toBe('');
      // With lazy fetches off, selection equals the one that reads the complete repository.
      vi.stubEnv('GIT_NO_LAZY_FETCH', '1');
      const selection = run(args, clone);
      expect(selection).toEqual(run(args, origin));
      expect(selection.output).toContain('browser_ui=false\n');
    });

    // An old file that cannot be read fails the fetch, and a repeated run completes it. Selection
    // itself never reads such a file as unchanged: it selects the suite that it otherwise skips.
    it.each(['base-lock', 'fork-lock', 'fork-ci'])(
      'fails closed then recovers a missing %s blob',
      (name) => {
        const tip = name === 'fork-ci' ? head : lockHead;
        const rev = name === 'base-lock' ? base : fork;
        const [file, output] = name === 'fork-ci' ? [ci, 'browser_ui'] : [lock, 'colab_app'];
        const blob = git(origin, 'rev-parse', `${rev}:${file}`);
        const object = path.join(origin, '.git/objects', blob.slice(0, 2), blob.slice(2));
        const clone = checkout(name, origin, tip);
        const selected = () => {
          vi.stubEnv('GIT_NO_LAZY_FETCH', '1');
          const { output: text } = run([base, tip], clone);
          vi.stubEnv('GIT_NO_LAZY_FETCH', undefined);
          return text;
        };
        renameSync(object, `${object}.gone`);
        try {
          expect(() => run(['fetch-history', base, tip], clone)).toThrow(`${rev}:${file}`);
          expect(selected()).toContain(`${output}=true\n`);
        } finally {
          renameSync(`${object}.gone`, object);
        }
        run(['fetch-history', base, tip], clone);
        expect(selected()).toContain(`${output}=false\n`);
      }
    );

    it('selects a file absent at the old commit', () => {
      git(origin, 'checkout', '--quiet', '--orphan', 'bare', fork);
      git(origin, 'rm', '--quiet', '-r', '-f', '.');
      const bare = commit({ 'README.md': 'bare\n' });
      const added = commit({ [ci]: workflow + 'added\n' });
      const addition = checkout('addition', origin, added);
      run(['fetch-history', bare, added], addition);
      vi.stubEnv('GIT_NO_LAZY_FETCH', '1');
      expect(run([bare, added], addition).output).toContain('browser_ui=true\n');
    });

    it('rejects a missing commit before selection', () => {
      const absent = '0'.repeat(40);
      expect(() => run(['fetch-history', base, absent], checkout('absent', origin, head))).toThrow(
        'Selection history fetch failed'
      );
    });
    it('rejects a still shallow history before selection', () => {
      const cut = path.join(root, 'cut');
      git(root, 'clone', '--quiet', '--depth=1', `file://${origin}`, cut, '--branch=main');
      git(cut, 'config', 'uploadpack.allowFilter', 'true');
      expect(() =>
        run(['fetch-history', 'merge-group', base], checkout('from-cut', cut, base))
      ).toThrow('still shallow');
    });
    it('requires exact commit arguments', () => {
      for (const args of [[], [base], ['merge-group'], [base, 'main'], [base, head, head]])
        expect(() => run(['fetch-history', ...args], origin)).toThrow('Expected exact commit SHAs');
    });
  });

  it.each(['ci.yml', 'page-browser.yml'])(
    'fetches the selection history before %s selects, without lazy reads',
    (file) => {
      const workflow = readFileSync(
        new URL(`../../../.github/workflows/${file}`, import.meta.url),
        'utf8'
      );
      const job = workflow.split('\n  changes:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
      expect(job).toContain('uses: actions/checkout@v4');
      expect(job).not.toContain('fetch-depth');
      const steps = job.split(/\n {6}- /).slice(1);
      const field = (step: string, name: string) =>
        new RegExp(`^ *${name}: (.*)$`, 'm').exec(step)?.[1];
      const selections = steps.filter((step) =>
        /ci-scope\.mjs (?:merge-group )?"\$(?:BASE|HEAD)_SHA"/.test(field(step, 'run') ?? '')
      );
      expect(selections).toHaveLength(file === 'ci.yml' ? 2 : 1);
      for (const step of selections) {
        const history = steps[steps.indexOf(step) - 1];
        expect(step).toContain('GIT_NO_LAZY_FETCH: 1\n');
        expect(field(history, 'timeout-minutes')).toBe('3');
        for (const name of ['if', 'BASE_SHA', 'HEAD_SHA'])
          expect(field(history, name)).toBe(field(step, name));
        expect(field(history, 'run')).toBe(
          field(step, 'run')
            ?.replace('node ', 'sh scripts/retry-command.sh 3 5 node ')
            .replace('ci-scope.mjs ', 'ci-scope.mjs fetch-history ')
            .replace(' >> "$GITHUB_OUTPUT"', '')
        );
      }
    }
  );

  /** Builds a commit graph in one Git process and runs the selector in it. */
  const selectionGraph = <Name extends string>(
    history: Record<Name, readonly [string | null, ...(string | readonly [string, string])[]]>
  ) => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-queue-'));
    const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' };
    const git = (args: string[]) => runPackedCommand('git', args, { cwd: root, env });
    // Only changed paths matter to the selector, so a commit writes its name as distinct content
    // (including edits), unless the file comes with its own.
    const importHistory = () => {
      const marks = new Map<string, number>();
      const commands = [];
      for (const [name, [parent, ...files]] of Object.entries<(typeof history)[Name]>(history)) {
        const mark = marks.size + 1;
        marks.set(name, mark);
        commands.push(
          `commit refs/heads/${name}`,
          `mark :${mark}`,
          'committer TMT Test <test@example.invalid> 1700000000 +0000',
          `data ${name.length}`,
          name,
          ...(parent ? [`from :${marks.get(parent)}`] : [])
        );
        for (const file of files) {
          const [target, text] = typeof file === 'string' ? [file, name] : file;
          commands.push(`M 100644 inline ${target}`, `data ${text.length}`, text);
        }
        commands.push('', `get-mark :${mark}`);
      }
      const result = spawnSync('git', ['fast-import', '--quiet', '--done'], {
        cwd: root,
        env,
        input: [...commands, 'done', ''].join('\n'),
        encoding: 'utf8',
        timeout: 5000,
      });
      expect(result.status, result.stderr).toBe(0);
      const ids = result.stdout.trim().split('\n');
      expect(ids).toHaveLength(marks.size);
      return Object.fromEntries(
        Array.from(marks, ([name, mark]) => [name, ids[mark - 1]])
      ) as Record<Name, string>;
    };
    const select = (args: string[], cwd = root) => {
      let output = '';
      let evidence = '';
      runCiScope(args, {
        cwd,
        stdout: {
          write: (text) => {
            output += text;
          },
        },
        stderr: {
          write: (text) => {
            evidence += text;
          },
        },
      });
      return {
        evidence,
        outputs: Object.fromEntries(
          output
            .trim()
            .split('\n')
            .map((line) => line.split('='))
        ),
      };
    };
    return { root, env, git, importHistory, select };
  };

  it('selects cumulative merge-group endpoints and fails closed when the diff is unreadable', () => {
    const { root, env, git, importHistory, select } = selectionGraph({
      base: [null, 'README.md'],
      first: ['base', '.agents/first.md'],
      docs: ['first', '.agents/second.md'],
      ops: ['docs', 'extensions/tmt-ops/rust/tmt-ops/src/main.rs'],
      shared: ['ops', 'unknown-input'],
      office: ['shared', 'extensions/tmt-office/rust/tmt-office/src/main.rs'],
      chromeHead: ['office', 'go/scripts/build-colab.sh'],
      galleryHead: ['base', 'design/browser-ui/gallery/main.tsx'],
      browser: ['base', 'extensions/tmt-page/typescript/app/src/style.css'],
      browserTip: ['browser', 'extensions/tmt-page/typescript/app/e2e/reader-editor.spec.ts'],
      native: ['browserTip', 'skills/native.md'],
      browserOnlyTip: ['native', 'extensions/tmt-page/typescript/app/test/reader.test.ts'],
      contract: ['base', 'extensions/tmt-page/contracts/colab-v1.md'],
      vector: ['contract', 'extensions/tmt-page/contracts/vectors/fixture.json'],
      contractTip: ['vector', 'extensions/tmt-page/contracts/colab-v1.md'],
      workspace: ['base', 'go/go.mod', 'go/go.sum'],
      siteTip: ['workspace', 'site/src/chapters/start.mdx'],
      goOps: ['base', 'go/internal/ops/fixture.go'],
      goTui: ['base', 'go/internal/tui/fixture.go'],
      core: ['base', 'skills/fixture.md'],
    });
    try {
      // HEAD must point at the divergent core tip for the real shallow clone below.
      git(['init', '--quiet', '--initial-branch=core']);
      const {
        base,
        docs,
        ops,
        shared,
        office,
        chromeHead,
        galleryHead,
        browserTip,
        native,
        browserOnlyTip,
        contract,
        vector,
        contractTip,
        workspace,
        siteTip,
        goOps,
        goTui,
        core,
      } = importHistory();
      git(['update-ref', 'refs/remotes/origin/main', base]);
      const docsRun = select(['merge-group', docs]);
      expect(docsRun.outputs).toMatchObject({
        native: 'false',
        native_scope: 'none',
        go_tests: 'false',
        e2e_shard_1: '',
        e2e_shard_2: '',
        e2e_shard_3: '',
      });
      expect(docsRun.evidence).toContain(`${base.slice(0, 12)}..${docs.slice(0, 12)}`);
      expect(docsRun.evidence).toContain('.agents/first.md');
      expect(docsRun.evidence).toContain('.agents/second.md');
      const docsPr = select([base, docs]).outputs;
      expect(docsRun.outputs).toEqual(docsPr);
      const opsRun = select(['merge-group', ops]);
      expect(opsRun.outputs).toMatchObject({
        native: 'true',
        native_scope: 'ops',
        go_tests: 'false',
        e2e_shard_2: '',
        e2e_shard_3: '',
      });
      expect(opsRun.outputs.e2e_shard_1).toBe(
        'ops.e2e.test.ts ops-chat.e2e.test.ts ops-reminder.e2e.test.ts claude-channel.e2e.test.ts'
      );
      const opsPr = select([base, ops]).outputs;
      expect(opsRun.outputs).toEqual(opsPr);
      const full = select(['seed']).outputs;
      expect(full.go_tests).toBe('true');
      expect(select(['full']).outputs).toMatchObject({});
      expect(select([shared, office]).outputs).toMatchObject({});
      expect(select(['merge-group', office]).outputs).toMatchObject({
        colab_harness: 'false',
        colab_app: 'false',
        colab_served: 'false',
        colab_acceptance: 'false',
      });
      expect(select(['merge-group', shared]).outputs).toEqual(full);
      git(['update-ref', 'refs/remotes/origin/main', docs]);
      const empty = select(['merge-group', docs]);
      git(['update-ref', 'refs/remotes/origin/main', base]);
      expect(empty.outputs).toEqual({
        ...full,
        colab_container: 'true',
        colab_power_cut: 'true',
        colab_worker: 'true',
        native_notices: 'true',
        wire_contracts: 'true',
      });
      expect(empty.evidence).toContain('diff is empty; using full verification');
      for (const args of [
        ['merge-group', '0'.repeat(40)],
        ['merge-group', '--help'],
        ['merge-group', base, docs],
        ['merge-group'],
      ]) {
        const fallback = select(args);
        expect(fallback.outputs).toEqual({
          ...full,
          colab_container: 'true',
          colab_power_cut: 'true',
          colab_worker: 'true',
          native_notices: 'true',
          wire_contracts: 'true',
        });
        expect(fallback.evidence).toContain('diff unreadable; using full verification');
      }
      const chromeQueue = select(['merge-group', chromeHead]);
      expect(chromeQueue.outputs.colab_chrome).toBe('true');
      expect(chromeQueue.outputs.colab_container).toBe('true');
      expect(docsRun.outputs.colab_container).toBe('false');
      expect(docsRun.outputs.colab_power_cut).toBe('false');
      expect(select(['main-full']).outputs.colab_container).toBe('true');
      expect(select(['main-full']).outputs.colab_power_cut).toBe('true');
      expect(select(['seed']).outputs.colab_container).toBe('false');
      expect(select(['seed']).outputs.colab_power_cut).toBe('false');
      // The PR range holds unknown-input and Office paths, which fail safe to every Pages browser
      // job; only PRs run page-browser.yml, so the queue selects none of it and matches otherwise.
      const noColabBrowser = {
        colab_harness: 'false',
        colab_app: 'false',
        colab_served: 'false',
        colab_acceptance: 'false',
      };
      const chromePr = select([base, chromeHead]).outputs;
      expect(chromePr).toMatchObject({
        colab_harness: 'true',
        colab_app: 'true',
        colab_served: 'true',
        colab_acceptance: 'true',
      });
      expect(chromeQueue.outputs).toEqual({ ...chromePr, ...noColabBrowser });
      expect(chromeQueue.evidence).toContain('Pages cross-screen chrome spec selection');
      expect(select(['full']).outputs.colab_chrome).toBe('false');
      expect(select(['seed']).outputs.colab_chrome).toBe('false');
      expect(select(['merge-group', galleryHead]).outputs.browser_ui).toBe('true');
      expect(select([base, galleryHead]).outputs.browser_ui).toBe('true');
      expect(select(['full']).outputs.browser_ui).toBe('true');
      expect(select(['seed']).outputs.browser_ui).toBe('false');
      expect(select(['merge-group', browserTip]).outputs).toMatchObject({
        native_scope: 'none',
        colab_app: 'false',
      });
      expect(select([base, browserTip]).outputs).toMatchObject({
        native_scope: 'none',
        colab_app: 'true',
      });
      expect(select([native, browserOnlyTip]).outputs.native_scope).toBe('none');
      const browserQueue = select(['merge-group', browserOnlyTip]);
      expect(browserQueue.outputs.native_scope).toBe('full');
      expect(browserQueue.evidence).toContain('skills/native.md');
      expect(select(['merge-group', contract]).outputs.native_scope).toBe('none');
      expect(select([vector, contractTip]).outputs.native_scope).toBe('none');
      const contractQueue = select(['merge-group', contractTip]);
      expect(contractQueue.outputs.native_scope).toBe('full');
      expect(contractQueue.evidence).toContain(
        'extensions/tmt-page/contracts/vectors/fixture.json'
      );
      // The earlier queued workspace change selects native, even when HEADGREEN's last tip is site-only.
      // The old event-base range contains no native files: this is the causal negative control.
      const siteOnly = select([workspace, siteTip]);
      expect(siteOnly.outputs.native_scope).toBe('none');
      expect(siteOnly.outputs.native_notices).toBe('false');
      const pending = select(['merge-group', siteTip]);
      expect(siteOnly.outputs.colab_container).toBe('false');
      expect(siteOnly.outputs.colab_power_cut).toBe('false');
      expect(pending.outputs).toEqual({
        ...full,
        native_notices: 'true',
        wire_contracts: 'true',
        colab_container: 'true',
        colab_power_cut: 'true',
        colab_worker: 'true',
      });
      expect(pending.evidence).toContain(`${base.slice(0, 12)}..${siteTip.slice(0, 12)}`);
      for (const file of ['go/go.mod', 'go/go.sum']) {
        expect(pending.evidence).toContain(file);
      }
      git(['update-ref', '-d', 'refs/remotes/origin/main']);
      const absentTarget = select(['merge-group', siteTip]);
      expect(absentTarget.outputs).toEqual({
        ...full,
        colab_container: 'true',
        colab_power_cut: 'true',
        colab_worker: 'true',
        native_notices: 'true',
        wire_contracts: 'true',
      });
      expect(absentTarget.evidence).toContain('diff unreadable; using full verification');
      git(['update-ref', 'refs/remotes/origin/main', base]);
      // Each Go-only PR and its merge group retain the Ops inventory and require Go tests.
      for (const tip of [goOps, goTui]) {
        for (const args of [
          [base, tip],
          ['merge-group', tip],
        ]) {
          expect(select(args).outputs).toMatchObject({
            native_scope: 'ops',
            scoped_unit_tests: 'true',
            go_tests: 'true',
          });
        }
      }
      // Divergent target/head histories use their common ancestor, excluding target-only work.
      git(['update-ref', 'refs/remotes/origin/main', core]);
      expect(select(['merge-group', docs]).outputs.native_scope).toBe('none');
      expect(select([core, docs]).outputs.native_scope).toBe('none');
      // A real shallow checkout lacks the base object: it must not become an empty/none diff.
      const shallow = path.join(root, 'shallow');
      git([
        '-c',
        'advice.detachedHead=false',
        'clone',
        '--quiet',
        '--depth=1',
        `file://${root}`,
        shallow,
      ]);
      const fallback = select(['merge-group', core], shallow);
      expect(fallback.outputs).toEqual({
        ...full,
        colab_container: 'true',
        colab_power_cut: 'true',
        colab_worker: 'true',
        native_notices: 'true',
        wire_contracts: 'true',
      });
      expect(fallback.evidence).toContain('diff unreadable; using full verification');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }, 5000);

  it('selects the light queue by the setting on main, and whole suites by every path', () => {
    const setting = '.github/merge-queue.json';
    const migrations = 'go/internal/adapters/storage/migrations.go';
    const { root, git, importHistory, select } = selectionGraph({
      base: [null, 'README.md'],
      own: ['base', [setting, '{"light": true}']],
      no: ['base', [setting, '{"light": false}']],
      text: ['base', [setting, '{"light": "true"}']],
      broken: ['base', [setting, '{']],
      nothing: ['base', [setting, 'null']],
      noTip: ['no', 'unknown-input'],
      textTip: ['text', 'unknown-input'],
      brokenTip: ['broken', 'unknown-input'],
      nothingTip: ['nothing', 'unknown-input'],
      quick: ['own', 'go/internal/ops/fixture.go'],
      store: ['own', migrations],
      storeTip: ['store', 'go/internal/ops/fixture.go'],
      team: ['own', 'go/internal/adapters/workspace/snapshot_version_test.go'],
      teamTip: ['team', 'go/internal/ops/fixture.go'],
      teamStore: ['team', migrations],
      unknown: ['own', 'unknown-input'],
      docs: ['own', '.agents/x.md'],
      pull: ['base', migrations],
    });
    try {
      git(['init', '--quiet', '--initial-branch=core']);
      const at = importHistory();
      const main = (commit: string) => git(['update-ref', 'refs/remotes/origin/main', commit]);
      main(at.base);
      const full = select(['seed']).outputs;
      expect(select(['merge-group', at.own]).outputs).toEqual(full);
      for (const [off, tip] of [
        [at.no, at.noTip],
        [at.text, at.textTip],
        [at.broken, at.brokenTip],
        [at.nothing, at.nothingTip],
      ]) {
        main(off);
        expect(select(['merge-group', tip]).outputs).toEqual(full);
      }
      main(at.own);
      const light = {
        colab_chrome: 'false',
        colab_container: 'false',
        colab_power_cut: 'false',
        browser_ui: 'false',
        native_notices: 'false',
        e2e_shard_1: '',
        e2e_shard_2: '',
        e2e_shard_3: '',
        native_scope: 'queue',
        go_tests: 'false',
        queue_workspace: 'false',
        scoped_unit_tests: 'false',
      };
      const quick = select(['merge-group', at.quick]);
      expect(quick.outputs).toMatchObject(light);
      expect(quick.evidence).toContain('Light merge queue: quick checks. Main runs everything');
      // The whole group counts, not only its last pull request.
      expect(select(['merge-group', at.storeTip]).outputs).toMatchObject({
        ...light,
        go_tests: 'true',
      });
      const team = select(['merge-group', at.teamTip]);
      expect(team.outputs).toMatchObject({ ...light, queue_workspace: 'true' });
      expect(team.evidence).toContain('all workspace tests (queue-workspace: `');
      // All Go tests contain the workspace package, so it does not run twice.
      expect(select(['merge-group', at.teamStore]).outputs).toMatchObject({
        ...light,
        go_tests: 'true',
      });
      expect(select(['merge-group', at.unknown]).outputs).toMatchObject({
        ...light,
        native_scope: 'queue-release',
        go_tests: 'true',
        scoped_unit_tests: 'true',
      });
      expect(select(['merge-group', at.docs]).outputs.native_scope).toBe('none');
      // A pull request keeps its full checks, and a group without a readable diff the full queue.
      expect(select([at.own, at.store]).outputs).toEqual(select([at.base, at.pull]).outputs);
      expect(select([at.own, at.team]).outputs.queue_workspace).toBe('false');
      expect(select(['merge-group', at.own]).outputs).toEqual(
        select(['merge-group', '0'.repeat(40)]).outputs
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('propagates gate failure to the command exit instead of only returning a boolean', () => {
    const script = fileURLToPath(new URL('../../scripts/ci-scope.mjs', import.meta.url));
    const options = { cwd: tmpdir(), env: process.env };
    expect(runPackedCommand(process.execPath, [script, 'gate', 'true', 'success'], options)).toBe(
      ''
    );
    expect(() =>
      runPackedCommand(process.execPath, [script, 'gate', 'true', 'skipped'], options)
    ).toThrow('Selected CI work did not complete successfully');
  });
});

describe('required CI gate', () => {
  it('records go/VERSION before Cargo has created the target profile', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const command = workflow
      .split('      - name: Record the Go CLI version\n')[1]
      .split('        run: |\n')[1]
      .split('\n      - ')[0];
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-version-profile-'));
    try {
      mkdirSync(path.join(root, 'go'));
      writeFileSync(path.join(root, 'go/VERSION'), '5.0.0-alpha.123\n');
      for (const target of [
        'x86_64-unknown-linux-musl',
        'aarch64-unknown-linux-musl',
        'aarch64-apple-darwin',
      ]) {
        const result = spawnSync(
          'bash',
          ['-eo', 'pipefail', '-c', command.replaceAll('${{ matrix.target }}', target)],
          {
            cwd: root,
            encoding: 'utf8',
            env: { ...process.env, PATH: `${root}${path.delimiter}${process.env.PATH}` },
          }
        );
        expect(result.status, result.stderr).toBe(0);
        expect(
          readFileSync(path.join(root, 'rust', 'target', target, 'release/version.txt'), 'utf8')
        ).toBe('5.0.0-alpha.123\n');
      }
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('collects only current debug process binaries with or without a stale release directory', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const pack = workflow
      .split('      - name: Pack the process-test executables\n')[1]
      .split('\n      - ')[0];
    const command = pack.match(/^ +find .* -maxdepth 1 -type f -perm -u\+x$/m)![0];
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-process-profile-'));
    try {
      for (const profile of ['debug', 'release']) {
        mkdirSync(path.join(root, profile));
        writeExecutable(path.join(root, profile, 'tmt-remote'), '#!/bin/sh\n', 0o755);
        const result = spawnSync('bash', ['-c', command], { cwd: root, encoding: 'utf8' });
        expect(result.status, result.stderr).toBe(0);
        expect(result.stdout).toBe('debug/tmt-remote\n');
      }
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('accepts only successful selected work or explicitly unselected skipped work', () => {
    expect(ciGatePasses('true', ['success', 'success'])).toBe(true);
    expect(ciGatePasses('false', ['skipped', 'skipped'])).toBe(true);
  });

  it.each(['failure', 'cancelled', 'skipped', '', 'unknown'])(
    'rejects selected result %s',
    (result) => {
      expect(ciGatePasses('true', ['success', result])).toBe(false);
    }
  );

  it('rejects missing selection/results and contradictions rather than claiming a pass', () => {
    expect(ciGatePasses('', ['skipped'])).toBe(false);
    expect(ciGatePasses('true', [])).toBe(false);
    expect(ciGatePasses('false', ['success'])).toBe(false);
    expect(ciGatePasses('false', ['failure'])).toBe(false);
  });

  it.each([
    {
      selection: 'Office only',
      office: ['true', ['success', 'success']] as const,
      native: ['false', ['skipped', 'skipped', 'skipped', 'skipped', 'skipped']] as const,
    },
    {
      selection: 'native only',
      office: ['false', ['skipped']] as const,
      native: ['true', ['success', 'success', 'success', 'success', 'success', 'success']] as const,
    },
    {
      selection: 'Office and native',
      office: ['true', ['success', 'success']] as const,
      native: ['true', ['success', 'success', 'success', 'success', 'success', 'success']] as const,
    },
    {
      selection: 'neither',
      office: ['false', ['skipped']] as const,
      native: ['false', ['skipped', 'skipped', 'skipped', 'skipped', 'skipped']] as const,
    },
  ])('accepts the complete $selection partition result', ({ office, native }) => {
    expect(ciGatePasses(native[0], [...native[1]])).toBe(true);
  });

  /** The results of the nine native jobs, all `success` unless overridden. */
  const native = (overrides: Record<string, string> = {}) => ({
    nativeProcess: 'success',
    unitTests: 'success',
    e2eShard1: 'success',
    e2eShard2: 'success',
    e2eShard3: 'success',
    runtimeBuild: 'success',
    packedInstall: 'success',
    macosRuntimeBuild: 'success',
    macosPackedInstall: 'success',
    ...overrides,
  });
  const allSkipped = {
    nativeProcess: 'skipped',
    unitTests: 'skipped',
    e2eShard1: 'skipped',
    e2eShard2: 'skipped',
    e2eShard3: 'skipped',
    runtimeBuild: 'skipped',
    packedInstall: 'skipped',
    macosRuntimeBuild: 'skipped',
    macosPackedInstall: 'skipped',
  };
  const opsRun = native({
    unitTests: 'success',
    e2eShard2: 'skipped',
    e2eShard3: 'skipped',
    runtimeBuild: 'success',
    packedInstall: 'skipped',
    macosRuntimeBuild: 'skipped',
    macosPackedInstall: 'skipped',
  });

  it.each([
    ['full', native()],
    ['ops', opsRun],
    ['none', allSkipped],
  ])('accepts exactly the %s native results', (scope, expected) => {
    expect(nativeGatePasses(scope, expected, 'true')).toBe(true);
  });

  it.each([
    ['full', native({ unitTests: 'skipped' }), 'a skipped job that must run'],
    ['full', native({ packedInstall: 'failure' }), 'a failed job'],
    ['full', native({ packedInstall: 'cancelled' }), 'a cancelled job'],
    ['full', native({ e2eShard2: 'skipped' }), 'a skipped second E2E shard'],
    ['full', native({ e2eShard1: 'failure' }), 'a failed first E2E shard'],
    ['ops', { ...opsRun, unitTests: 'skipped' }, 'required Unit tests'],
    ['ops', { ...opsRun, e2eShard1: 'skipped' }, 'a skipped E2E shard'],
    ['ops', { ...opsRun, e2eShard2: 'success' }, 'a second E2E shard that must be skipped'],
    ['ops', { ...opsRun, nativeProcess: 'skipped' }, 'a skipped native contract'],
    ['ops', { ...opsRun, runtimeBuild: 'skipped' }, 'a required runtime build'],
    ['ops', { ...opsRun, e2eShard1: 'failure' }, 'a failed E2E shard'],
    ['none', { ...allSkipped, nativeProcess: 'success' }, 'work when nothing was selected'],
    ['unknown', native(), 'an unknown scope'],
    ['', allSkipped, 'an empty scope'],
    ['office', opsRun, 'a component without scoped checks'],
    ['ops', { ...opsRun, packedInstall: '' }, 'an empty result'],
  ])('rejects %s with %o (%s)', (scope, actual) => {
    expect(nativeGatePasses(scope, actual, 'true')).toBe(false);
  });

  it('allows exactly the macOS omissions on merge groups and rejects missing evidence', () => {
    const queue = native({ macosRuntimeBuild: 'skipped', macosPackedInstall: 'skipped' });
    expect(nativeGatePasses('full', queue, 'false')).toBe(true);
    expect(nativeGatePasses('full', queue, 'true')).toBe(false);
    expect(nativeGatePasses('full', native(), 'false')).toBe(false);
    for (const [job, expected] of Object.entries(queue)) {
      for (const result of ['success', 'skipped', 'failure', 'cancelled', '', undefined]) {
        if (result === expected) continue;
        expect(nativeGatePasses('full', { ...queue, [job]: result }, 'false')).toBe(false);
      }
    }
    for (const macos of ['', 'unknown', undefined]) {
      expect(nativeGatePasses('full', queue, macos as string)).toBe(false);
      expect(nativeGatePasses('none', allSkipped, macos as string)).toBe(false);
      expect(nativeGatePasses('ops', opsRun, macos as string)).toBe(false);
    }
    expect(nativeGatePasses('ops', opsRun, 'false')).toBe(true);
    expect(nativeGatePasses('none', allSkipped, 'false')).toBe(true);
  });

  it('rejects missing native results rather than claiming a pass', () => {
    expect(nativeGatePasses('full', {} as never, 'true')).toBe(false);
    expect(nativeGatePasses('none', undefined as never, 'true')).toBe(false);
    const { e2eShard2: _missing, ...withoutShard } = native();
    expect(nativeGatePasses('full', withoutShard as never, 'true')).toBe(false);
  });
  describe('Docker E2E gate', () => {
    it.each([
      ['full', 'success', 'success', 'success'],
      ['ops', 'success', 'skipped', 'skipped'],
      ['none', 'skipped', 'skipped', 'skipped'],
    ])('requires all three exact results for %s', (scope, e2eShard1, e2eShard2, e2eShard3) => {
      const results = { e2eShard1, e2eShard2, e2eShard3 };
      expect(e2eGatePasses(scope, results)).toBe(true);
      expect(e2eGatePasses('', results)).toBe(false);
      expect(e2eGatePasses('unknown', results)).toBe(false);
      for (const [key, expected] of Object.entries(results)) {
        for (const value of ['success', 'skipped', 'cancelled', 'failure', '', undefined]) {
          if (value === expected) continue;
          expect(e2eGatePasses(scope, { ...results, [key]: value }), key).toBe(false);
        }
      }
    });

    it('rejects results that are not there at all', () => {
      expect(e2eGatePasses('full', {} as never)).toBe(false);
      expect(e2eGatePasses('full', { e2eShard1: 'success' } as never)).toBe(false);
      expect(e2eGatePasses('none', undefined as never)).toBe(false);
    });

    it('gates Native process contracts on its build and selected shards, failing closed', () => {
      const all = (result: string) => PROCESS_JOBS.map(() => result);
      const scoped = ['success', 'success', 'skipped', 'skipped'];
      expect(PROCESS_JOBS).toHaveLength(4);
      for (const [scope, expected] of [
        ['full', all('success')],
        ['ops', scoped],
        ['none', all('skipped')],
      ] as const) {
        expect(processGatePasses(scope, expected)).toBe(true);
        for (const at of expected.keys())
          for (const result of ['success', 'skipped', 'failure', 'cancelled', ''])
            if (result !== expected[at]) {
              const results = expected.map((value, index) => (index === at ? result : value));
              expect(processGatePasses(scope, results), `${scope} ${results.join(' ')}`).toBe(
                false
              );
            }
        expect(processGatePasses(scope, expected.slice(1))).toBe(false);
        expect(processGatePasses(scope, [...expected, expected[0]!])).toBe(false);
      }
      expect(processGatePasses('', all('skipped'))).toBe(false);
      expect(processGatePasses('unknown', scoped)).toBe(false);
      // A scoped component that names no native tests skips all four jobs.
      const map = {
        components: [
          { name: 'quiet', scopedChecks: { nativeTests: [], e2eFiles: [], unitTests: false } },
        ],
      } as never;
      expect(processGatePasses('quiet', all('skipped'), map)).toBe(true);
      expect(processGatePasses('quiet', scoped, map)).toBe(false);
      const io = () => ({
        cwd: fileURLToPath(new URL('../../../', import.meta.url)),
        stdout: { write: () => {} },
        stderr: { write: () => {} },
      });
      runCiScope(['gate-process', 'full', ...all('success')], io());
      for (const last of ['skipped', 'failure', 'cancelled'])
        expect(() =>
          runCiScope(['gate-process', 'full', 'success', 'success', 'success', last], io())
        ).toThrow('native process jobs');
      expect(() =>
        runCiScope(['gate-process', 'full', 'success', 'success', 'success'], io())
      ).toThrow('native process jobs');
    });

    it('fails the command with the same rules, and needs exactly three shard results', () => {
      const io = () => ({
        cwd: fileURLToPath(new URL('../../../', import.meta.url)),
        stdout: { write: () => {} },
        stderr: { write: () => {} },
      });
      runCiScope(['gate-e2e', 'full', 'true', 'success', 'success', 'success'], io());
      runCiScope(['gate-e2e', 'ops', 'true', 'success', 'skipped', 'skipped'], io());
      runCiScope(['gate-e2e', 'none', 'false', 'skipped', 'skipped', 'skipped'], io());
      for (const args of [
        ['gate-e2e', 'full', 'true', 'success', 'skipped', 'success'],
        ['gate-e2e', 'full', 'true', 'success', 'success'],
        ['gate-e2e', 'full', 'true', 'success', 'success', 'success', 'success'],
        ['gate-e2e', 'none', 'false', 'success', 'skipped', 'skipped'],
        ['gate-e2e', 'full', 'true', 'success', 'success', 'cancelled'],
        ['gate-e2e', 'full', 'true', 'success', 'success', 'skipped'],
        ['gate-e2e', '', 'true', 'skipped', 'skipped', 'skipped'],
      ]) {
        expect(() => runCiScope(args, io()), args.join(' ')).toThrow('Docker E2E shards');
      }
      // The aggregate excuses skipped shards only for the selector's explicit `false`.
      runCiScope(['gate-e2e', 'full', 'false', 'skipped', 'skipped', 'skipped'], io());
      runCiScope(['gate-e2e', 'ops', 'false', 'skipped', 'skipped', 'skipped'], io());
      for (const selected of ['true', '', 'skipped', 'unknown'])
        expect(
          () => runCiScope(['gate-e2e', 'full', selected, 'skipped', 'skipped', 'skipped'], io()),
          selected
        ).toThrow('Docker E2E shards');
      for (const result of ['failure', 'cancelled', 'success', ''])
        for (const shard of [0, 1, 2]) {
          const results = [0, 1, 2].map((at) => (at === shard ? result : 'skipped'));
          expect(
            () => runCiScope(['gate-e2e', 'full', 'false', ...results], io()),
            results.join(' ')
          ).toThrow('Docker E2E shards');
        }
      const queueResults = [
        'success',
        'success',
        'success',
        'success',
        'success',
        'success',
        'success',
        'skipped',
        'skipped',
      ];
      runCiScope(['gate-native', 'false', 'full', 'true', ...queueResults], io());
      for (const macos of ['true', '', 'unknown']) {
        expect(() =>
          runCiScope(['gate-native', macos, 'full', 'true', ...queueResults], io())
        ).toThrow('native CI work');
      }
      expect(() =>
        runCiScope(['gate-native', 'false', 'full', 'true', ...queueResults.slice(1)], io())
      ).toThrow('native CI work');
      runCiScope(['gate-native', 'true', 'ops', 'true', ...Object.values(opsRun)], io());
      expect(() =>
        runCiScope(
          [
            'gate-native',
            'true',
            'full',
            'true',
            'success',
            'success',
            'success',
            'success',
            'skipped',
            'success',
            'success',
            'success',
            'success',
          ],
          io()
        )
      ).toThrow('native CI work');
      const replaced = (results: readonly string[], at: number, value: string) =>
        results.map((result, index) => (index === at ? value : result));
      const withoutE2e = [2, 3, 4].reduce<string[]>(
        (results, at) => replaced(results, at, 'skipped'),
        queueResults
      );
      runCiScope(['gate-native', 'false', 'full', 'false', ...withoutE2e], io());
      for (const [selected, results] of [
        ['true', withoutE2e],
        ['', withoutE2e],
        ['false', queueResults],
        ['false', replaced(withoutE2e, 3, 'failure')],
        ['false', replaced(withoutE2e, 4, 'cancelled')],
        ['false', replaced(withoutE2e, 0, 'skipped')],
      ] as const)
        expect(() =>
          runCiScope(['gate-native', 'false', 'full', selected, ...results], io())
        ).toThrow('native CI work');
    });
  });

  it('fails both stable aggregates when selector output is unavailable', () => {
    expect(ciGatePasses('', ['skipped'])).toBe(false);
    expect(ciGatePasses('', ['skipped', 'skipped', 'skipped', 'skipped', 'skipped'])).toBe(false);
  });

  it('keeps all PR runtime rows but skips only the separate macOS jobs on merge groups', () => {
    const workflow = readFileSync(
      fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
      'utf8'
    );
    const job = (name: string) => {
      const start = workflow.indexOf(`\n  ${name}:\n`);
      expect(start).toBeGreaterThan(0);
      const next = workflow.slice(start + 1).search(/\n {2}[a-z0-9-]+:\n/);
      return workflow.slice(start, next < 0 ? undefined : start + 1 + next);
    };
    const build = job('native-runtime-build');
    const macBuild = job('native-runtime-build-macos');
    const packed = job('packed-native-install');
    const macPacked = job('packed-native-install-macos');
    expect(build.match(/- target: (.+)/g)).toEqual([
      '- target: x86_64-unknown-linux-musl',
      '- target: aarch64-unknown-linux-musl',
    ]);
    expect(macBuild.match(/- target: (.+)/g)).toEqual(['- target: aarch64-apple-darwin']);
    expect(packed.match(/- label: (.+)/g)).toEqual([
      '- label: Linux glibc + musl x64',
      '- label: Linux glibc + musl arm64',
    ]);
    expect(packed).toContain('scripts/run-native-verification.sh');
    expect(packed).toContain('docker run --rm --init --network none');
    expect(packed).not.toContain('matrix.container');
    expect(packed.match(/if: runner.os == 'Linux'/g)).toHaveLength(4);
    expect(macPacked.match(/- label: (.+)/g)).toEqual(['- label: macOS arm64']);
    expect(macBuild).toContain(
      "if: needs.changes.outputs.macos == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    expect(macPacked).toContain(
      "if: needs.changes.outputs.macos == 'true' && needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    expect(macPacked).toContain('needs: [changes, native-runtime-build-macos]');
    expect(packed).toContain('needs: [changes, native-runtime-build]');
    expect(build).toContain('steps: &native-runtime-build-steps');
    expect(macBuild).toContain('steps: *native-runtime-build-steps');
    expect(packed).toContain('steps: &packed-native-install-steps');
    expect(macPacked).toContain('steps: *packed-native-install-steps');
    for (const section of [build, macBuild]) {
      expect(section).toContain('name: Build native runtime (${{ matrix.target }})');
    }
    for (const section of [packed, macPacked]) {
      expect(section).toContain('name: Packed install (${{ matrix.label }})');
    }
    const gate = job('native-install-gate');
    expect(gate).toContain('MACOS_SELECTED: ${{ needs.changes.outputs.macos }}');
    for (const name of ['native-runtime-build-macos', 'packed-native-install-macos']) {
      expect(gate).toContain(`        ${name},`);
    }
  });

  it('runs the shipped Go shards and verifies standalone smoke results before merge', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const job = (id: string) => workflow.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
    const tests = job('go-tests');
    const beforeMerge = "github.event_name == 'pull_request' || github.event_name == 'merge_group'";
    expect(tests).toContain(
      `fromJSON((${beforeMerge}) && '["nativecompat"]' || contains(needs.changes.outputs.reused, '|go-tests-nativecompat|') && '["standalone"]' || '["standalone","nativecompat"]')`
    );
    // race-shards.py ORDINARY_SHARDS, in order; the workspace budget step runs beside the last.
    const shards = ['cli-0', 'cli-1', 'cli-2', 'cli-3', 'rest-0', 'rest-1', 'rest-2'];
    expect(tests).toContain(
      `        shard:\n${shards.map((shard) => `          - ordinary-${shard}\n`).join('')}`
    );
    expect(tests).toContain("if: ${{ !cancelled() && matrix.shard == 'ordinary-rest-2' }}");
    // The sharing tests run beside the other shard (race-shards.py ORDINARY_REST_STEPS).
    expect(tests).toContain(
      "- name: Pages sharing tests\n        if: ${{ !cancelled() && matrix.flavour == 'nativecompat' && matrix.shard == 'ordinary-rest-0' }}\n"
    );
    // Two halves at once: a file is in the first or, whatever its name, in the other (#9720).
    const sharing = tests.split('name: Pages sharing tests')[1]!;
    expect(sharing).toContain('first=$(grep -E "$half" <<< "$files")\n');
    expect(sharing).toContain('other=$(grep -vE "$half" <<< "$files")\n');
    expect(sharing).toMatch(/share \$first .* & pid=\$!\n/);
    expect(sharing).toMatch(/share \$other \|\| status=\$\?\n\s+wait "\$pid" \|\| status=\$\?\n/);
    expect(sharing).toContain('exit "$status"\n');
    expect(tests).toContain('ORDINARY_TAGS=nativecompat');
    expect(tests).toContain(
      "uses: ./.github/actions/apt-install/cached\n        with:\n          family: shell\n          save: ${{ github.event_name == 'push' && matrix.flavour == 'standalone' && matrix.shard == 'ordinary-cli-0' }}"
    );
    expect(tests).toContain('packages: tmux zsh');
    const checks = job('go-checks');
    const trial = checks.split('name: Trial build tests')[1]!.split('\n      - ')[0]!;
    // Only a light merge group leaves these two to main.
    const heavy = "!startsWith(needs.changes.outputs.native_scope, 'queue')";
    expect(trial.match(/if: .*/g)).toEqual([`if: \${{ ${heavy} }}`]);
    expect(trial).toContain('-tags nativecompat,trial');
    expect(trial).toContain('./internal/home ./internal/adapters/install');
    expect(trial).toContain('./internal/cli ./internal/adapters/storage');
    expect(tests).toContain("GO_SPLIT_CONCURRENT: 'true'");
    const race = job('go-race');
    expect(race).not.toContain('matrix:');
    expect(race).toContain("CGO_ENABLED: '1'");
    expect(race).toContain('ORDINARY_TAGS=nativecompat python3 scripts/race-shards.py concurrent');
    expect(race).toContain(
      "if: github.event_name != 'pull_request' && github.event_name != 'merge_group'"
    );
    expect(race).toContain('race-standalone.json');
    const warm = race
      .split('      - name: Warm the archive fixture build cache')[1]!
      .split('\n      - ')[0]!;
    expect(warm).not.toContain('if:');
    expect(warm).toContain('go build -o /dev/null ./cmd/tmt');
    expect(warm).toContain('go build -tags nativecompat -o /dev/null ./cmd/tmt');
    expect(race.indexOf(warm)).toBeLessThan(race.indexOf('scripts/race-shards.py concurrent'));
    const smoke = checks.split('name: Standalone smoke')[1]!.split('\n      - ')[0]!;
    expect(smoke).toContain(
      `if: github.event_name == 'pull_request' || (github.event_name == 'merge_group' && ${heavy})`
    );
    expect(smoke).toContain('TestDefaultRootIsolatedFlavorIgnoresLegacyRoots');
    expect(smoke).toContain('TestChildEnvPinsTheIsolatedRoot');
    expect(smoke).toContain('TestVersionWithoutInjectionIsTheFlavorDevVersion');
    expect(smoke).toContain('grep -q "^--- PASS: $name "');
    expect(smoke).not.toContain('-tags');
  });

  it('separates CGO modes and schedules the full race suite with its collector on main', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const go = readFileSync(new URL('../../../.github/workflows/go.yml', import.meta.url), 'utf8');
    const job = (workflow: string, id: string) =>
      workflow.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
    for (const id of ['go-checks', 'go-tests']) {
      expect(job(ci, id)).toContain("CGO_ENABLED: '0'");
      expect(job(ci, id)).not.toMatch(/CGO_ENABLED: '1'|go test -race/);
    }
    expect(ci).not.toContain('GO_FULL_RACE');
    expect(go).toContain("schedule:\n    - cron: '37 2 * * *'");
    const fullRace = "github.event_name == 'schedule' || inputs.race == 'full'";
    expect(go).toMatch(
      /workflow_dispatch:\n    inputs:\n      race:\n        description: .+\n        type: choice\n        options: \[concurrent, full\]\n        default: concurrent\n/
    );
    expect(go.split('\njobs:\n')[0]).not.toContain('GO_FULL_RACE');
    expect(job(go, 'test')).not.toContain('GO_FULL_RACE');
    expect(job(go, 'race-shard')).toContain('GO_FULL_RACE: &full-race ${{ ' + fullRace + ' }}');
    for (const id of ['race-nativecompat', 'race'])
      expect(job(go, id)).toContain('GO_FULL_RACE: *full-race');
    for (const id of ['race-shard', 'race-nativecompat', 'race']) {
      expect(job(go, id)).toContain(
        "github.event_name == 'schedule' && github.ref == 'refs/heads/main'"
      );
      if (id !== 'race') {
        expect(job(go, id)).toContain("CGO_ENABLED: '1'");
        if (id === 'race-shard') {
          expect(job(go, id)).toContain(
            `shard: \${{ fromJSON((${fullRace}) && '["cli-0","cli-1","cli-2","cli-3","api-0","api-1","storage-0","storage-1","page-0","page-1","serve-0","serve-1","serve-2","pagecmd-0","pagecmd-1","pagecmd-2","remainder-0","remainder-1","workspace"]' || '["concurrent"]') }}`
          );
        }
      }
    }
    for (const id of ['test', 'dist'])
      expect(job(go, id)).toContain("github.event_name != 'schedule'");
    const report = job(go, 'report-nightly');
    expect(report).toContain(
      "if: failure() && github.event_name == 'schedule' && github.ref == 'refs/heads/main'\n"
    );
    const reporter = readFileSync(
      new URL('../../../.github/workflows/report-scheduled-failure.yml', import.meta.url),
      'utf8'
    );
    expect(reporter).toContain(
      "if: (github.event_name == 'schedule' || github.event_name == 'workflow_run') && github.ref == 'refs/heads/main'"
    );
    expect(reporter).toContain('concurrency: scheduled-failure-${{ github.workflow }}');
    expect(reporter).toContain('<!-- nightly-go-race -->');
    expect(reporter).toContain('<!-- nightly-colab-stress -->');
    expect(reporter).not.toContain('actions/checkout');
    expect(reporter).toContain('gh api --method PATCH');
    expect(reporter).toContain('gh api --method POST');
    expect(report).toContain('needs: [race, page-store-benchmark]\n');
    const benchmark = job(go, 'page-store-benchmark');
    expect(benchmark).toContain(
      "if: (github.event_name == 'schedule' && github.ref == 'refs/heads/main') || (github.event_name == 'workflow_dispatch' && !inputs.release_prepare)\n"
    );
    expect(benchmark).toContain("-bench '^BenchmarkPageStore$' -benchtime 1x ");
    expect(ci).not.toContain('BenchmarkPageStore');
    expect(report).toContain('uses: ./.github/workflows/report-scheduled-failure.yml');
    expect(report).toContain('issues: write');
  });

  it('keeps trimpath across workflows and native version overrides', () => {
    for (const [name, overrides] of [
      ['ci', 3],
      ['go', 1],
      ['remote-pairing', 0],
    ] as const) {
      const workflow = readFileSync(
        new URL(`../../../.github/workflows/${name}.yml`, import.meta.url),
        'utf8'
      );
      expect(workflow).toMatch(/^env:\n  GOFLAGS: -trimpath$/m);
      const assignments = workflow.match(/GOFLAGS=[^\n]+/g) ?? [];
      expect(assignments).toHaveLength(overrides);
      for (const assignment of assignments) {
        expect(assignment).toContain(
          '-trimpath -ldflags=-X=github.com/tmt-ninja/tmt/go/internal/cli.Version='
        );
      }
    }
  });

  it('shares the Go test cache but permits only the main push race job to save it', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const go = readFileSync(new URL('../../../.github/workflows/go.yml', import.meta.url), 'utf8');
    const hosted = readFileSync(
      new URL('../../../.github/workflows/hosted-test.yml', import.meta.url),
      'utf8'
    );
    const prefix =
      "go-ci-v3-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('go/go.mod', 'go/go.sum') }}";
    const repeated = readFileSync(
      new URL('../../../.github/workflows/repeat-runs.yml', import.meta.url),
      'utf8'
    );
    // Where each step starts, and the anchor its workflow's other jobs reuse, if any do.
    for (const [workflow, start, anchor] of [
      [ci, '&go-cache-restore', 'go-cache-restore'],
      [go, '&go-cache-restore', 'go-cache-restore'],
      [hosted, '&go-cache', 'go-cache'],
      [repeated, 'name: Restore Go modules and build cache'],
    ]) {
      const restore = workflow!.split(` - ${start}\n`)[1]!.split('\n      - ')[0]!;
      expect(restore).toContain('uses: actions/cache/restore@v4');
      // A saved exact key would pin every job to that day's sources. Only the dated prefix:
      // an entry named like the bare prefix would win over every dated one.
      expect(restore).toContain(`key: ${prefix}-newest\n`);
      expect(restore).toContain(`restore-keys: ${prefix}-`);
      expect(restore).not.toContain('restore-keys: |');
      if (anchor) expect(workflow).toContain(`      - *${anchor}`);
    }
    const writer = ci.split('\n  go-race:\n')[1]!.split('\n  unit-tests:')[0]!;
    expect(writer).toContain(`PREFIX: ${prefix}\n`);
    expect(writer).toContain('run: echo "key=$PREFIX-$(date -u +%F)" >> "$GITHUB_OUTPUT"');
    expect(writer).toContain('lookup-only: true');
    const unsaved =
      "if: github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-today.outcome == 'success' && steps.go-today.outputs.cache-hit != 'true'\n";
    expect(writer).toContain(`${unsaved}        uses: actions/cache/save@v4`);
    // The shards compile without cgo, so the saved cache must hold their packages too.
    const saves = writer.split(unsaved);
    expect(saves).toHaveLength(3);
    expect(saves[1]).toContain(
      "env:\n          CGO_ENABLED: '0'\n        # The restore tests build tmt-ops without the tag (#9733).\n        run: |\n          go list -export -deps -test -tags nativecompat ./... > /dev/null\n          go list -export -deps ./cmd/tmt-ops > /dev/null\n"
    );
    expect(saves[1]).toContain('name: Save Go modules and build cache');
    const key = 'key: ${{ steps.go-day.outputs.key }}';
    expect(writer.split(key)).toHaveLength(3);
    expect(ci.split(key)).toHaveLength(3);
    expect(go).not.toContain(key);
  });

  it('shares the native cache only between Linux x64 builds and saves only on main push', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const job = (id: string) => ci.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
    const producer = job('native-process-build');
    const restore = producer.split(' - &go-native-cache-restore\n')[1]!.split('\n      - ')[0]!;
    expect(restore).toContain("if: runner.os == 'Linux' && runner.arch == 'X64'");
    expect(restore).toContain('uses: actions/cache/restore@v4');
    expect(restore).toContain(
      "key: go-native-ci-v1-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('go/go.mod', 'go/go.sum') }}"
    );
    expect(restore).not.toContain('restore-keys');
    const save = producer.split(' - name: Save Go modules and trimpath build cache\n')[1]!;
    expect(save).toContain(
      "if: github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-native-cache.outputs.cache-primary-key != '' && steps.go-native-cache.outputs.cache-hit != 'true'\n        uses: actions/cache/save@v4"
    );
    const paths = ['~/go/pkg/mod', '~/.cache/go-build'];
    for (const step of [restore, save]) {
      expect(step.split('path: |\n')[1]!.split('\n          key:')[0]!.trim().split(/\s+/)).toEqual(
        paths
      );
    }
    const key = 'key: ${{ steps.go-native-cache.outputs.cache-primary-key }}';
    expect(save).toContain(key);
    expect(ci.split(key)).toHaveLength(2);
    expect(job('native-runtime-build')).toContain(' - *go-native-cache-restore');
    expect(ci.split(' - *go-native-cache-restore')).toHaveLength(2);
    for (const id of ['go-checks', 'go-tests', 'go-race'])
      expect(job(id)).toContain('go-cache-restore');
  });

  it('keeps exact unit consumer selection, source discovery and report verification behind one required context', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const job = (id: string) => workflow.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
    const tooling = job('unit-tooling'),
      shell = job('unit-release'),
      release = job('unit-release'),
      gate = job('unit-tests');
    expect(tooling).toContain(`name: ${UNIT_CONSUMER_NAMES.tooling}\n`);
    expect(shell).toContain('name: Shell and release subprocess tests');
    for (const consumer of [tooling, shell]) {
      expect(consumer).toContain('needs: [changes, native-runtime-build]');
      expect(consumer).toContain('runs-on: ubuntu-latest');
      expect(consumer).toContain('timeout-minutes: 15');
    }
    expect(tooling).not.toContain('apt-install');
    expect(tooling).not.toContain('packages:');
    expect(shell).toContain('packages: zsh');
    expect(tooling).not.toContain('unit-test-consumers.mjs collect');
    expect(tooling).toContain('pnpm test:run --project=tooling --maxWorkers=3');
    expect(shell).toContain('pnpm test:run --project=shell --maxWorkers=1');
    expect(release).toContain('needs: [changes, native-runtime-build]');
    expect(release).toContain('runs-on: ubuntu-latest');
    expect(release).toContain('timeout-minutes: 15');
    expect(release).toContain('pnpm test:run --project=release --maxWorkers=2');
    for (const [consumer, step] of [
      [job('code-quality'), 'Run code quality checks'],
      [tooling, 'Run retained developer tooling tests'],
      [release, 'Run release subprocess tests'],
    ] as const) {
      const prepare = consumer.indexOf(
        'working-directory: typescript/test/fixtures/cargo\n        run: env -u RUSTUP_TOOLCHAIN cargo --version'
      );
      expect(prepare).toBeGreaterThan(0);
      expect(consumer.indexOf('name: ' + step)).toBeGreaterThan(prepare);
      expect(consumer).not.toContain('cargo fetch --locked');
    }
    for (const [group, consumer] of [
      ['tooling', tooling],
      ['shell', shell],
      ['release', release],
    ]) {
      expect(consumer).toContain(`unit-test-consumers.mjs context ${group}`);
      expect(consumer).toContain('--reporter=./scripts/unit-test-consumers.mjs');
      expect(consumer).toContain(`UNIT_TEST_EVIDENCE: \${{ runner.temp }}/unit-${group}`);
      expect(consumer).toContain(`name: unit-${group}-\${{ github.run_id }}`);
      expect(consumer).toContain('overwrite: true');
      expect(consumer).toContain('if: always()');
      expect(gate).toContain(`name: unit-${group}-\${{ github.run_id }}`);
    }
    expect(
      gate
        .split('    if: ')[0]
        .match(/^ +- (.+)$/gm)
        ?.map((line) => line.trim().slice(2))
    ).toEqual([
      'changes',
      'unit-tooling',
      'unit-release',
      'go-checks',
      'go-tests',
      'go-race',
      'queue-app',
      'queue-guards',
      'queue-workspace',
    ]);
    // Outside a light merge group its own jobs must be skipped, and inside it the selected must pass.
    expect(gate).toContain('ci-scope.mjs gate "$LIGHT" "$APP_RESULT" "$GUARDS_RESULT"\n');
    expect(gate).toContain('ci-scope.mjs gate "$WORKSPACE" "$WORKSPACE_RESULT"\n');
    expect(gate).toContain('WORKSPACE: ${{ needs.changes.outputs.queue_workspace }}');
    expect(gate).toContain('WORKSPACE_RESULT: ${{ needs.queue-workspace.result }}');
    expect(job('changes')).toContain(
      "queue_workspace: ${{ steps.queue.outputs.queue_workspace || 'false' }}"
    );
    expect(gate).toContain("LIGHT: ${{ startsWith(needs.changes.outputs.native_scope, 'queue') }}");
    expect(gate).toContain(
      "Require exactly the selected successful consumers\n        if: needs.changes.outputs.native_scope != 'queue'"
    );
    expect(job('changes')).toContain(
      'go_tests: ${{ steps.mainfull.outputs.go_tests || steps.scope.outputs.go_tests || steps.queue.outputs.go_tests }}'
    );
    for (const [variable, expression] of [
      ['GO_SELECTED', 'needs.changes.outputs.go_tests'],
      ['GO_CHECKS', 'needs.go-checks.result'],
      ['GO_TESTS', 'needs.go-tests.result'],
      ['GO_RACE', 'needs.go-race.result'],
    ]) {
      expect(gate).toContain(`${expression} }}`);
      expect(gate).toContain(`${variable}: \${{ ${expression}`);
    }
    const script = gate
      .split('Require the selected Go suites')[1]!
      .split('run: |')[1]!
      .split('\n      - ')[0]!;
    const passes = (
      scope: string,
      selected: string,
      checks: string,
      ordinary: string,
      race: string
    ) =>
      spawnSync('bash', ['-ec', script], {
        env: {
          SCOPE: scope,
          GO_SELECTED: selected,
          GO_CHECKS: checks,
          GO_TESTS: ordinary,
          GO_RACE: race,
        },
      }).status === 0;
    expect(passes('full', 'true', 'success', 'success', 'success')).toBe(true);
    expect(passes('full', 'false', 'success', 'skipped', 'skipped')).toBe(false);
    expect(passes('ops', 'false', 'skipped', 'skipped', 'skipped')).toBe(true);
    expect(passes('ops', 'true', 'skipped', 'success', 'success')).toBe(true);
    expect(passes('ops', '', 'skipped', 'skipped', 'skipped')).toBe(false);
    for (const scope of ['queue', 'queue-release']) {
      expect(passes(scope, 'false', 'success', 'skipped', 'skipped')).toBe(true);
      expect(passes(scope, 'true', 'success', 'success', 'success')).toBe(true);
      expect(passes(scope, 'false', 'skipped', 'skipped', 'skipped')).toBe(false);
      expect(passes(scope, 'true', 'success', 'skipped', 'success')).toBe(false);
      expect(passes(scope, 'true', 'success', 'success', 'skipped')).toBe(false);
    }
    for (const result of ['skipped', 'failure', 'cancelled']) {
      expect(passes('ops', 'true', 'skipped', result, 'success')).toBe(false);
      expect(passes('ops', 'true', 'skipped', 'success', result)).toBe(false);
    }
    for (const name of ['go-tests', 'go-race']) {
      const worker = job(name);
      expect(worker.match(/^    if: (.*)$/m)?.[1]).toBe(
        "needs.changes.outputs.verify == 'true' && needs.changes.outputs.go_tests == 'true'"
      );
    }
    for (const [variable, expression] of [
      ['TOOLING_RESULT', 'needs.unit-tooling.result'],
      ['SHELL_RESULT', 'needs.unit-release.result'],
      ['RELEASE_RESULT', 'needs.unit-release.result'],
    ]) {
      expect(gate).toContain(`${expression} }}`);
      expect(gate).toContain(`${variable}: \${{ ${expression}`);
    }
    expect(gate).toContain('node scripts/unit-test-consumers.mjs results');
    expect(gate).toContain(
      'unit-test-consumers.mjs verify "$RUNNER_TEMP/unit-tooling" "$RUNNER_TEMP/unit-shell" "$RUNNER_TEMP/unit-release"'
    );
    expect(gate).not.toContain('continue-on-error');
  });

  it('builds the Go CLI and its Go Herdr companion with Go process fixtures', () => {
    const workflow = readFileSync(
      fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
      'utf8'
    );
    const start = workflow.indexOf('\n  native-process-build:\n');
    const native = workflow.slice(start, workflow.indexOf('\n  unit-tooling:\n', start));
    expect(native).toContain(
      'go build -trimpath -tags nativecompat -o bin/tmt-driver-herdr ./cmd/tmt-driver-herdr'
    );
    expect(native).toContain(
      'cp go/bin/tmt-driver-herdr go/bin/native-release-fixture/tmt-driver-herdr'
    );
    expect(native).not.toContain('-p tmt-driver-herdr ');
    expect(native).not.toContain('-p tmt-cli ');
    // The shipped CLI is the Go tmt in its Go-owned path (#6938).
    expect(native).toContain(
      'sh go/scripts/build-cli.sh --rehearsal go/bin/rehearsal.test-only-seed go/bin/tmt'
    );
    expect(native).toContain(
      'TMT_TEST_CLI: \'{"executable":"${{ github.workspace }}/go/bin/tmt","args":[]}\''
    );
    const runtime = workflow
      .split('\n  native-runtime-build:\n')[1]
      .split('\n  native-runtime-build-macos:\n')[0];
    expect(runtime).toContain('sh go/scripts/build-cli.sh "go/bin/$TARGET/tmt" "$platform"');
    expect(runtime).toContain(
      'GOOS="${platform%/*}" GOARCH="${platform#*/}" go build -trimpath -tags nativecompat -o "bin/$TARGET/tmt-driver-herdr" ./cmd/tmt-driver-herdr'
    );
    expect(runtime).not.toContain('-p tmt-driver-herdr ');
    expect(runtime).toContain(
      'cp "go/bin/$TARGET/tmt" "go/bin/$TARGET/tmt-driver-herdr" "$release/version.txt" "$stage/"'
    );
    expect(runtime).toContain(
      'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -tags nativecompat -o bin/fixtures/ ./test/fixtures/runtime-caller-fixture ./test/fixtures/colab-runtime-fixture'
    );
    expect(runtime).toContain('name: go-tooling-fixtures-${{ matrix.target }}');
    expect(runtime).toContain(
      'go/bin/fixtures/runtime-caller-fixture\n            go/bin/fixtures/colab-runtime-fixture'
    );
    expect(runtime).not.toMatch(
      /install-ci-rust|rust-cache|musl-tools|cargo build|stage\/examples/
    );
    const tooling = workflow.split('\n  unit-tooling:\n')[1].split('\n  unit-release:\n')[0];
    expect(tooling).toContain('name: runtime-x86_64-unknown-linux-musl');
    expect(tooling).toContain('path: rust/target/debug');
    expect(tooling).toContain(
      'chmod +x ../rust/target/debug/tmt ../rust/target/debug/tmt-driver-herdr'
    );
    expect(tooling).toContain('name: go-tooling-fixtures-x86_64-unknown-linux-musl');
    expect(tooling).toContain('path: go/bin/fixtures');
    expect(tooling).toContain(
      'chmod +x ../go/bin/fixtures/runtime-caller-fixture ../go/bin/fixtures/colab-runtime-fixture'
    );
    expect(tooling).toContain('mv ../rust/target/debug/tmt ../go/bin/tmt');
    expect(native).toContain('sh go/scripts/build-colab.sh');
    expect(native).not.toMatch(/cargo \+\d/);
    expect(native).toContain('go/bin/storage-probe');
    expect(native).toContain(
      '-tags nativecompat,storageprobe -o bin/storage-probe ./test/storageprobe'
    );
    expect(native).toContain('pnpm test:native --reporter=verbose');
  });
  it('keeps browser diagnostics outside required aggregates while required results fail closed', () => {
    const workflow = readFileSync(
      fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
      'utf8'
    );
    const codeQuality = workflow.slice(
      workflow.indexOf('\n  code-quality:\n'),
      workflow.indexOf('\n  native-install-gate:\n')
    );
    const native = workflow.slice(workflow.indexOf('\n  native-install-gate:\n'));

    expect(codeQuality).toContain('needs: changes');
    expect(native).toContain('ci-scope.mjs gate-process');
    expect(native).toContain('unit-tests');
    expect(native).toContain('docker-e2e');
    expect(native).toContain('native-runtime-build');
    expect(native).toContain('packed-native-install');
    expect(native).not.toContain('native-office-browser');
    expect(native).not.toContain('BROWSER_RESULT');

    expect(ciGatePasses('true', ['success'])).toBe(true);
    expect(ciGatePasses('true', ['failure'])).toBe(false);
    expect(ciGatePasses('true', ['failure', 'success', 'success', 'success', 'success'])).toBe(
      false
    );
  });

  it('keeps complete disjoint fallback shards and wires merge-group selection with read-only caches', () => {
    const capture = () => {
      let value = '';
      return {
        write: (text: string) => {
          value += text;
        },
        text: () => value,
      };
    };
    const stdout = capture();
    const stderr = capture();
    runCiScope(['full'], { cwd: '/no-diff-required', stdout, stderr });
    const outputs: Record<string, string> = Object.fromEntries(
      stdout
        .text()
        .trim()
        .split('\n')
        .map((line) => line.split('='))
    );
    expect(outputs).toMatchObject({ native: 'true', native_scope: 'full' });
    const shards = [outputs.e2e_shard_1, outputs.e2e_shard_2, outputs.e2e_shard_3];
    for (const files of shards) expect(files).not.toBe('');
    expect(shards.flatMap((files) => files.split(' ')).sort()).toEqual(listE2eFiles());
    expect(stderr.text()).toContain('Weekly/manual retained-product verification.');
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toContain('\n  merge_group:\n');
    expect(workflow).toContain(
      "VERIFY: ${{ github.event_name == 'pull_request' || github.event_name == 'merge_group' }}"
    );
    expect(workflow).toContain("if: steps.event.outputs.verify != 'true'");
    expect(workflow).toContain(
      'verify: ${{ steps.main.outputs.verify || steps.event.outputs.verify }}'
    );
    expect(workflow).toContain(
      'macos: ${{ steps.main.outputs.macos || steps.event.outputs.macos }}'
    );
    // Required checks never wait on macOS: PRs and merge groups skip it (#2547).
    expect(workflow).toContain(
      "MACOS: ${{ github.event_name != 'merge_group' && github.event_name != 'pull_request' }}"
    );
    expect(workflow).not.toContain('github.event.merge_group.base_sha');
    expect(workflow).toContain('HEAD_SHA: ${{ github.event.merge_group.head_sha }}');
    expect(workflow).toContain(
      'run: node typescript/scripts/ci-scope.mjs merge-group "$HEAD_SHA" >> "$GITHUB_OUTPUT"'
    );
    expect(workflow).not.toContain('Swatinem/rust-cache@');
    for (const name of ['code-quality', 'docker-e2e', 'native-install-gate']) {
      const body = workflow.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
      expect(body).toContain("!cancelled() && needs.changes.outputs.verify != 'false'");
    }
  });
  it('feeds the Pages chrome spec from the current source, never a pinned or stored copy', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const chrome = ci.split('\n  colab-chrome:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    // One checkout, of the commit under test: no reference, other path or artifact.
    expect(chrome.match(/uses: actions\/checkout@/g)).toHaveLength(1);
    expect(chrome).not.toMatch(/^ +(?:ref|repository): |chrome-reference|download-artifact/m);
    expect(chrome).not.toMatch(/cargo|rustc|rustup|install-ci-rust|CARGO_/);
    expect(ci).not.toMatch(/cargo (?:fetch|clippy)|workspace-partitions/);
    const spec = readFileSync(
      new URL('../../../extensions/tmt-page/typescript/app/e2e/chrome.spec.ts', import.meta.url),
      'utf8'
    );
    // The HTML, stylesheet and recovery script are the executable's own answers.
    expect(spec).toContain("spawn(executable, ['serve', '--json']");
    for (const answer of [
      "private: await nativeGet(socket, '/')",
      "public: await nativeGet(socket, '/p/00000000', { 'tmt-mount': nativeMount })",
      "css: await nativeGet(socket, '/assets/chrome.css')",
      "script: await nativeGet(socket, '/assets/recovery.js')",
    ])
      expect(spec).toContain(answer);
  });
  it('retains failure traces without enabling video recording', () => {
    const source = readFileSync(
      new URL('../../../extensions/tmt-page/typescript/app/playwright.config.ts', import.meta.url),
      'utf8'
    );
    const exported: {
      default?: {
        use: { trace: string };
        timeout: number;
        retries: number;
        workers: number;
      };
    } = {};
    const requireBuiltin = createRequire(import.meta.url);
    runInNewContext(
      ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS } })
        .outputText,
      {
        exports: exported,
        process: { env: {} },
        require: (specifier: string) => {
          if (specifier === '@playwright/test')
            return { defineConfig: (config: unknown) => config };
          expect(['node:crypto', 'node:os', 'node:path']).toContain(specifier);
          return requireBuiltin(specifier);
        },
      }
    );
    expect(exported.default?.use.trace).toBe('retain-on-failure');
    expect(exported.default?.use).not.toHaveProperty('video');
    expect(source).not.toContain('COLAB_CHROME_REQUIRED');
    expect(exported.default).toMatchObject({ timeout: 30000, retries: 0, workers: 2 });
  });
  it.each([
    { available: '11534336', status: 0, action: 'run' },
    { available: '11534336', status: 124, action: 'run' },
    { available: '11534336', status: 1, action: 'run' },
    { available: '20971520', status: 0, action: 'skipped' },
    { available: '85983232', status: 0, action: 'skipped' },
    { available: 'unknown', status: 0, action: 'refused' },
  ])(
    'bounds conditional root cleanup for $available KiB / exit $status / $action',
    ({ available, status, action }) => {
      const ci = readFileSync(
        new URL('../../../.github/workflows/ci.yml', import.meta.url),
        'utf8'
      );
      const job = ci.split('\n  colab-chrome:\n')[1].split(/\n  [a-z][a-z-]*:\n/)[0];
      const step = job
        .split('      - name: Reserve root disk headroom for chrome artifacts\n')[1]
        .split('      - name:')[0];
      expect(step).toContain('timeout-minutes: 2');
      expect(job.indexOf('Reserve root disk headroom')).toBeLessThan(
        job.indexOf('Run the cross-screen chrome spec')
      );
      expect(job).toContain("COLAB_CHROME_REQUIRED: '1'");
      expect(ci.match(/name: Reserve root disk headroom for chrome artifacts/g)).toHaveLength(1);
      const script = step
        .split('        run: |\n')[1]
        .split('\n')
        .map((line) => line.replace(/^ {10}/, ''))
        .join('\n');
      const root = mkdtempSync(path.join(tmpdir(), 'chrome-disk-cleanup-'));
      try {
        const log = path.join(root, 'sudo.json'),
          summary = path.join(root, 'summary.md'),
          count = path.join(root, 'df-count');
        writeFileSync(count, '0');
        writeExecutable(
          path.join(root, 'sudo'),
          `#!${process.execPath}\nrequire('node:fs').writeFileSync(process.env.CLEANUP_LOG,JSON.stringify(process.argv.slice(2)));process.exit(Number(process.env.CLEANUP_STATUS));\n`,
          0o700
        );
        writeExecutable(
          path.join(root, 'df'),
          `#!${process.execPath}\nconst fs=require('node:fs');if(process.argv[2]==='-Pk'){console.log('Filesystem 1024-blocks Used Available Capacity Mounted on');console.log('/dev/root 100000000 10000000 '+process.env.ROOT_AVAILABLE+' 10% /');}else{let n=Number(fs.readFileSync(process.env.DF_COUNT,'utf8'));fs.writeFileSync(process.env.DF_COUNT,String(n+1));console.log(n===0?'root-before':'root-after');}\n`,
          0o700
        );
        const result = spawnSync('bash', ['-c', script], {
          encoding: 'utf8',
          timeout: 5000,
          env: {
            ...process.env,
            PATH: root + path.delimiter + process.env.PATH,
            RUNNER_TEMP: root,
            GITHUB_STEP_SUMMARY: summary,
            CLEANUP_LOG: log,
            CLEANUP_STATUS: String(status),
            DF_COUNT: count,
            ROOT_AVAILABLE: available,
          },
        });
        expect(result.status, result.stdout + result.stderr).toBe(
          action === 'refused' || status === 1 ? 1 : 0
        );
        expect(existsSync(log)).toBe(action === 'run');
        if (action === 'run')
          expect(JSON.parse(readFileSync(log, 'utf8'))).toEqual([
            'timeout',
            '--kill-after=5s',
            '60s',
            'rm',
            '-rf',
            '--',
            '/usr/local/lib/android',
            '/usr/share/dotnet',
            '/usr/local/.ghcup',
            '/opt/ghc',
          ]);
        const text = readFileSync(summary, 'utf8');
        expect(text).toContain('root-before');
        if (action === 'refused') {
          expect(result.stdout).toContain('Could not read root available space.');
          expect(text).not.toContain('After cleanup:');
          expect(readFileSync(count, 'utf8')).toBe('1');
        } else {
          expect(text).toContain('root-after');
          expect(text).toContain(
            `Root available KiB: ${available}; cleanup threshold KiB: 20971520`
          );
          expect(text).toContain(`Cleanup: ${action}`);
          expect(text).toContain('Elapsed seconds:');
          expect(text).toContain(`Cleanup exit: ${status}`);
          expect(readFileSync(count, 'utf8')).toBe('2');
          if (status === 124) expect(result.stdout).toContain('::warning::');
        }
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    }
  );

  it('keeps disk observations read-only in both browser jobs (#4742)', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    for (const [name, playwright, results] of [
      [
        'colab-chrome',
        'Run the cross-screen chrome spec without skips',
        '"$RUNNER_TEMP/colab-chrome-results"',
      ],
      ['browser-ui', 'Run design gallery audits', '"design/browser-ui/test-results"'],
    ]) {
      const job = ci.split(`\n  ${name}:\n`)[1].split(/\n  [a-z][a-z-]*:\n/)[0];
      const baseline = job
        .split('      - name: Record browser disk baseline\n')[1]
        .split('      - name:')[0];
      expect(baseline.trim()).toBe('run: df -h / /tmp /dev/shm "$RUNNER_TEMP"');
      expect(job.indexOf('Record browser disk baseline')).toBeLessThan(job.indexOf(playwright));
      const diagnostic = job
        .split('      - name: Record browser disk usage after failure\n')[1]
        .split('      - name:')[0];
      expect(diagnostic).toContain('if: failure()');
      expect(diagnostic).toContain('df -h / /tmp /dev/shm "$RUNNER_TEMP"');
      expect(diagnostic).toContain('timeout 30s du -sh "$RUNNER_TEMP" /tmp /dev/shm');
      expect(diagnostic).toContain(results);
      expect(diagnostic).toContain('"$PLAYWRIGHT_BROWSERS_PATH"');
      expect(baseline + diagnostic).not.toMatch(/rm |sudo|playwright/);
    }
  });

  // #5743: hosted blob storage failed every internal retry of an artifact download in a
  // merge group and a release, while other jobs downloaded the same artifact minutes later.
  it('retries each CI and release-manifest artifact download once, then fails closed', () => {
    const read = (file: string) =>
      readFileSync(fileURLToPath(new URL(`../../../${file}`, import.meta.url)), 'utf8');
    const steps = (body: string, indent: string) =>
      body
        .split(`\n${indent}- `)
        .slice(1)
        .map((step) => ({ name: /^name: (.*)$/m.exec(step)?.[1] ?? '', body: step }));

    const action = steps(read('.github/actions/download-artifact-retry/action.yml'), '    ');
    expect(action.map((step) => step.name)).toEqual([
      'Download artifacts',
      'Wait before retrying the artifact download',
      'Retry the artifact download once',
    ]);
    const [first, wait, retry] = action.map((step) => step.body);
    expect(first).toMatch(/\n\s+id: first\n\s+continue-on-error: true\n/);
    expect(wait).toMatch(/\n\s+if: steps\.first\.outcome == 'failure'\n[\s\S]*\n\s+run: sleep 45/);
    // The retry keeps the default failure: a second failed download fails the job.
    expect(retry).toMatch(/\n\s+if: steps\.first\.outcome == 'failure'\n/);
    expect(retry).not.toContain('continue-on-error');
    const inputs = (body: string) => body.split(/\n\s+with:\n/)[1].trimEnd();
    expect(inputs(retry)).toBe(inputs(first));
    for (const name of ['name', 'artifact-ids', 'pattern', 'path', 'merge-multiple'])
      expect(inputs(first)).toContain(`${name}: \${{ inputs.${name} }}`);

    for (const file of ['ci.yml']) {
      const workflow = read(`.github/workflows/${file}`);
      expect(workflow, file).not.toMatch(/uses: actions\/download-artifact@/);
      const callers = steps(workflow, '      ').filter((step) =>
        step.body.includes('uses: ./.github/actions/download-artifact-retry')
      );
      expect(callers.length, file).toBeGreaterThan(0);
      // Two failed attempts and the backoff took about 8.5 minutes on 10-30.
      for (const caller of callers) {
        // Small JSON coverage reports belong to the five-minute Unit collector.
        const unitReport =
          file === 'ci.yml' &&
          [
            'Download retained tooling evidence',
            'Download shell contract evidence',
            'Download release subprocess evidence',
          ].includes(caller.name);
        expect(caller.body, `${file}: ${caller.name}`).toMatch(
          unitReport ? /\n\s+timeout-minutes: 2\n/ : /\n\s+timeout-minutes: 10\n/
        );
      }
    }

    for (const file of [
      'native-release-bundle.yml',
      'native-release-prepare.yml',
      'native-release-upgrade-prove.yml',
    ]) {
      const workflow = read(`.github/workflows/${file}`);
      const raw = steps(workflow, '      ').filter((step) =>
        step.body.includes('uses: actions/download-artifact@')
      );
      expect(raw, file).toHaveLength(0);
      const bounded = steps(workflow, '      ').filter((step) =>
        step.body.includes('uses: ./.github/actions/download-artifact-retry')
      );
      expect(bounded.length, file).toBeGreaterThan(0);
      for (const step of bounded) expect(step.body).toContain('timeout-minutes: 10');
    }
  });

  it('gives every native step and job an explicit scope, and gates on exactly those results', () => {
    const workflow = readFileSync(
      fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
      'utf8'
    );
    const job = (name: string) => {
      const start = workflow.indexOf(`\n  ${name}:\n`);
      const next = workflow.slice(start + 1).search(/\n {2}[a-z0-9-]+:\n/);
      return workflow.slice(start, next < 0 ? undefined : start + 1 + next);
    };
    const steps = (body: string) =>
      body
        .split('\n      - ')
        .slice(1)
        .map((step) => ({
          name: /^name: (.*)$/m.exec(step)?.[1] ?? '',
          scope: /^ {8}if: (.*)$/m.exec(step)?.[1],
          body: step,
        }));

    const changes = job('changes');
    for (const output of ['scoped_native_tests', 'e2e_shard_1', 'e2e_shard_2', 'e2e_shard_3']) {
      expect(changes).toContain(
        `${output}: \${{ steps.mainfull.outputs.${output} || steps.scope.outputs.${output} || steps.queue.outputs.${output} }}`
      );
    }
    // A seeding run (no pull request, no diff) builds the whole workspace, so it is the full scope.
    expect(changes).toContain(
      'native_scope: ${{ steps.mainfull.outputs.native_scope || steps.scope.outputs.native_scope || steps.queue.outputs.native_scope || steps.seed.outputs.native_scope }}'
    );
    expect(changes).toContain('node typescript/scripts/ci-scope.mjs "$SEED_SCOPE"');
    expect(changes).toContain(
      "(github.event_name == 'schedule' || github.event_name == 'workflow_dispatch') && 'full' || 'seed'"
    );
    // Jobs about the CLI runtime and tooling run only for the full scope; the runtime build also
    // runs for the seeding runs, whose scope is full, and the other two only for verification events.
    // A scoped component that declares unitTests keeps the runtime builds and Unit tests.
    expect(job('native-runtime-build')).toContain(
      "if: (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true') && !contains(needs.changes.outputs.reused, '|native-runtime-build|')"
    );
    for (const consumer of ['unit-tooling', 'unit-release'])
      expect(job(consumer)).toContain(
        "if: needs.changes.outputs.verify == 'true' && (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true')"
      );
    expect(job('unit-tests')).toContain(
      "if: ${{ !cancelled() && needs.changes.result == 'success' && needs.changes.outputs.verify == 'true' && (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true' || startsWith(needs.changes.outputs.native_scope, 'queue')) }}"
    );
    const workspace = job('queue-workspace');
    expect(workspace).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.queue_workspace == 'true'\n"
    );
    // The two parts are complements of one list, so together they are the whole package.
    expect(workspace).toContain('for part in -skip -run; do');
    expect(workspace).toContain('"$part" "$budget" ./internal/adapters/workspace\n');
    expect(workspace).toContain('packages: tmux zsh');
    for (const id of ['queue-app', 'queue-guards'])
      expect(job(id)).toContain(
        "if: needs.changes.outputs.verify == 'true' && startsWith(needs.changes.outputs.native_scope, 'queue')\n"
      );
    expect(job('queue-guards')).toContain(
      'go test -tags nativecompat -count=1 ./internal/archtest ./internal/ops/... ./internal/tui/... ./internal/tuicomponents/...'
    );
    expect(job('packed-native-install')).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    expect(changes).toContain(
      "scoped_unit_tests: ${{ steps.mainfull.outputs.scoped_unit_tests || steps.scope.outputs.scoped_unit_tests || steps.queue.outputs.scoped_unit_tests || 'false' }}"
    );
    for (const worker of ['native-clippy', 'native-workspace-tests', 'native-msrv'])
      expect(workflow).not.toContain('\n  ' + worker + ':\n');
    expect(workflow).not.toContain('gate-rust');
    expect(job('native-process-build')).toContain(
      'go test -tags nativecompat -count=1 ./internal/archtest ./internal/ops/... ./internal/tui/... ./internal/tuicomponents/...'
    );
    // The E2E suite is three shard jobs; only the first runs for a scoped component that
    // names E2E files. No shard runs the retired Rust adapter tests (#6938).
    // An empty file list would make the harness run every file, so it skips the job.
    expect(job('docker-e2e-shard-1')).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.native == 'true' && needs.changes.outputs.e2e_shard_1 != ''"
    );
    expect(job('docker-e2e-shard-1')).toContain(
      'TMT_E2E_FILES: ${{ needs.changes.outputs.e2e_shard_1 }}'
    );
    expect(job('docker-e2e-shard-1')).toContain("TMT_E2E_ADAPTER_TESTS: '0'");
    expect(job('docker-e2e-shard-1')).toContain('steps: &docker-e2e-steps');
    for (const index of [2, 3]) {
      const worker = job(`docker-e2e-shard-${index}`);
      expect(worker).toContain(
        `if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_scope == 'full' && needs.changes.outputs.e2e_shard_${index} != ''`
      );
      expect(worker).toContain(`TMT_E2E_FILES: \${{ needs.changes.outputs.e2e_shard_${index} }}`);
      expect(worker).toContain("TMT_E2E_ADAPTER_TESTS: '0'");
      expect(worker).toContain('steps: *docker-e2e-steps');
    }
    const dockerSteps = job('docker-e2e-shard-1').split('steps: &docker-e2e-steps')[1];
    expect(dockerSteps).toContain('uses: ./.github/actions/setup-node-toolchain');
    expect(dockerSteps).toContain('node-version: 26.15.1');
    expect(dockerSteps).toContain('run: node scripts/run-e2e.mjs');
    expect(dockerSteps).not.toMatch(/setup-tooling|pnpm|corepack|Install dependencies/);
    for (const name of ['docker-e2e-shard-1', 'docker-e2e-shard-2', 'docker-e2e-shard-3']) {
      expect(job(name).match(/^ {4}runs-on: (.+)$/gm)).toEqual(['    runs-on: ubuntu-latest']);
    }
    expect(dockerSteps).not.toMatch(/buildx|cargo|rust/i);
    const workflows = new URL('../../../.github/workflows/', import.meta.url);
    for (const file of readdirSync(workflows).filter((name) => /\.ya?ml$/.test(name))) {
      const allSteps = steps(readFileSync(new URL(file, workflows), 'utf8'));
      expect(
        allSteps.filter((step) => /cleanup:\s*false/.test(step.body)).map((step) => step.name),
        file
      ).toEqual([]);
      // #5708: keep binary cache restores disabled.
      for (const step of allSteps.filter((step) =>
        step.body.includes('docker/setup-buildx-action@')
      ))
        expect(step.body, `${file}: ${step.name}`).toMatch(/\n\s+cache-binary: false(\n|$)/);
    }
    // A throttled restore (actions/cache and rust-cache) falls back to a miss in
    // minutes instead of the toolkit's 10-minute segment timeout.
    expect(workflow.split('\nenv:\n')[1].split('\n\n')[0]).toContain(
      "  SEGMENT_DOWNLOAD_TIMEOUT_MINS: '2'"
    );
    expect(readFileSync(new URL('../../scripts/run-e2e.mjs', import.meta.url), 'utf8')).toContain(
      "await run('docker', ['image', 'rm', '--force', image]"
    );

    // `Docker E2E`, the required check, is a gate over exactly the three shards.
    const e2eGate = job('docker-e2e');
    expect(e2eGate).toContain('name: Docker E2E\n');
    expect(e2eGate).toContain(
      'needs: [changes, docker-e2e-shard-1, docker-e2e-shard-2, docker-e2e-shard-3]'
    );
    // Like the other gates, only for verification events: a seeding run has no gate to satisfy.
    expect(e2eGate).toContain(
      "if: ${{ !cancelled() && needs.changes.outputs.verify != 'false' && !contains(needs.changes.outputs.reused, '|docker-e2e|') }}"
    );
    expect(e2eGate).toContain('DOCKER_E2E: ${{ needs.changes.outputs.docker_e2e }}');
    expect(e2eGate).toContain('SHARD_1_RESULT: ${{ needs.docker-e2e-shard-1.result }}');
    expect(e2eGate).toContain('SHARD_2_RESULT: ${{ needs.docker-e2e-shard-2.result }}');
    expect(e2eGate).toContain('SHARD_3_RESULT: ${{ needs.docker-e2e-shard-3.result }}');
    expect(e2eGate).toContain(
      'ci-scope.mjs gate-e2e "$NATIVE_SCOPE" "$DOCKER_E2E" "$SHARD_1_RESULT" "$SHARD_2_RESULT" "$SHARD_3_RESULT"'
    );
    // Each required check name belongs to exactly one job, and no shard reuses one.
    for (const required of ['Code quality', 'Unit tests', 'Docker E2E', 'Native package matrix']) {
      expect(workflow.match(new RegExp(`^ {4}name: ${required}$`, 'gm')), required).toHaveLength(1);
    }
    expect(workflow.match(/^ {4}name: Docker E2E shard \d\/3$/gm)).toHaveLength(3);
    expect(job('unit-tooling')).toContain(
      'name: runtime-x86_64-unknown-linux-musl\n          path: rust/target/debug'
    );
    // The package gate consumes the build and its three test shards directly.
    expect(workflow).not.toMatch(/^  (native-process-tests|native-rust|native-msrv|unit-shell):/m);
    const processSelected =
      "needs.changes.outputs.native == 'true' && (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_native_tests != '')";
    expect(job('native-process-build')).toContain('needs: changes');
    expect(job('native-process-build')).toContain(`if: \${{ ${processSelected} }}`);
    expect(job('native-process-build')).toContain('timeout-minutes: 20');
    expect(job('native-process-build')).toContain('name: native-process-fixtures');
    expect(job('native-process-shard-1')).toContain(
      `if: \${{ ${processSelected} && !contains(needs.changes.outputs.reused, '|native-process-shard-1|') }}`
    );
    for (const index of [2, 3]) {
      const shard = job(`native-process-shard-${index}`);
      expect(shard).toContain(
        `if: needs.changes.outputs.native == 'true' && needs.changes.outputs.native_scope == 'full' && !contains(needs.changes.outputs.reused, '|native-process-shard-${index}|')`
      );
      expect(shard).toContain('steps: *native-process-shard-steps');
    }
    for (const index of [1, 2, 3]) {
      const shard = `native-process-shard-${index}`;
      expect(job(shard)).toContain(`name: Native process shard ${index}/3`);
      expect(job(shard)).toContain(`NATIVE_SHARD: '${index}'`);
      expect(job('native-install-gate')).toContain(
        `SHARD_${index}_RESULT: \${{ needs.${shard}.result == 'skipped'`
      );
      expect(job('native-install-gate')).toContain(`        ${shard},\n`);
      expect(job(shard)).toContain('needs: [changes, native-process-build]');
      expect(job(shard)).toContain('timeout-minutes: 20');
    }
    const shardSteps = job('native-process-shard-1');
    expect(shardSteps).toContain(
      'uses: ./.github/actions/apt-install/cached\n        with:\n          family: shell\n          packages: tmux zsh'
    );
    expect(shardSteps).toContain('uses: ./.github/actions/download-artifact-retry');
    expect(shardSteps).toContain('node scripts/native-shards.mjs "$NATIVE_SHARD"');
    expect(shardSteps).not.toMatch(/cargo |install-ci-rust|rust-cache/);
    const processGate = job('native-install-gate');
    expect(processGate).toContain(
      "id: process\n        if: needs.changes.outputs.native_scope != 'none'"
    );
    expect(processGate.indexOf('id: process')).toBeLessThan(
      processGate.indexOf('ci-scope.mjs gate-native')
    );
    expect(processGate).toContain(
      "CONTRACT_RESULT: ${{ needs.changes.outputs.native_scope == 'none' && 'skipped' || steps.process.outcome }}"
    );
    expect(processGate).toContain(
      'ci-scope.mjs gate-process "$NATIVE_SCOPE" "$BUILD_RESULT" "$SHARD_1_RESULT" "$SHARD_2_RESULT" "$SHARD_3_RESULT"'
    );
    expect(PROCESS_JOBS).toEqual(['build', 'shard1', 'shard2', 'shard3']);
    const scoped = (worker: string, scope: string) =>
      steps(job(worker))
        .filter((step) => step.scope === `needs.changes.outputs.native_scope == '${scope}'`)
        .map((step) => step.name);
    expect(scoped('native-process-build', 'full')).toEqual([]);
    expect(scoped('native-process-build', 'ops')).toEqual(['Test Ops and architecture']);
    const goFixtures = steps(job('native-process-build')).find(
      (step) => step.name === 'Build the shipped Go CLI and its process fixtures'
    );
    expect(goFixtures?.scope).toBeUndefined();
    expect(goFixtures?.body).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/fixtures/ ./test/fixtures/runtime-caller-fixture ./test/fixtures/recording-cli-fixture'
    );
    const digestFixture = steps(job('native-process-build')).find(
      (step) => step.name === 'Build Go Digest for TypeScript fixtures'
    );
    expect(digestFixture?.scope).toBeUndefined();
    expect(digestFixture?.body).toContain('fixture=../rust/target/debug/tmt-digest');
    expect(digestFixture?.body).toContain('version=$(cat internal/digestcmd/VERSION)');
    expect(digestFixture?.body).toContain(
      'go build -trimpath -tags nativecompat -ldflags "$flags" -o "$fixture" ./cmd/tmt-digest'
    );
    expect(job('native-process-build')).not.toContain('digestparity');
    // Both scopes run extension-install, whose archives use these debug executables.
    const debugFixtures = steps(job('native-process-build')).find(
      (step) => step.name === 'Build Go Pages for process tests'
    );
    expect(debugFixtures?.scope).toBeUndefined();
    // The bundles only: required Code quality runs the app's checks on the same commit.
    expect(debugFixtures?.body).toContain(
      'pnpm --filter @tmt/colab-app --fail-if-no-match build:bundles'
    );
    const { scripts } = JSON.parse(
      readFileSync(
        new URL('../../../extensions/tmt-page/typescript/app/package.json', import.meta.url),
        'utf8'
      )
    ) as { scripts: Record<string, string> };
    expect(scripts.build).toContain(` && ${scripts['build:bundles']}`);
    const checks = scripts.build!.slice(0, -` && ${scripts['build:bundles']}`.length).split(' && ');
    expect(checks).toHaveLength(3);
    for (const check of checks) expect(scripts.check!.split(' && '), check).toContain(check);
    const colabCheck = steps(job('code-quality')).find(
      (step) => step.name === 'Verify colab app on every pull request'
    );
    expect(colabCheck?.scope).toBe(
      "${{ !startsWith(needs.changes.outputs.native_scope, 'queue') }}"
    );
    expect(colabCheck?.body).toContain('pnpm --filter @tmt/colab-app --fail-if-no-match check\n');
    expect(debugFixtures?.body).toContain(
      'sh go/scripts/build-colab.sh extensions/tmt-page/typescript/app/dist rust/target/debug/tmt-page "$(cat go/internal/pagecmd/VERSION)"'
    );
    expect(debugFixtures?.body).toContain(
      'rust/target/debug/tmt-page skill | cmp - extensions/tmt-page/skills/tmt-page/SKILL.md'
    );
    expect(debugFixtures?.body).not.toContain('recording-cli-fixture');
    // Both scopes prepare all official extension archives, including Digest (#5182).
    expect(goFixtures?.body).toContain(
      'go build -trimpath -tags nativecompat -o bin/tmt-ops ./cmd/tmt-ops'
    );
    expect(goFixtures?.body).toContain(
      'go build -trimpath -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote'
    );
    expect(job('native-process-build')).toMatch(/go build [^\n]*\.\/cmd\/tmt-digest/);
    // The gate names the same eight jobs, in the order nativeGatePasses expects.
    const gate = job('native-install-gate');
    expect(gate).toContain('NATIVE_SCOPE: ${{ needs.changes.outputs.native_scope }}');
    expect(gate).toContain('DOCKER_E2E: ${{ needs.changes.outputs.docker_e2e }}');
    expect(gate).toContain(
      'ci-scope.mjs gate-native "$MACOS_SELECTED" "$NATIVE_SCOPE" "$DOCKER_E2E" "$CONTRACT_RESULT" "$UNIT_RESULT" "$SHARD_1_RESULT" "$SHARD_2_RESULT" "$SHARD_3_RESULT" "$BUILD_RESULT" "$MATRIX_RESULT" "$MACOS_BUILD_RESULT" "$MACOS_MATRIX_RESULT"'
    );
    for (const [variable, jobName] of [
      ['UNIT_RESULT', 'unit-tests'],
      ['SHARD_1_RESULT', 'docker-e2e-shard-1'],
      ['SHARD_2_RESULT', 'docker-e2e-shard-2'],
      ['SHARD_3_RESULT', 'docker-e2e-shard-3'],
      ['BUILD_RESULT', 'native-runtime-build'],
      ['MATRIX_RESULT', 'packed-native-install'],
      ['MACOS_BUILD_RESULT', 'native-runtime-build-macos'],
      ['MACOS_MATRIX_RESULT', 'packed-native-install-macos'],
    ]) {
      expect(gate).toContain(`${variable}: \${{ needs.${jobName}.result`);
    }
  });

  it('keeps the complete Pages harness separate from required gates and PR cache writes', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/page-browser.yml', import.meta.url),
      'utf8'
    );
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    expect(ci).not.toContain('colab_harness');
    expect(ci).not.toContain('needs.colab-browser');
    expect(workflow).toContain('permissions: {}');
    expect(workflow).not.toContain('paths:');
    expect(workflow).not.toContain('pull_request_target:');
    expect(workflow).not.toContain('merge_group:');
    expect(workflow).not.toContain('continue-on-error');
    // Only the cut dispatch supplies release evidence. Its run ID isolates
    // the proof and a moving branch cannot substitute a newer SHA.
    expect(workflow).toContain("format('Pages pinned release cut {0}', inputs.release_cut)");
    expect(workflow).toContain(
      '[[ "$GITHUB_REF" == refs/heads/main && "$CUT" =~ ^[0-9a-f]{40}$ ]] || exit 1'
    );
    expect(workflow).toContain('compare/$CUT...$GITHUB_SHA');
    expect(workflow).toContain('test "$base" = "$CUT"');
    const cutAdmission =
      /Verify the dispatched release commit[\s\S]*?run: \|\n([\s\S]*?\n          fi)/.exec(
        workflow
      )![1];
    const captured = 'a'.repeat(40);
    const moved = 'b'.repeat(40);
    for (const [cut, main, base, expected, ref = 'refs/heads/main'] of [
      [captured, captured, '', 0],
      [captured, moved, captured, 0],
      [captured, moved, moved, 1],
      ['main', moved, 'main', 1],
      [captured, captured, '', 1, 'refs/heads/other'],
    ] as const) {
      const result = spawnSync('bash', ['-c', 'gh() { echo "$BASE"; }\n' + cutAdmission], {
        env: {
          GITHUB_REF: ref,
          GITHUB_REPOSITORY: 'test/repo',
          CUT: cut,
          GITHUB_SHA: main,
          BASE: base,
        },
      });
      expect(result.status, result.stderr.toString()).toBe(expected);
    }
    expect(workflow.match(/format\('-cut-\{0\}', github.run_id\)/g)).toHaveLength(5);
    expect(workflow).not.toMatch(/^  push:|github\.event_name == 'push'/m);
    expect(workflow).toContain('\n  pull_request:\n');
    expect(workflow).toContain('workflow_dispatch:');
    expect(workflow).toContain("cron: '23 5 * * 1'");
    expect(workflow).not.toMatch(/^concurrency:/m);
    expect(workflow).toContain('types: [opened, synchronize, reopened, labeled, unlabeled]');
    expect(ci).not.toContain('needs.colab-acceptance');
    const job = (name: string) => {
      const start = workflow.indexOf(`\n  ${name}:\n`);
      const next = workflow.slice(start + 1).search(/\n {2}[a-z0-9-]+:\n/);
      return workflow.slice(start, next < 0 ? undefined : start + 1 + next);
    };
    for (const name of [
      'colab-browser',
      'colab-app',
      'colab-binaries',
      'colab-served',
      'colab-acceptance',
    ]) {
      const body = job(name);
      expect(body, name).toContain(
        'uses: actions/checkout@v4\n        with:\n          ref: ${{ inputs.release_cut }}\n          persist-credentials: false\n      - ' +
          (name === 'colab-browser' ? '&' : '*') +
          'verify-release-cut'
      );
    }
    const guard = /- &verify-release-cut[\s\S]*?run: (.+)/.exec(job('colab-browser'))!;
    expect(guard[0]).toContain('CUT: ${{ inputs.release_cut }}');
    const head = spawnSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).stdout.trim();
    expect(head).toMatch(/^[0-9a-f]{40}$/);
    for (const cut of [head, 'b'.repeat(40)]) {
      const result = spawnSync('bash', ['-c', guard[1]], { env: { ...process.env, CUT: cut } });
      expect(result.status).toBe(cut === head ? 0 : 1);
    }
    for (const name of ['changes', 'colab-browser']) {
      const body = job(name);
      expect(body).toMatch(/^ {4}concurrency:\n {6}group: colab-browser-/m);
      expect(body).toContain('${{ github.event.pull_request.number || github.ref }}');
      expect(body).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    }
    expect(job('changes')).toContain(
      "if: github.event.action != 'unlabeled' && (github.event.action != 'labeled' || github.event.label.name == 'colab-acceptance') && !cancelled()\n"
    );
    // A label run reads the selection in its own group, never cancelling the head's own run.
    expect(job('changes')).toContain("${{ github.event.action == 'labeled' && '-label' || '' }}");
    expect(job('colab-browser')).toContain('needs: changes');
    const app = job('colab-app');
    expect(app).toContain('needs: changes');
    expect(app).toMatch(/^ {4}concurrency:\n {6}group: colab-browser-app-/m);
    expect(app).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    expect(app).toContain(
      "if: (github.event_name == 'schedule' || (github.event_name == 'workflow_dispatch' && (!inputs.release_cut || inputs.component_specs)) || (github.event.action != 'labeled' && needs.changes.outputs.colab_app == 'true')) && needs.changes.result == 'success' && !cancelled()\n"
    );
    // The component specs run every day, on demand and for selected PRs, never for an alpha cut.
    const runsApp = new Function(
      'github',
      'inputs',
      'needs',
      `const cancelled = () => false; return (${app.match(/^ {4}if: (.+)$/m)![1]})`
    ) as (github: object, inputs: object, needs: object) => boolean;
    const selected = (value: string) => ({
      changes: { result: 'success', outputs: { colab_app: value } },
    });
    const dispatch = { event_name: 'workflow_dispatch', event: {} };
    const cut = { release_cut: 'a'.repeat(40) };
    for (const schedule of ['23 5 * * 1', '37 2 * * 0,2-6'])
      expect(runsApp({ event_name: 'schedule', event: { schedule } }, {}, selected('false'))).toBe(
        true
      );
    expect(runsApp(dispatch, {}, selected('false'))).toBe(true);
    expect(runsApp(dispatch, cut, selected('false'))).toBe(false);
    expect(runsApp(dispatch, { ...cut, component_specs: true }, selected('false'))).toBe(true);
    const pull = { event_name: 'pull_request', event: { action: 'synchronize' } };
    expect(runsApp(pull, {}, selected('true'))).toBe(true);
    expect(runsApp(pull, {}, selected('false'))).toBe(false);
    // One cron or the other fires on every day of the week.
    expect([...workflow.matchAll(/cron: '\d+ \d+ \* \* ([\d,-]+)'/g)].map((m) => m[1])).toEqual([
      '1',
      '0,2-6',
    ]);
    expect(app).toContain('permissions:\n      contents: read');
    expect(app).toContain('pnpm --filter @tmt/colab-app --fail-if-no-match test:browser');
    expect(app).toContain('uses: ./.github/actions/install-chromium-deps');
    expect(app).toContain('playwright install chromium');
    expect(app).not.toContain('--with-deps');
    // Whole-file shards retain separate concurrency groups and evidence; none cancels another.
    expect(app).toContain('fail-fast: false');
    expect(app).toContain(
      `|| '[${Array.from({ length: COMPONENT_SHARDS }, (_, index) => index + 1).join(', ')}]') }}`
    );
    expect(app).toContain(
      'shard_files="$(node scripts/colab-acceptance-shards.mjs ${{ matrix.shard }} ${{ strategy.job-total }} component)"'
    );
    expect(app).not.toContain('--shard=');
    expect(app).toContain('--reporter=dot,json');
    expect(app).toContain(
      'PLAYWRIGHT_JSON_OUTPUT_FILE: ${{ runner.temp }}/colab-app-results/results.json'
    );
    expect(app).toContain('-${{ matrix.shard }}\n      cancel-in-progress');
    expect(app).toContain('name: colab-app-results-${{ matrix.shard }}');
    expect(app).toContain('retention-days: 7');
    expect(app).not.toContain('COLAB_SERVE_EXECUTABLE');
    expect(app).not.toContain('cargo');
    expect(workflow).toContain('ci-scope.mjs "$BASE_SHA" "$HEAD_SHA" >> "$GITHUB_OUTPUT"');
    expect(workflow).toContain(
      "if: (github.event.schedule == '23 5 * * 1' || github.event_name == 'workflow_dispatch' || (github.event.action != 'labeled' && needs.changes.outputs.colab_harness == 'true')) && needs.changes.result == 'success' && !cancelled()\n"
    );
    expect(workflow).toContain('test:browser --engines chromium 2>&1 | tee');
    expect(workflow).toContain('shell: bash');
    const linux = job('colab-browser');
    const safetyNet = linux.slice(
      linux.indexOf('      - name: Select safety net libraries'),
      linux.indexOf('      - name: Set up Go')
    );
    expect(safetyNet.match(/if: github.event_name != 'pull_request'/g)).toHaveLength(3);
    expect(safetyNet).toContain('id: safety-deps');
    expect(safetyNet).toContain('uses: ./.github/actions/apt-install');
    expect(safetyNet).toContain('${{ steps.safety-deps.outputs.packages }}');
    expect(safetyNet.trim().endsWith('exec playwright install chromium firefox webkit')).toBe(true);
    const common =
      safetyNet
        .match(/packages: >-\n((?: {12}[a-z0-9].+\n)+)/)?.[1]
        .trim()
        .split(/\s+/) ?? [];
    // Sorted, deduplicated tools + three browser package sets from Playwright 1.63.0.
    for (const [version, digest] of [
      ['24.04', '94656d88ccff3eb2be9242a4ef16bdecb30c23db6acceda049e9332189448899'],
      ['26.04', '83836ebd2d8708cde0e8d3ba226ce1e7d1b4384ce5d82e1bb9f6154dcaa76823'],
    ]) {
      const line = safetyNet.split('\n').find((row) => row.includes('ubuntu:' + version + ')'));
      const extra = line?.match(/'packages=([^']+)'/)?.[1].split(' ') ?? [];
      expect(
        createHash('sha256')
          .update([...common, ...extra].sort().join('\n'))
          .digest('hex'),
        version
      ).toBe(digest);
    }
    expect(linux).toContain('runs-on: ubuntu-latest');
    expect(linux).toContain('COLAB_EXPECT_REFUSED_ENGINES: webkit');
    expect(linux).toContain('test:browser --engines chromium,firefox,webkit 2>&1 | tee');
    expect(linux).toContain('pnpm --filter @tmt/colab-app --fail-if-no-match build');
    const macos = job('colab-webkit-macos');
    expect(macos).toContain('runs-on: macos-latest');
    expect(macos).not.toContain('COLAB_EXPECT_REFUSED_ENGINES');
    // Only the job that can end an experiment run comes before it (runner-queue.test.ts).
    expect(macos).toContain('\n    needs: give-way\n');
    expect(macos).toContain('permissions:\n      contents: read');
    expect(macos).toContain('playwright install webkit');
    expect(macos).toContain('test:browser --engines webkit 2>&1 | tee');
    for (const platform of [linux, macos]) {
      expect(platform).toContain('uses: ./.github/actions/setup-go-toolchain');
      expect(platform).toContain('go-mod: go/go.mod');
      expect(platform).not.toMatch(/install-ci-rust|rust-cache|cargo build/);
    }
    const runner = readFileSync(
      new URL(
        '../../../extensions/tmt-page/typescript/colab-client/test/differential.mjs',
        import.meta.url
      ),
      'utf8'
    );
    expect(runner).toContain("'test', '-c', '-mod=readonly', '-o', peer, './internal/pagemodel'");
    expect(runner).toContain('spawnSync(peer, [example]');
    expect(runner).not.toContain("'cargo'");
    expect(macos).toContain('name: colab-webkit-macos-results');
    const admission = macos.match(/^ {4}if: (.+)$/m)?.[1];
    expect(admission).toBe(
      "(github.event.schedule == '23 5 * * 1' || (github.event_name == 'workflow_dispatch' && !inputs.release_cut)) && !cancelled()"
    );
    const admitted = new Function(
      'github',
      'inputs = {}',
      `const cancelled = () => false; return (${admission})`
    );
    expect(
      admitted({ event_name: 'workflow_dispatch', event: {} }, { release_cut: 'a'.repeat(40) })
    ).toBe(false);
    for (const event_name of [
      'schedule',
      'workflow_dispatch',
      'pull_request',
      'merge_group',
      'push',
    ]) {
      expect(
        admitted({
          event_name,
          event: { schedule: event_name === 'schedule' ? '23 5 * * 1' : undefined },
        }),
        event_name
      ).toBe(['schedule', 'workflow_dispatch'].includes(event_name));
    }
    expect(admitted({ event_name: 'schedule', event: { schedule: '37 2 * * 0,2-6' } })).toBe(false);
    expect(ci).not.toContain('colab-webkit-macos');
    expect(workflow).toContain('if: always()');
    expect(workflow).toContain('retention-days: 7');
    expect(workflow).toContain('actions/cache/restore@v4');
    expect(workflow).toContain(
      'colab-playwright-${{ runner.os }}-${{ runner.arch }}-${{ steps.playwright.outputs.version }}'
    );
    expect(workflow).toContain(
      "if: github.ref == 'refs/heads/main' && steps.browsers.outputs.cache-hit != 'true'"
    );
    expect(workflow).toContain('actions/cache/save@v4');
    expect(workflow).not.toMatch(/colab-rust-reference|matrix\.colab|native-rust|install-ci-rust/);
    // One job builds what the served and acceptance jobs run (#6938 CI step 1); they never build.
    const binaries = job('colab-binaries');
    expect(binaries).toContain('needs: changes');
    expect(binaries).toContain(
      "!cancelled() && (!inputs.release_cut || needs.changes.result == 'success') && ("
    );
    expect(binaries).toContain(
      "(github.event.action != 'labeled' && needs.changes.outputs.colab_served == 'true') ||"
    );
    // Neither a label edit nor a newer head cancels the build a running wave downloads from.
    expect(binaries).not.toContain('concurrency:');
    expect(binaries).toContain('runs-on: ubuntu-24.04');
    expect(binaries).toContain('permissions:\n      contents: read');
    expect(binaries).toContain('persist-credentials: false');
    expect(binaries).not.toContain('CARGO_BUILD_JOBS:');
    expect(binaries).not.toContain('actions/cache/save');
    const appBuild = binaries.indexOf('pnpm --filter @tmt/colab-app --fail-if-no-match build');
    const nativeBuild = binaries.indexOf(
      'sh go/scripts/build-colab.sh extensions/tmt-page/typescript/app/dist go/bin/tmt-page "$(cat go/internal/pagecmd/VERSION)"'
    );
    expect(appBuild).toBeGreaterThan(0);
    expect(nativeBuild).toBeGreaterThan(appBuild);
    expect(binaries).not.toContain('cargo build');
    expect(job('colab-acceptance')).toContain(
      '- *place-colab-binaries\n      - name: Record the tested source'
    );
    expect(binaries).toContain('sh go/scripts/build-cli.sh go/bin/tmt\n');
    expect(binaries).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote'
    );
    expect(binaries).toContain('cp go/bin/tmt go/bin/tmt-remote go/bin/tmt-page');
    expect(binaries).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/examples/provider-script-fixture ./test/fixtures/provider-script-fixture\n'
    );
    expect(binaries).toContain(
      'cp go/bin/examples/provider-script-fixture go/bin/examples/serve-proxy-fixture "$out/real-binaries/examples/"'
    );
    // Built for the browser tests of the page store (#8101), of the owner's remote mount (#8762) and
    // of the share service (#8980) alone; archtest keeps their names out of every release and package step.
    for (const line of [
      'sh go/scripts/build-colab.sh --unpackaged-page-store-on extensions/tmt-page/typescript/app/dist go/bin/tmt-page-unpackaged-page-store-on "$(cat go/internal/pagecmd/VERSION)"\n',
      '(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat,networkcolab -o bin/tmt-remote-unpackaged-network-colab ./cmd/tmt-remote)\n',
      '(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat,colabshare -o bin/tmt-page-unpackaged-share ./cmd/tmt-page)\n',
      'CGO_ENABLED=0 go build -trimpath -o bin/examples/serve-proxy-fixture ./test/fixtures/serve-proxy-fixture\n',
      'cp go/bin/tmt-page-unpackaged-page-store-on go/bin/tmt-page-unpackaged-share go/bin/tmt-remote-unpackaged-network-colab "$out/real-binaries/"\n',
    ])
      expect(binaries).toContain(line);
    expect(binaries).not.toContain('-p tmt-adapters');
    expect(binaries).toContain(
      '(cd "$out" && find real-binaries app-dist -type f -print0 | sort -z | xargs -0 sha256sum) > "$RUNNER_TEMP/SHA256SUMS"'
    );
    expect(binaries).toContain(
      'name: colab-binaries\n          path: ${{ runner.temp }}/colab-binaries\n          if-no-files-found: error\n          retention-days: 1'
    );
    // Every download is checked before use: each digest matches and no unlisted file arrived.
    const placeBinaries = [
      '(cd "$src" && sha256sum --strict --quiet --check SHA256SUMS)',
      'test "$(cd "$src" && find real-binaries app-dist -type f | LC_ALL=C sort)" = "$(cut -c67- "$src/SHA256SUMS" | LC_ALL=C sort)"',
      'cp -R "$src/real-binaries" go/bin/real-binaries',
      'cp -R "$src/app-dist" extensions/tmt-page/typescript/app/dist',
    ];
    expect(workflow.match(/- &download-colab-binaries\n/g)).toHaveLength(1);
    expect(workflow.match(/- &place-colab-binaries\n/g)).toHaveLength(1);
    for (const line of placeBinaries) expect(workflow).toContain(line);
    expect(workflow.indexOf(placeBinaries[0])).toBeLessThan(workflow.indexOf(placeBinaries[2]));
    expect(workflow).toContain(
      "colab_acceptance: ${{ steps.scope.outputs.colab_acceptance || 'false' }}"
    );
    const acceptance = job('colab-acceptance');
    expect(acceptance).toContain('needs: [changes, colab-binaries]');
    expect(acceptance).toContain("!cancelled() && needs.colab-binaries.result == 'success' && (");
    expect(acceptance).toContain(
      "github.event.schedule == '23 5 * * 1' || github.event_name == 'workflow_dispatch' ||"
    );
    // Evaluate the admission for each event: every head runs once, selected or labeled.
    const foldedAdmission = (body: string) => {
      const text = /^ {4}if: >-\n([\s\S]*?)\n {4}[a-z#]/m.exec(body)?.[1];
      expect(text, 'a folded job condition').toBeDefined();
      const expression = text!
        .replace(/\s+/g, ' ')
        .replace("!cancelled() && needs.colab-binaries.result == 'success' && ", '')
        .replaceAll(
          "contains(github.event.pull_request.labels.*.name, 'colab-acceptance')",
          "github.event.pull_request.labels.includes('colab-acceptance')"
        )
        .replaceAll('needs.colab-binaries.result', 'needs.binaries')
        .replaceAll('needs.changes.', 'needs.changes_.')
        .replaceAll(' == ', ' === ')
        .replaceAll(' != ', ' !== ');
      return new Function('github', 'needs', `return (${expression});`) as (
        github: unknown,
        needs: unknown
      ) => boolean;
    };
    const admits = foldedAdmission(acceptance);
    const event = (
      event_name: string,
      action = '',
      labels: string[] = [],
      label = '',
      selected = '',
      schedule = event_name === 'schedule' ? '23 5 * * 1' : undefined
    ) =>
      admits(
        {
          event_name,
          event: { action, schedule, label: { name: label }, pull_request: { labels } },
        },
        { changes_: { outputs: { colab_acceptance: selected } } }
      );
    expect(event('push')).toBe(false);
    for (const name of ['schedule', 'workflow_dispatch']) expect(event(name), name).toBe(true);
    expect(event('schedule', '', [], '', '', '37 2 * * 0,2-6')).toBe(false);
    const label = ['colab-acceptance'];
    for (const [action, labels, added, selected, expected] of [
      // Selected by the diff: runs on each new head, label or not; adding the label starts nothing.
      ['opened', [], '', 'true', true],
      ['synchronize', [], '', 'true', true],
      ['reopened', label, '', 'true', true],
      ['labeled', label, 'colab-acceptance', 'true', false],
      // Not selected: only the label admits it, and a PR created with it runs on `labeled` alone.
      ['opened', label, '', 'false', false],
      ['labeled', label, 'colab-acceptance', 'false', true],
      ['synchronize', label, '', 'false', true],
      ['synchronize', [], '', 'false', false],
      ['labeled', label, 'other', 'false', false],
      ['unlabeled', [], 'colab-acceptance', '', false],
    ] as const) {
      expect(
        event('pull_request', action, [...labels], added, selected),
        `${action} ${labels.join()} ${added} selected=${selected}`
      ).toBe(expected);
    }
    expect(acceptance).toContain(
      "contains(github.event.pull_request.labels.*.name, 'colab-acceptance')"
    );
    expect(acceptance).toMatch(/^ {4}concurrency:\n {6}group: colab-acceptance-/m);
    expect(acceptance).toContain(
      "cancel-in-progress: ${{ github.event_name == 'pull_request' && github.event.action != 'labeled' }}"
    );
    expect(acceptance).toContain('runs-on: ubuntu-24.04');
    expect(acceptance).toContain('timeout-minutes: 30');
    expect(acceptance.indexOf('name: Record acceptance job start')).toBeLessThan(
      acceptance.indexOf('uses: actions/checkout@v4')
    );
    expect(acceptance).toContain('TMT_ACCEPTANCE_STARTED_AT=$(date +%s)');
    expect(acceptance).not.toContain('actions: read');
    expect(acceptance).toContain('node scripts/colab-acceptance-run.mjs ${{ matrix.shard }} pnpm');
    expect(acceptance).toContain('permissions:\n      contents: read');
    // Shards build nothing: they run the once-built executables and app after the digest check.
    expect(acceptance).not.toContain('cargo ');
    expect(acceptance).not.toContain('build-cli.sh');
    expect(acceptance).not.toContain('install-ci-rust');
    expect(acceptance).not.toContain('--fail-if-no-match build');
    expect(acceptance).toContain(
      '      - *download-colab-binaries\n      - *place-colab-binaries\n'
    );
    expect(acceptance).toContain(
      'pnpm --filter @tmt/colab-app... --fail-if-no-match install --frozen-lockfile --ignore-scripts'
    );
    expect(acceptance).toContain(
      'uses: ./.github/actions/apt-install\n        with:\n          packages: tmux'
    );
    expect(acceptance).not.toContain('actions/cache/save');
    // A stale PR head may lack helpers added on main, including the always-run report step.
    // PRs have no release_cut input, so checkout still defaults to the merge ref.
    expect(acceptance.match(/^ +ref:.*$/gm)).toEqual(['          ref: ${{ inputs.release_cut }}']);
    expect(acceptance).toContain('PR_HEAD_SHA: ${{ github.event.pull_request.head.sha }}');
    expect(acceptance).toContain(
      'printf \'pr-head: %s\\ntested-merge: %s\\n\' "$PR_HEAD_SHA" "$(git rev-parse HEAD)" > "$RUNNER_TEMP/colab-acceptance-results/tested-head.txt"'
    );
    expect(acceptance).toContain('persist-credentials: false');
    // The executables and fixture are placed before the shard runs and recorded as tested.
    expect(acceptance.indexOf('*place-colab-binaries')).toBeLessThan(
      acceptance.indexOf('test:acceptance --workers=1 --reporter=list,json')
    );
    expect(acceptance).toContain(
      '(cd go/bin/real-binaries && sha256sum tmt tmt-remote tmt-page examples/provider-script-fixture) >'
    );
    expect(acceptance).toContain('test:acceptance --workers=1 --reporter=list,json');
    // Eight shards run the one single-worker suite (#2827): each builds its own world from the
    // once-built executables, keeps its own concurrency group and evidence, and none cancels another.
    expect(acceptance).toContain('fail-fast: false');
    // All eight unless the Core-only selection asks for the one smoke job (#8829).
    expect(acceptance).toContain(`|| '[1, 2, 3, 4, 5, 6, 7, 8]') }}`);
    expect(acceptance).toContain(
      'shard_files="$(node scripts/colab-acceptance-shards.mjs ${{ matrix.shard }} 8)"'
    );
    expect(acceptance).toContain('if [ "${#files[@]}" -eq 0 ]; then');
    expect(acceptance).toContain('"${files[@]}"');
    expect(acceptance).not.toContain('--shard=');
    expect(acceptance).toContain('-${{ matrix.shard }}\n      # A label edit must never cancel');
    expect(acceptance).toContain('name: colab-acceptance-results-${{ matrix.shard }}');
    expect(acceptance).not.toContain('continue-on-error');
    expect(acceptance).not.toContain('|| true');
    const upload = acceptance.slice(
      acceptance.indexOf('      - name: Upload public acceptance evidence')
    );
    expect(upload).toContain('if: always()');
    expect(upload).toContain('path: ${{ runner.temp }}/colab-acceptance-results');
    expect(upload).toContain('retention-days: 7');
    expect(upload).not.toContain('colab-acceptance-private');

    expect(acceptance).toContain('node typescript/scripts/colab-acceptance-report.mjs');
    expect(acceptance).toContain('RELEASE_CUT: ${{ inputs.release_cut }}');
    expect(acceptance).toContain('ACCEPTANCE_SHARD: ${{ matrix.shard }}');
    expect(acceptance).not.toContain('dist-hosted');
    expect(workflow).toContain("colab_served: ${{ steps.scope.outputs.colab_served || 'false' }}");
    const served = job('colab-served');
    expect(app).toContain('&app-chromium-restore');
    expect(app).toContain(
      'colab-chrome-chromium-${{ runner.os }}-${{ runner.arch }}-${{ steps.playwright.outputs.version }}'
    );
    const stress = job('colab-stress');
    expect(workflow).toContain("cron: '37 2 * * 0,2-6'");
    expect(binaries).toContain("github.event_name == 'schedule' ||");
    expect(stress).toContain(
      "if: github.event_name == 'schedule' && github.ref == 'refs/heads/main' && needs.changes.result == 'success' && needs.colab-binaries.result == 'success' && !cancelled()\n"
    );
    expect(stress).toContain('needs: [changes, colab-binaries]');
    expect(stress).toContain('permissions:\n      contents: read');
    expect(stress).toContain('- *download-colab-binaries\n      - *place-colab-binaries');
    expect(stress).toContain(
      'pnpm --filter @tmt/colab-app --fail-if-no-match test:stress --workers=1'
    );
    expect(stress).not.toMatch(/issues: write|upload-artifact|test:acceptance|cache\/save/);
    const report = job('report-scheduled');
    expect(report).toContain('needs: [colab-binaries, colab-stress, colab-app]');
    expect(report).toContain(
      "!cancelled() && github.event_name == 'schedule' && github.ref == 'refs/heads/main' &&\n" +
        "      (contains(needs.*.result, 'failure') || needs.colab-app.result != 'success')\n"
    );
    expect(report).toContain('permissions:\n      issues: write');
    expect(report).toContain('uses: ./.github/workflows/report-scheduled-failure.yml');
    for (const consumer of [acceptance, served, stress]) {
      expect(consumer).toContain('PLAYWRIGHT_BROWSERS_PATH=$RUNNER_TEMP/colab-chrome-browsers');
      expect(consumer).toContain('- *app-playwright-version\n      - *app-chromium-restore');
      expect(consumer.indexOf('*app-chromium-restore')).toBeLessThan(
        consumer.indexOf('playwright install chromium')
      );
    }
    expect(served).toContain('needs: [changes, colab-binaries]');
    expect(served).toContain(
      "!cancelled() && needs.colab-binaries.result == 'success' &&\n      (github.event.schedule == '23 5 * * 1' || github.event_name == 'workflow_dispatch' || (github.event.action != 'labeled' && needs.changes.outputs.colab_served == 'true'))"
    );
    expect(served).toContain(
      'group: colab-served-${{ github.event.pull_request.number || github.ref }}'
    );
    expect(served).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    expect(served).toContain('permissions:\n      contents: read');
    expect(served).toContain('persist-credentials: false');
    expect(served).not.toContain('actions/cache/save');
    expect(served).not.toContain('cargo ');
    expect(served).toContain('- &download-colab-binaries\n');
    expect(served).toContain(
      'COLAB_SERVE_EXECUTABLE: ${{ github.workspace }}/go/bin/real-binaries/tmt-page'
    );
    // The isolated door's paired checks run the same executables, or they would skip.
    expect(served).toContain(
      'TMT_REMOTE_BINARY: ${{ github.workspace }}/go/bin/real-binaries/tmt-remote'
    );
    expect(served).toContain(
      'TMT_COLAB_BINARY: ${{ github.workspace }}/go/bin/real-binaries/tmt-page'
    );
    expect(served).toContain('name: Pages native served specs (Chromium)');
    expect(served).toContain("COLAB_SERVE_REQUIRED: '1'");
    expect(served).toContain("COLAB_SERVE_EMBEDDED: '1'");
    expect(served).toContain("TMT_AGENT: '1'");
    expect(served).toContain('BROWSER: /usr/bin/true');
    expect(served).toContain('COLAB_SERVE_APP_DIR: ${{ runner.temp }}/colab-served-app');
    // The share service (#8980) runs on its own executable, and a change of its spec selects it.
    expect(served).toContain(
      'COLAB_SHARE_BIN: ${{ github.workspace }}/go/bin/real-binaries/tmt-page-unpackaged-share'
    );
    expect(served).toContain('pnpm --filter @tmt/colab-app --fail-if-no-match test:share --output');
    for (const file of [
      'share/share-page.spec.ts',
      'share/whole-path.spec.ts',
      'share/service.ts',
      'playwright.share.config.ts',
    ])
      expect(selectColabServed([`extensions/tmt-page/typescript/app/${file}`]), file).toBe(true);
    expect(served).toContain(
      'cp -R ../extensions/tmt-page/typescript/app/dist "$COLAB_SERVE_APP_DIR"'
    );
    expect(served).toContain(
      'trap \'mv "$RUNNER_TEMP/colab-served-checkout" ../extensions/tmt-page/typescript/app/dist\' EXIT'
    );
    const appPath = 'extensions/tmt-page/typescript/app';
    const appRoot = fileURLToPath(new URL(`../../../${appPath}/`, import.meta.url));
    const door = path.join(appRoot, 'e2e/isolated-door');
    const doorSuites = { 'e2e/spa-links.spec.ts': 'the door serving the TMT app' };
    const doorSpecs = readdirSync(path.join(appRoot, 'e2e'), { encoding: 'utf8', recursive: true })
      .filter((file) => /\.(?:spec|test)\.[cm]?[jt]sx?$/.test(file))
      .map((file) => `e2e/${file}`)
      .filter((file) => {
        const source = path.join(appRoot, file);
        return imports(source, readFileSync(source, 'utf8')).some(
          (edge) =>
            edge.startsWith('.') &&
            path.resolve(path.dirname(source), edge.replace(/\.[cm]?[jt]sx?$/, '')) === door
        );
      })
      .sort();
    expect(
      doorSpecs,
      'Register each isolated-door spec and its native describe in colab-served'
    ).toEqual(Object.keys(doorSuites).sort());
    const grep = [' served\\.spec\\.ts '];
    for (const [file, title] of Object.entries(doorSuites)) {
      const source = path.join(appRoot, file);
      const spec = ts.createSourceFile(file, readFileSync(source, 'utf8'), ts.ScriptTarget.Latest);
      expect(
        spec.statements.some(
          (statement) =>
            ts.isExpressionStatement(statement) &&
            ts.isCallExpression(statement.expression) &&
            statement.expression.expression.getText(spec) === 'test.describe' &&
            statement.expression.arguments.length > 0 &&
            ts.isStringLiteralLike(statement.expression.arguments[0]) &&
            statement.expression.arguments[0].text === title
        ),
        `${file} must declare the native describe selected by colab-served`
      ).toBe(true);
      expect(selectColabServed([`${appPath}/${file}`]), file).toBe(true);
      const literal = `${path.basename(file)} ${title}`.replace(/[.*+?^${}()|[\]\\$]/g, '\\$&');
      grep.push(` ${literal} `);
    }
    expect(served).toContain(
      `native_specs=(e2e/served.spec.ts ${doorSpecs.join(' ')}\n` +
        `            --grep '${grep.join('|')}')`
    );
    expect(served).toContain('test:browser "${native_specs[@]}" --list --reporter=json');
    expect(served).toContain('test:browser "${native_specs[@]}" --workers=1 --reporter=list,json');
    const [proof, servedUpload] = served.split(
      '      - name: Upload native served failure evidence'
    );
    expect(
      proof
        .trim()
        .endsWith(
          'node scripts/colab-native-spec-report.mjs "$RUNNER_TEMP/colab-served-results/list.json" "$PLAYWRIGHT_JSON_OUTPUT_FILE"'
        )
    ).toBe(true);
    expect(servedUpload.trim()).toBe(
      [
        'if: failure()',
        '        uses: actions/upload-artifact@v4',
        '        with:',
        '          name: colab-served-results',
        '          path: ${{ runner.temp }}/colab-served-results',
        '          if-no-files-found: warn',
        '          retention-days: 7',
      ].join('\n')
    );

    expect(served).not.toContain('colab-acceptance-shards');
    expect(served).not.toContain('continue-on-error');
  });
});

it.each([
  'go/cmd/tmt-page/main.go',
  'go/internal/pagemodel/doc.go',
  'go/internal/adapters/pages/serve/assets.go',
])('keeps released Pages %s in full CI', (file) => {
  const files = [file];
  expect(explainCiSelection(files)).toMatchObject([{ owner: 'tmt-page', native: true }]);
  expect(selectNativeScope(files)).toBe('full');
  expect(
    isReleased(
      parseComponentMap(
        readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
      ),
      'tmt-page'
    )
  ).toBe(true);
});

it('schedules full CI for the component map and archive producers', () => {
  for (const file of [
    '.github/components.json',
    'scripts/build-native-artifact.sh',
    'go/scripts/go-native-artifact.sh',
    'go/scripts/build-colab.sh',
    'go/internal/archtest/goroutine_test.go',
  ]) {
    expect(selectNativeScope([file]), file).toBe('full');
  }
});
it('enforces current PR Agent attribution for PRs and merge groups in Code quality', () => {
  const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
  const quality = ci.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
  expect(quality.indexOf('Check current PR Agent attribution')).toBeGreaterThan(
    quality.indexOf('Check conventional PR titles')
  );
  expect(quality).toContain('run: node typescript/scripts/pr-agent-check.mjs');
  expect(quality).not.toContain('pr-agent-check.mjs --');
  const feedback = readFileSync(
    new URL('../../../.github/workflows/pr-title.yml', import.meta.url),
    'utf8'
  );
  expect(feedback).toContain('types: [opened, edited, reopened, synchronize]');
  expect(feedback).toContain('name: Conventional PR title');
  expect(feedback).toContain('run: node typescript/scripts/pr-agent-check.mjs');
  expect(feedback).not.toContain('--report-only');
  expect(feedback).toContain('contents: read');
  expect(feedback).toContain('pull-requests: read');
  expect(ci).not.toContain('pull-requests: write');
});

it('rejects hostname commit addresses on pull requests first in Code quality', () => {
  const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
  const quality = ci.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
  const step = quality.split('      - name: Check PR commit author and committer emails\n')[1];
  expect(step.split('\n      - name:')[0]).toBe(
    "        if: github.event_name == 'pull_request'\n        run: node typescript/scripts/pr-commit-email-check.mjs"
  );
  expect(quality.indexOf('Check PR commit author and committer emails')).toBeLessThan(
    quality.indexOf('Install dependencies')
  );
  expect(quality).toContain('test/tooling/pr-commit-email-check.test.ts');
});

describe('browser UI gallery gate', () => {
  it('selects the complete leaf and closed shared build inputs without unrelated products', () => {
    for (const input of [
      'design/browser-ui/gallery/main.tsx',
      'design/browser-ui/e2e/design-audit.spec.ts',
      'design/tokens/browser.css',
      '.github/workflows/ci.yml',
      'typescript/pnpm-lock.yaml',
      'typescript/pnpm-workspace.yaml',
      'typescript/package.json',
      'typescript/scripts/lint-config.mjs',
      '.github/actions/setup-tooling/action.yml',
      '.github/actions/fetch-pinned-archive/action.yml',
      '.github/actions/fetch-pinned-archive/download.sh',
      '.github/actions/fill-tool-cache/action.yml',
      '.github/actions/setup-node-toolchain/action.yml',
      '.github/actions/apt-install/action.yml',
      '.github/actions/apt-install/cached/action.yml',
      '.github/actions/install-chromium-deps/action.yml',
      'go/internal/ops/testdata/board/home/tests/oracle.json',
      'go/internal/clistyle/theme.go',
    ])
      expect(selectBrowserUi([input]), input).toBe(true);
    for (const input of [
      'site/src/main.tsx',
      'extensions/tmt-page/typescript/app/src/router.tsx',
      'extensions/tmt-remote/assets/pair.js',
      'README.md',
      // No gallery step runs the selector; its own tests cover it.
      'typescript/scripts/ci-scope.mjs',
      'typescript/scripts/ci-scope.d.mts',
      'typescript/test/tooling/ci-scope.test.ts',
    ])
      expect(selectBrowserUi([input]), input).toBe(false);
    expect(selectBrowserUi([])).toBe(false);
    for (const result of ['failure', 'cancelled', 'skipped', ''])
      expect(ciGatePasses('true', [result])).toBe(false);
    expect(ciGatePasses('true', [])).toBe(false);
    expect(ciGatePasses('true', ['success'])).toBe(true);
    expect(ciGatePasses('false', ['skipped'])).toBe(true);
  });

  it('selects main and scheduled/manual full runs, but never cache-only seeds', () => {
    const output = (mode: string) => {
      let text = '';
      runCiScope([mode], {
        cwd: '/unused',
        stdout: {
          write: (value: string) => {
            text += value;
          },
        },
        stderr: { write() {} },
      });
      return Object.fromEntries(
        text
          .trim()
          .split('\n')
          .map((line) => line.split('='))
      );
    };
    expect(output('main-full').browser_ui).toBe('true');
    expect(output('full').browser_ui).toBe('true');
    expect(output('seed').browser_ui).toBe('false');
  });

  it('selects every file the TUI docs read at build time', async () => {
    const { sources } = await import('../../../design/browser-ui/docs/tui/generate.mjs');
    for (const source of sources) expect(selectBrowserUi([source]), source).toBe(true);
  });

  it('keeps every local non-test gallery import within the selector', () => {
    const root = fileURLToPath(new URL('../../../', import.meta.url));
    const seen = new Set<string>();
    const outside: string[] = [];
    const visit = (file: string) => {
      if (seen.has(file)) return;
      seen.add(file);
      const relative = path.relative(root, file).split(path.sep).join('/');
      if (!selectBrowserUi([relative])) {
        outside.push(relative);
        return;
      }
      const text = readFileSync(file, 'utf8');
      const edges = /\.[cm]?[jt]sx?$/.test(file)
        ? imports(file, text)
        : file.endsWith('.css')
          ? [...text.matchAll(/@import\s+(?:url\()?['"]([^'"]+)['"]/g)].map((m) => m[1])
          : file.endsWith('.html')
            ? [...text.matchAll(/(?:src|href)=["']([^"']+)["']/g)].map((m) => m[1])
            : [];
      for (const edge of edges) {
        if (edge.startsWith('node:') || /^(?:https?:|data:|#)/.test(edge)) continue;
        const clean = edge.split('?')[0];
        if (!clean.startsWith('.') && !clean.startsWith('/')) {
          // Code quality runs the tooling tests before installing the leaf. Registry packages
          // are covered by the selected manifest/lockfile, not by ambient node_modules links.
          let home = path.dirname(file);
          while (!ts.sys.fileExists(path.join(home, 'package.json')) && home !== root)
            home = path.dirname(home);
          const manifest = JSON.parse(readFileSync(path.join(home, 'package.json'), 'utf8'));
          const name = clean.startsWith('@')
            ? clean.split('/').slice(0, 2).join('/')
            : clean.split('/')[0];
          const pin = {
            ...manifest.dependencies,
            ...manifest.devDependencies,
            ...manifest.peerDependencies,
          }[name];
          expect(typeof pin, `undeclared package ${edge} in ${relative}`).toBe('string');
          // A new local/workspace package needs an explicit graph edge, never a registry escape.
          expect(pin, `local package ${edge} needs selector coverage`).not.toMatch(
            /^(?:workspace:|file:|link:)/
          );
          continue;
        }
        const resolved = ts.resolveModuleName(
          clean,
          file,
          { moduleResolution: ts.ModuleResolutionKind.Bundler },
          ts.sys
        ).resolvedModule;
        const target =
          resolved?.resolvedFileName ??
          (clean.startsWith('/')
            ? path.join(root, 'design/browser-ui/gallery', clean)
            : path.resolve(path.dirname(file), clean));
        visit(target);
      }
    };
    visit(path.join(root, 'design/browser-ui/gallery/index.html'));
    visit(path.join(root, 'design/browser-ui/vite.gallery.config.ts'));
    expect(seen.size).toBeGreaterThan(20);
    expect(outside).toEqual([]);
    // A future relative import cannot silently add an unselected product input.
    expect(selectBrowserUi(['extensions/tmt-page/typescript/app/src/router.tsx'])).toBe(false);
  });

  it('uses the existing Chromium install verbatim and gates the selected job', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const job = (name: string) =>
      ci.split(`\n  ${name}:\n`)[1]?.split(/\n {2}[a-z0-9-]+:\n/)[0] ?? '';
    const browser = job('browser-ui');
    const chrome = job('colab-chrome');
    const chromiumSteps = (text: string) =>
      text.slice(
        text.indexOf('      - name: Point Playwright'),
        text.indexOf('      - name: Set up Go for the shipped executable')
      );
    expect(browser).toContain(
      "if: needs.changes.outputs.browser_ui == 'true' && !contains(needs.changes.outputs.reused, '|browser-ui|')"
    );
    expect(browser).toContain('runs-on: ubuntu-24.04');
    expect(browser).toContain('timeout-minutes: 15');
    expect(browser).toContain('SHARD: ${{ matrix.shard }}');
    expect(browser).toContain("previews='docs-previews[.]spec[.]ts'");
    expect(browser).toContain('1|2) selection=(--grep-invert "$previews" --shard="$SHARD/2") ;;');
    expect(browser).toContain('3) selection=(--grep "$previews" --fully-parallel) ;;');
    expect(browser).toContain('test:browser --workers=2 "${selection[@]}"');
    // Three gallery shards and two TUI docs shards; every entry runs under the same gate result.
    for (const shard of [1, 2, 3])
      expect(browser).toContain(`- { suite: gallery, shard: ${shard} }`);
    for (const shard of [1, 2]) expect(browser).toContain(`- { suite: tui-docs, shard: ${shard} }`);
    expect(browser).toContain("if: matrix.suite == 'tui-docs'");
    expect(browser).toContain(
      'run: pnpm --filter @tmt/browser-ui --fail-if-no-match test:tui-docs --fully-parallel --workers=2 --shard="$SHARD/2"\n'
    );
    expect(browser).toContain('fail-fast: false');
    expect(browser).toContain('retention-days: 7');
    expect(browser).not.toContain('continue-on-error');
    const browserSteps = browser.slice(
      browser.indexOf('      - name: Point Playwright'),
      browser.indexOf('      # #4742: identify the mount')
    );
    // The only package-specific directory/filter substitutions are outside the installer logic.
    expect(
      browserSteps
        .replaceAll('design/browser-ui', 'extensions/tmt-page/typescript/app')
        .replaceAll('@tmt/browser-ui', '@tmt/colab-app')
    ).toBe(chromiumSteps(chrome));
    const gate = job('native-install-gate');
    expect(gate).toMatch(/needs:[\s\S]*browser-ui,/);
    expect(gate).toContain('BROWSER_UI_SELECTED: ${{ needs.changes.outputs.browser_ui }}');
    expect(gate).toContain(
      "BROWSER_UI_RESULT: ${{ needs.browser-ui.result == 'skipped' && contains(needs.changes.outputs.reused, '|browser-ui|') && 'success' || needs.browser-ui.result }}"
    );
    expect(gate).toContain('gate "$BROWSER_UI_SELECTED" "$BROWSER_UI_RESULT"');
    expect(job('complete-main')).toContain('      - browser-ui\n');
    expect(MAIN_FULL_JOBS).toContain('browser-ui');
  });
});

describe('release attribution of the Go-built CLI (#6938)', () => {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  const map = parseComponentMap(readFileSync(`${root}.github/components.json`, 'utf8'));
  const cargo = {
    packages: [],
    closure() {
      throw new Error('Go release consulted Cargo');
    },
  };
  // A synthetic closure of the archive's Go commands: tmt, its Herdr companion, one library
  // package and one embedded tree.
  const goTmt = {
    packages: ['go/cmd/tmt', 'go/cmd/tmt-driver-herdr', 'go/internal/cli'],
    embedded: ['go/internal/cli/guides/tmt', 'go/cmd/tmt-driver-herdr/VERSION'],
  };
  const released = (path: string, workspace?: Parameters<typeof releasedComponentsForPath>[2]) =>
    releasedComponentsForPath(path, map, workspace).map(({ name }) => name);

  it('counts go/ for the CLI only through its Go commands closure or build inputs', () => {
    const workspace = {
      ...cargo,
      goSources: {
        'tmt-page': {
          packages: ['go/cmd/tmt-page', 'go/internal/pagecmd', 'go/internal/sys'],
          embedded: [],
        },
        'tmt-remote': {
          packages: [
            'go/cmd/tmt-remote',
            'go/internal/adapters/remote/door',
            'go/internal/sys',
            'go/internal/remoteprotocol',
          ],
          embedded: [
            'go/internal/adapters/remote/door/assets',
            'go/internal/remoteprotocol/bip39-english.txt',
          ],
        },
        'driver-herdr': {
          packages: ['go/cmd/tmt-driver-herdr', 'go/internal/sys'],
          embedded: ['go/cmd/tmt-driver-herdr/VERSION'],
        },
        cli: { ...goTmt, packages: [...goTmt.packages, 'go/internal/sys'] },
        digest: {
          packages: ['go/cmd/tmt-digest', 'go/internal/digestcmd'],
          embedded: ['go/internal/digestcmd/skill.md'],
        },
        ops: {
          packages: ['go/cmd/tmt-ops', 'go/internal/ops', 'go/internal/sys'],
          embedded: ['go/internal/ops/guides'],
        },
      },
    };
    // The path rule: a commit touching only these roots cuts a CLI alpha only when the shipped
    // archive reads the path (lead and Infra approval, 2026-12-12).
    for (const component of map.components)
      if (component.name === 'cli' || component.name === 'tmt-page')
        expect(component.go?.closureOnly).toEqual(['go']);
    expect(released('go/scripts/archive/NATIVE-INSTALL.md', workspace).sort()).toEqual([
      'cli',
      'digest',
      'driver-herdr',
      'ops',
      'tmt-page',
      'tmt-remote',
    ]);
    expect(released('go/cmd/tmt/main.go', workspace)).toEqual(['cli']);
    expect(released('go/cmd/tmt-driver-herdr/main.go', workspace)).toEqual(['cli', 'driver-herdr']);
    expect(released('go/cmd/tmt-driver-herdr/VERSION', workspace)).toEqual(['cli', 'driver-herdr']);
    expect(released('go/cmd/tmt-driver-herdr/version_test.go', workspace)).toEqual([]);
    expect(released('go/internal/cli/root.go', workspace)).toEqual(['cli']);
    expect(released('go/internal/cli/guides/tmt/SKILL.md', workspace)).toEqual(['cli']);
    expect(released('go/VERSION', workspace)).toEqual(['cli']);
    expect(released('go/scripts/go-native-artifact.sh', workspace)).toEqual([
      'cli',
      'digest',
      'ops',
      'tmt-page',
      'tmt-remote',
      'driver-herdr',
    ]);
    expect(released('go/cmd/tmt-digest/main.go', workspace)).toEqual(['digest']);
    expect(released('go/internal/digestcmd/skill.md', workspace)).toEqual(['digest']);
    expect(released('go/internal/digestcmd/run_test.go', workspace)).toEqual([]);
    expect(released('go/internal/cli/root_test.go', workspace)).toEqual([]);
    expect(released('go/internal/cli/sub/x.go', workspace)).toEqual([]);
    for (const path of [
      'go/cmd/tmt-remote/main.go',
      'go/internal/remotecmd/VERSION',
      'go/internal/adapters/remote/door/assets/remote-v1.js',
      'go/internal/remoteprotocol/bip39-english.txt',
    ])
      expect(released(path, workspace), path).toEqual(['tmt-remote']);
    for (const path of [
      'go/internal/adapters/remote/door/pages_test.go',
      'extensions/tmt-remote/assets/pair.js',
    ])
      expect(released(path, workspace), path).toEqual([]);
    expect(released('go/cmd/tmt-ops/main.go', workspace)).toEqual(['ops']);
    expect(released('go/internal/ops/guides/tmt-ops/SKILL.md', workspace)).toEqual(['ops']);
    expect(released('go/internal/ops/session_test.go', workspace)).toEqual([]);
    expect(released('go/internal/sys/main.go', workspace)).toEqual([
      'cli',
      'ops',
      'tmt-page',
      'tmt-remote',
      'driver-herdr',
    ]);
    expect(released('go/README.md', workspace)).toEqual([]);
    expect(released('go/test/fixtures/example/main.go', workspace)).toEqual([]);
    expect(released('go/internal/unused/main.go', workspace)).toEqual([]);
    // Outside the closure-only roots the CLI keeps its owned roots.
    expect(released('rust/Cargo.lock', workspace)).toContain('cli');
    expect(released('skills/tmt/SKILL.md', workspace)).toEqual(['cli']);
    // Callers without a workspace keep the owned roots, as before.
    expect(released('go/README.md')).toEqual(['cli']);
    expect(released('rust/crates/tmt-core/src/lib.rs')).toEqual(['cli']);
    // A release workspace without the Go closure is refused rather than guessed.
    expect(() => released('go/VERSION', cargo)).toThrow('Missing the Go tmt closure of cli.');
    expect(goTmtSourcesInclude(goTmt, 'go/internal/cli/guides/tmt/references/a.md')).toBe(true);
  });

  it('keeps the CLI go block in step with the release targets and its archive build', () => {
    const go = map.components.find(({ name }) => name === 'cli')!.go!;
    const toml = readFileSync(`${root}dist-workspace.toml`, 'utf8');
    const targets = JSON.parse(/^targets = (\[.*\])$/m.exec(toml)![1]) as string[];
    const platform = (target: string) =>
      `${target.includes('apple-darwin') ? 'darwin' : 'linux'}/${target.startsWith('x86_64') ? 'amd64' : 'arm64'}`;
    expect([...go.platforms].sort()).toEqual(targets.map(platform).sort());
    for (const file of go.files) expect(existsSync(`${root}${file}`), file).toBe(true);
    const artifact = readFileSync(`${root}go/scripts/go-native-artifact.sh`, 'utf8');
    expect(artifact).toContain('tags=nativecompat');
    expect(artifact).toContain('./cmd/tmt');
    for (const companion of go.cargoCompanions)
      expect(artifact).toContain(`cargo build --locked -p ${companion} `);
  });

  it('refuses a go block outside the supported producers or with unknown fields or platforms', () => {
    const parse = (name: string, go: unknown) =>
      parseComponentMap(
        JSON.stringify({ components: { [name]: { package: `tmt-${name}`, owns: ['x'], go } } })
      );
    const valid = { platforms: ['linux/amd64'], files: ['go/go.mod'], closureOnly: ['go'] };
    expect(parse('cli', valid).components[0].go).toEqual({
      ...valid,
      commands: ['./cmd/tmt'],
      cargoCompanions: [],
    });
    expect(
      parse('cli', { ...valid, commands: ['./cmd/tmt', './cmd/tmt-driver-herdr'] }).components[0].go
        ?.commands
    ).toEqual(['./cmd/tmt', './cmd/tmt-driver-herdr']);
    expect(() => parse('cli', { ...valid, commands: ['./cmd/tmt-driver-herdr'] })).toThrow(
      'including ./cmd/tmt'
    );
    // A Cargo companion survives only in historical snapshots (alpha cuts before #7485).
    const companion = { ...valid, cargoCompanions: ['tmt-driver-herdr'] };
    expect(() => parse('cli', companion)).toThrow('only to historical snapshots');
    expect(
      parseComponentMap(
        JSON.stringify({
          components: { cli: { package: 'tmt-cli', owns: ['x'], go: companion } },
        }),
        { historical: true }
      ).components[0].go?.cargoCompanions
    ).toEqual(['tmt-driver-herdr']);
    expect(() => parse('tmt-page', valid)).toThrow('./cmd/tmt-page');
    expect(() => parse('tmt-remote', valid)).toThrow('./cmd/tmt-remote');
    expect(() => parse('cli', { ...valid, commands: ['./cmd/tmt', './cmd/tmt-remote'] })).toThrow(
      'including ./cmd/tmt'
    );
    expect(() => parse('remote', valid)).toThrow(
      'only the CLI, Ops, Remote, Pages, Digest and standalone Herdr'
    );
    expect(() => parse('digest', valid)).toThrow('./cmd/tmt-digest');
    expect(
      parse('digest', { ...valid, commands: ['./cmd/tmt-digest'] }).components[0].go?.commands
    ).toEqual(['./cmd/tmt-digest']);
    expect(() => parse('driver-herdr', valid)).toThrow('./cmd/tmt-driver-herdr');
    expect(() => parse('ops', valid)).toThrow('./cmd/tmt-ops');
    expect(
      parse('ops', { ...valid, commands: ['./cmd/tmt-ops'] }).components[0].go?.commands
    ).toEqual(['./cmd/tmt-ops']);
    expect(() => parse('cli', { ...valid, command: './cmd/tmt' })).toThrow(
      'accepts only platforms'
    );
    expect(() => parse('cli', { ...valid, platforms: ['windows/amd64'] })).toThrow(
      'unknown platform'
    );
    expect(() => parse('cli', { ...valid, closureOnly: [] })).toThrow();
  });

  it('reads the Go tmt closure offline for each release platform and unions it', () => {
    const calls: { env: NodeJS.ProcessEnv }[] = [];
    const sources = readGoTmtSources(
      root,
      (_command, _args, options) => {
        calls.push({ env: options.env });
        const dir = options.env.GOOS === 'darwin' ? 'internal/darwinonly' : 'internal/linuxonly';
        return [
          {
            Dir: `${realpathSync(root)}/go/cmd/tmt`,
            Module: { Path: 'github.com/tmt-ninja/tmt/go' },
          },
          {
            Dir: `${realpathSync(root)}/go/${dir}`,
            Module: { Path: 'github.com/tmt-ninja/tmt/go' },
          },
        ]
          .map((entry) => JSON.stringify(entry))
          .join('\n');
      },
      ['linux/amd64', 'darwin/arm64']
    );
    expect(
      calls.map(({ env }) => [
        env.GOOS,
        env.GOARCH,
        env.CGO_ENABLED,
        env.GOPROXY,
        env.GOTOOLCHAIN,
        env.GOFLAGS,
      ])
    ).toEqual([
      ['linux', 'amd64', '0', 'off', 'local', '-mod=readonly'],
      ['darwin', 'arm64', '0', 'off', 'local', '-mod=readonly'],
    ]);
    expect(sources.packages).toEqual([
      'go/cmd/tmt',
      'go/internal/linuxonly',
      'go/internal/darwinonly',
    ]);
  });
});

it('assembles the CLI from the Go release plan and checks all three archives', () => {
  const go = readFileSync(new URL('../../../.github/workflows/go.yml', import.meta.url), 'utf8');
  const assemble = go.split('  release-assemble:\n')[1]!.split('  release-verify:\n')[0]!;
  expect(assemble).toContain('go-dist-plan.py "v$RELEASE_VERSION" > "$RUNNER_TEMP/plan.json"');
  expect(assemble).toContain('go-dist-manifest.py "$RUNNER_TEMP/plan.json" "$RUNNER_TEMP/distrib"');
  expect(assemble).toContain(
    'expected="tmt-cli-aarch64-apple-darwin.tar.gz tmt-cli-aarch64-unknown-linux-musl.tar.gz tmt-cli-x86_64-unknown-linux-musl.tar.gz "'
  );
  expect(assemble).toContain('sha256sum --strict -c "$RUNNER_TEMP/sha256.lines"');
  expect(assemble).not.toMatch(/cargo|rustup|dist (?:plan|build)/i);
});

describe('browser UI selection for a ci.yml change', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/ci.yml', import.meta.url),
    'utf8'
  );
  const edited = (from: string | RegExp, to: string) => {
    const next = workflow.replace(from, to);
    expect(next).not.toBe(workflow);
    return next;
  };

  it('ignores other jobs and runs for the header, the changes job and the gallery job', () => {
    expect(browserUiWorkflowChanged(workflow, workflow)).toBe(false);
    expect(
      browserUiWorkflowChanged(workflow, edited('    name: Go checks\n', '    name: Go check\n'))
    ).toBe(false);
    for (const [from, to] of [
      ['permissions:\n', '# header\npermissions:\n'],
      ['    name: Select affected areas\n', '    name: Select areas\n'],
      ['      - name: Run design gallery audits\n', '      - name: Run audits\n'],
    ])
      expect(browserUiWorkflowChanged(workflow, edited(from!, to!)), from).toBe(true);
  });

  it('follows a YAML anchor the gallery uses, and runs on anything it cannot read', () => {
    const jobs = (shared: string, use = '*setup', extra = '') =>
      `on: push\njobs:\n  changes:\n    steps: []\n  other:\n    steps:\n      - &setup\n        run: ${shared}\n  browser-ui:\n    steps:\n      - ${use}\n${extra}`;
    expect(browserUiWorkflowChanged(jobs('a'), jobs('a'))).toBe(false);
    expect(browserUiWorkflowChanged(jobs('a'), jobs('b'))).toBe(true);
    expect(browserUiWorkflowChanged(jobs('a', 'run: x'), jobs('b', 'run: x'))).toBe(false);
    expect(browserUiWorkflowChanged(jobs('a', '*gone'), jobs('a', '*gone'))).toBe(true);
    const twice = jobs('a', '*setup', '  third:\n    steps:\n      - &setup\n        run: c\n');
    expect(browserUiWorkflowChanged(twice, twice)).toBe(true);
    expect(browserUiWorkflowChanged('on: push\n', 'on: push\n')).toBe(true);
    expect(browserUiWorkflowChanged('on: push\njobs:\n  changes:\n', workflow)).toBe(true);
  });

  it('reads both sides of the selected diff', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'gallery-scope-'));
    try {
      const git = (...args: string[]) =>
        runPackedCommand('git', args, { cwd: root, env: process.env }).trim();
      git('init', '-q', '-b', 'main');
      git('config', 'user.email', 'ci@example.invalid');
      git('config', 'user.name', 'CI');
      git('config', 'commit.gpgsign', 'false');
      const commit = (text: string) => {
        mkdirSync(path.join(root, '.github/workflows'), { recursive: true });
        writeFileSync(path.join(root, '.github/workflows/ci.yml'), text);
        git('add', '-A');
        git('commit', '-q', '-m', 'change');
        return git('rev-parse', 'HEAD');
      };
      const base = commit(workflow);
      const other = commit(edited('    name: Go checks\n', '    name: Go check\n'));
      const gallery = commit(edited('Run design gallery audits', 'Run audits'));
      git('update-ref', 'refs/remotes/origin/main', base);
      const select = (args: string[]) => {
        let out = '';
        runCiScope(args, {
          cwd: root,
          stdout: { write: (text: string) => (out += text) },
          stderr: { write: () => true },
        } as never);
        return out.match(/^browser_ui=(.+)$/m)?.[1];
      };
      expect(select([base, other])).toBe('false');
      expect(select(['merge-group', other])).toBe('false');
      expect(select([other, gallery])).toBe('true');
      expect(select(['merge-group', gallery])).toBe('true');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});

describe('Docker E2E selection', () => {
  const sources = readE2eImageSources();

  it('builds its source list from what the image builds', () => {
    expect(e2eImageCommands()).toEqual(
      expect.arrayContaining([
        './cmd/tmt',
        './cmd/tmt-ops',
        './cmd/tmt-remote',
        './test/fixtures/claude-hook-fixture',
      ])
    );
    expect(sources.packages).toEqual(
      expect.arrayContaining(['go/cmd/tmt', 'go/internal/cli', 'go/internal/adapters/storage'])
    );
    expect(sources.packages).not.toContain('go/internal/pagecmd');
    // Remote's line to a share service is in no released build, and so not in the image.
    expect(sources.packages).toContain('go/internal/remotecmd');
    expect(sources.packages).not.toContain('go/internal/adapters/pages/shares');
    expect(checkE2eImageSources(undefined, () => sources.packages)).toBe(sources.packages.length);
    expect(() => checkE2eImageSources(undefined, () => ['go/internal/unseen'])).toThrow(
      'misses Go packages: go/internal/unseen'
    );
  });

  it('fails when go list reports fewer packages than the selection holds', () => {
    expect(() => checkE2eImageSources(undefined, () => sources.packages.slice(1))).toThrow(
      `go list did not report: ${sources.packages[0]}`
    );
  });

  describe('offline go list', () => {
    const module = 'github.com/tmt-ninja/tmt/go';
    const offline = { Err: 'module lookup disabled by GOPROXY=off' };
    const notice = 'go: downloading golang.org/x/term v0.48.0\n';
    type Row = { ImportPath: string; Dir?: string; Error?: object; DepsErrors?: object[] };
    const root = fileURLToPath(new URL('../../../', import.meta.url));
    const own = (dir: string) => ({
      ImportPath: `${module}/${dir}`,
      Dir: path.join(root, 'go', dir),
      Module: { Path: module },
      DepsErrors: [offline],
    });
    const images = e2eImageCommands().map((command) => own(path.posix.normalize(command)));
    const healthy: Row[] = [
      { ImportPath: 'golang.org/x/term', Error: offline },
      own('internal/cli'),
    ];
    const list = (rows: Row[], cause?: { status: number; stderr: string }) => {
      const stdout = [...rows, ...images].map((row) => JSON.stringify(row, null, '\t')).join('\n');
      return listE2eImagePackages(undefined, (_command, args, { env }) => {
        expect(args.slice(0, 2)).toEqual(['list', '-e']);
        expect(env).toMatchObject({ GOPROXY: 'off', GOTOOLCHAIN: 'local' });
        if (cause) throw new Error('go list', { cause: { ...cause, stdout } });
        return stdout;
      });
    };

    it('accepts third-party packages that were not downloaded, and only download notices', () => {
      const packages = [
        'go/internal/cli',
        ...e2eImageCommands().map((c) => path.posix.join('go', c)),
      ];
      expect(list(healthy)).toEqual(packages);
      expect(list(healthy, { status: 0, stderr: notice })).toEqual(packages);
      for (const cause of [
        { status: 1, stderr: notice },
        { status: 0, stderr: `${notice}go: warning\n` },
        { status: 0, stderr: '' },
      ])
        expect(() => list(healthy, cause)).toThrow('go list');
    });

    it.each<[string, Row]>([
      [
        'a missing import of this module, which go blames on the proxy',
        {
          ImportPath: `${module}/internal/nothere`,
          Error: { Err: 'connectrpc.com/connect@v1.21.1: module lookup disabled by GOPROXY=off' },
        },
      ],
      [
        'a file of this module that does not parse',
        { ImportPath: `${module}/internal/home`, Error: { Err: 'string literal not terminated' } },
      ],
      [
        'any other dependency error',
        { ImportPath: `${module}/internal/home`, DepsErrors: [offline, { Err: 'import cycle' }] },
      ],
      [
        'a third-party package broken for another reason',
        { ImportPath: 'golang.org/x/sys', Error: { Err: 'missing go.sum entry' } },
      ],
    ])('fails for %s', (_reason, row) => {
      for (const cause of [undefined, { status: 0, stderr: notice }])
        expect(() => list([...healthy, row], cause)).toThrow(
          `go list could not resolve ${row.ImportPath}`
        );
    });
  });

  it.each([
    ['go/internal/cli/root_test.go', 'Go test file'],
    ['go/internal/pagecmd/settings.go', 'package the image does not build'],
    ['AGENTS.md', 'prose'],
  ])('skips for %s (%s)', (file) => {
    expect(selectDockerE2e([file])).toBe(false);
  });

  it.each([
    ['go/internal/cli/root.go', 'built package'],
    ['go/internal/adapters/storage/schema.go', 'embedded source'],
    ['go/internal/adapters/remote/door/assets/new.js', 'embedded tree'],
    ['go/internal/cli/testdata/golden.txt', 'test data a scenario may read'],
    ['go/internal/pagecmd/deleted.go', 'deleted source'],
    ['go/go.mod', 'module file'],
    ['go/go.sum', 'module sums'],
    ['go/go.work', 'workspace file'],
    ['go/VERSION', 'CLI version'],
    ['go/scripts/build-cli.sh', 'build script'],
    ['go/test/fixtures/tmux-probe/main.go', 'fixture'],
    ['go/test/clitest/new_test.go', 'copied helper tree'],
    ['typescript/test/e2e/Dockerfile', 'image definition'],
    ['typescript/test/e2e/talk.e2e.test.ts', 'scenario'],
    ['typescript/test/support/executable-fixture.mjs', 'support file'],
    ['typescript/scripts/run-e2e.mjs', 'runner'],
    ['.github/workflows/ci.yml', 'workflow'],
    ['unknown/new.txt', 'unknown path'],
  ])('runs for %s (%s), alone or beside a skipped path', (file) => {
    expect(selectDockerE2e([file])).toBe(true);
    expect(selectDockerE2e(['go/internal/cli/root_test.go', file])).toBe(true);
  });

  it('runs for an empty diff and when the sources cannot be read', () => {
    expect(selectDockerE2e([])).toBe(true);
    const unreadable = () => {
      throw new Error('unreadable');
    };
    expect(selectDockerE2e(['go/internal/pagecmd/settings.go'], undefined, unreadable)).toBe(true);
    expect(selectDockerE2e(['go/internal/cli/root_test.go'], undefined, unreadable)).toBe(true);
  });

  it('keeps the assumptions behind the skip: no adapter compile and no scenario reads Go code', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    expect(workflow.match(/TMT_E2E_ADAPTER_TESTS: '0'/g)).toHaveLength(3);
    expect(workflow).toContain('run: node typescript/scripts/ci-scope.mjs check-e2e-sources');
    for (const dir of ['e2e', 'support']) {
      const root = fileURLToPath(new URL(`../${dir}/`, import.meta.url));
      for (const name of readdirSync(root, { recursive: true, encoding: 'utf8' }))
        if (/\.(?:ts|mjs)$/.test(name))
          expect(
            readFileSync(path.join(root, name), 'utf8').replace(/^\s*(?:\/\/|\*).*$/gm, ''),
            name
          ).not.toMatch(/go\/(?:cmd|internal)\/[^'"`\s]*\.go\b/);
    }
  });
});

describe('Pages acceptance Go sources', () => {
  const repository = fileURLToPath(new URL('../../../', import.meta.url));
  const module = 'github.com/tmt-ninja/tmt/go';
  const offline = { Err: 'module lookup disabled by GOPROXY=off' };
  const notice = 'go: downloading golang.org/x/term v0.48.0\n';
  // The real import graph of the built executables, reported as a runner without Go modules does.
  let cachedReached: string[] | undefined;
  const reached = () => {
    if (cachedReached) return cachedReached;
    const found = new Set([
      'cmd/tmt',
      'cmd/tmt-remote',
      'cmd/tmt-page',
      'test/fixtures/provider-script-fixture',
      'test/fixtures/serve-proxy-fixture',
    ]);
    for (const dir of found)
      for (const name of readdirSync(path.join(repository, 'go', dir)))
        if (name.endsWith('.go') && !name.endsWith('_test.go'))
          for (const [, target] of readFileSync(
            path.join(repository, 'go', dir, name),
            'utf8'
          ).matchAll(/"github\.com\/tmt-ninja\/tmt\/go\/([^"\s]+)"/g))
            found.add(target!);
    cachedReached = [...found];
    return cachedReached;
  };
  let gitRoot: string;
  let gitBase: string;
  beforeAll(() => {
    gitRoot = mkdtempSync(path.join(tmpdir(), 'colab-go-sources-'));
    const git = (...args: string[]) =>
      runPackedCommand('git', args, { cwd: gitRoot, env: process.env }).trim();
    git('init', '-q', '-b', 'main');
    git('config', 'user.email', 'ci@example.invalid');
    git('config', 'user.name', 'CI');
    git('config', 'commit.gpgsign', 'false');
    git('commit', '-q', '--allow-empty', '-m', 'base');
    gitBase = git('rev-parse', 'HEAD');
  });
  afterAll(() => rmSync(gitRoot, { recursive: true, force: true }));
  const read = (dirs: string[], broken: object[] = []) =>
    readColabAcceptanceSources(repository, (_command, args) => {
      expect(args).toEqual(
        expect.arrayContaining(['-e', './cmd/tmt', './cmd/tmt-remote', './cmd/tmt-page'])
      );
      // As go list does, leave out the package that only a build with online sharing has.
      const sharing = args[args.indexOf('-tags') + 1]!.split(',').includes('colabshare');
      const listed = dirs.filter((dir) => sharing || dir !== 'internal/adapters/pages/sharehost');
      const rows = listed.map((dir) => ({
        ImportPath: `${module}/${dir}`,
        Dir: path.join(repository, 'go', dir),
        Module: { Path: module },
        DepsErrors: [offline],
      }));
      const stdout = [{ ImportPath: 'golang.org/x/term', Error: offline }, ...rows, ...broken]
        .map((row) => JSON.stringify(row, null, '\t'))
        .join('\n');
      throw new Error('go list', { cause: { status: 0, stderr: notice, stdout } });
    });
  const select = (file: string, sources: () => ReturnType<typeof read>) => {
    let out = '';
    let evidence = '';
    const git = (...args: string[]) =>
      runPackedCommand('git', args, { cwd: gitRoot, env: process.env }).trim();
    git('checkout', '-q', '--detach', gitBase);
    git('clean', '-fdx', '-q');
    mkdirSync(path.dirname(path.join(gitRoot, file)), { recursive: true });
    writeFileSync(path.join(gitRoot, file), 'changed\n');
    git('add', '-A');
    git('commit', '-q', '-m', 'change');
    runCiScope([gitBase, git('rev-parse', 'HEAD')], {
      cwd: gitRoot,
      stdout: { write: (text: string) => (out += text) },
      stderr: { write: (text: string) => (evidence += text) },
      readTmtSources: sources,
    } as never);
    return { selected: /^colab_acceptance=(.+)$/m.exec(out)?.[1], evidence };
  };

  it('lists every Go program the executables job builds', () => {
    const workflow = readFileSync(
      path.join(repository, '.github/workflows/page-browser.yml'),
      'utf8'
    );
    const built = [
      ...workflow.matchAll(/go build [^\n]*?(\.\/(?:cmd|test)\/[\w/-]+)/g),
      ...['build-cli.sh', 'build-colab.sh'].flatMap((script) => {
        expect(workflow).toContain(`sh go/scripts/${script}`);
        return [
          ...readFileSync(path.join(repository, 'go/scripts', script), 'utf8').matchAll(
            /(cmd\/tmt(?:-colab)?)(?=\/main\.go|\n)/g
          ),
        ];
      }),
    ].map(([, command]) => `./${path.posix.normalize(command!)}`);
    let listed: string[] = [];
    expect(() =>
      readColabAcceptanceSources(repository, (_command, args) => {
        listed = args.filter((arg) => arg.startsWith('./'));
        throw new Error('listed');
      })
    ).toThrow('listed');
    expect([...new Set(built)].sort()).toEqual(listed.sort());
  });

  it('skips acceptance for Go files outside the executables when no module is downloaded', () => {
    const healthy = () => read(reached());
    for (const file of [
      'go/scripts/race-duration-weights.json',
      'go/internal/cli/root_test.go',
      'go/internal/ops/board.go',
    ])
      expect(select(file, healthy).selected, file).toBe('false');
    for (const file of [
      'go/internal/cli/root.go',
      'go/internal/pagecmd/settings.go',
      'go/internal/adapters/interrupt/termination.go',
      // The decoder child is `tmt-page __decoder`; race_on.go builds only under a tag.
      'go/internal/adapters/pagedecoder/request.go',
      'go/internal/adapters/pagedecoder/race_on.go',
      // Online sharing is in no released build, but its changes select acceptance too.
      'go/internal/adapters/pages/sharehost/new.go',
      'go/internal/pagecmd/share_hosted.go',
      'go/go.sum',
      'go/test/fixtures/provider-script-fixture/main.go',
      'go/VERSION',
      'go/internal/pagecmd/VERSION',
      'go/go.mod',
    ])
      expect(select(file, healthy).selected, file).toBe('true');
  });

  it.each<[string, () => ReturnType<typeof read>]>([
    [
      'a package of this module does not resolve',
      () => read(reached(), [{ ImportPath: `${module}/internal/nothere`, Error: offline }]),
    ],
    [
      'a dependency fails for another reason',
      () => read(reached(), [{ ImportPath: `${module}/x`, DepsErrors: [{ Err: 'import cycle' }] }]),
    ],
    [
      'the list lacks a package the imports reach',
      () => read(reached().filter((dir) => dir !== 'internal/pagecmd')),
    ],
  ])('keeps acceptance selected when %s', (_reason, sources) => {
    expect(sources).toThrow('go list');
    const { selected, evidence } = select('go/scripts/race-duration-weights.json', sources);
    expect(selected).toBe('true');
    expect(evidence).toContain('Go tmt build closure unreadable (keeping acceptance selected)');
  });

  it('reads the real package list in Code quality, which has the pinned Go', () => {
    const quality = readFileSync(path.join(repository, '.github/workflows/ci.yml'), 'utf8')
      .split('\n  code-quality:\n')[1]!
      .split(/\n  [\w-]+:\n/)[0]!;
    const command = 'run: node typescript/scripts/ci-scope.mjs check-acceptance-sources\n';
    expect(quality.indexOf(command)).toBeGreaterThan(
      quality.indexOf('uses: ./.github/actions/setup-go-toolchain')
    );
    let out = '';
    const check = (dirs: string[]) =>
      runCiScope(['check-acceptance-sources'], {
        cwd: repository,
        stdout: { write: (text: string) => (out += text) },
        readTmtSources: () => read(dirs),
      } as never);
    check(reached());
    expect(out).toBe(`Pages acceptance selection reads all ${reached().length} Go packages.\n`);
    expect(() => check(reached().filter((dir) => dir !== 'internal/pagecmd'))).toThrow(
      'go list did not report: go/internal/pagecmd'
    );
  });
});

describe('Pages smoke group for a Core-only PR (#8829)', () => {
  const none = () => null;
  const core = 'go/internal/cli/talk.go';
  const workflow = readFileSync(
    new URL('../../../.github/workflows/page-browser.yml', import.meta.url),
    'utf8'
  );

  it('holds the Core-only list', () => {
    expect(
      createHash('sha256').update(COLAB_CORE_ONLY_GO.join('\n')).digest('hex'),
      'Adding a directory moves seven shards off its PRs: update this digest only with that decision.'
    ).toBe('439b06b37cbf3b584bf402732c241cb1e888d16fb896b928519676cf0bb993db');
    for (const root of COLAB_CORE_ONLY_GO) {
      expect(existsSync(new URL(`../../../${root}`, import.meta.url)), root).toBe(true);
      expect(root).not.toMatch(/colab|remote|digest|storage|sqlite|extstate|extobjects|extserve/);
    }
  });

  it.each([[core], [core, 'go/internal/core/digest.go'], [core, 'AGENTS.md']])(
    'runs smoke for %j',
    (...paths) => {
      expect(selectColabSmoke(paths, undefined, none)).toBe(true);
    }
  );

  it.each([
    'go/internal/pagemodel/page.go',
    'go/internal/pagecmd/serve_test.go',
    'go/internal/remotecmd/run.go',
    'go/cmd/tmt-digest/main.go',
    'go/internal/adapters/storage/open.go',
    'go/internal/extstate/store.go',
    'go/internal/adapters/extserve/frame.go',
    'go/internal/newpackage/new.go',
    'go/internal/cli/help_native.json',
    'go/internal/adapters/skills/guides/tmt/SKILL.md',
    'go/go.mod',
    'go/go.sum',
    'design/tokens/colors.css',
    'design/browser-ui/README.md',
    'extensions/tmt-page/typescript/app/src/main.tsx',
    'extensions/tmt-remote/contracts/pairing.md',
    '.github/workflows/page-browser.yml',
    '.github/actions/apt-install/action.yml',
    'an/unknown/file',
  ])('runs all eight when %s is beside a Core file', (other) => {
    expect(selectColabSmoke([core, other], undefined, none)).toBe(false);
    expect(selectColabSmoke([other], undefined, none)).toBe(false);
  });

  it('runs eight under the label and on every dispatch or schedule', () => {
    const job = workflow.split('\n  colab-acceptance:\n')[1].split('\n  colab-stress:\n')[0];
    const expression = job.match(/shard: \$\{\{ fromJSON\((.+)\) \}\}/)![1];
    const matrix = (smoke: string, action: string | undefined, labels: string[]) =>
      JSON.parse(
        new Function(
          'needs',
          'github',
          'contains',
          `return ${expression.replace('github.event.pull_request.labels.*.name', 'github.labels')}`
        )(
          { changes: { outputs: { colab_smoke: smoke } } },
          { event: { action }, labels },
          (list: string[], item: string) => list.includes(item)
        )
      ) as unknown[];
    const all = [1, 2, 3, 4, 5, 6, 7, 8];
    for (const action of ['opened', 'synchronize', 'reopened'])
      expect(matrix('true', action, [])).toEqual(['smoke']);
    expect(matrix('true', 'opened', ['colab-acceptance'])).toEqual(['smoke']);
    for (const action of ['synchronize', 'reopened', 'labeled'])
      expect(matrix('true', action, ['colab-acceptance'])).toEqual(all);
    expect(matrix('false', 'synchronize', [])).toEqual(all);
    expect(matrix('false', undefined, [])).toEqual(all);
    // The label's run is admitted for a smoke head, in both jobs.
    const admitted =
      "needs.changes.outputs.colab_acceptance != 'true' || needs.changes.outputs.colab_smoke == 'true'";
    expect(workflow.split(admitted)).toHaveLength(3);
  });
});
