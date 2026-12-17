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
  symlinkSync,
  rmSync,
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
import { describe, expect, it } from 'vite-plus/test';
import { listE2eFiles } from '../../scripts/e2e-shards.mjs';
import { COMPONENT_SHARDS } from '../../scripts/colab-acceptance-shards.mjs';
import { UNIT_CONSUMER_NAMES } from '../../scripts/unit-test-consumers.mjs';
import { readCargoWorkspace } from '../../scripts/cargo-workspace.mjs';
import {
  PROCESS_JOBS,
  RUST_WORKERS,
  MAIN_FULL_JOBS,
  admitMainFull,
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
  rustGatePasses,
  scopedChecks,
  selectCiAreas,
  selectNativeScope,
  selectRustTests,
  selectColabApp,
  selectColabHarness,
  selectColabChrome,
  selectBrowserUi,
  selectWireContracts,
  selectColabServed,
  selectColabAcceptance,
  selectsColabFull,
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
      '../extensions/tmt-colab/typescript/app': {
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
  const parity = workflow
    .split('      - name: Verify TypeScript terminal frames against the frozen Rust fixture\n')[1]
    .split('\n      - ')[0];
  expect(parity).toContain(
    'pnpm --filter @tmt/colab-app --fail-if-no-match test test/terminal-frame.test.ts'
  );
  expect(parity).not.toMatch(/^\s+if:/m);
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

it('keeps rehearsal proofs runnable after a skipped declaration without bypassing direct dependencies', () => {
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
      rust_tests: 'true',
      native_notices: 'true',
    });
  });

  it('admits current main once and skips a superseded event without retargeting it', () => {
    const reads: string[] = [];
    expect(
      admitMainFull(context, () => {
        reads.push('current');
        return context.sha;
      })
    ).toBe(true);
    expect(
      admitMainFull(context, () => {
        reads.push('newer');
        return 'b'.repeat(40);
      })
    ).toBe(false);
    expect(reads).toEqual(['current', 'newer']);
    const failure = new Error('API unavailable');
    expect(() =>
      admitMainFull(context, () => {
        throw failure;
      })
    ).toThrow(failure);
    expect(() => admitMainFull(context, () => null)).toThrow('no exact commit SHA');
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
    expect(() =>
      admitMainFull(bad, () => {
        reads += 1;
        return context.sha;
      })
    ).toThrow('trusted main push');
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
      'browser_ui',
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
    const names = [
      'Go checks',
      'Native dependency notices',
      'Native process shard 1/2',
      'Native process shard 2/2',
      'Unit tests',
      'Retained tooling tests',
      'Shell and release subprocess tests',
      'Packed install (Linux glibc + musl arm64)',
      'Packed install (Linux glibc + musl x64)',
      'Docker E2E',
      'Docker E2E shard 1/3',
      'Docker E2E shard 2/3',
      'Docker E2E shard 3/3',
    ];
    const rows = names.map((name) => ({
      name,
      run_id: 100,
      head_sha: context.sha,
      status: 'completed',
      conclusion: 'success',
    }));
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
    const reused = read();
    const ids = [
      'go-checks',
      'native-notices',
      'native-process-shard-1',
      'native-process-shard-2',
      'unit-tooling',
      'unit-release',
      'packed-native-install',
      'docker-e2e',
      'docker-e2e-shard-1',
      'docker-e2e-shard-2',
      'docker-e2e-shard-3',
    ];
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    for (const id of MAIN_FULL_JOBS) {
      const job = workflow.split(`\n  ${id}:\n`)[1]!.split(/\n  [\w-]+:\n/)[0]!;
      const condition = /^    if: (.*)$/m.exec(job)?.[1] ?? '';
      expect(condition.includes('outputs.reused'), id).toBe(ids.includes(id));
      if (ids.includes(id)) {
        expect(condition).toContain(`!contains(needs.changes.outputs.reused, '|${id}|')`);
        if (id !== 'docker-e2e')
          expect(workflow).toContain(
            `needs.${id}.result == 'skipped' && contains(needs.changes.outputs.reused, '|${id}|') && 'success' || needs.${id}.result`
          );
      }
    }
    expect(reused.split('|').filter(Boolean).sort()).toEqual(ids.sort());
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
    expect(read(run, rows.slice(1))).toBe('|native-notices|');
    expect(read(run, [...rows, rows[2]])).not.toContain('|native-process-shard-1|');
    for (const change of [
      { head_sha: 'b'.repeat(40) },
      { run_id: 101 },
      { conclusion: 'failure' },
      { conclusion: 'cancelled' },
      { conclusion: 'skipped' },
      { status: 'queued' },
    ]) {
      const partial = read(
        run,
        rows.map((row) => ({
          ...row,
          ...(row.name === 'Unit tests' || row.name.endsWith('arm64)') || row.name.endsWith('2/3')
            ? change
            : {}),
        }))
      );
      expect(partial).not.toMatch(/unit-|packed-|docker-/);
    }
    const needs = completeNeeds();
    needs.changes.outputs!.reused = reused;
    for (const id of ids) needs[id].result = 'skipped';
    expect(mainFullGatePasses(context, needs)).toBe(true);
    for (const id of MAIN_FULL_JOBS) {
      for (const result of ['failure', 'cancelled', ids.includes(id) ? 'success' : 'skipped'])
        expect(mainFullGatePasses(context, { ...needs, [id]: { ...needs[id], result } }), id).toBe(
          false
        );
    }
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
    const stdout = capture();
    const routes: string[] = [];
    runCiScope(['main-admit'], {
      cwd: '/unused',
      env,
      stdout,
      stderr: capture(),
      request: (route) => {
        routes.push(route);
        return { object: { sha: 'b'.repeat(40) } };
      },
    });
    expect(stdout.text()).toBe('admitted=false\nverify=false\nmacos=false\n');
    expect(routes).toEqual(['git/ref/heads/main']);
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
      'issues/3054/comments',
    ]);
    const post = calls[2];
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

  it('retries a timed-out jobs read inside the visibility budget but never retries a POST', () => {
    let reads = 0;
    let writes = 0;
    const timeout = Object.assign(new Error('gh timeout'), { code: 'ETIMEDOUT' });
    expect(() =>
      notifyMainFullFailure(
        context,
        (route, method) => {
          if (route.startsWith('actions/')) {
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
        if (route.startsWith('actions/')) {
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
    expect(routes).toHaveLength(4);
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
    expect(ids.sort()).toEqual([...MAIN_FULL_JOBS, 'complete-main', 'notify-main-failure'].sort());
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
    expect(workflow).toContain(
      "cancel-in-progress: ${{ github.event_name == 'pull_request' || github.event_name == 'push' }}"
    );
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
    'rust/Cargo.lock',
    'rust/rust-toolchain.toml',
    'rust/about.toml',
    'rust/about.hbs',
    'rust/licenses/yrs-0.28.0/LICENSE',
    'rust/Cargo.toml',
    'extensions/tmt-colab/rust/tmt-colab/Cargo.toml',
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
    'rust/Cargo.lock.backup',
    'rust/MyCargo.toml',
    'rust/about.toml.backup',
    'rust/licenses-other/LICENSE',
    'extensions/tmt-colab/rust/tmt-colab/Cargo.toml.backup',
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
    expect(notices).toContain('uses: actions/cache/restore@v4');
    expect(notices).toContain('save-if: false');
    expect(notices).toContain('cargo fetch --locked');
    expect(notices).toContain('cargo-about --version 0.9.2 --features cli --locked');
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

  it('gates the Colab chrome spec through the native gate with a required fixture', () => {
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
      "needs.changes.outputs.verify == 'true' && needs.changes.outputs.colab_chrome == 'true'"
    );
    expect(chrome).toContain('permissions:\n      contents: read');
    expect(chrome).toContain('persist-credentials: false');
    expect(chrome).toContain('shared-key: native-rust\n          save-if: false');
    expect(chrome).toContain('-p tmt-colab --test socket --no-run --message-format=json');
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
    expect(chrome.trim()).not.toContain('continue-on-error');
    expect(chrome).not.toMatch(/--retries|sleep /);
    expect(chrome.indexOf('sh scripts/install-ci-rust.sh ')).toBeLessThan(
      chrome.indexOf('uses: Swatinem/rust-cache@')
    );
    expect(ci).toContain(
      "      colab_chrome: ${{ steps.mainfull.outputs.colab_chrome || steps.scope.outputs.colab_chrome || steps.queue.outputs.colab_chrome || 'false' }}"
    );
    expect(native).toMatch(/needs:[\s\S]*colab-chrome,/);
    expect(native).toContain('CHROME_SELECTED: ${{ needs.changes.outputs.colab_chrome }}');
    expect(native).toContain('CHROME_RESULT: ${{ needs.colab-chrome.result }}');
    expect(native).toContain('gate "$CHROME_SELECTED" "$CHROME_RESULT"');
    expect(job('code-quality')).not.toContain('colab-chrome');
    expect(job('complete-main')).toContain('      - colab-chrome\n');
    expect(MAIN_FULL_JOBS).toContain('colab-chrome');
    const spec = readFileSync(
      new URL('../../../extensions/tmt-colab/typescript/app/e2e/chrome.spec.ts', import.meta.url),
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
        new URL('../../../extensions/tmt-colab/typescript/app/package.json', import.meta.url),
        'utf8'
      )
    ).devDependencies['@playwright/test'];
    expect(playwright).toBe('1.63.0');
    for (const [manifest, dependency] of [
      ['extensions/tmt-colab/typescript/colab-client/package.json', 'playwright'],
      ['extensions/tmt-remote/typescript/remote-client/package.json', '@playwright/test'],
      ['extensions/tmt-remote/typescript/browser-addon/package.json', '@playwright/test'],
    ]) {
      const consumer = JSON.parse(
        readFileSync(new URL(`../../../${manifest}`, import.meta.url), 'utf8')
      );
      expect(consumer.devDependencies[dependency], manifest).toBe(playwright);
    }

    expect(helper).toContain('using: composite');
    const packages = (helper.match(/\n {8}PACKAGES: >-\n((?: {10}.+\n)+)/)?.[1] ?? '')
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
    expect(helper.match(/uses: \.\/\.github\/actions\/apt-install/g)).toHaveLength(1);
    expect(helper).toContain('packages: ${{ steps.debs.outputs.packages }}');
    expect(helper).toContain("CACHE_WRITER: ${{ github.ref == 'refs/heads/main' }}");
    expect(helper).toContain('uses: actions/cache/restore@v4');
    expect(helper).toContain('uses: actions/cache/save@v4');
    expect(helper).not.toContain('restore-keys:');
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
      ['colab-browser.yml', ['colab-browser', 'colab-app', 'colab-served', 'colab-acceptance']],
    ] as const) {
      const source = readFileSync(path.join(workflows, file), 'utf8');
      if (file !== 'colab-browser.yml')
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
    const colab = readFileSync(path.join(workflows, 'colab-browser.yml'), 'utf8');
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

  it('keeps the extension state leaf privately owned by Remote with full native verification', () => {
    const paths = [
      'rust/crates/tmt-extension-state/Cargo.toml',
      'rust/crates/tmt-extension-state/src/lib.rs',
      'rust/crates/tmt-extension-state/tests/state.rs',
    ];
    for (const file of paths) expect(ownerOf(file)).toBe('tmt-remote');
    expect(
      isReleased(
        parseComponentMap(
          readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
        ),
        'tmt-remote'
      )
    ).toBe(true);
    const rows = explainCiSelection(paths);
    for (const row of rows) {
      expect(row.owner).toBe('tmt-remote');
      expect(row.rule).toBe('native-source');
      expect(selectCiAreas([row.path])).toEqual(
        selectCiAreas(['rust/crates/tmt-invoke/src/lib.rs'])
      );
    }
    expect(ownerOf('rust/crates/tmt-extension-state-other/src/lib.rs')).toBe('cli');
  });

  it('runs the full native workspace for Colab contract vectors consumed by Rust', () => {
    const vectors = [
      'extensions/tmt-colab/contracts/vectors/attachment-v1.json',
      'extensions/tmt-colab/contracts/vectors/authority-v1.json',
    ];
    for (const file of vectors) {
      expect(existsSync(new URL(`../../../${file}`, import.meta.url)), file).toBe(true);
    }
    for (const row of explainCiSelection(vectors)) {
      expect(row.owner).toBe('tmt-colab');
      expect(row.rule).toBe('unmapped');
      expect(row.native).toBe(true);
    }
    expect(selectNativeScope(vectors)).toBe('full');
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    expect(ci).toContain('uses: ./.github/workflows/workspace-partitions.yml');
    const workspace = readFileSync(
      new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
      'utf8'
    );
    expect(workspace).toContain('cargo test --locked --workspace --doc');
    expect(workspace).toContain('workspace-nextest.mjs inventory');
  });

  it('keeps the extension serve leaf selected by its consumers with full native verification', () => {
    const paths = [
      'rust/crates/tmt-extension-serve/Cargo.toml',
      'rust/crates/tmt-extension-serve/src/lib.rs',
      'rust/crates/tmt-extension-serve/tests/handoff.rs',
    ];
    for (const file of paths) expect(ownerOf(file)).toBe('extension-serve');
    for (const row of explainCiSelection(paths)) {
      expect(row.owner).toBe('extension-serve');
      expect(row.rule).toBe('native-source');
      expect(selectCiAreas([row.path])).toEqual(
        selectCiAreas(['rust/crates/tmt-invoke/src/lib.rs'])
      );
    }
    expect(ownerOf('rust/crates/tmt-extension-serve-other/src/lib.rs')).toBe('cli');
  });

  it('keeps the extension objects leaf privately owned by Remote with full native verification', () => {
    const paths = [
      'rust/crates/tmt-extension-objects/Cargo.toml',
      'rust/crates/tmt-extension-objects/src/lib.rs',
      'rust/crates/tmt-extension-objects/src/codec/tests.rs',
    ];
    for (const row of explainCiSelection(paths)) {
      expect(row.owner).toBe('tmt-remote');
      expect(row.rule).toBe('native-source');
      expect(selectCiAreas([row.path])).toEqual(
        selectCiAreas(['rust/crates/tmt-invoke/src/lib.rs'])
      );
    }
    expect(ownerOf('rust/crates/tmt-extension-objects-other/src/lib.rs')).toBe('cli');
  });

  it('rejects a misspelled private-release declaration', () => {
    expect(() =>
      parseComponentMap(
        JSON.stringify({ components: { addon: { owns: ['addon'], release: 'false' } } })
      )
    ).toThrow('release must be boolean');
  });

  it('owns colab-client privately while frozen Office stays unselected', () => {
    const file = 'extensions/tmt-colab/typescript/colab-client/src/object.ts';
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
    const file = 'extensions/tmt-colab/typescript/app/src/renderer.ts';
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

  it('keeps executable Remote parity against one locked pre-retirement revision', () => {
    const workflow = (name: string) =>
      readFileSync(new URL(`../../../.github/workflows/${name}.yml`, import.meta.url), 'utf8');
    const pairing = workflow('remote-pairing');
    const ci = workflow('ci');
    const lint = ci.split('\n  native-clippy:\n')[1]!.split('\n  native-workspace-tests:')[0]!;
    const process = ci
      .split('\n  native-process-build:\n')[1]!
      .split('\n  native-process-shard-1:')[0]!;
    for (const source of [pairing, lint]) {
      expect(source).toContain(
        'ref: 1e9574057bc952de5a39f7993209a4660060f6b6\n          path: remote-reference\n          persist-credentials: false'
      );
      expect(source).toContain('cargo build --locked -p tmt-remote');
      expect(source).toContain('remote-reference/rust/target/debug/');
      expect(source).toContain('.Action == "pass" and .Test == $row');
    }
    const restore = process.indexOf('Restore the reviewed development source before process tests');
    expect(restore).toBeGreaterThanOrEqual(0);
    expect(process.indexOf('Pack the process-test executables')).toBeGreaterThan(restore);
    expect(process).not.toContain('remote-reference');
    expect(lint).not.toContain('inject-release-version');
    const checkout = lint.indexOf('Check out the locked Rust Remote store peer');
    expect(checkout).toBeGreaterThan(lint.indexOf('Set up Go for store parity'));
    const colab = lint.indexOf('Reopen private Colab stores across Go and Rust');
    expect(lint.indexOf('Read the declared minimum Rust version')).toBeGreaterThan(
      lint.indexOf('Verify Rust and Go can reopen')
    );
    expect(colab).toBeGreaterThan(checkout);
    const reopen = lint.slice(colab, lint.indexOf('Verify Rust and Go can reopen'));
    expect(reopen).toContain('remote-reference/rust/target/debug/examples/colab_store_peer');
    expect(reopen).toContain(
      'cd remote-reference/rust && cargo build --locked -p tmt-colab --example colab_store_peer'
    );
    expect(reopen).toContain('Rust-to-Go Go-to-Rust');
    expect(reopen).toContain('.Action == "pass" and .Test == $row');
    expect(lint).toContain('Go_then_Rust Rust_then_Go');
    expect(pairing).toContain('TestRemoteServeInterop/go TestRemoteServeInterop/native');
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
    const shared = [
      'go/go.mod',
      'go/go.sum',
      '.github/workflows/remote-pairing.yml',
      '.github/actions/setup-tooling/**',
      '.github/actions/install-chromium-deps/**',
      '.github/actions/apt-install/**',
      'scripts/retry-command.sh',
      'typescript/package.json',
      'typescript/pnpm-workspace.yaml',
      'typescript/pnpm-lock.yaml',
      'rust/Cargo.lock',
    ];
    const paths = [...workflow.matchAll(/^      - '([^']+)'$/gm)].map((m) => m[1]);
    expect(paths.sort()).toEqual(
      [...owned.map((root) => `${root}/**`), ...digestInputs, ...shared].sort()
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
        'tmt-colab',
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
    'retains full native verification for embedded Colab %s',
    (name) => {
      const file = `extensions/tmt-colab/typescript/app/src/${name}`;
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
    'rust/archive/NATIVE-INSTALL.md',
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
    'contracts/extension-api.md',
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

  it('pins the local Colab generated input', () => {
    expect(
      map.components
        .find((component) => component.name === 'tmt-colab')!
        .generatedInputs.map((entry) => entry.variable)
    ).toEqual(['TMT_COLAB_APP_DIR']);
  });

  it.each(['reversed', 'variable', 'generator', 'includeSite', 'third'])(
    'rejects %s generated-input drift in a historical two-generator map',
    (drift) => {
      expect(
        invalid((value) => {
          const entries = value.components['tmt-colab'].generatedInputs;
          entries.push({
            ...entries[0],
            variable: 'TMT_COLAB_HOSTING_DIR',
            generator: 'extensions/tmt-colab/rust/tmt-colab/build/hosting.rs',
            includeSite: 'extensions/tmt-colab/rust/tmt-colab/src/hosting.rs',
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
    ['extensions/tmt-colab/rust/src/lib.rs', ['tmt-colab']],
    ['rust/crates/tmt-test-support/src/lib.rs', []],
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
    const rows = explainCiSelection(['ARCHITECTURE.md', 'rust/lib.rs'], map);
    const text = renderSelectionEvidence({
      base: 'a'.repeat(40),
      head: 'b'.repeat(40),
      rows,
      areas: selectCiAreas(['ARCHITECTURE.md', 'rust/lib.rs'], map),
      digest: map.digest,
    });
    expect(text).toContain('Diff `aaaaaaaaaaaa...bbbbbbbbbbbb`, 2 changed path(s)');
    expect(text).toContain(`sha256:${map.digest}`);
    expect(text).toContain('Selected: native=true.');
    expect(text).toContain('| `ARCHITECTURE.md` | cli | prose | nothing |');
    expect(text).toContain('| `rust/lib.rs` | cli | native-source | native |');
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
      nativeRust: 'success',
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
    value.components['tmt-colab'].scopedChecks = {
      nativeTests: ['extension-install.test.ts'],
      e2eFiles: [],
      unitTests: true,
    };
    const colab = parseComponentMap(JSON.stringify(value));
    const rust = 'extensions/tmt-colab/rust/tmt-colab/src/lib.rs';
    expect(explainCiSelection([rust], colab)[0].rule).toBe('colab-rust');
    expect(selectNativeScope([rust], colab)).toBe('tmt-colab');
    for (const unmapped of [
      'extensions/tmt-colab/skills/tmt-colab/SKILL.md',
      'extensions/tmt-colab/contracts/vectors/authority-v1.json',
    ]) {
      expect(explainCiSelection([unmapped], colab)[0], unmapped).toMatchObject({
        owner: 'tmt-colab',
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
    // Code quality runs these on every pull request; Unit tests runs the rest.
    const qualityCommand = /vp test run ([^\n]+)/.exec(
      readFileSync(path.join(repository, '.github/workflows/ci.yml'), 'utf8')
    )![1];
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
    // A Colab scope that skipped Unit tests would skip the tooling tests that read Colab.
    const value = JSON.parse(mapText);
    value.components['tmt-colab'].scopedChecks = {
      nativeTests: ['extension-install.test.ts'],
      e2eFiles: [],
      unitTests: false,
    };
    const colab = skipping(parseComponentMap(JSON.stringify(value))).find(
      (component) => component.name === 'tmt-colab'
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

  it('keeps the tooling tests, which the Ops scope skips, from reading Ops sources', () => {
    const files = tracked().filter((file) =>
      /^typescript\/test\/(tooling|support)\/[^/]+\.ts$/.test(file)
    );
    // Code quality runs these on every pull request, so skipping Unit tests does not skip
    // them: they check inputs that Ops-only changes can also change.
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
    const qualityCommand = /vp test run ([^\n]+)/.exec(
      readFileSync(path.join(repository, '.github/workflows/ci.yml'), 'utf8')
    )?.[1];
    for (const file of alwaysRun) {
      expect(qualityCommand, file).toContain(file.replace('typescript/', ''));
    }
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
          root === '.' || files.some((file) => file.startsWith(`${root}/`)),
          `${component.name}: root ${root} has no tracked file`
        ).toBe(true);
      }
    }
    for (const file of files) expect(ownerOf(file, map), file).not.toBe('unowned');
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
      'site/src/chapters/dev-extension.mdx': 'the handbook site links to the contract on GitHub',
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
    const readers: string[] = [];
    for (const file of candidates) {
      const text = readFileSync(path.join(repository, file), 'utf8');
      const references = new Set(text.match(/[A-Za-z0-9_./-]+\.md\b/g) ?? []);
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
    expect(readers, 'these files read or name inert prose; map the prose to its consumer').toEqual(
      []
    );
  });
});

describe('Colab browser-only native scope', () => {
  const app = 'extensions/tmt-colab/typescript/app/';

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
    const file = 'extensions/tmt-colab/scripts/generate-renderer-style.mjs';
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
    'extensions/tmt-colab/rust/tmt-colab/app-entries.txt',
    'extensions/tmt-colab/skills/tmt-colab/SKILL.md',
    'extensions/tmt-colab/skills/tmt-colab/references/editing.md',
    'extensions/tmt-colab/contracts/vectors/authority-v1.json',
    'extensions/tmt-colab/typescript/colab-client/src/link.ts',
    'extensions/tmt-remote/typescript/remote-client/test/vectors.json',
    'typescript/scripts/ci-scope.mjs',
    'typescript/test/e2e/mock-claude-channel.mjs',
    '.github/workflows/ci.yml',
    'extensions/tmt-colab/typescript/app-other/src/reader.ts',
    'extensions/tmt-colab/typescript/app/src-other/reader.ts',
    'extensions/tmt-colab/typescript/app/src/new.input',
    'extensions/tmt-colab/scripts/generate-renderer-style.mjs.backup',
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

it('keeps every tracked Rust embedded Colab app input in full native scope', () => {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  const inventory: string = runPackedCommand('git', ['ls-files', '-z'], {
    cwd: root,
    env: process.env,
  });
  const tracked = new Set(inventory.split('\0').filter(Boolean));
  const embedded = new Set<string>();
  for (const source of tracked) {
    if (!source.endsWith('.rs')) continue;
    const text = readFileSync(path.join(root, source), 'utf8');
    // Match the literal and manifest-relative concat! forms used by the Docker copy audit.
    const inputs = [...text.matchAll(/include_(?:str|bytes)!\s*\(\s*"([^"\n]+)"/g)].map(
      ([, value]) => path.posix.normalize(path.posix.join(path.posix.dirname(source), value))
    );
    let crate = path.posix.dirname(source);
    while (crate !== '.' && !tracked.has(`${crate}/Cargo.toml`)) crate = path.posix.dirname(crate);
    for (const [, value] of text.matchAll(
      /include_(?:str|bytes)!\s*\(\s*concat!\(\s*env!\("CARGO_MANIFEST_DIR"\),\s*"([^"\n]+)"/g
    ))
      inputs.push(path.posix.normalize(`${crate}${value}`));
    for (const input of inputs) {
      if (!input.startsWith('extensions/tmt-colab/typescript/app/')) continue;
      embedded.add(input);
      expect(selectNativeScope([input]), `${source} embeds ${input}`).toBe('full');
    }
  }
  expect([...embedded]).toContain('extensions/tmt-colab/typescript/app/src/colab-header.css');
});

describe('Colab contract prose native scope', () => {
  const contract = 'extensions/tmt-colab/contracts/colab-v1.md';

  it('scopes only the exact prose path out of native verification', () => {
    expect(selectNativeScope([contract])).toBe('none');
    expect(selectNativeScope(['README.md', contract])).toBe('none');
    expect(explainCiSelection([contract])[0].rule).toBe('colab-contract-prose');
  });

  it.each([
    'extensions/tmt-colab/contracts/vectors/authority-v1.json',
    'extensions/tmt-colab/contracts/vectors/README.md',
    'extensions/tmt-colab/contracts/colab-v1.md.backup',
    'extensions/tmt-colab/contracts/colab-v2.md',
    'extensions/tmt-colab/contracts-other/colab-v1.md',
    'extensions/tmt-colab-other/contracts/colab-v1.md',
    'extensions/tmt-colab/rust/tmt-colab/app-entries.txt',
    'extensions/tmt-colab/skills/tmt-colab/SKILL.md',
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
      nativeRust: 'success',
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

  it.each([
    { matches: true, exampleStatus: 0, testStatus: 0, status: 0 },
    { matches: false, exampleStatus: 0, testStatus: 0, status: 1 },
    { matches: true, exampleStatus: 7, testStatus: 0, status: 7 },
    { matches: true, exampleStatus: 0, testStatus: 8, status: 8 },
  ])('executes producer discovery/compilation with status $status', (fixture) => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
      'utf8'
    );
    const step = workflow
      .split('      - name: Test and build workspace\n')[1]
      ?.split('\n      - name:')[0];
    expect(step).toContain("if: inputs.scope == 'full'");
    expect(step).toContain('working-directory: rust');
    const script = step.split('        run: |\n')[1].replace(/^ {10}/gm, '');
    const root = realpathSync(mkdtempSync(path.join(tmpdir(), 'tmt-remote-ci-')));
    try {
      // Execute the committed shell and actual inventory helper with bounded fake Cargo/nextest.
      // Native execution failure is independently guarded by the partition aggregate tests.
      mkdirSync(path.join(root, 'rust'));
      symlinkSync(fileURLToPath(new URL('../..', import.meta.url)), path.join(root, 'typescript'));
      const executable = path.join(root, 'rust', 'fixture-tests');
      writeExecutable(
        executable,
        '#!/bin/sh\ncase "$*" in *--ignored*) echo "ignored: test";; *) printf "a: test\\nb: test\\nignored: test\\n";; esac\n',
        0o755
      );
      const packageName = 'tmt-colab';
      const packageRoot = path.join(root, 'extensions', packageName, 'rust', packageName);
      const packageId = `path+file://${packageRoot}#0.1.0`;
      const build = JSON.stringify({
        reason: 'compiler-artifact',
        profile: { test: true },
        package_id: packageId,
        manifest_path: path.join(packageRoot, 'Cargo.toml'),
        target: { name: 'fixture', kind: ['test'] },
        executable,
      });
      const example = path.join(root, 'rust/target/debug/examples/fixture-example');
      mkdirSync(path.dirname(example), { recursive: true });
      writeExecutable(example, '#!/bin/sh\nexit 0\n', 0o755);
      const examples = JSON.stringify({
        reason: 'compiler-artifact',
        profile: { test: false },
        target: { kind: ['example'] },
        executable: example,
      });
      const suites = {
        'rust-suites': {
          fixture: {
            'binary-id': 'fixture',
            'package-name': packageName,
            'package-id': packageId,
            'binary-name': 'fixture',
            kind: 'test',
            'binary-path': fixture.matches ? executable : path.join(root, 'unrelated'),
            testcases: { a: { ignored: false }, b: { ignored: false }, ignored: { ignored: true } },
          },
        },
        'rust-build-meta': { 'non-test-binaries': {} },
      };
      writeExecutable(
        path.join(root, 'cargo-nextest'),
        `#!/usr/bin/env node
const inventory = ${JSON.stringify(suites)};
const args = process.argv.slice(2);
const slice = args[args.indexOf('--partition') + 1];
const selected = args.includes('--partition') ? (slice === 'slice:1/2' ? 'a' : 'b') : null;
for (const [name,test] of Object.entries(inventory['rust-suites'].fixture.testcases)) {
  test['filter-match'] = test.ignored ? {status:'mismatch',reason:'ignored'} :
    selected === null || name === selected ? {status:'matches'} : {status:'mismatch',reason:'partition'};
}
console.log(JSON.stringify(inventory));
`,
        0o755
      );
      writeExecutable(
        path.join(root, 'cargo'),
        `#!/bin/sh
printf '%s\\n' "$*" >> "$CALLS"
case "$*" in
  'test --locked --workspace --no-run --message-format=json') printf '%s\\n' "$BUILD"; exit "$TEST_STATUS" ;;
  'build --locked --workspace --examples --message-format=json') printf '%s\\n' "$EXAMPLES"; exit "$EXAMPLE_STATUS" ;;
esac
`,
        0o755
      );
      runPackedCommand(
        'bash',
        ['--noprofile', '--norc', '-eo', 'pipefail', '-c', `{\n${script}\n} 2>&1`],
        {
          cwd: path.join(root, 'rust'),
          env: {
            ...process.env,
            PATH: `${root}:${process.env.PATH}`,
            CALLS: path.join(root, 'calls'),
            BUILD: build,
            EXAMPLES: examples,
            RUNNER_TEMP: path.join(root, 'temp'),
            K: '2',
            EXAMPLE_STATUS: String(fixture.exampleStatus),
            TEST_STATUS: String(fixture.testStatus),
          },
          expectedStatus: fixture.status === 0 ? 0 : 1,
        }
      );
      const calls = readFileSync(path.join(root, 'calls'), 'utf8').trim().split('\n');
      const expected = ['test --locked --workspace --no-run --message-format=json'];
      if (fixture.testStatus === 0)
        expected.push('build --locked --workspace --examples --message-format=json');
      if (fixture.status === 0) {
        expect(
          JSON.parse(
            readFileSync(path.join(root, 'temp/workspace-proof/runtime-files.json'), 'utf8')
          )
        ).toEqual(['debug/examples/fixture-example']);
      }
      expect(calls).toEqual(expected);
      const phases = JSON.parse(
        readFileSync(path.join(root, 'temp/workspace-proof/phases.json'), 'utf8')
      );
      if (fixture.testStatus !== 0) expect(phases[0].exit).toBe(fixture.testStatus);
      if (fixture.exampleStatus !== 0) expect(phases.at(-1).exit).toBe(fixture.exampleStatus);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});

describe('Colab real-binary acceptance selection', () => {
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
      'go/internal/cli/help_native.json',
      'go/internal/adapters/skills/guides/tmt',
      'go/internal/adapters/remote/door/assets',
    ],
  };
  const select = (path: string, sources: () => typeof closure | null = () => closure) =>
    selectColabAcceptance([path], undefined, sources);

  it.each([
    ['.github/workflows/ci.yml', 'workflow'],
    ['.github/components.json', 'component map'],
    ['contracts/discovery-v1.json', 'shared contract'],
    ['typescript/scripts/colab-acceptance-shards.mjs', 'shard script'],
    ['typescript/scripts/anything-new.mjs', 'tooling script'],
    ['rust/Cargo.lock', 'Cargo lockfile'],
    ['go/go.sum', 'Go module sums'],
    ['go/go.mod', 'Go module'],
    ['typescript/package.json', 'workspace manifest'],
    ['typescript/test/e2e/Dockerfile', 'Dockerfile'],
    ['typescript/test/native/artifact.Dockerfile', 'named Dockerfile'],
    ['go/internal/adapters/storage/schema/v1.sql', 'schema'],
    ['docs/unmapped.md', 'unmapped path'],
  ])('fails safe to the whole Colab browser suite for %s (%s)', (path) => {
    expect(selectsColabFull(path)).toBe(true);
    expect(select(path)).toBe(true);
  });

  it.each([
    ['extensions/tmt-colab/typescript/app/src/page.tsx', 'Colab app'],
    ['extensions/tmt-colab/rust/tmt-colab/src/serve.rs', 'Colab server'],
    ['extensions/tmt-remote/assets/pair.js', 'Remote browser asset'],
    ['extensions/tmt-remote/typescript/remote-client/src/main.ts', 'Remote client'],
    ['extensions/tmt-digest/pricing/pricing-v2.json', 'Digest pricing'],
    ['design/browser-ui/src/shell.tsx', 'browser UI and shared shell'],
    ['design/tokens/tokens.json', 'design tokens'],
    ['rust/crates/tmt-adapters/src/lib.rs', 'Rust server source'],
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
      mkdirSync(path.join(root, 'rust'));
      const target = path.join(root, 'rust/fixture.rs');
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

  it('writes only the step outputs to stdout and the evidence to stderr and the summary', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-scope-run-'));
    const { git, commit } = fixtureGit(root);
    try {
      git(['init', '--quiet']);
      writeFileSync(path.join(root, 'ARCHITECTURE.md'), 'fixture\n');
      const base = commit();
      mkdirSync(path.join(root, 'rust'));
      writeFileSync(path.join(root, 'rust/fixture.rs'), '// fixture\n');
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
        rust_tests: 'true',
        scoped_native_tests: '',
      });
      // Every retained scenario file is in exactly one of the two shards.
      const shardFiles = [full.e2e_shard_1, full.e2e_shard_2, full.e2e_shard_3].flatMap((files) =>
        files.split(' ')
      );
      expect(shardFiles.sort()).toEqual(listE2eFiles());
      expect(stderr.text()).toContain('### CI selection');
      expect(stderr.text()).toContain('native scope full.');
      expect(stderr.text()).toContain('| `rust/fixture.rs` | cli | native-source | native |');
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
        colab_served: 'false',
        colab_acceptance: 'false',
        colab_chrome: 'false',
        browser_ui: 'false',
        native_scope: 'ops',
        rust_tests: 'false',
        go_tests: 'false',
        wire_contracts: 'false',
        native_notices: 'false',
        remote_runtime_proof: 'false',
        colab_runtime_proof: 'false',
        scoped_native_tests:
          'ops.test.ts extension-install.test.ts extension-upgrade-proof.test.ts native-installation.test.ts uninstall.test.ts',
        scoped_unit_tests: 'true',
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
        rust_tests: 'false',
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
      const colabPath = path.join(root, 'extensions/tmt-colab/contracts/vectors/fixture.json');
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
      // A path no component rule maps fails safe to the whole Colab browser suite.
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
          .find((line) => line.startsWith('Colab app lockfile fallback'));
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
          .filter((line) => line.startsWith('Colab app lockfile fallback'));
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
    'extensions/tmt-colab/typescript/colab-client/src/index.ts',
    'extensions/tmt-colab/typescript/colab-client/test/differential.mjs',
    'extensions/tmt-colab/typescript/colab-client/package.json',
    'extensions/tmt-colab/rust/tmt-colab-model/src/lib.rs',
    'extensions/tmt-colab/rust/tmt-colab-model/examples/browser_authority.rs',
    'go/internal/colabmodel/browser_test.go',
    'go/internal/colabmodel/object.go',
    'go/go.mod',
    'go/go.sum',
    'extensions/tmt-colab/contracts/vectors/ed25519-829.jsonl',
    '.github/workflows/colab-browser.yml',
    'rust/Cargo.lock',
    'rust/Cargo.toml',
    'typescript/pnpm-lock.yaml',
  ])('selects the advisory Colab harness for %s', (file) => {
    expect(selectColabHarness([file])).toBe(true);
    expect(selectColabHarness(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-colab/typescript/colab-client-other/src/index.ts',
    'extensions/tmt-colab/rust/tmt-colab-model-other/src/lib.rs',
    'go/internal/colabmodel-other/browser_test.go',
    'extensions/tmt-colab/contracts/vectors-other/model.json',
    'extensions/tmt-colab/rust/tmt-colab/src/main.rs',
    'extensions/tmt-colab/contracts/colab-v1.md',
    'extensions/tmt-remote/typescript/remote-client/src/index.ts',
    'extensions/tmt-office/typescript/apps/office/src/main.tsx',
    'typescript/scripts/ci-scope.mjs',
    'typescript/pnpm-lock.yaml.backup',
    'rust/Cargo.lock.backup',
    'rust/Cargo.toml.backup',
    '.github/workflows/ci.yml',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select advisory Colab work for %s', (file) => {
    expect(selectColabHarness([file])).toBe(false);
  });

  it.each([
    'extensions/tmt-colab/typescript/app/src/annotation-input.tsx',
    'extensions/tmt-colab/typescript/app/e2e/fold.spec.ts',
    'extensions/tmt-colab/typescript/app/vite.config.ts',
    'extensions/tmt-colab/typescript/colab-client/src/index.ts',
    'design/browser-ui/src/static.css',
    'design/browser-ui/docs/tui/catalog.ts',
    '.github/workflows/colab-browser.yml',
    '.github/actions/install-chromium-deps/action.yml',
    'typescript/pnpm-lock.yaml',
  ])('selects the advisory Colab app component suite for %s', (file) => {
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

  // #7354: the Colab bundle compiles remote-client's `registered-doors` and every file it imports.
  // Each of them selects the Colab app and chrome suites; the rest of remote-client does not.
  it('selects the Colab app suites for every remote-client file the Colab bundle compiles', () => {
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
    [
      'an absent app importer',
      lock.replace('../extensions/tmt-colab/typescript/app', '../unknown'),
    ],
    ['an absent linked importer', lock.replace('"../design/browser-ui"', '"../unknown"')],
    ['malformed YAML', 'not: [yaml'],
  ])(
    'keeps Colab selected for %s',
    (_change, variant) => {
      expect(colabAppLockfilesDiffer(lock, variant)).toBe(true);
    },
    5000
  );

  it('recognizes an unchanged app closure in the repository lockfile', () => {
    const current = readFileSync(new URL('../../pnpm-lock.yaml', import.meta.url), 'utf8');
    expect(colabAppLockfilesDiffer(current, current)).toBe(false);
  }, 5000);

  it('keeps Chrome selected and honors direct Colab and resolution inputs', () => {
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
    'extensions/tmt-colab/typescript/app-other/src/index.ts',
    'extensions/tmt-colab/rust/tmt-colab/src/main.rs',
    'extensions/tmt-colab/rust/tmt-colab-model/src/lib.rs',
    'extensions/tmt-colab/contracts/colab-v1.md',
    'extensions/tmt-remote/typescript/remote-client/src/index.ts',
    'typescript/pnpm-lock.yaml.backup',
    '.github/workflows/ci.yml',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select the advisory Colab app component suite for %s', (file) => {
    expect(selectColabApp([file])).toBe(false);
  });

  it('runs the component shard-model guard before merge when a Colab spec change skips Unit tests', () => {
    // #4128: a new component spec can push the modeled shard wall past its guard. Colab
    // spec changes are not full scope, so Unit tests skip; Code quality must run it.
    const spec = 'extensions/tmt-colab/typescript/app/e2e/brand-new.spec.ts';
    expect(selectColabApp([spec])).toBe(true);
    expect(selectNativeScope([spec])).not.toBe('full');
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const quality = ci.split('\n  code-quality:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
    expect(quality).not.toContain('native_scope');
    const checks = quality
      .split('      - name: Run code quality checks\n')[1]
      .split('      - name:')[0];
    expect(checks).not.toMatch(/continue-on-error|\n\s+if:/);
    expect(checks).toContain('test/tooling/colab-component-shards.test.ts');
  });

  it.each([
    '.github/workflows/colab-browser.yml',
    'extensions/tmt-colab/typescript/app/package.json',
    'extensions/tmt-colab/typescript/app/vite.config.ts',
    'extensions/tmt-colab/rust/tmt-colab/src/serve.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/socket.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/door.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/assets.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/readers.rs',
    'extensions/tmt-colab/rust/tmt-colab/build.rs',
    'extensions/tmt-colab/typescript/app/public/reader.html',
    'extensions/tmt-colab/typescript/app/src/reader-link.ts',
    'extensions/tmt-colab/typescript/app/src/reader-main.tsx',
    'extensions/tmt-colab/typescript/app/src/reader.ts',
    'extensions/tmt-colab/typescript/app/e2e/served.spec.ts',
    'extensions/tmt-colab/typescript/app/src/index.tsx',
    'extensions/tmt-colab/typescript/app/acceptance/page-save.spec.ts',
    'design/browser-ui/src/browser-shell.tsx',
  ])('selects the native served job for %s', (file) => {
    expect(selectColabServed([file])).toBe(true);
    expect(selectColabServed(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-remote/typescript/remote-client/package.json',
    'extensions/tmt-colab/rust/tmt-colab/src/serve_release.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/socket_tests.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/readers/tests.rs',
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
  // alongside the four native files that render or capture the fallback chrome.
  it.each([
    'extensions/tmt-colab/rust/tmt-colab/src/chrome.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/socket.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/assets.rs',
    'extensions/tmt-colab/rust/tmt-colab/tests/socket.rs',
    'extensions/tmt-colab/typescript/app/e2e/chrome.spec.ts',
    'extensions/tmt-colab/typescript/app/src/colab-header.tsx',
    'extensions/tmt-colab/typescript/app/src/home.tsx',
    'design/browser-ui/src/list.tsx',
    'typescript/pnpm-lock.yaml',
    '.github/workflows/ci.yml',
    '.github/workflows/colab-browser.yml',
  ])('selects the gating Colab chrome spec for %s', (file) => {
    expect(selectColabChrome([file])).toBe(true);
    expect(selectColabChrome(['.agents/skills/tmt-dev/references/development.md', file])).toBe(
      true
    );
  });

  it.each([
    'extensions/tmt-colab/rust/tmt-colab/src/sync.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/serve_release.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/deploy_declaration.rs',
    'extensions/tmt-colab/rust/tmt-colab/tests/state.rs',
    'extensions/tmt-remote/typescript/remote-client/src/browser.ts',
    '.agents/skills/tmt-dev/references/development.md',
    'unknown/input',
  ])('does not select the Colab chrome spec for %s', (file) => {
    expect(selectColabChrome([file])).toBe(false);
  });

  it('does not select the Colab chrome spec for an empty diff', () => {
    expect(selectColabChrome([])).toBe(false);
  });

  it('requires mapped ownership and does not expand empty Colab app scope', () => {
    expect(selectColabApp([])).toBe(false);
    const map = parseComponentMap(
      JSON.stringify({ components: { cli: { owns: ['.'] } }, rules: [] })
    );
    expect(selectColabApp(['extensions/tmt-colab/typescript/app/src/index.ts'], map)).toBe(false);
  });

  it('requires mapped Colab ownership and does not expand empty advisory scope', () => {
    expect(selectColabHarness([])).toBe(false);
    const map = parseComponentMap(
      JSON.stringify({
        components: { cli: { owns: ['.'] } },
        rules: [],
      })
    );
    expect(
      selectColabHarness(['extensions/tmt-colab/typescript/colab-client/src/index.ts'], map)
    ).toBe(false);
  });

  it('selects cumulative merge-group endpoints and fails closed when the diff is unreadable', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-ci-queue-'));
    const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' };
    const git = (args: string[]) => runPackedCommand('git', args, { cwd: root, env });
    // Build the real commit graph in one process. Only changed paths matter to the
    // selector, so each commit writes its name as distinct content (including edits).
    const history = {
      base: [null, 'README.md'],
      first: ['base', '.agents/first.md'],
      docs: ['first', '.agents/second.md'],
      ops: ['docs', 'extensions/tmt-ops/rust/tmt-ops/src/main.rs'],
      shared: ['ops', 'unknown-input'],
      office: ['shared', 'extensions/tmt-office/rust/tmt-office/src/main.rs'],
      chromeHead: ['office', 'extensions/tmt-colab/rust/tmt-colab/src/chrome.rs'],
      galleryHead: ['base', 'design/browser-ui/gallery/main.tsx'],
      browser: ['base', 'extensions/tmt-colab/typescript/app/src/style.css'],
      browserTip: ['browser', 'extensions/tmt-colab/typescript/app/e2e/reader-editor.spec.ts'],
      native: ['browserTip', 'rust/native.rs'],
      browserOnlyTip: ['native', 'extensions/tmt-colab/typescript/app/test/reader.test.ts'],
      contract: ['base', 'extensions/tmt-colab/contracts/colab-v1.md'],
      vector: ['contract', 'extensions/tmt-colab/contracts/vectors/fixture.json'],
      contractTip: ['vector', 'extensions/tmt-colab/contracts/colab-v1.md'],
      workspace: ['base', 'rust/Cargo.toml', 'rust/Cargo.lock'],
      siteTip: ['workspace', 'site/src/chapters/start.mdx'],
      goOps: ['base', 'go/internal/ops/fixture.go'],
      goTui: ['base', 'go/internal/tui/fixture.go'],
      core: ['base', 'rust/fixture.rs'],
    } as const;
    const importHistory = () => {
      const marks = new Map<string, number>();
      const commands = [];
      for (const [name, [parent, ...files]] of Object.entries(history)) {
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
        for (const file of files)
          commands.push(`M 100644 inline ${file}`, `data ${name.length}`, name);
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
      ) as Record<keyof typeof history, string>;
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
      expect(docsPr.rust_tests).toBe('false');
      expect(docsRun.outputs).toEqual({ ...docsPr, rust_tests: 'true' });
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
      expect(opsPr.rust_tests).toBe('false');
      expect(opsRun.outputs).toEqual({ ...opsPr, rust_tests: 'true' });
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
          native_notices: 'true',
          wire_contracts: 'true',
        });
        expect(fallback.evidence).toContain('diff unreadable; using full verification');
      }
      const chromeQueue = select(['merge-group', chromeHead]);
      expect(chromeQueue.outputs.colab_chrome).toBe('true');
      // The PR range holds unknown-input and Office paths, which fail safe to every Colab browser
      // job; only PRs run colab-browser.yml, so the queue selects none of it and matches otherwise.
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
      expect(chromeQueue.evidence).toContain('Colab cross-screen chrome spec selection');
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
      expect(browserQueue.evidence).toContain('rust/native.rs');
      expect(select(['merge-group', contract]).outputs.native_scope).toBe('none');
      expect(select([vector, contractTip]).outputs.native_scope).toBe('none');
      const contractQueue = select(['merge-group', contractTip]);
      expect(contractQueue.outputs.native_scope).toBe('full');
      expect(contractQueue.evidence).toContain(
        'extensions/tmt-colab/contracts/vectors/fixture.json'
      );
      // The earlier queued workspace change selects native, even when HEADGREEN's last tip is site-only.
      // The old event-base range contains no native files: this is the causal negative control.
      const siteOnly = select([workspace, siteTip]);
      expect(siteOnly.outputs.native_scope).toBe('none');
      expect(siteOnly.outputs.native_notices).toBe('false');
      const pending = select(['merge-group', siteTip]);
      expect(pending.outputs).toEqual({ ...full, native_notices: 'true' });
      expect(pending.evidence).toContain(`${base.slice(0, 12)}..${siteTip.slice(0, 12)}`);
      for (const file of ['rust/Cargo.toml', 'rust/Cargo.lock']) {
        expect(pending.evidence).toContain(file);
      }
      git(['update-ref', '-d', 'refs/remotes/origin/main']);
      const absentTarget = select(['merge-group', siteTip]);
      expect(absentTarget.outputs).toEqual({
        ...full,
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
        native_notices: 'true',
        wire_contracts: 'true',
      });
      expect(fallback.evidence).toContain('diff unreadable; using full verification');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }, 5000);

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
    nativeRust: 'success',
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
    nativeRust: 'skipped',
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
    ['ops', { ...opsRun, nativeRust: 'skipped' }, 'a skipped native contract'],
    ['ops', { ...opsRun, runtimeBuild: 'skipped' }, 'a required runtime build'],
    ['ops', { ...opsRun, e2eShard1: 'failure' }, 'a failed E2E shard'],
    ['none', { ...allSkipped, nativeRust: 'success' }, 'work when nothing was selected'],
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
  it.each([
    'rust/crates/a/src/lib.rs',
    'extensions/tmt-colab/rust/model/src/lib.rs',
    'Cargo.toml',
    'nested/Cargo.lock',
    'rust-toolchain',
    'rust-toolchain.toml',
  ])('selects Rust tests for %s even with other changes', (file) => {
    expect(selectRustTests(['go/main.go', file])).toBe(true);
  });
  it('excludes non-Rust PRs but keeps ambiguous changes', () => {
    expect(
      selectRustTests([
        'rustdoc/a',
        'extensions/tmt-colab/typescript/a.ts',
        'go/internal/ops/main.go',
        'Cargo.lock.md',
      ])
    ).toBe(false);
    expect(selectRustTests([])).toBe(true);
  });
  describe('Native Rust contracts gate', () => {
    const expectedFor = (scope: string, selected = 'true') => {
      const results = Array<string>(4).fill(scope === 'none' ? 'skipped' : 'success');
      results[1] = selected === 'true' || scope === 'ops' ? 'success' : 'skipped';
      return results;
    };
    for (const selected of ['true', 'false'])
      it.each(['full', 'ops', 'none'])(
        'requires exactly the selected workers for %s (rust_tests=' + selected + ')',
        (scope) => {
          const expected = expectedFor(scope, selected);
          expect(rustGatePasses(scope, expected, selected)).toBe(true);
          for (let index = 0; index < expected.length; index++)
            for (const value of ['success', 'skipped', 'failure', 'cancelled', '', undefined]) {
              if (value === expected[index]) continue;
              const changed = [...expected];
              changed[index] = value as string;
              expect(rustGatePasses(scope, changed, selected)).toBe(false);
            }
          for (const results of [[], expected.slice(1), [...expected, 'success'], undefined])
            expect(rustGatePasses(scope, results as string[], selected)).toBe(false);
        }
      );
    it.each(['', 'unknown', 'office'])('rejects unsupported scope %s', (scope) =>
      expect(rustGatePasses(scope, expectedFor('full'), 'true')).toBe(false)
    );
    describe('job condition', () => {
      // Evaluates the job's `if:` for the changes outputs, supporting only the `!cancelled()` and
      // `needs.changes.outputs.<name> != '<literal>'` terms that the condition is made of.
      const jobRuns = (outputs: Record<string, string>, cancelled = false) => {
        const workflow = readFileSync(
          fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
          'utf8'
        );
        const start = workflow.indexOf('\n  native-install-gate:\n');
        const condition = /^ {4}if: \$\{\{ (.*) \}\}$/m.exec(workflow.slice(start))?.[1] ?? '';
        expect(workflow.slice(start)).toContain('id: rust\n        env:');
        const terms = condition.split(' && ');
        expect(terms.length).toBeGreaterThan(1);
        return terms.every((term) => {
          if (term === '!cancelled()') return !cancelled;
          const match = /^needs\.changes\.outputs\.(\w+) != '(\w+)'$/.exec(term);
          if (!match) throw new Error(`Unsupported condition term: ${term}`);
          return (outputs[match[1]] ?? '') !== match[2];
        });
      };

      it('stops on workflow cancellation even after full admission', () => {
        expect(jobRuns({ native_scope: 'full', verify: 'true' }, true)).toBe(false);
      });
      it('skips a superseded main run, whose workers were skipped with verify=false', () => {
        expect(jobRuns({ native_scope: 'full', verify: 'false' })).toBe(false);
      });
      it('checks workspace evidence even on a scoped-out merge group', () => {
        expect(jobRuns({ native_scope: 'none', verify: 'true' })).toBe(true);
        for (const scope of ['full', 'ops'])
          expect(jobRuns({ native_scope: scope, verify: 'true' })).toBe(true);
      });
      it('still runs, and fails, when the selection is missing', () => {
        // The changes job failed: every output is empty, all workers were skipped.
        expect(jobRuns({})).toBe(true);
        expect(rustGatePasses('', Array<string>(4).fill('skipped'), 'true')).toBe(false);
      });
    });
    it('accepts a workspace skip only on an explicitly selected-out PR', () => {
      const args = ['gate-rust', 'full', 'false', ...expectedFor('full', 'false')];
      const options = {
        cwd: process.cwd(),
        stdout: { write: () => {} },
        stderr: { write: () => {} },
        env: { GITHUB_EVENT_NAME: 'pull_request' },
      };
      expect(() => runCiScope(args, options)).not.toThrow();
      for (const value of ['', 'unknown', 'true'])
        expect(() => runCiScope([...args.slice(0, 2), value, ...args.slice(3)], options)).toThrow(
          'Selected native Rust'
        );
      for (const event of ['merge_group', 'push']) {
        options.env.GITHUB_EVENT_NAME = event;
        expect(() => runCiScope(args, options)).toThrow('Selected native Rust');
      }
    });
    it('enforces missing, extra and failed workers through the actual command', () => {
      const script = fileURLToPath(new URL('../../scripts/ci-scope.mjs', import.meta.url));
      const options = { cwd: process.cwd(), env: process.env };
      for (const scope of ['full', 'ops', 'none']) {
        const expected = expectedFor(scope);
        expect(
          runPackedCommand(
            process.execPath,
            [script, 'gate-rust', scope, 'true', ...expected],
            options
          )
        ).toBe('');
        const wrong = expected.map((_, index) =>
          expected.map((value, i) => (i === index ? 'failure' : value))
        );
        for (const values of [expected.slice(1), [...expected, 'success'], ...wrong])
          expect(() =>
            runPackedCommand(
              process.execPath,
              [script, 'gate-rust', scope, 'true', ...values],
              options
            )
          ).toThrow('Selected native Rust workers');
      }
    });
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
      expect(processGatePasses('full', ['success', 'success', 'success'])).toBe(true);
      expect(processGatePasses('ops', ['success', 'success', 'skipped'])).toBe(true);
      expect(processGatePasses('none', ['skipped', 'skipped', 'skipped'])).toBe(true);
      for (const [scope, results] of [
        ['full', ['success', 'success', 'skipped']],
        ['full', ['skipped', 'skipped', 'skipped']],
        ['full', ['failure', 'skipped', 'skipped']],
        ['full', ['success', 'cancelled', 'success']],
        ['full', ['success', 'success']],
        ['full', ['success', 'success', 'success', 'success']],
        ['ops', ['success', 'success', 'success']],
        ['ops', ['success', 'skipped', 'skipped']],
        ['ops', ['success', 'failure', 'skipped']],
        ['none', ['success', 'skipped', 'skipped']],
        ['', ['skipped', 'skipped', 'skipped']],
        ['unknown', ['success', 'success', 'skipped']],
      ] as const) {
        expect(processGatePasses(scope, results), `${scope} ${results.join(' ')}`).toBe(false);
      }
      // A scoped component that names no native tests skips all three jobs.
      const map = {
        components: [
          { name: 'quiet', scopedChecks: { nativeTests: [], e2eFiles: [], unitTests: false } },
        ],
      } as never;
      expect(processGatePasses('quiet', ['skipped', 'skipped', 'skipped'], map)).toBe(true);
      expect(processGatePasses('quiet', ['success', 'success', 'skipped'], map)).toBe(false);
      const io = () => ({
        cwd: fileURLToPath(new URL('../../../', import.meta.url)),
        stdout: { write: () => {} },
        stderr: { write: () => {} },
      });
      runCiScope(['gate-process', 'full', 'success', 'success', 'success'], io());
      expect(() =>
        runCiScope(['gate-process', 'full', 'success', 'success', 'skipped'], io())
      ).toThrow('native process jobs');
      expect(PROCESS_JOBS).toHaveLength(3);
    });

    it('fails the command with the same rules, and needs exactly three shard results', () => {
      const io = () => ({
        cwd: fileURLToPath(new URL('../../../', import.meta.url)),
        stdout: { write: () => {} },
        stderr: { write: () => {} },
      });
      runCiScope(['gate-e2e', 'full', 'success', 'success', 'success'], io());
      runCiScope(['gate-e2e', 'ops', 'success', 'skipped', 'skipped'], io());
      runCiScope(['gate-e2e', 'none', 'skipped', 'skipped', 'skipped'], io());
      for (const args of [
        ['gate-e2e', 'full', 'success', 'skipped', 'success'],
        ['gate-e2e', 'full', 'success', 'success'],
        ['gate-e2e', 'full', 'success', 'success', 'success', 'success'],
        ['gate-e2e', 'none', 'success', 'skipped', 'skipped'],
        ['gate-e2e', 'full', 'success', 'success', 'cancelled'],
        ['gate-e2e', 'full', 'success', 'success', 'skipped'],
        ['gate-e2e', '', 'skipped', 'skipped', 'skipped'],
      ]) {
        expect(() => runCiScope(args, io()), args.join(' ')).toThrow('Docker E2E shards');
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
      runCiScope(['gate-native', 'false', 'full', ...queueResults], io());
      for (const macos of ['true', '', 'unknown']) {
        expect(() => runCiScope(['gate-native', macos, 'full', ...queueResults], io())).toThrow(
          'native CI work'
        );
      }
      expect(() =>
        runCiScope(['gate-native', 'false', 'full', ...queueResults.slice(1)], io())
      ).toThrow('native CI work');
      runCiScope(['gate-native', 'true', 'ops', ...Object.values(opsRun)], io());
      expect(() =>
        runCiScope(
          [
            'gate-native',
            'true',
            'full',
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
      `fromJSON((${beforeMerge}) && '["nativecompat"]' || '["standalone","nativecompat"]')`
    );
    expect(tests).toContain('shard: [ordinary-cli-0, ordinary-cli-1, ordinary-rest]');
    expect(tests).toContain('ORDINARY_TAGS=nativecompat');
    const checks = job('go-checks');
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
    const shared = job('unit-release');
    expect(checks).toContain(
      "if: github.event_name != 'pull_request' && needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    expect(checks).toContain("if: github.event_name == 'merge_group'");
    expect(shared).toContain(
      "!cancelled() && github.event_name == 'pull_request' && needs.changes.outputs.native_scope == 'full' && steps.unit-checkout.outcome == 'success'"
    );
    expect(shared.indexOf('id: pr-go\n')).toBeGreaterThan(
      shared.indexOf('Preserve shell contract evidence')
    );
    expect(shared).toContain('with: *go-cache-inputs');
    expect(job('native-clippy')).toContain('with: &go-cache-inputs');
    for (const [id, anchor] of [
      ['build', 'format-build'],
      ['smoke', 'smoke'],
      ['scripts', 'scripts'],
    ]) {
      const step = shared.split(`id: pr-go-${id}\n`)[1]!.split('\n      - ')[0]!;
      expect(step).toContain("if: ${{ !cancelled() && steps.pr-go.outcome == 'success' }}");
      expect(step).toContain('working-directory: go');
      expect(step).toContain("CGO_ENABLED: '0'");
      expect(step).toContain(`run: &go-${anchor} |`);
      expect(checks).toContain(`run: *go-${anchor}`);
    }
    expect(shared).toContain(
      "go_checks: ${{ steps.pr-go-build.outcome == 'success' && steps.pr-go-smoke.outcome == 'success' && steps.pr-go-scripts.outcome == 'success' && 'success' || 'incomplete' }}"
    );
    const smoke = shared.split('name: Standalone smoke')[1]!.split('\n      - ')[0]!;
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
    expect(go).toContain("GO_FULL_RACE: ${{ github.event_name == 'schedule' }}");
    for (const id of ['race-shard', 'race-nativecompat', 'race']) {
      expect(job(go, id)).toContain(
        "github.event_name == 'schedule' && github.ref == 'refs/heads/main'"
      );
      if (id !== 'race') {
        expect(job(go, id)).toContain("CGO_ENABLED: '1'");
        if (id === 'race-shard') {
          expect(job(go, id)).toContain(`|| '["concurrent"]'`);
          expect(job(go, id)).toContain('"storage","remainder","workspace"');
        }
      }
    }
    for (const id of ['test', 'dist'])
      expect(job(go, id)).toContain("github.event_name != 'schedule'");
    const report = job(go, 'report-nightly');
    expect(report).toContain("failure() && github.event_name == 'schedule'");
    const reporter = readFileSync(
      new URL('../../../.github/workflows/report-scheduled-failure.yml', import.meta.url),
      'utf8'
    );
    expect(reporter).toContain(
      "if: github.event_name == 'schedule' && github.ref == 'refs/heads/main'"
    );
    expect(reporter).toContain('concurrency: scheduled-failure-${{ github.workflow }}');
    expect(reporter).toContain('<!-- nightly-go-race -->');
    expect(reporter).toContain('<!-- nightly-colab-stress -->');
    expect(reporter).not.toContain('actions/checkout');
    expect(reporter).toContain('gh api --method PATCH');
    expect(reporter).toContain('gh api --method POST');
    expect(report).toContain('needs: race');
    expect(report).toContain('uses: ./.github/workflows/report-scheduled-failure.yml');
    expect(report).toContain('issues: write');
  });

  it('shares the Go CI cache but permits only the main push race job to save', () => {
    const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
    const go = readFileSync(new URL('../../../.github/workflows/go.yml', import.meta.url), 'utf8');
    for (const workflow of [ci, go]) {
      const restore = workflow.split(' - &go-cache-restore\n')[1]!.split('\n      - ')[0]!;
      expect(restore).toContain('uses: actions/cache/restore@v4');
      expect(restore).toContain(
        "key: go-ci-v1-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('go/go.mod', 'go/go.sum') }}"
      );
      expect(restore).not.toContain('restore-keys');
      expect(workflow).not.toMatch(/go-version-file: go\/go\.mod\n(?! +cache: false)/);
      expect(workflow).toContain('      - *go-cache-restore');
    }
    const writer = ci.split('\n  go-race:\n')[1]!.split('\n  unit-tests:')[0]!;
    expect(writer).toContain(
      "if: github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-cache.outputs.cache-primary-key != '' && steps.go-cache.outputs.cache-hit != 'true'\n        uses: actions/cache/save@v4"
    );
    const key = 'key: ${{ steps.go-cache.outputs.cache-primary-key }}';
    expect(writer).toContain(key);
    expect(ci.split(key)).toHaveLength(2);
    expect(go).not.toContain(key);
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
    const prepareCargo = release.indexOf('working-directory: rust\n        run: cargo --version\n');
    expect(prepareCargo).toBeGreaterThan(0);
    expect(prepareCargo).toBeLessThan(release.indexOf('pnpm test:run --project=release'));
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
    expect(gate).toContain(
      'needs: [changes, unit-tooling, unit-release, go-checks, go-tests, go-race]'
    );
    expect(job('changes')).toContain(
      'go_tests: ${{ steps.mainfull.outputs.go_tests || steps.scope.outputs.go_tests || steps.queue.outputs.go_tests }}'
    );
    for (const [variable, expression] of [
      ['GO_SELECTED', 'needs.changes.outputs.go_tests'],
      ['GO_CHECKS', 'needs.go-checks.result'],
      ['PR_GO_CHECKS', 'needs.unit-release.outputs.go_checks'],
      ['PR_WORKER', 'needs.unit-release.result'],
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
      race: string,
      event = 'merge_group',
      worker = 'success',
      combined = ''
    ) =>
      spawnSync('bash', ['-ec', script], {
        env: {
          SCOPE: scope,
          GO_SELECTED: selected,
          EVENT: event,
          PR_WORKER: worker,
          PR_GO_CHECKS: combined,
          GO_CHECKS: checks,
          GO_TESTS: ordinary,
          GO_RACE: race,
        },
      }).status === 0;
    const fullPr = (worker: string, combined: string) =>
      passes('full', 'true', 'skipped', 'success', 'success', 'pull_request', worker, combined);
    expect(fullPr('success', 'success')).toBe(true);
    for (const bad of ['', 'incomplete', 'failure', 'skipped', 'cancelled']) {
      expect(fullPr(bad, 'success')).toBe(false);
      expect(fullPr('success', bad)).toBe(false);
    }
    for (const event of ['push', 'merge_group']) {
      expect(
        passes('full', 'true', 'skipped', 'success', 'success', event, 'success', 'success')
      ).toBe(false);
    }
    expect(passes('ops', 'true', 'skipped', 'success', 'success', 'pull_request')).toBe(true);
    expect(passes('full', 'true', 'success', 'success', 'success')).toBe(true);
    expect(passes('full', 'false', 'success', 'skipped', 'skipped')).toBe(false);
    expect(passes('ops', 'false', 'skipped', 'skipped', 'skipped')).toBe(true);
    expect(passes('ops', 'true', 'skipped', 'success', 'success')).toBe(true);
    expect(passes('ops', '', 'skipped', 'skipped', 'skipped')).toBe(false);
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

  it('builds the Go CLI and its Go Herdr companion without replacing debug Rust verification', () => {
    const workflow = readFileSync(
      fileURLToPath(new URL('../../../.github/workflows/ci.yml', import.meta.url)),
      'utf8'
    );
    const start = workflow.indexOf('\n  native-clippy:\n');
    const native = workflow.slice(start, workflow.indexOf('\n  unit-tooling:\n', start));
    expect(native).toContain(
      'go build -trimpath -tags nativecompat -o bin/tmt-driver-herdr ./cmd/tmt-driver-herdr'
    );
    expect(native).toContain(
      'cp ../go/bin/tmt-driver-herdr ../go/bin/native-release-fixture/tmt-driver-herdr'
    );
    expect(native).not.toContain('-p tmt-driver-herdr ');
    expect(native).not.toContain('-p tmt-cli ');
    // The shipped CLI is the Go tmt in its Go-owned path (#6938).
    expect(native).toContain('sh go/scripts/build-cli.sh go/bin/tmt');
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
    const workspace = readFileSync(
      new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
      'utf8'
    );
    expect(workspace).toContain('cargo test --locked --workspace --doc');
    expect(workspace).toContain('workspace-nextest.mjs inventory');
    expect(native).toContain('cargo clippy --locked --workspace --all-targets -- -D warnings');
    expect(native).toContain('cargo +"$MSRV" check --locked --workspace --all-targets');
    expect(native).not.toMatch(/cargo \+\d/);
    expect(native).toContain('go/bin/storage-probe');
    expect(native).toContain(
      '-tags nativecompat,storageprobe -o bin/storage-probe ./test/storageprobe'
    );
    expect(native).toContain('cargo fmt --all --check');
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
    expect(native).toContain('ci-scope.mjs gate-rust');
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
    expect(workflow).toContain('fetch-depth: 0');
    expect(workflow).not.toContain('github.event.merge_group.base_sha');
    expect(workflow).toContain('HEAD_SHA: ${{ github.event.merge_group.head_sha }}');
    expect(workflow).toContain(
      'run: node typescript/scripts/ci-scope.mjs merge-group "$HEAD_SHA" >> "$GITHUB_OUTPUT"'
    );
    const cachePolicies = workflow.match(/^\s+save-if:.*$/gm) ?? [];
    const writers = cachePolicies.filter((line) => line.trim() !== 'save-if: false');
    expect(cachePolicies).toHaveLength(6);
    expect(writers).toHaveLength(3);
    for (const writer of writers) {
      expect(writer.trim()).toBe(
        "save-if: ${{ github.ref == 'refs/heads/main' && (needs.changes.outputs.verify == 'false' || needs.changes.outputs.main_full_admitted == 'true') }}"
      );
    }
    for (const name of ['code-quality', 'docker-e2e', 'native-install-gate']) {
      const body = workflow.split(`\n  ${name}:\n`)[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
      expect(body).toContain("!cancelled() && needs.changes.outputs.verify != 'false'");
    }
  });
  it('normalizes every CI cache consumer and Colab through one install owner before restore', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/ci.yml', import.meta.url),
      'utf8'
    );
    const sites = [
      'native-notices',
      'colab-chrome',
      'native-clippy',
      'native-process-build',
      'msrv',
    ];
    const workspace = readFileSync(
      new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
      'utf8'
    );
    expect((workflow + workspace).match(/sh scripts\/install-ci-rust\.sh /g)).toHaveLength(
      sites.length + 2
    );
    expect(workspace.indexOf('sh scripts/install-ci-rust.sh ')).toBeLessThan(
      workspace.indexOf('uses: Swatinem/rust-cache@')
    );
    expect(workspace).toContain('install-ci-rust.sh 1.97.0 --profile minimal');
    expect(workflow).not.toContain('add-rust-environment-hash-key: false');
    for (const name of sites) {
      const jobText = workflow
        .split(`\n  ${name === 'msrv' ? 'native-clippy' : name}:\n`)[1]
        .split(/\n {2}[a-z0-9-]+:\n/)[0];
      const body =
        name === 'msrv' ? jobText.split('Read the declared minimum Rust version')[1] : jobText;
      const install = body.indexOf('sh scripts/install-ci-rust.sh ');
      expect(install, name).toBeGreaterThan(0);
      expect(install, name).toBeLessThan(body.indexOf('uses: Swatinem/rust-cache@'));
      expect(body).toContain(
        name === 'msrv'
          ? 'install-ci-rust.sh "$MSRV" --profile minimal'
          : 'install-ci-rust.sh 1.97.0 --profile minimal'
      );
    }
    expect(workflow).toContain('steps: &native-runtime-build-steps');
    expect(workflow).toContain('steps: *native-runtime-build-steps');
    expect(
      (workflow + workspace).match(
        /install-ci-rust\.sh 1\.97\.0 --profile minimal --component rustfmt,clippy/g
      )
    ).toHaveLength(4);
    const colab = readFileSync(
      new URL('../../../.github/workflows/colab-browser.yml', import.meta.url),
      'utf8'
    );
    const install = colab.indexOf('sh scripts/install-ci-rust.sh 1.97.0 --profile minimal');
    // Only the real-executable build installs Rust. Both browser jobs compile the Go peer.
    expect(colab.match(/sh scripts\/install-ci-rust\.sh /g)).toHaveLength(1);
    expect(install).toBeGreaterThan(0);
    expect(install).toBeLessThan(colab.indexOf('uses: Swatinem/rust-cache@'));
    expect(colab).toContain('shared-key: native-rust');
    expect(colab).toContain('save-if: false');
  });

  it('retains failure traces without enabling video recording', () => {
    const source = readFileSync(
      new URL('../../../extensions/tmt-colab/typescript/app/playwright.config.ts', import.meta.url),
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

    for (const file of ['ci.yml', 'workspace-partitions.yml']) {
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
      expect(raw.length, file).toBe(file === 'native-release-prepare.yml' ? 2 : 0);
      const bounded = steps(workflow, '      ').filter((step) =>
        step.body.includes('uses: ./.github/actions/download-artifact-retry')
      );
      expect(bounded.length, file).toBeGreaterThan(0);
      for (const step of bounded) expect(step.body).toContain('timeout-minutes: 10');
    }

    const prepare = read('.github/workflows/native-release-prepare.yml');
    const assemble = steps(prepare.split('\n  assemble:\n')[1].split('\n  verify:\n')[0], '      ');
    const download = assemble.findIndex((step) => step.body.includes('id: archives-download'));
    expect(download).toBeGreaterThan(0);
    const [manifestFirst, manifestWait, manifestRetry] = assemble
      .slice(download, download + 3)
      .map((step) => step.body);
    expect(manifestFirst).toMatch(/\n\s+continue-on-error: true\n\s+timeout-minutes: 5\n/);
    expect(manifestWait).toMatch(
      /\n\s+if: steps\.archives-download\.outcome == 'failure'\n\s+run: sleep 45/
    );
    expect(manifestRetry).toMatch(/\n\s+if: steps\.archives-download\.outcome == 'failure'\n/);
    expect(manifestRetry).not.toContain('continue-on-error');
    expect(inputs(manifestRetry)).toBe(inputs(manifestFirst));
    expect(manifestRetry).toContain('uses: actions/download-artifact@v4');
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
      "if: needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true'"
    );
    for (const consumer of ['unit-tooling', 'unit-release'])
      expect(job(consumer)).toContain(
        "if: needs.changes.outputs.verify == 'true' && (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true')"
      );
    expect(job('unit-tests')).toContain(
      "if: ${{ !cancelled() && needs.changes.result == 'success' && needs.changes.outputs.verify == 'true' && (needs.changes.outputs.native_scope == 'full' || needs.changes.outputs.scoped_unit_tests == 'true') }}"
    );
    expect(job('packed-native-install')).toContain(
      "if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    expect(changes).toContain(
      "scoped_unit_tests: ${{ steps.mainfull.outputs.scoped_unit_tests || steps.scope.outputs.scoped_unit_tests || steps.queue.outputs.scoped_unit_tests || 'false' }}"
    );
    expect(job('native-clippy')).toContain("if: needs.changes.outputs.native == 'true'");
    expect(changes).toContain(
      'rust_tests: ${{ steps.mainfull.outputs.rust_tests || steps.scope.outputs.rust_tests || steps.queue.outputs.rust_tests || steps.seed.outputs.rust_tests }}'
    );
    expect(job('code-quality')).toContain(
      "Test portable CLI style\n        if: needs.changes.outputs.rust_tests == 'true'"
    );
    expect(job('native-workspace-tests')).toContain(
      "ops: ${{ needs.changes.outputs.native_scope == 'ops' }}"
    );
    const rustGate = job('native-install-gate');
    for (const id of [
      'native-clippy',
      'native-workspace-tests',
      'native-process-build',
      'native-process-shard-1',
      'native-process-shard-2',
    ])
      expect(rustGate).toContain(`        ${id},`);
    expect(rustGate).toContain('RUST_TESTS: ${{ needs.changes.outputs.rust_tests }}');
    expect(rustGate).toContain('CLIPPY_RESULT: ${{ needs.native-clippy.result }}');
    expect(rustGate).toContain('TESTS_RESULT: ${{ needs.native-workspace-tests.result }}');
    expect(rustGate).toContain('NATIVE_RESULT: ${{ steps.process.outcome }}');
    expect(rustGate).toContain('MSRV_RESULT: ${{ needs.native-clippy.result }}');
    const rustVariables = {
      clippy: 'CLIPPY_RESULT',
      tests: 'TESTS_RESULT',
      process: 'NATIVE_RESULT',
      msrv: 'MSRV_RESULT',
    };
    const rustArguments = RUST_WORKERS.map((worker) => `"$${rustVariables[worker]}"`).join(' ');
    expect(rustGate).toContain(
      `ci-scope.mjs gate-rust "$NATIVE_SCOPE" "$RUST_TESTS" ${rustArguments}`
    );
    const msrvSteps = job('native-clippy').split('Read the declared minimum Rust version')[1]!;
    expect(msrvSteps).toContain('shared-key: native-rust-msrv');
    expect(msrvSteps).toContain(
      "save-if: ${{ github.ref == 'refs/heads/main' && (needs.changes.outputs.verify == 'false' || needs.changes.outputs.main_full_admitted == 'true') }}"
    );
    expect(msrvSteps).toContain('["workspace"]["package"]["rust-version"]');
    expect(msrvSteps).toContain('RUSTUP_TOOLCHAIN=%s');
    expect(msrvSteps).toContain('sh scripts/install-ci-rust.sh "$MSRV" --profile minimal');
    expect(msrvSteps).not.toMatch(/install-ci-rust\.sh \d/);
    expect(msrvSteps).toContain('cargo +"$MSRV" check --locked --workspace --all-targets');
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
    expect(dockerSteps).toContain('uses: actions/setup-node@v4');
    expect(dockerSteps).toContain('node-version: 26.14.0');
    expect(dockerSteps).toContain('run: node scripts/run-e2e.mjs');
    expect(dockerSteps).not.toMatch(/setup-tooling|pnpm|corepack|Install dependencies/);
    for (const name of ['docker-e2e-shard-1', 'docker-e2e-shard-2', 'docker-e2e-shard-3']) {
      expect(job(name).match(/^ {4}runs-on: (.+)$/gm)).toEqual(['    runs-on: ubuntu-latest']);
    }
    const builder = steps(job('docker-e2e-shard-1')).find((step) =>
      step.body.includes('id: e2e-mirror-builder')
    )!;
    expect(builder.body).toContain('cleanup: false');
    expect(builder.body).toContain(
      'docker/setup-buildx-action@e468171a9de216ec08956ac3ada2f0791b6bd435'
    );
    expect(builder.body).toContain('version: v0.29.1');
    expect(builder.body).toContain(
      'image=mirror.gcr.io/moby/buildkit:buildx-stable-1@sha256:cec9f139f45e93c5c69c60f8b07cfad9f43f4ef6b6a6cd917527fea5ff2e3dea'
    );
    const workflows = new URL('../../../.github/workflows/', import.meta.url);
    for (const file of readdirSync(workflows).filter((name) => /\.ya?ml$/.test(name))) {
      const disabled = steps(readFileSync(new URL(file, workflows), 'utf8')).filter((step) =>
        /cleanup:\s*false/.test(step.body)
      );
      expect(
        disabled.map((step) => step.name),
        file
      ).toEqual(file === 'ci.yml' ? ['Set up Buildx only for an admitted archive'] : []);
      // #5708: keep binary cache restores disabled; #6129 fallback uses the runner plugin.
      const allSteps = steps(readFileSync(new URL(file, workflows), 'utf8'));
      const buildx = allSteps.filter((step) => step.body.includes('docker/setup-buildx-action@'));
      for (const step of buildx)
        expect(step.body, `${file}: ${step.name}`).toMatch(/\n\s+cache-binary: false(\n|$)/);
      if (['ci.yml', 'e2e-dependency-cache.yml'].includes(file)) {
        expect(buildx, file).toHaveLength(2);
        const [primary, fallback] = buildx;
        expect(primary.body).toContain('version: v0.29.1');
        expect(primary.body).toContain('continue-on-error: true');
        expect(fallback.name).toBe('Fall back to runner-provided Buildx');
        expect(fallback.body).not.toMatch(/\n\s+version:/);
        const preflight = allSteps.find(
          (step) => step.name === 'Verify runner-provided Buildx for fallback'
        )!;
        expect(preflight.body).toContain('id: direct-buildkit');
        expect(preflight.body).toMatch(
          /docker buildx version\s+bash \.github\/actions\/setup-docker-mirror\/pull-buildkit\.sh/
        );
        expect(fallback.body).toContain(
          'driver-opts: image=${{ steps.direct-buildkit.outputs.image }}'
        );
        expect(preflight.body).not.toContain('continue-on-error: true');
        const condition =
          file === 'ci.yml'
            ? "steps.e2e-admission.outputs.usable == 'true' && steps.e2e-mirror-builder.outcome == 'failure'"
            : "steps.existing.outputs.cache-hit != 'true' && steps.mirror-builder.outcome == 'failure'";
        expect(preflight.body).toContain(`if: ${condition}`);
        expect(fallback.body).toContain(`if: ${condition}`);
        expect(allSteps.indexOf(preflight)).toBeGreaterThan(allSteps.indexOf(primary));
        expect(allSteps.indexOf(fallback)).toBe(allSteps.indexOf(preflight) + 1);
      }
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
    expect(e2eGate).toContain('SHARD_1_RESULT: ${{ needs.docker-e2e-shard-1.result }}');
    expect(e2eGate).toContain('SHARD_2_RESULT: ${{ needs.docker-e2e-shard-2.result }}');
    expect(e2eGate).toContain('SHARD_3_RESULT: ${{ needs.docker-e2e-shard-3.result }}');
    expect(e2eGate).toContain(
      'ci-scope.mjs gate-e2e "$NATIVE_SCOPE" "$SHARD_1_RESULT" "$SHARD_2_RESULT" "$SHARD_3_RESULT"'
    );
    // Each required check name belongs to exactly one job, and no shard reuses one.
    for (const required of ['Code quality', 'Unit tests', 'Docker E2E', 'Native package matrix']) {
      expect(workflow.match(new RegExp(`^ {4}name: ${required}$`, 'gm')), required).toHaveLength(1);
    }
    expect(workflow.match(/^ {4}name: Docker E2E shard \d\/3$/gm)).toHaveLength(3);
    expect(job('unit-tooling')).toContain(
      'name: runtime-x86_64-unknown-linux-musl\n          path: rust/target/debug'
    );
    // The package gate consumes the build and its two test shards directly.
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
    expect(job('native-process-shard-2')).toContain(
      "if: needs.changes.outputs.native == 'true' && needs.changes.outputs.native_scope == 'full'"
    );
    for (const shard of ['native-process-shard-1', 'native-process-shard-2']) {
      expect(job(shard)).toContain('needs: [changes, native-process-build]');
      expect(job(shard)).toContain('timeout-minutes: 20');
    }
    const shardSteps = job('native-process-shard-1');
    expect(shardSteps).toContain(
      'uses: ./.github/actions/apt-install\n        with:\n          packages: zsh'
    );
    expect(shardSteps).toContain('uses: ./.github/actions/download-artifact-retry');
    expect(shardSteps).toContain('node scripts/native-shards.mjs "$NATIVE_SHARD"');
    // Shards fetch locked crate sources for `cargo metadata` but never compile.
    expect(shardSteps).toContain('run: cargo fetch --locked');
    expect(shardSteps.replace('cargo fetch --locked', '')).not.toMatch(
      /cargo |install-ci-rust|rust-cache/
    );
    expect(job('native-process-shard-2')).toContain('steps: *native-process-shard-steps');
    const processGate = job('native-install-gate');
    expect(processGate).toContain(
      "id: process\n        if: needs.changes.outputs.native_scope != 'none'"
    );
    expect(processGate.indexOf('id: process')).toBeLessThan(processGate.indexOf('id: rust'));
    expect(processGate).toContain(
      "CONTRACT_RESULT: ${{ needs.changes.outputs.native_scope == 'none' && 'skipped' || steps.rust.outcome }}"
    );
    expect(processGate).toContain(
      'ci-scope.mjs gate-process "$NATIVE_SCOPE" "$BUILD_RESULT" "$SHARD_1_RESULT" "$SHARD_2_RESULT"'
    );
    expect(PROCESS_JOBS).toEqual(['build', 'shard1', 'shard2']);
    expect(job('native-clippy')).toContain('Reject an unknown native scope');
    const scoped = (worker: string, scope: string) =>
      steps(job(worker))
        .filter((step) => step.scope === `needs.changes.outputs.native_scope == '${scope}'`)
        .map((step) => step.name);
    expect(scoped('native-clippy', 'full')).toEqual([
      'Lint workspace',
      'Set up Go for store parity',
      'Check out the locked Rust Remote store peer',
      'Cache locked store peer dependencies',
      'Reopen private Colab stores across Go and Rust',
      "Verify Rust and Go can reopen each other's Remote stores",
    ]);
    expect(scoped('native-clippy', 'ops')).toEqual([]);
    expect(job('native-workspace-tests')).toContain(
      'uses: ./.github/workflows/workspace-partitions.yml'
    );
    expect(job('native-workspace-tests')).toContain(
      "scope: ${{ needs.changes.outputs.rust_tests == 'true' && 'full' || 'ops' }}"
    );
    expect(scoped('native-process-build', 'full')).toEqual([
      'Build independent native process fixtures',
    ]);
    expect(scoped('native-process-build', 'ops')).toEqual(['Build Ops process fixtures']);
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
    for (const scope of ['full', 'ops']) {
      const fixtures = steps(job('native-process-build')).find(
        (step) =>
          step.scope === `needs.changes.outputs.native_scope == '${scope}'` &&
          step.name.startsWith('Build ')
      );
      const debugBuilds = [...(fixtures?.body.matchAll(/cargo build ([^\n]+)/g) ?? [])]
        .map((match) => match[1])
        .filter((args) => !args.includes('--release'));
      // Both scopes prepare all official extension archives, including Digest (#5182).
      expect(goFixtures?.body).toContain(
        'go build -trimpath -tags nativecompat -o bin/tmt-ops ./cmd/tmt-ops'
      );
      expect(goFixtures?.body).toContain(
        'go build -trimpath -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote'
      );
      expect(job('native-process-build')).toMatch(/go build [^\n]*\.\/cmd\/tmt-digest/);
      expect(debugBuilds.join(' ')).not.toContain('tmt-digest');
      const products = ['tmt-colab'];
      for (const product of products) {
        expect(
          debugBuilds.some((args) => new RegExp(`(?:^|\\s)-p\\s+${product}(?=\\s|$)`).test(args)),
          `${scope} native process fixtures must build ${product} in debug`
        ).toBe(true);
      }
      expect(debugBuilds.join(' ')).not.toContain('recording-cli-fixture');
    }
    const parity = readFileSync(
      new URL('../../../.github/workflows/go.yml', import.meta.url),
      'utf8'
    );
    expect(parity).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o "$RUNNER_TEMP/tmt-go-parity/fixtures/recording-cli-fixture" ./test/fixtures/recording-cli-fixture'
    );
    expect(parity).toContain(
      "source={root / 'fixtures' / 'recording-cli-fixture'},target=/workspace/go/bin/fixtures/recording-cli-fixture,readonly"
    );
    expect(parity).toContain('            fixtures/recording-cli-fixture\n');
    for (const consumer of [workflow, parity])
      expect(consumer).not.toMatch(
        /--example (recording-cli|colab-runtime)-fixture|debug\/examples\/(recording-cli|colab-runtime)-fixture/
      );
    expect(job('native-clippy')).toContain('shared-key: native-rust');
    expect(job('native-clippy')).toContain('save-if: false');
    const workspaceWorkflow = readFileSync(
      new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
      'utf8'
    );
    expect(workspaceWorkflow).toContain('shared-key: native-rust');
    expect(workspaceWorkflow).toContain(
      "save-if: ${{ github.ref == 'refs/heads/main' && inputs.save-cache }}"
    );
    expect(job('native-workspace-tests')).toContain(
      "save-cache: ${{ github.ref == 'refs/heads/main' && (needs.changes.outputs.verify == 'false' || needs.changes.outputs.main_full_admitted == 'true') }}"
    );
    // The process job seeds its existing dev/release builds in an isolated main-only cache.
    const processCache = job('native-process-build');
    expect(processCache).toContain('shared-key: native-process-rust');
    const peerCache = job('native-clippy')
      .split('Cache locked store peer dependencies')[1]!
      .split('Reopen private Colab stores')[0]!;
    expect(peerCache).toContain(
      'workspaces: remote-reference/rust\n          shared-key: native-process-store-peers'
    );
    const saves = [...(processCache + peerCache).matchAll(/^ {10}save-if: (.+)$/gm)].map(
      (match) => match[1]
    );
    expect(saves).toHaveLength(2);
    expect(saves[1]).toBe(saves[0]);
    expect(processCache).not.toContain('shared-key: native-rust');
    expect(processCache + peerCache).not.toMatch(/cache-workspace-crates:|cache-on-failure:/);
    const save = saves[0];
    expect(save).toBeDefined();
    const evaluateSave = new Function(
      'needs',
      'github',
      `return (${save!.replace(/^\$\{\{\s*|\s*\}\}$/g, '')})`
    );
    for (const ref of [
      'refs/heads/main',
      'refs/heads/feature',
      'refs/pull/1/merge',
      'refs/heads/gh-readonly-queue/main/pr-1',
      'refs/tags/v5.0.0-alpha.1',
    ]) {
      for (const verify of ['false', 'true', '']) {
        for (const scope of ['full', 'ops']) {
          expect(
            evaluateSave({ changes: { outputs: { verify, native_scope: scope } } }, { ref }),
            `${ref} verify=${verify} scope=${scope}`
          ).toBe(ref === 'refs/heads/main' && verify === 'false');
        }
      }
    }
    // The gate names the same eight jobs, in the order nativeGatePasses expects.
    const gate = job('native-install-gate');
    expect(gate).toContain('NATIVE_SCOPE: ${{ needs.changes.outputs.native_scope }}');
    expect(gate).toContain(
      'ci-scope.mjs gate-native "$MACOS_SELECTED" "$NATIVE_SCOPE" "$CONTRACT_RESULT" "$UNIT_RESULT" "$SHARD_1_RESULT" "$SHARD_2_RESULT" "$SHARD_3_RESULT" "$BUILD_RESULT" "$MATRIX_RESULT" "$MACOS_BUILD_RESULT" "$MACOS_MATRIX_RESULT"'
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

  it('keeps the complete Colab harness separate from required gates and PR cache writes', () => {
    const workflow = readFileSync(
      new URL('../../../.github/workflows/colab-browser.yml', import.meta.url),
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
    expect(workflow).toContain("format('Colab release cut {0}', inputs.release_cut)");
    expect(workflow).toContain(
      'test "$GITHUB_REF" = refs/heads/main && test "$CUT" = "$GITHUB_SHA"'
    );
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
    for (const name of ['changes', 'colab-browser']) {
      const body = job(name);
      expect(body).toMatch(/^ {4}concurrency:\n {6}group: colab-browser-/m);
      expect(body).toContain('${{ github.event.pull_request.number || github.ref }}');
      expect(body).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    }
    expect(job('changes')).toContain(
      "if: github.event.action != 'unlabeled' && (github.event.action != 'labeled' || github.event.label.name == 'colab-acceptance')"
    );
    // A label run reads the selection in its own group, never cancelling the head's own run.
    expect(job('changes')).toContain("${{ github.event.action == 'labeled' && '-label' || '' }}");
    expect(job('colab-browser')).toContain('needs: changes');
    const app = job('colab-app');
    expect(app).toContain('needs: changes');
    expect(app).toMatch(/^ {4}concurrency:\n {6}group: colab-browser-app-/m);
    expect(app).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    expect(app).toContain(
      "if: github.event.schedule == '23 5 * * 1' || github.event_name == 'workflow_dispatch' || (github.event.action != 'labeled' && needs.changes.outputs.colab_app == 'true')"
    );
    expect(app).toContain('permissions:\n      contents: read');
    expect(app).toContain('pnpm --filter @tmt/colab-app --fail-if-no-match test:browser');
    expect(app).toContain('uses: ./.github/actions/install-chromium-deps');
    expect(app).toContain('playwright install chromium');
    expect(app).not.toContain('--with-deps');
    // Whole-file shards retain separate concurrency groups and evidence; none cancels another.
    expect(app).toContain('fail-fast: false');
    expect(app).toContain(
      `shard: [${Array.from({ length: COMPONENT_SHARDS }, (_, index) => index + 1).join(', ')}]`
    );
    expect(app).toContain(
      `shard_files="$(node scripts/colab-acceptance-shards.mjs \${{ matrix.shard }} ${COMPONENT_SHARDS} component)"`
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
      "if: github.event.schedule == '23 5 * * 1' || github.event_name == 'workflow_dispatch' || (github.event.action != 'labeled' && needs.changes.outputs.colab_harness == 'true')"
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
    expect(macos).not.toContain('needs:');
    expect(macos).toContain('permissions:\n      contents: read');
    expect(macos).toContain('playwright install webkit');
    expect(macos).toContain('test:browser --engines webkit 2>&1 | tee');
    for (const platform of [linux, macos]) {
      expect(platform).toContain('uses: actions/setup-go@v5');
      expect(platform).toContain('go-version-file: go/go.mod');
      expect(platform).not.toMatch(/install-ci-rust|rust-cache|cargo build/);
    }
    const runner = readFileSync(
      new URL(
        '../../../extensions/tmt-colab/typescript/colab-client/test/differential.mjs',
        import.meta.url
      ),
      'utf8'
    );
    expect(runner).toContain("'test', '-c', '-mod=readonly', '-o', peer, './internal/colabmodel'");
    expect(runner).toContain('spawnSync(peer, [example]');
    expect(runner).not.toContain("'cargo'");
    expect(macos).toContain('name: colab-webkit-macos-results');
    const admission = macos.match(/^ {4}if: (.+)$/m)?.[1];
    expect(admission).toBe(
      "github.event.schedule == '23 5 * * 1' || (github.event_name == 'workflow_dispatch' && !inputs.release_cut)"
    );
    const admitted = new Function('github', 'inputs = {}', `return (${admission})`);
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
    expect(workflow).toContain('shared-key: native-rust\n          save-if: false');
    // One job builds what the served and acceptance jobs run (#6938 CI step 1); they never build.
    const binaries = job('colab-binaries');
    expect(binaries).toContain('needs: changes');
    expect(binaries).toMatch(/^ {4}if: >-\n {6}!cancelled\(\) && \(\n/m);
    expect(binaries).toContain(
      "(github.event.action != 'labeled' && needs.changes.outputs.colab_served == 'true') ||"
    );
    // Neither a label edit nor a newer head cancels the build a running wave downloads from.
    expect(binaries).not.toContain('concurrency:');
    // tmt-colab embeds the app it was built beside, the one the shards serve and compare.
    expect(binaries).toContain(
      'TMT_COLAB_APP_DIR: ${{ github.workspace }}/extensions/tmt-colab/typescript/app/dist'
    );
    expect(binaries).toContain('runs-on: ubuntu-24.04');
    expect(binaries).toContain('permissions:\n      contents: read');
    expect(binaries).toContain('persist-credentials: false');
    expect(binaries).not.toContain('CARGO_BUILD_JOBS:');
    expect(binaries).toContain('sh scripts/install-ci-rust.sh 1.97.0 --profile minimal');
    expect(binaries).toContain('shared-key: native-rust\n          save-if: false');
    expect(binaries).not.toContain('actions/cache/save');
    const appBuild = binaries.indexOf('pnpm --filter @tmt/colab-app --fail-if-no-match build');
    const nativeBuild = binaries.indexOf('cargo build --locked --manifest-path rust/Cargo.toml');
    expect(appBuild).toBeGreaterThan(0);
    expect(nativeBuild).toBeGreaterThan(appBuild);
    // Both implementations use the same Core, Remote, app and provider fixture.
    const compare =
      "github.event_name == 'pull_request' || (github.event_name == 'workflow_dispatch' && !inputs.release_cut)";
    expect(binaries.split('if: ' + compare)).toHaveLength(3);
    const compareGo = new Function('github', 'inputs = {}', `return (${compare})`);
    expect(compareGo({ event_name: 'pull_request' })).toBe(true);
    expect(compareGo({ event_name: 'workflow_dispatch' })).toBe(true);
    expect(compareGo({ event_name: 'workflow_dispatch' }, { release_cut: 'a'.repeat(40) })).toBe(
      false
    );
    expect(compareGo({ event_name: 'schedule' })).toBe(false);
    expect(compareGo({ event_name: 'push' })).toBe(false);
    const arms = `colab: \${{ fromJSON((${compare}) && '["rust","go"]' || '["rust"]') }}`;
    for (const id of ['colab-served', 'colab-acceptance']) {
      const leg = job(id);
      expect(leg).toContain(arms);
      expect(leg).toContain('fail-fast: false');
      expect(leg).toMatch(/^      group: .*\$\{\{ matrix\.colab \}\}/m);
    }
    expect(binaries).toContain('candidate_sha: ${{ steps.candidate.outputs.sha }}');
    expect(binaries).toContain('name: colab-go-candidate');
    expect(binaries).toContain('sha256sum go/bin/tmt-colab');
    const candidateBuild = binaries.indexOf(
      'sh go/scripts/build-colab.sh extensions/tmt-colab/typescript/app/dist go/bin/tmt-colab'
    );
    expect(candidateBuild).toBeGreaterThan(appBuild);
    const servedCandidate = job('colab-served');
    expect(servedCandidate).toContain("- &download-colab-go\n        if: matrix.colab == 'go'");
    expect(servedCandidate).toContain('name: colab-go-candidate');
    const install = servedCandidate.slice(
      servedCandidate.indexOf('- &install-colab-go'),
      servedCandidate.indexOf('# Last:')
    );
    expect(install).toContain("if: matrix.colab == 'go'");
    expect(install).toContain('CANDIDATE_SHA: ${{ needs.colab-binaries.outputs.candidate_sha }}');
    const digest = install.indexOf(
      `test "$(sha256sum "$candidate" | cut -d' ' -f1)" = "$CANDIDATE_SHA"`
    );
    expect(digest).toBeGreaterThan(0);
    expect(
      install.indexOf('install -m 0755 "$candidate" go/bin/real-binaries/tmt-colab')
    ).toBeGreaterThan(digest);
    expect(job('colab-acceptance')).toContain(
      '- *place-colab-binaries\n      - *download-colab-go\n      - *install-colab-go\n      - name: Record the tested source'
    );
    // Only Colab still needs a Cargo build.
    expect(binaries.match(/cargo build /g)).toHaveLength(1);
    expect(binaries).toContain(
      'cargo build --locked --manifest-path rust/Cargo.toml -j 2 -p tmt-colab --bins\n'
    );
    expect(binaries).toContain('sh go/scripts/build-cli.sh go/bin/tmt\n');
    expect(binaries).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote'
    );
    expect(binaries).toContain('cp go/bin/tmt go/bin/tmt-remote rust/target/debug/tmt-colab');
    expect(binaries).toContain(
      'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/examples/provider-script-fixture ./test/fixtures/provider-script-fixture\n'
    );
    expect(binaries).toContain(
      'cp go/bin/examples/provider-script-fixture "$out/real-binaries/examples/"'
    );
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
      'cp -R "$src/app-dist" extensions/tmt-colab/typescript/app/dist',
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
    // Default checkout tests the merge ref, where those workflow inputs are integrated.
    expect(acceptance).not.toMatch(/^\s*ref:/m);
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
      '(cd go/bin/real-binaries && sha256sum tmt tmt-remote tmt-colab examples/provider-script-fixture) >'
    );
    expect(acceptance).toContain('test:acceptance --workers=1 --reporter=list,json');
    // Eight shards run the one single-worker suite (#2827): each builds its own world from the
    // once-built executables, keeps its own concurrency group and evidence, and none cancels another.
    expect(acceptance).toContain('fail-fast: false');
    expect(acceptance).toContain('shard: [1, 2, 3, 4, 5, 6, 7, 8]');
    expect(acceptance).toContain(
      'shard_files="$(node scripts/colab-acceptance-shards.mjs ${{ matrix.shard }} 8)"'
    );
    expect(acceptance).toContain('if [ "${#files[@]}" -eq 0 ]; then');
    expect(acceptance).toContain('"${files[@]}"');
    expect(acceptance).not.toContain('--shard=');
    expect(acceptance).toContain('-${{ matrix.shard }}\n      # A label edit must never cancel');
    expect(acceptance).toContain(
      'name: colab-acceptance-results-${{ matrix.shard }}-${{ matrix.colab }}'
    );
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
      "if: github.event_name == 'schedule' && github.ref == 'refs/heads/main'"
    );
    expect(stress).toContain('needs: colab-binaries');
    expect(stress).toContain('permissions:\n      contents: read');
    expect(stress).toContain('- *download-colab-binaries\n      - *place-colab-binaries');
    expect(stress).toContain(
      'pnpm --filter @tmt/colab-app --fail-if-no-match test:stress --workers=1'
    );
    expect(stress).not.toMatch(/issues: write|upload-artifact|test:acceptance|cache\/save/);
    const report = job('report-stress');
    expect(report).toContain('needs: [colab-binaries, colab-stress]');
    expect(report).toContain(
      "if: failure() && github.event_name == 'schedule' && github.ref == 'refs/heads/main'"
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
      'COLAB_SERVE_EXECUTABLE: ${{ github.workspace }}/go/bin/real-binaries/tmt-colab'
    );
    // The isolated door's paired checks run the same executables, or they would skip.
    expect(served).toContain(
      'TMT_REMOTE_BINARY: ${{ github.workspace }}/go/bin/real-binaries/tmt-remote'
    );
    expect(served).toContain(
      'TMT_COLAB_BINARY: ${{ github.workspace }}/go/bin/real-binaries/tmt-colab'
    );
    expect(served).toContain('name: Colab native served specs (Chromium)');
    expect(served).toContain("COLAB_SERVE_REQUIRED: '1'");
    expect(served).toContain("COLAB_SERVE_EMBEDDED: '1'");
    expect(served).toContain("TMT_AGENT: '1'");
    expect(served).toContain('BROWSER: /usr/bin/true');
    expect(served).toContain('COLAB_SERVE_APP_DIR: ${{ runner.temp }}/colab-served-app');
    expect(served).toContain(
      'cp -R ../extensions/tmt-colab/typescript/app/dist "$COLAB_SERVE_APP_DIR"'
    );
    expect(served).toContain(
      'trap \'mv "$RUNNER_TEMP/colab-served-checkout" ../extensions/tmt-colab/typescript/app/dist\' EXIT'
    );
    const appPath = 'extensions/tmt-colab/typescript/app';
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
        '          name: colab-served-results-${{ matrix.colab }}',
        '          path: ${{ runner.temp }}/colab-served-results',
        '          if-no-files-found: warn',
        '          retention-days: 7',
      ].join('\n')
    );

    expect(served).not.toContain('colab-acceptance-shards');
    expect(served).not.toContain('continue-on-error');
  });
});

it.each(['Cargo.toml', 'src/store.rs', 'tests/state.rs'])(
  'keeps released Colab Rust %s in full workspace CI',
  (suffix) => {
    const files = ['extensions/tmt-colab/rust/tmt-colab/' + suffix];
    expect(explainCiSelection(files)).toMatchObject([
      { owner: 'tmt-colab', rule: 'colab-rust', native: true },
    ]);
    expect(selectNativeScope(files)).toBe('full');
    expect(
      isReleased(
        parseComponentMap(
          readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
        ),
        'tmt-colab'
      )
    ).toBe(true);
  }
);

it('schedules architecture CI for the map, every declaring crate file and release script', () => {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  const map = parseComponentMap(readFileSync(`${root}.github/components.json`, 'utf8'));
  const workspace = readCargoWorkspace(root);
  const files: string[] = runPackedCommand('git', ['ls-files', '-z'], {
    cwd: root,
    env: process.env,
  })
    .split('\0')
    .filter(Boolean);
  const protectedPaths = ['.github/components.json', 'scripts/build-native-artifact.sh'];
  for (const component of map.components.filter(
    (c) => c.neverShippedPaths.length || c.generatedInputs.length
  )) {
    if (component.go) {
      expect(component.name).toBe('cli');
      expect(component.neverShippedPaths.map(({ root }) => root)).toEqual([
        '.agents/skills/tmt-colab/references',
      ]);
      protectedPaths.push('go/scripts/go-native-artifact.sh');
      continue;
    }
    const crate = workspace.packages.find((p) => p.name === component.package)!;
    expect(crate).toBeDefined();
    protectedPaths.push(
      ...files.filter((path) => path.startsWith(`${crate.dir}/`)),
      `${crate.dir}/new-input.md`
    );
  }
  for (const path of protectedPaths) {
    expect(selectCiAreas([path], map).native, path).toBe(true);
    expect(selectNativeScope([path], map), path).toBe('full');
  }
  const workflow = readFileSync(`${root}.github/workflows/ci.yml`, 'utf8');
  const job = workflow.split('\n  native-workspace-tests:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
  expect(job).toContain(
    "if: needs.changes.outputs.rust_tests == 'true' || needs.changes.outputs.native_scope == 'ops'"
  );
  expect(job).toContain(
    "scope: ${{ needs.changes.outputs.rust_tests == 'true' && 'full' || 'ops' }}"
  );
  const workspaceWorkflow = readFileSync(
    `${root}.github/workflows/workspace-partitions.yml`,
    'utf8'
  );
  expect(workspaceWorkflow).toContain("if: inputs.scope == 'full'");
  expect(workspaceWorkflow).toContain('cargo test --locked --workspace --doc');
  expect(workspaceWorkflow).toContain('workspace-nextest.mjs inventory');
});

it('pins and verifies Node before native-workspace-tests executes Rust tests', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
    'utf8'
  );
  const job = workflow.split('\n  producer:\n')[1].split(/\n {2}[a-z0-9-]+:\n/)[0];
  expect(job).toContain(`uses: actions/setup-node@v4
        with:
          node-version: 26.14.0`);
  expect(job).toContain(`node --version
          test "$(node --version)" = v26.14.0`);
  expect(job.indexOf('actions/setup-node@v4')).toBeLessThan(job.indexOf('node --version'));
  expect(job.indexOf('node --version')).toBeLessThan(job.indexOf('cargo test'));
  expect(job).not.toContain('uses: ./.github/actions/setup-tooling');
});

it('keeps native E2E archive consumers restore-only and the sole writer main-only', () => {
  const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
  const shard = ci.slice(ci.indexOf('  docker-e2e-shard-1:'), ci.indexOf('  docker-e2e-shard-2:'));
  expect(shard).toContain('uses: actions/cache/restore@v4');
  expect(shard).toContain('continue-on-error: true');
  expect(shard).not.toMatch(
    /actions\/cache\/save|restore-keys|cache-(?:from|to)|fail-on-cache-miss/
  );
  expect(shard).toContain("if: steps.e2e-admission.outputs.usable == 'true'");
  expect(shard).toContain('node typescript/scripts/e2e-dependency-cache.mjs admit');
  expect(shard).toContain("steps.e2e-admission.outputs.usable == 'true' && format");
  const seed = readFileSync(
    new URL('../../../.github/workflows/e2e-dependency-cache.yml', import.meta.url),
    'utf8'
  );
  expect(seed).toContain("if: github.event_name == 'push' && github.ref == 'refs/heads/main'");
  expect(seed).toContain('group: e2e-dependency-cache-${{ github.ref }}');
  expect(seed).toContain('cancel-in-progress: false');
  expect(seed).toContain('lookup-only: true');
  expect(seed).toContain('uses: actions/cache/save@v4');
  expect(seed).toContain('outputs: type=local,dest=${{ runner.temp }}/tmt-e2e-dependencies');
  expect(seed).toContain('provenance: false');
  expect(seed).toContain('sbom: false');
  expect(seed).not.toMatch(/pull_request|merge_group|workflow_dispatch|restore-keys|type=gha/);
  expect(seed).toContain("- '**/Cargo.toml'");
  expect(seed).toContain('- rust/Cargo.lock');
  expect(seed).toContain('node typescript/scripts/e2e-dependency-cache.mjs stamp');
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
      'typescript/scripts/ci-scope.mjs',
      'typescript/scripts/ci-scope.d.mts',
      'typescript/test/tooling/ci-scope.test.ts',
      'typescript/pnpm-lock.yaml',
      'typescript/pnpm-workspace.yaml',
      'typescript/package.json',
      'typescript/scripts/lint-config.mjs',
      '.github/actions/setup-tooling/action.yml',
      '.github/actions/apt-install/action.yml',
      '.github/actions/install-chromium-deps/action.yml',
      'go/internal/ops/testdata/board/home/tests/oracle.json',
      'rust/crates/tmt-cli-style/src/theme.rs',
    ])
      expect(selectBrowserUi([input]), input).toBe(true);
    for (const input of [
      'site/src/main.tsx',
      'extensions/tmt-colab/typescript/app/src/router.tsx',
      'extensions/tmt-remote/assets/pair.js',
      'README.md',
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
    expect(selectBrowserUi(['extensions/tmt-colab/typescript/app/src/router.tsx'])).toBe(false);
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
        text.indexOf('      - name: Install pinned Rust toolchain')
      );
    expect(browser).toContain("needs.changes.outputs.browser_ui == 'true'");
    expect(browser).toContain('runs-on: ubuntu-24.04');
    expect(browser).toContain('timeout-minutes: 15');
    expect(browser).toContain('SHARD: ${{ matrix.shard }}');
    expect(browser).toContain("sweep='docs previews keep to their cells at'");
    expect(browser).toContain('1|2) selection=(--grep-invert "$sweep" --shard="$SHARD/2") ;;');
    expect(browser).toContain('3) selection=(--grep "$sweep") ;;');
    expect(browser).toContain('test:browser --workers=2 "${selection[@]}"');
    // Three gallery shards and one TUI docs entry; every entry runs under the same gate result.
    for (const shard of [1, 2, 3])
      expect(browser).toContain(`- { suite: gallery, shard: ${shard} }`);
    expect(browser).toContain('- { suite: tui-docs, shard: 4 }');
    expect(browser).toContain("if: matrix.suite == 'tui-docs'");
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
        .replaceAll('design/browser-ui', 'extensions/tmt-colab/typescript/app')
        .replaceAll('@tmt/browser-ui', '@tmt/colab-app')
    ).toBe(chromiumSteps(chrome));
    const gate = job('native-install-gate');
    expect(gate).toMatch(/needs:[\s\S]*browser-ui,/);
    expect(gate).toContain('BROWSER_UI_SELECTED: ${{ needs.changes.outputs.browser_ui }}');
    expect(gate).toContain('BROWSER_UI_RESULT: ${{ needs.browser-ui.result }}');
    expect(gate).toContain('gate "$BROWSER_UI_SELECTED" "$BROWSER_UI_RESULT"');
    expect(job('complete-main')).toContain('      - browser-ui\n');
    expect(MAIN_FULL_JOBS).toContain('browser-ui');
  });
});

describe('release attribution of the Go-built CLI (#6938)', () => {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  const map = parseComponentMap(readFileSync(`${root}.github/components.json`, 'utf8'));
  const cargo = readCargoWorkspace(root);
  // A synthetic closure of the archive's Go commands: tmt, its Herdr companion, one library
  // package and one embedded tree.
  const goTmt = {
    packages: ['go/cmd/tmt', 'go/cmd/tmt-driver-herdr', 'go/internal/cli'],
    embedded: ['go/internal/cli/guides/tmt', 'go/cmd/tmt-driver-herdr/VERSION'],
  };
  const released = (path: string, workspace?: Parameters<typeof releasedComponentsForPath>[2]) =>
    releasedComponentsForPath(path, map, workspace).map(({ name }) => name);

  it('counts go/ and rust/crates for the CLI only through its Go commands closure or build inputs', () => {
    const workspace = {
      ...cargo,
      goSources: {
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
    expect(map.components.find(({ name }) => name === 'cli')?.go?.closureOnly).toEqual([
      'go',
      'rust/crates',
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
      'tmt-remote',
      'driver-herdr',
    ]);
    expect(released('go/PORTING.md', workspace)).toEqual([]);
    expect(released('rust/crates/tmt-core/src/lib.rs', workspace)).toEqual([]);
    expect(released('rust/crates/tmt-driver-protocol/src/lib.rs', workspace)).toEqual([]);
    // Outside the closure-only roots the CLI keeps its owned roots.
    expect(released('rust/Cargo.lock', workspace)).toContain('cli');
    expect(released('skills/tmt/SKILL.md', workspace)).toEqual(['cli']);
    // Callers without a workspace keep the owned roots, as before.
    expect(released('go/PORTING.md')).toEqual(['cli']);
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

  it('refuses a go block outside the CLI, Ops and Remote or with unknown fields or platforms', () => {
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
    expect(() => parse('tmt-remote', valid)).toThrow('./cmd/tmt-remote');
    expect(() => parse('cli', { ...valid, commands: ['./cmd/tmt', './cmd/tmt-remote'] })).toThrow(
      'including ./cmd/tmt'
    );
    expect(() => parse('remote', valid)).toThrow(
      'only the CLI, Ops, Remote, Digest and standalone Herdr'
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
