import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import {
  mkdtempSync,
  readFileSync,
  rmSync,
  existsSync,
  mkdirSync,
  symlinkSync,
  chmodSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { runInPrivateWorld } from '../../scripts/private-world.mjs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { describe, expect, it } from 'vite-plus/test';
import {
  runWorkspacePhase,
  admitProducerReceipt,
  admitManifest,
  admitExecutionIdentity,
  planPartitionRecovery,
  createRecoveryReader,
  resultArtifactName,
  type ProducerReceipt,
  exampleExecutables,
  runtimeArchiveConfig,
  verifyRuntimeExecutables,
  consumerEnvironment,
  admitMachineIdentity,
  TOOLCHAIN,
  admitArchive,
  admitPartition,
  aggregatePartitions,
  partitionCases,
  NEXTEST_VERSION,
  type WorkspaceManifest,
  type PartitionResult,
  type TestCase,
  compareInventories,
  admitRemoteInventory,
  libtestCases,
  verifyExecution,
} from '../../scripts/workspace-nextest.mjs';

const cargo = () => [
  { executable: '/target/tests', tests: ['active', 'ignored'], ignored: ['ignored'] },
];
const nextest = () => ({
  'rust-suites': {
    suite: {
      'binary-path': '/target/tests',
      'binary-id': 'owner::suite',
      testcases: {
        active: { ignored: false, 'filter-match': { status: 'matches' } },
        ignored: { ignored: true, 'filter-match': { status: 'matches' } },
      },
    },
  },
});

describe('workspace nextest equivalence evidence', () => {
  it('reads libtest names, including panic decoration, and rejects duplicate identities', () => {
    expect(
      libtestCases('active: test\npanic - should panic: test\n2 tests, 0 benchmarks\n')
    ).toEqual(['active', 'panic']);
    expect(() => libtestCases('a: test\na: test\n')).toThrow('duplicate libtest case');
  });

  it('matches the independent binary, case and ignored inventories, including empty binaries', () => {
    const cases = compareInventories(cargo(), nextest());
    expect(cases).toEqual([
      { binary: 'owner::suite', name: 'active', ignored: false },
      { binary: 'owner::suite', name: 'ignored', ignored: true },
    ]);
    const empty = nextest();
    empty['rust-suites'].suite.testcases =
      {} as (typeof empty)['rust-suites']['suite']['testcases'];
    expect(
      compareInventories([{ executable: '/target/tests', tests: [], ignored: [] }], empty)
    ).toEqual([]);
  });

  it.each(['binary', 'case', 'ignored', 'filter', 'empty'] as const)(
    'refuses a %s mismatch',
    (kind) => {
      const input = nextest();
      if (kind === 'binary') input['rust-suites'].suite['binary-path'] = '/other';
      if (kind === 'case')
        delete (
          input['rust-suites'].suite.testcases as Partial<
            (typeof input)['rust-suites']['suite']['testcases']
          >
        ).active;
      if (kind === 'ignored') input['rust-suites'].suite.testcases.active.ignored = true;
      if (kind === 'filter')
        input['rust-suites'].suite.testcases.active['filter-match'].status = 'mismatch';
      if (kind === 'empty') input['rust-suites'] = {} as (typeof input)['rust-suites'];
      expect(() => compareInventories(cargo(), input)).toThrow();
    }
  );

  it('requires an active Remote target from the exact Cargo package', () => {
    const manifestPath = '/work/extensions/tmt-remote/Cargo.toml';
    const packageId = 'path+file:///work/extensions/tmt-remote#0.1.0-dev';
    const remote = {
      ...cargo()[0],
      manifestPath,
      packageId,
      targetName: 'sessions',
      targetKind: ['test'],
    };
    const suite = {
      ...nextest()['rust-suites'].suite,
      'package-name': 'tmt-remote',
      'package-id': packageId,
      'binary-name': 'sessions',
      kind: 'test',
    };
    const input = { 'rust-suites': { suite } };

    expect(compareInventories([remote], input)).toHaveLength(2);
    expect(() => admitRemoteInventory([remote], input, manifestPath)).not.toThrow();
    expect(() =>
      admitRemoteInventory(
        [{ ...remote, manifestPath: '/work/other/Cargo.toml' }],
        input,
        manifestPath
      )
    ).toThrow('expected exactly one Remote Cargo package');
    expect(() =>
      admitRemoteInventory([{ ...remote, ignored: remote.tests }], input, manifestPath)
    ).toThrow('no active Remote cases');
    expect(() =>
      admitRemoteInventory([{ ...remote, targetName: 'another' }], input, manifestPath)
    ).toThrow('Remote target name differs');
    suite['package-id'] = 'path+file:///foreign/tmt-remote#0.1.0-dev';
    expect(() => admitRemoteInventory([remote], input, manifestPath)).toThrow(
      'Remote package ID differs'
    );
  });

  it('admits the default nextest ignored reason only for independently ignored cases', () => {
    const input = nextest();
    input['rust-suites'].suite.testcases.ignored['filter-match'] = {
      status: 'mismatch',
      reason: 'ignored',
    } as { status: string };
    expect(compareInventories(cargo(), input)).toHaveLength(2);
    input['rust-suites'].suite.testcases.active['filter-match'] = {
      status: 'mismatch',
      reason: 'ignored',
    } as { status: string };
    expect(() => compareInventories(cargo(), input)).toThrow('filtered test');
    input['rust-suites'].suite.testcases.active['filter-match'] = { status: 'matches' };
    input['rust-suites'].suite.testcases.ignored['filter-match'] = {
      status: 'mismatch',
      reason: 'expression',
    } as { status: string };
    expect(() => compareInventories(cargo(), input)).toThrow('filtered test');
  });

  it('pins real PASS identities, not a green summary or a matching count', () => {
    const cases = compareInventories(cargo(), nextest());
    const pass = '        PASS [  0.123s] (1/1) owner::suite active\n';
    expect(verifyExecution(cases, pass)).toEqual({ passed: 1, ignored: 1, total: 2 });
    for (const output of [
      '',
      'Summary: 1 test passed',
      pass.replace('active', 'other'),
      pass + pass,
      pass.replace('PASS', 'FAIL'),
      pass + pass.replace('active', 'ignored'),
    ]) {
      expect(() => verifyExecution(cases, output)).toThrow();
    }
  });
});

// Terminal formats from nextest 0.9.148's status_line_all_variants snapshot.
// No nextest process or host fixture is needed to reproduce the classification.
describe('nextest terminal status evidence', () => {
  const cases = [{ binary: 'tmt-cli::external_host', name: 'fixture_case', ignored: false }];
  const record = (status: string) =>
    `        ${status} [   2.000s] (  1/1) tmt-cli::external_host fixture_case\n`;

  it('admits exactly the listed PASS identity with ANSI formatting', () => {
    expect(verifyExecution(cases, `\x1b[32m${record('PASS')}\x1b[0m`, '3/3')).toEqual({
      passed: 1,
      ignored: 0,
      total: 1,
    });
  });

  it.each([
    ['LEAK', 'executed, leaked handles'],
    ['LEAK-FAIL', 'executed, leaked handles'],
    ['FAIL + LEAK', 'executed, leaked handles'],
    ['FAIL', 'executed, non-PASS status'],
    ['XFAIL', 'executed, non-PASS status'],
    ['TIMEOUT', 'executed, non-PASS status'],
    ['TIMEOUT-PASS', 'executed, non-PASS status'],
  ])('rejects %s with the actual execution reason and identity', (status, reason) => {
    expect(() => verifyExecution(cases, record(status), '3/3')).toThrow(
      `partition 3/3:\n["tmt-cli::external_host","fixture_case"]: ${reason} (${status})`
    );
  });

  it('reports missing completion as unproven, including after a SLOW notice', () => {
    const log = 'SLOW [> 60.000s] (─────────) tmt-cli::external_host fixture_case\n';
    expect(() => verifyExecution(cases, log, '1/3')).toThrow(
      'partition 1/3:\n["tmt-cli::external_host","fixture_case"]: missing terminal record (execution unproven)'
    );
  });

  it('still rejects duplicate, foreign and ignored terminal identities', () => {
    expect(() => verifyExecution([...cases, ...cases], record('PASS'))).toThrow(
      'duplicate expected case identity'
    );
    expect(() => verifyExecution(cases, record('PASS') + record('PASS'))).toThrow(
      'repeated terminal record'
    );
    expect(() =>
      verifyExecution(cases, record('PASS').replace('fixture_case', 'foreign_case'))
    ).toThrow('unexpected terminal record');
    expect(() =>
      verifyExecution(
        [...cases, { binary: 'other', name: 'ignored', ignored: true }],
        record('PASS') + 'PASS [0.1s] (2/2) other ignored\n'
      )
    ).toThrow('unexpected terminal record');
  });

  it('keeps a failed test visible after a large nextest inventory without losing evidence', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'workspace-large-list-'));
    try {
      const module = new URL('../../scripts/workspace-nextest.mjs', import.meta.url).href;
      const script = `
        import { runWorkspacePhase } from ${JSON.stringify(module)};
        const directory = ${JSON.stringify(root)};
        const inventory = JSON.stringify({payload:'x'.repeat(1024 ** 2)});
        const list = await runWorkspacePhase(directory, 'downloaded-extract-list', 'cargo-nextest', ['nextest','list'], {
          spawn: () => ({status: 0, signal: null, stdout: inventory, stderr: 'Extracted 133 files\\n'}),
        });
        if (list !== inventory) throw new Error('inventory truncated');
        await runWorkspacePhase(directory, 'nextest-execution', 'cargo-nextest', ['nextest','run'], {
          spawn: () => ({status: 100, signal: null, stdout: '', stderr: ' FAIL [ 2.665s] ( 203/1634) suite stale_base\\n'}),
        });
      `;
      const result = spawnSync(process.execPath, ['--input-type=module', '-e', script], {
        encoding: 'utf8',
        timeout: 10_000,
        maxBuffer: 64 * 1024,
      });
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(1);
      const inventory = JSON.stringify({ payload: 'x'.repeat(1024 ** 2) });
      expect(result.stdout).toContain(
        `list bytes=${Buffer.byteLength(inventory)} log=downloaded-extract-list.log\n`
      );
      expect(result.stderr).toContain('Extracted 133 files');
      expect(result.stderr).toContain(
        'failed phase=nextest-execution exit=100 signal=none error=none FAIL suite stale_base'
      );
      expect(readFileSync(path.join(root, 'downloaded-extract-list.log'), 'utf8')).toBe(
        inventory + 'Extracted 133 files\n'
      );
      expect(readFileSync(path.join(root, 'nextest-execution.log'), 'utf8')).toBe(
        ' FAIL [ 2.665s] ( 203/1634) suite stale_base\n'
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('drains a successful phase before a subsequent verification failure exits', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'workspace-output-drain-'));
    try {
      const module = new URL('../../scripts/workspace-nextest.mjs', import.meta.url).href;
      const script = `
        import { runWorkspacePhase, verifyExecution } from ${JSON.stringify(module)};
        await runWorkspacePhase(${JSON.stringify(root)}, 'fixture', 'fixture', [], {
          spawn: () => ({ status: 0, signal: null,
            stdout: 'o'.repeat(512 * 1024) + 'STDOUT-TAIL\\n',
            stderr: 'e'.repeat(512 * 1024) + 'STDERR-TAIL\\n' }),
        });
        verifyExecution(${JSON.stringify(cases)}, '', '1/3');
      `;
      const result = spawnSync(process.execPath, ['--input-type=module', '-e', script], {
        encoding: 'utf8',
        timeout: 10_000,
        maxBuffer: 2 * 1024 ** 2,
      });
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(1);
      expect(result.stdout).toContain('o'.repeat(512 * 1024) + 'STDOUT-TAIL\n');
      expect(result.stderr).toContain('e'.repeat(512 * 1024) + 'STDERR-TAIL\n');
      expect(result.stderr).toContain('missing terminal record (execution unproven)');
      expect(readFileSync(path.join(root, 'fixture.log'), 'utf8')).toContain('STDERR-TAIL\n');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});

describe('compiled workspace partitions', () => {
  const cases = [
    { binary: 'suite', name: 'a', ignored: false },
    { binary: 'suite', name: 'b', ignored: false },
    { binary: 'suite', name: 'c', ignored: false },
    { binary: 'suite', name: 'd', ignored: false },
    { binary: 'suite', name: 'ignored', ignored: true },
  ];
  const identity = { source: 'a'.repeat(40), run: '123', attempt: '1' };
  const bytes = Buffer.from('compiled test closure');
  const manifest = (): WorkspaceManifest => ({
    schema: 2,
    producerIdentity: identity,
    partitions: 2,
    cases,
    runtimeFiles: [],
    archive: { bytes: bytes.length, sha256: createHash('sha256').update(bytes).digest('hex') },
  });
  const log = (tests: TestCase[]) =>
    tests.map((test) => `PASS [ 0.001s] (1/2) ${test.binary} ${test.name}`).join('\n');
  const results = (): PartitionResult[] =>
    [1, 2].map((index) => {
      const selected = partitionCases(cases, index, 2);
      return {
        schema: 2,
        producerIdentity: identity,
        executionIdentity: identity,
        manifestSha256: createHash('sha256')
          .update(JSON.stringify(manifest()) + '\n')
          .digest('hex'),
        archive: manifest().archive,
        index,
        partitions: 2,
        exit: 0,
        worldRemoved: true,
        cases: selected,
        log: log(selected),
      };
    });
  const inventory = (index: number) => ({
    'rust-suites': {
      suite: {
        'binary-path': '/target/test',
        'binary-id': 'suite',
        testcases: Object.fromEntries(
          cases.map((test) => [
            test.name,
            {
              ignored: test.ignored,
              'filter-match': test.ignored
                ? { status: 'mismatch', reason: 'ignored' }
                : partitionCases(cases, index, 2).some((selected) => selected.name === test.name)
                  ? { status: 'matches' }
                  : { status: 'mismatch', reason: 'partition' },
            },
          ])
        ),
      },
    },
  });
  const success = { producer: 'success', consumers: 'success' };

  it('uses a stable case slice and refuses invalid or duplicate independent identities', () => {
    expect(partitionCases([...cases].reverse(), 1, 2).map((test) => test.name)).toEqual(['d', 'b']);
    expect(partitionCases(cases, 2, 2).map((test) => test.name)).toEqual(['b', 'd']);
    expect(partitionCases(cases, 3, 3).map((test) => test.name)).toEqual(['c']);
    expect(partitionCases(cases, 4, 4).map((test) => test.name)).toEqual(['d']);
    for (const [index, total] of [
      [0, 2],
      [3, 2],
      [1, 0],
      [5, 4],
      [1, 5],
      [1, 2.5],
    ])
      expect(() => partitionCases(cases, index, total)).toThrow();
    expect(() => partitionCases([...cases, cases[0]], 1, 2)).toThrow('duplicate case');
    expect(() => partitionCases([], 1, 2)).toThrow('case bound');
    expect(() =>
      partitionCases(
        cases.filter((test) => test.ignored),
        1,
        2
      )
    ).toThrow('no active cases');
  });

  it('admits pinned-tool partition listings only when the exact selected identities match', () => {
    expect(admitPartition(cases, inventory(1), 1, 2)).toEqual(partitionCases(cases, 1, 2));
    expect(() => admitPartition(cases, inventory(2), 1, 2)).toThrow('slice assignment differs');
    const filtered = inventory(1);
    filtered['rust-suites'].suite.testcases.b['filter-match'] = {
      status: 'mismatch',
      reason: 'expression',
    };
    expect(() => admitPartition(cases, filtered, 1, 2)).toThrow('unexpected partition filter');
    const missing = inventory(1);
    delete missing['rust-suites'].suite.testcases.b;
    expect(() => admitPartition(cases, missing, 1, 2)).toThrow('omitted inventory case');
    const unknown = inventory(1);
    unknown['rust-suites'].suite.testcases.other = unknown['rust-suites'].suite.testcases.a;
    expect(() => admitPartition(cases, unknown, 1, 2)).toThrow('unknown case');
    const ignored = inventory(1);
    ignored['rust-suites'].suite.testcases.ignored.ignored = false;
    expect(() => admitPartition(cases, ignored, 1, 2)).toThrow('ignored set differs');
  });

  it('binds source/run/attempt/toolchain/platform and exact archive bytes before decoding', () => {
    expect(admitArchive(manifest(), bytes, identity)).toEqual(manifest());
    expect(() => admitArchive({ ...manifest(), schema: 1 }, bytes, identity)).toThrow('schema');
    for (const field of ['source', 'run', 'attempt', 'toolchain', 'platform'])
      expect(() => admitArchive(manifest(), bytes, { ...identity, [field]: 'other' })).toThrow(
        'identity differs'
      );
    expect(() =>
      admitArchive(manifest(), Buffer.concat([bytes, Buffer.from('!')]), identity)
    ).toThrow('size differs');
    expect(() => admitArchive(manifest(), Buffer.alloc(bytes.length), identity)).toThrow(
      'hash differs'
    );
  });

  it('proves every active independent case exactly once and retains the ignored obligation', () => {
    expect(aggregatePartitions(manifest(), results(), success)).toEqual({
      passed: 4,
      ignored: 1,
      total: 5,
    });
  });

  it.each(['producer', 'consumers'] as const)('refuses any non-success %s worker', (worker) => {
    for (const state of ['failure', 'cancelled', 'skipped', '', 'unknown'])
      expect(() =>
        aggregatePartitions(manifest(), results(), { ...success, [worker]: state })
      ).toThrow('worker failed or skipped');
  });

  it.each([
    'missing',
    'extra',
    'duplicate',
    'failed',
    'retained',
    'foreign',
    'archive',
    'schema',
    'partition',
    'case',
    'pass',
    'repeat',
  ])('refuses %s result evidence without replacing identity proof with counts', (kind) => {
    const input = results();
    if (kind === 'missing') input.pop();
    if (kind === 'extra') input.push(input[0]);
    if (kind === 'duplicate') input[1] = input[0];
    if (kind === 'failed') input[0].exit = 1;
    if (kind === 'retained') input[0].worldRemoved = false;
    if (kind === 'foreign') input[0].producerIdentity = { ...identity, attempt: '2' };
    if (kind === 'archive') input[0].archive = { ...manifest().archive, sha256: 'b'.repeat(64) };
    if (kind === 'schema') input[0].schema = 1;
    if (kind === 'partition') input[0].partitions = 3;
    if (kind === 'case') input[0].cases = partitionCases(cases, 2, 2);
    if (kind === 'pass') input[0].log = input[0].log.replace(' a', ' z');
    if (kind === 'repeat') input[0].log += '\n' + input[0].log;
    expect(() => aggregatePartitions(manifest(), input, success)).toThrow();
  });
});

it('captures timing and the original failure in a real bounded child phase', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'workspace-phase-'));
  try {
    const script = fileURLToPath(new URL('../../scripts/workspace-nextest.mjs', import.meta.url));
    const run = (code: string) =>
      spawnSync(
        process.execPath,
        [script, 'phase', root, 'fixture', process.execPath, '-e', code],
        { encoding: 'utf8' }
      );
    expect(run('console.log("complete")').status).toBe(0);
    const red = run('console.error("original phase failure"); process.exit(7)');
    expect(red.status).not.toBe(0);
    expect(readFileSync(path.join(root, 'fixture.log'), 'utf8')).toContain(
      'original phase failure'
    );
    const phases = JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'));
    expect(phases.map((phase: { exit: number }) => phase.exit)).toEqual([0, 7]);
    expect(phases.every((phase: { worldRemoved: boolean }) => phase.worldRemoved)).toBe(true);
    for (const phase of phases) expect(existsSync(phase.world)).toBe(false);
    expect(phases.every((phase: { seconds: number }) => phase.seconds >= 0)).toBe(true);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

it.each([0, 7])('forwards complete large phase output to parent pipes with exit %s', (exit) => {
  const root = mkdtempSync(path.join(tmpdir(), 'workspace-phase-output-'));
  try {
    const stdoutTail =
      '\nFAIL [ 0.001s] suite broken\npanic: stdout failure detail\nSummary: 1 failed\nstdout tail\n';
    const stderrTail =
      '\nFAIL [ 0.001s] suite broken\npanic: stderr failure detail\nSummary: 1 failed\nstderr tail\n';
    const stdout = 'stdout begin\n' + 'o'.repeat(256 * 1024) + stdoutTail;
    const stderr = 'stderr begin\n' + 'e'.repeat(256 * 1024) + stderrTail;
    const code = `const { writeFileSync } = require('node:fs');
writeFileSync(1, 'stdout begin\\n' + 'o'.repeat(256 * 1024) + ${JSON.stringify(stdoutTail)});
writeFileSync(2, 'stderr begin\\n' + 'e'.repeat(256 * 1024) + ${JSON.stringify(stderrTail)});
process.exitCode = ${exit};`;
    const result = spawnSync(
      process.execPath,
      [
        fileURLToPath(new URL('../../scripts/workspace-nextest.mjs', import.meta.url)),
        'phase',
        root,
        'fixture',
        process.execPath,
        '-e',
        code,
      ],
      { encoding: 'utf8', maxBuffer: 2 * 1024 * 1024, timeout: 10_000 }
    );
    expect(result.error).toBeUndefined();
    expect(result.signal).toBeNull();
    expect(result.status).toBe(exit === 0 ? 0 : 1);
    expect(result.stdout.startsWith(stdout)).toBe(true);
    expect(result.stderr.startsWith(stderr)).toBe(true);
    expect(readFileSync(path.join(root, 'fixture.log'), 'utf8').startsWith(stdout + stderr)).toBe(
      true
    );
    const phases = JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'));
    expect(phases).toHaveLength(1);
    expect(phases[0].exit).toBe(exit);
    expect(phases[0].worldRemoved).toBe(true);
    expect(existsSync(phases[0].world)).toBe(false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

it('keeps the workflow compile-once, VM-isolated and fail-closed under its original caller gate', () => {
  const read = (file: string) => readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
  const ci = read('.github/workflows/ci.yml');
  const caller = ci.split('\n  native-workspace-tests:\n')[1].split('\n  native-process-tests:')[0];
  expect(caller).toContain('name: Native Rust workspace tests');
  expect(caller).toContain('needs: changes');
  expect(caller).toContain('uses: ./.github/workflows/workspace-partitions.yml');
  expect(caller).toContain(
    "partitions: ${{ needs.changes.outputs.native_scope == 'full' && 4 || 3 }}"
  );
  expect(caller).toContain('save-cache: ${{ github.ref');
  const workflow = read('.github/workflows/workspace-partitions.yml');
  const producer = workflow.split('\n  producer:\n')[1].split('\n  consumers:')[0];
  const consumers = workflow.split('\n  consumers:\n')[1].split('\n  aggregate:')[0];
  const aggregate = workflow.split('\n  aggregate:\n')[1];
  expect(workflow).not.toMatch(
    /pull_request:|workflow_dispatch:|schedule:|self-hosted|secrets:|write/
  );
  expect(workflow.match(/runs-on: ubuntu-latest/g)).toHaveLength(3);
  expect(workflow).toContain('contents: read');
  expect(producer).toContain('remote-check cargo check --locked -p tmt-remote --tests');
  expect(producer).not.toContain('remote-list');
  expect(producer).toContain('workspace-nextest.mjs inventory');
  expect(producer).toContain(
    'cargo test --locked --workspace --exclude tmt-adapters --exclude tmt-cli --exclude tmt-command-output --exclude tmt-core --exclude tmt-sys --doc'
  );
  expect(producer).toContain(
    'cargo build --locked --workspace --exclude tmt-adapters --exclude tmt-cli --exclude tmt-command-output --exclude tmt-core --exclude tmt-sys'
  );
  // The retired CLI crates leave the run, but the whole-workspace architecture test stays.
  expect(producer).toContain('cargo test --locked -p tmt-cli --test architecture');
  expect(consumers).toContain('needs: producer');
  expect(consumers).toContain('fail-fast: false');
  expect(consumers).toContain('fromJSON(needs.producer.outputs.matrix');
  expect(consumers).toContain('workspace-nextest.mjs consume');
  expect(consumers).not.toMatch(/rust-cache|cargo (build|test|nextest)/);
  expect(consumers).toContain(
    'sh scripts/install-ci-rust.sh 1.97.0 --profile minimal --component rustfmt,clippy'
  );
  expect(aggregate).toContain('needs: [producer, consumers]');
  expect(aggregate).toContain('if: always()');
  expect(aggregate).toContain('test "$PRODUCER_RESULT" = success');
  expect(aggregate).toContain('test "$CONSUMERS_RESULT" = success');
  expect(aggregate).toContain('workspace-nextest.mjs aggregate');
  expect(aggregate).toContain('EXPECTED_PARTITIONS: ${{ inputs.partitions }}');
  const setup = read('.github/actions/setup-nextest/action.yml');
  expect(setup).toContain(`cargo-nextest-${NEXTEST_VERSION}`);
  expect(setup).toContain('223ba936714cc861a9cdedad5a8eb664dfdd69d6fbdf6cea6aa8184f523290dc');
  // The pinned-archive action owns the download, the cache and the digest check (pinned-archive.test.ts).
  expect(setup).toContain('uses: ./.github/actions/fetch-pinned-archive');
  expect(setup).not.toContain('curl');
});

it('admits four workers only for full scope through the real workflow command', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
    'utf8'
  );
  const command = workflow.match(/^          (node -e .*?) >> "\$GITHUB_OUTPUT"$/m)?.[1];
  expect(command).toBeDefined();
  for (const [scope, count, expected] of [
    ['full', '2', 'matrix=[1,2]'],
    ['full', '3', 'matrix=[1,2,3]'],
    ['full', '4', 'matrix=[1,2,3,4]'],
    ['ops', '3', 'matrix=[1,2,3]'],
    ['ops', '4', ''],
    ['full', '5', ''],
    ['unknown', '4', ''],
  ]) {
    const result = spawnSync('/bin/sh', ['-c', command!], {
      encoding: 'utf8',
      env: { ...process.env, SCOPE: scope, K: count },
      timeout: 5000,
    });
    expect(result.status, `${scope}/${count}`).toBe(expected ? 0 : 1);
    expect(result.stdout.trim()).toBe(expected);
  }
});

it('keeps recovery and bounded failure evidence token-free and gives only the collector the read token', () => {
  const read = (file: string) => readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
  const workflow = read('.github/workflows/workspace-partitions.yml');
  const producer = workflow.split('\n  producer:\n')[1].split('\n  consumers:')[0];
  const consumers = workflow.split('\n  consumers:\n')[1].split('\n  aggregate:')[0];
  const aggregate = workflow.split('\n  aggregate:\n')[1];
  expect(producer.match(/\n      - /g)).toHaveLength(16);
  expect(consumers.match(/\n      - /g)).toHaveLength(8);
  expect(aggregate.match(/\n      - /g)).toHaveLength(7);
  expect(workflow.match(/actions: read/g)).toHaveLength(1);
  expect(workflow.split('\njobs:')[0]).toContain('permissions:\n  contents: read');
  expect(producer + consumers).not.toContain('GH_TOKEN');
  expect(producer + consumers).not.toContain('permissions:');
  expect(aggregate).toContain('permissions:\n      contents: read\n      actions: read');
  const caller = read('.github/workflows/ci.yml')
    .split('\n  native-workspace-tests:\n')[1]
    .split('\n  native-process-tests:')[0];
  expect(caller).toContain('permissions:\n      contents: read\n      actions: read');
  expect(aggregate.indexOf('actions/setup-node')).toBeLessThan(aggregate.indexOf('id: selection'));
  expect(
    aggregate.match(
      /if: inputs.scope == 'full' && needs\.producer\.result == 'success' && needs\.consumers\.result == 'success'/g
    )
  ).toHaveLength(2);
  expect(aggregate).toMatch(
    /if \[ "\$SCOPE" = full \]; then\n            cd rust\n            node .*workspace-nextest\.mjs plan/
  );
  expect(aggregate).toContain(
    'WORKFLOW_HEAD_SHA: ${{ github.event.pull_request.head.sha || github.sha }}'
  );
  const resultsDownload = aggregate
    .split('      - name: Download exact partition results\n')[1]
    .split('\n      - name:')[0];
  expect(resultsDownload).toContain('artifact-ids: ${{ steps.selection.outputs.artifact-ids }}');
  expect(resultsDownload).toContain(
    'pattern: workspace-result-*-${{ github.run_id }}-${{ fromJSON(needs.producer.outputs.receipt).proof.producerIdentity.attempt }}-${{ github.run_attempt }}'
  );
  expect(aggregate).toContain('merge-multiple: false');
  expect(aggregate).toContain('/workspace-proof/selection.json');
  expect(consumers).toContain('PRODUCER_RECEIPT: ${{ needs.producer.outputs.receipt }}');
  expect(consumers).toContain('PRODUCER_RESULT: ${{ needs.producer.result }}');
  expect(consumers).toContain(
    'workspace-result-${{ matrix.partition }}-${{ github.run_id }}-${{ fromJSON(needs.producer.outputs.receipt).proof.producerIdentity.attempt }}-${{ github.run_attempt }}'
  );
  const downloads = workflow
    .split(/\n      - /)
    .filter((step) => step.includes('uses: ./.github/actions/download-artifact-retry'));
  expect(downloads).toHaveLength(4);
  const retry = readFileSync(
    new URL('../../../.github/actions/download-artifact-retry/action.yml', import.meta.url),
    'utf8'
  );
  for (const attempt of retry.split(/\n    - /).filter((step) => step.includes('uses:'))) {
    expect(attempt).toContain('uses: actions/download-artifact@v8');
    expect(attempt).toContain('digest-mismatch: error');
  }
  for (const step of downloads.filter(
    (step) => !step.includes('Download exact partition results')
  )) {
    expect(step).toContain('artifact-ids: ${{ fromJSON(needs.producer.outputs.receipt).');
    expect(step).toContain('merge-multiple: true');
  }
  const uploads = workflow
    .split(/\n      - /)
    .filter((step) => step.includes('uses: actions/upload-artifact'));
  expect(uploads).toHaveLength(4);
  for (const step of uploads) {
    expect(step).toContain('uses: actions/upload-artifact@v4');
    expect(step).not.toMatch(/artifact-ids:|merge-multiple:|digest-mismatch:/);
  }
});

it('renders a producer receipt from the proof and original upload outputs only on whole-job success', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
    'utf8'
  );
  const output = workflow.split('      receipt: >-\n')[1].split('    steps:')[0];
  expect(output).toContain(
    "job.status == 'success' && steps.closure.outcome == 'success' && steps.inventory.outcome == 'success'"
  );
  expect(output).toContain(
    'steps.archive.outputs.proof, steps.closure.outputs.artifact-id, steps.closure.outputs.artifact-digest'
  );
  expect(output).toContain(
    'steps.inventory.outputs.artifact-id, steps.inventory.outputs.artifact-digest'
  );
  const format = /format\('([^']+)'/.exec(output)![1];
  const proof = { schema: 1, producerIdentity: { attempt: '1' } };
  const inputs = [JSON.stringify(proof), '101', 'a'.repeat(64), '102', 'b'.repeat(64)];
  // Interpret GitHub format's escaped braces/placeholders, then admit the actual JSON shape.
  const rendered = format.replace(/\{\{|\}\}|\{(\d+)\}/g, (match, index) =>
    match === '{{' ? '{' : match === '}}' ? '}' : inputs[Number(index)]
  );
  expect(JSON.parse(rendered)).toEqual({
    proof,
    closure: { id: '101', digest: 'a'.repeat(64) },
    inventory: { id: '102', digest: 'b'.repeat(64) },
  });
});

it('keeps Ops on common setup plus Go and architecture while full scope owns the partition path', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/workspace-partitions.yml', import.meta.url),
    'utf8'
  );
  const producer = workflow.split('\n  producer:\n')[1].split('\n  consumers:')[0];
  const steps = producer.split('\n      - ').slice(1);
  const common = [
    'name: Check out repository',
    'uses: actions/setup-node@v4',
    'name: Record the pinned Node version',
    'name: Admit scope and partition count',
    'name: Install pinned Rust toolchains',
    'name: Cache Rust dependencies',
  ];
  const full = [
    'Install pinned nextest',
    'Test and build workspace',
    'Archive the verified compilation inventory',
    'Build workspace development binaries',
    'Test the workspace architecture',
    'Upload compiled closure',
  ];
  const guards = new Map<string, string | undefined>([
    ...common.map((name) => [name, undefined] as const),
    ...full.map((name) => [`name: ${name}`, "inputs.scope == 'full'"] as const),
    [
      'name: Test workspace documentation separately',
      "always() && inputs.scope == 'full' && steps.toolchain.outcome == 'success'",
    ],
    [
      'name: Preserve independent inventory and phase evidence',
      "always() && inputs.scope == 'full'",
    ],
    ['name: Set up Go for Ops', "inputs.scope == 'ops'"],
    ['name: Test Ops and architecture', "inputs.scope == 'ops'"],
  ]);
  expect(steps).toHaveLength(guards.size);
  for (const step of steps) {
    const name = step.split('\n')[0];
    expect(guards.has(name), name).toBe(true);
    expect(step.match(/^        if: (.+)$/m)?.[1], name).toBe(guards.get(name));
    if (name === 'name: Test Ops and architecture') {
      expect(step).toContain(
        'go test -tags nativecompat -count=1 ./internal/archtest ./internal/ops/... ./internal/tui/... ./internal/tuicomponents/...'
      );
      expect(step).toContain('cargo test --locked -p tmt-cli --test architecture');
    }
  }
  const consumers = workflow.split('\n  consumers:\n')[1].split('\n  aggregate:')[0];
  expect(consumers).toContain("    if: inputs.scope == 'full'\n");
  const aggregate = workflow.split('\n  aggregate:\n')[1];
  expect(aggregate).toContain('if: always()');
  expect(aggregate).toContain('test "$PRODUCER_RESULT" = success');
  expect(aggregate).toContain('if [ "$SCOPE" = full ]; then test "$CONSUMERS_RESULT" = success');
  expect(aggregate).toContain('elif [ "$SCOPE" = ops ]; then test "$CONSUMERS_RESULT" = skipped');
});

it('admits observed compiler versions while collectors validate only their own run context', () => {
  const context = { source: 'a'.repeat(40), run: '123', attempt: '1', toolchain: TOOLCHAIN };
  const machine = {
    ...context,
    cargo: '/owned/toolchain/bin/cargo',
    cargoVersion: `cargo ${TOOLCHAIN} (fixture)`,
    rustcVersion: `rustc ${TOOLCHAIN} (fixture)`,
  };
  expect(admitMachineIdentity(machine, context)).toEqual(machine);
  for (const field of ['cargoVersion', 'rustcVersion'])
    expect(() => admitMachineIdentity({ ...machine, [field]: 'older compiler' }, context)).toThrow(
      'version differs'
    );
  expect(() => admitMachineIdentity({ ...machine, cargo: 'cargo' }, context)).toThrow('absolute');
  expect(() => admitMachineIdentity(machine, { ...context, attempt: '2' })).toThrow(
    'run identity differs'
  );
  expect(() => admitMachineIdentity({ ...machine, toolchain: 'other' }, context)).toThrow(
    'run identity differs'
  );
});

it('gives the isolated consumer a real Cargo executable without changing its parent environment', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'consumer-cargo-'));
  try {
    const cargo = path.join(root, 'cargo');
    writeExecutable(cargo, '#!/bin/sh\nprintf "%s\\n" "cargo fixture version"\n', 0o755);
    const base = { ...process.env, CARGO: '/missing/parent/cargo' };
    const env = consumerEnvironment(cargo, base);
    expect(base.CARGO).toBe('/missing/parent/cargo');
    expect(env.CARGO).toBe(cargo);
    let stdout = '';
    const result = runInPrivateWorld({
      argv: [
        process.execPath,
        '-e',
        `
        const assert = require('node:assert/strict');
        const {spawnSync} = require('node:child_process');
        const compiledCargo = process.argv[1];
        assert.equal(process.env.CARGO, compiledCargo, 'runtime Cargo missing');
        const versions = [compiledCargo, process.env.CARGO].map(cargo => {
          const child = spawnSync(cargo, ['--version'], {encoding:'utf8'});
          assert.equal(child.status, 0);
          return child.stdout.trim();
        });
        console.log(JSON.stringify({cargo:process.env.CARGO, versions}));
      `,
        cargo,
      ],
      base: env,
      spawn: (program, args, options) => {
        const child = spawnSync(program, args, {
          ...options,
          stdio: 'pipe',
          encoding: 'utf8',
          timeout: 10_000,
        });
        stdout = child.stdout;
        return child;
      },
      log: () => {},
    });
    expect(result.status).toBe(0);
    expect(JSON.parse(stdout)).toEqual({
      cargo,
      versions: ['cargo fixture version', 'cargo fixture version'],
    });
    expect(existsSync(result.world.root)).toBe(false);
    expect(() => consumerEnvironment('cargo', base)).toThrow('absolute');
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

// Contiguous six-active-case excerpt from producer artifact 12084071416, run 38987924215.
// Original active offset 1930 is even. Pinned nextest orders bin/tmt before tmt-cli-style;
// raw string sorting reverses those suites and changes every selected identity here.
it('preserves the real nextest 0.9.148 slice order across binary-id punctuation', () => {
  const listing = {
    'rust-suites': {
      'tmt-cli::bin/tmt': {
        'binary-id': 'tmt-cli::bin/tmt',
        'binary-path': '/home/runner/work/tmt/tmt/rust/target/debug/deps/tmt-b07081d2529c7f72',
        testcases: {
          'workspace_restore_command::tests::recorded_board_arguments_remain_literal_and_use_this_executable':
            {
              kind: 'test',
              ignored: false,
              'filter-match': {
                status: 'matches',
              },
            },
          'workspace_restore_command::tests::revival_uses_ordinary_resume_without_replaying_snapshot_coordinates_or_retry':
            {
              kind: 'test',
              ignored: false,
              'filter-match': {
                status: 'mismatch',
                reason: 'partition',
              },
            },
          'workspace_restore_command::tests::stale_missing_renamed_and_replaced_identities_never_get_a_launch_command':
            {
              kind: 'test',
              ignored: false,
              'filter-match': {
                status: 'matches',
              },
            },
        },
      },
      'tmt-cli-style': {
        'binary-id': 'tmt-cli-style',
        'binary-path':
          '/home/runner/work/tmt/tmt/rust/target/debug/deps/tmt_cli_style-cc027419151f5401',
        testcases: {
          'audit::hidden_tests::a_child_of_a_hidden_command_is_hidden_too': {
            kind: 'test',
            ignored: false,
            'filter-match': {
              status: 'mismatch',
              reason: 'partition',
            },
          },
          'audit::hidden_tests::a_double_underscore_command_must_be_hidden': {
            kind: 'test',
            ignored: false,
            'filter-match': {
              status: 'matches',
            },
          },
          'audit::hidden_tests::a_grammar_whose_hidden_commands_are_all_listed_is_clean': {
            kind: 'test',
            ignored: false,
            'filter-match': {
              status: 'mismatch',
              reason: 'partition',
            },
          },
        },
      },
    },
  };
  const cargo = [
    {
      executable: '/home/runner/work/tmt/tmt/rust/target/debug/deps/tmt-b07081d2529c7f72',
      tests: [
        'workspace_restore_command::tests::recorded_board_arguments_remain_literal_and_use_this_executable',
        'workspace_restore_command::tests::revival_uses_ordinary_resume_without_replaying_snapshot_coordinates_or_retry',
        'workspace_restore_command::tests::stale_missing_renamed_and_replaced_identities_never_get_a_launch_command',
      ],
      ignored: [],
    },
    {
      executable: '/home/runner/work/tmt/tmt/rust/target/debug/deps/tmt_cli_style-cc027419151f5401',
      tests: [
        'audit::hidden_tests::a_child_of_a_hidden_command_is_hidden_too',
        'audit::hidden_tests::a_double_underscore_command_must_be_hidden',
        'audit::hidden_tests::a_grammar_whose_hidden_commands_are_all_listed_is_clean',
      ],
      ignored: [],
    },
  ];
  const full = structuredClone(listing);
  for (const suite of Object.values(full['rust-suites']))
    for (const test of Object.values(suite.testcases)) test['filter-match'] = { status: 'matches' };
  const cases = compareInventories(cargo, full);
  const selected = admitPartition(cases, listing, 1, 2);
  expect(selected.map((test) => [test.binary, test.name])).toEqual([
    [
      'tmt-cli::bin/tmt',
      'workspace_restore_command::tests::recorded_board_arguments_remain_literal_and_use_this_executable',
    ],
    [
      'tmt-cli::bin/tmt',
      'workspace_restore_command::tests::stale_missing_renamed_and_replaced_identities_never_get_a_launch_command',
    ],
    ['tmt-cli-style', 'audit::hidden_tests::a_double_underscore_command_must_be_hidden'],
  ]);
  expect(partitionCases(cases, 2, 2)).toEqual(cases.filter((_, i) => i % 2 === 1));
  const sorted = [...cases].sort((a, b) =>
    a.binary < b.binary
      ? -1
      : a.binary > b.binary
        ? 1
        : a.name < b.name
          ? -1
          : a.name > b.name
            ? 1
            : 0
  );
  expect(() => admitPartition(sorted, listing, 1, 2)).toThrow('slice assignment differs');
});

it('archives a test-enabled example standalone once and excludes its test-profile harness', () => {
  const target = '/fixture/target';
  const normal = {
    reason: 'compiler-artifact',
    profile: { test: false },
    target: { name: 'provider-script-fixture', kind: ['example'], test: true },
    executable: `${target}/debug/examples/provider-script-fixture`,
  };
  const harness = {
    ...normal,
    profile: { test: true },
    executable: `${target}/debug/examples/provider_script_fixture-test-harness`,
  };
  // The normal record can occur in both cargo test --no-run and cargo build --examples.
  const files = exampleExecutables([harness, normal, { ...normal }], target);
  expect(files).toEqual(['debug/examples/provider-script-fixture']);
  const config = runtimeArchiveConfig(files);
  expect(config.match(/path = "debug\/examples\/provider-script-fixture"/g)).toHaveLength(1);
  expect(config).not.toContain('test-harness');
});

// Cargo JSON from producer 117283454313: fixture_worker is an example, not a nextest bin-exe.
it('carries Cargo-built example workers and refuses missing, foreign or non-executable runtime inputs', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'archive-runtime-'));
  try {
    const target = path.join(root, 'target');
    expect(() => verifyRuntimeExecutables([], target)).not.toThrow();
    const file = path.join(target, 'debug/examples/fixture_worker');
    mkdirSync(path.dirname(file), { recursive: true });
    writeExecutable(file, '#!/bin/sh\nexit 0\n', 0o755);
    const example = {
      reason: 'compiler-artifact',
      profile: { test: false },
      target: { kind: ['example'] },
      executable: file,
    };
    const files = exampleExecutables(
      [example, { ...example, profile: { test: true } }, { ...example, target: { kind: ['bin'] } }],
      target
    );
    expect(files).toEqual(['debug/examples/fixture_worker']);
    expect(runtimeArchiveConfig(files)).toContain(
      '{ path = "debug/examples/fixture_worker", relative-to = "target", on-missing = "error" }'
    );
    expect(() => verifyRuntimeExecutables(files, target)).not.toThrow();
    chmodSync(file, 0o644);
    expect(() => verifyRuntimeExecutables(files, target)).toThrow('runtime executable');
    rmSync(file);
    expect(() => verifyRuntimeExecutables(files, target)).toThrow();
    const outside = path.join(root, 'outside');
    writeExecutable(outside, '#!/bin/sh\nexit 0\n', 0o755);
    symlinkSync(outside, file);
    expect(() => verifyRuntimeExecutables(files, target)).toThrow('runtime executable');
    for (const bad of [
      '../outside',
      '/absolute',
      'debug/../outside',
      'debug/./worker',
      'debug/worker\n',
    ])
      expect(() => runtimeArchiveConfig([bad])).toThrow('runtime executable escape');
    expect(() => exampleExecutables([{ ...example, executable: outside }], target)).toThrow(
      'escape'
    );
    expect(() => runtimeArchiveConfig([...files, ...files])).toThrow('duplicate');
    const source = readFileSync(
      new URL('../../scripts/workspace-nextest.mjs', import.meta.url),
      'utf8'
    );
    expect(source).toContain('writeFileSync(config, runtimeArchiveConfig(runtimeFiles))');
    expect(source).toContain("'--config-file',\n    config,\n    'archive'");
    expect(source).toContain(
      "verifyRuntimeExecutables(manifest.runtimeFiles, path.resolve('target'))"
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

describe('successful producer generations and explicit recovery executions', () => {
  const source = 'a'.repeat(40);
  const workflowHead = 'b'.repeat(40); // PR REST head differs from the checked-out merge commit.
  const context = (attempt: string) => ({
    source,
    run: '123',
    attempt,
    toolchain: TOOLCHAIN,
    nextest: NEXTEST_VERSION,
    platform: 'linux-x64',
    debug: '0',
    incremental: '0',
    workspace: '/work/tmt/rust',
  });
  const machine = (attempt = '1') => ({
    ...context(attempt),
    cargo: '/toolchain/bin/cargo',
    cargoVersion: `cargo ${TOOLCHAIN} (fixture)`,
    rustcVersion: `rustc ${TOOLCHAIN} (fixture)`,
  });
  const hash = (bytes: string | Uint8Array) => createHash('sha256').update(bytes).digest('hex');
  const base = Date.parse('2026-10-17T19:05:59Z');
  const date = (offset: number) => new Date(base + offset * 1000).toISOString();
  const success = { producer: 'success', consumers: 'success' };
  const fixture = (k = 3, rerun = 2) => {
    const cases = Array.from({ length: 6 }, (_, i) => ({
      binary: 'suite',
      name: `case${i}`,
      ignored: false,
    }));
    cases.push({ binary: 'suite', name: 'ignored', ignored: true });
    const bytes = Buffer.from('same compiled archive bytes');
    const manifest: WorkspaceManifest = {
      schema: 2,
      producerIdentity: machine(),
      partitions: k,
      cases,
      runtimeFiles: [],
      archive: { bytes: bytes.length, sha256: hash(bytes) },
    };
    const raw = Buffer.from(JSON.stringify(manifest) + '\n');
    const receipt: ProducerReceipt = {
      proof: {
        schema: 1,
        producerIdentity: machine(),
        partitions: k,
        manifestSha256: hash(raw),
        archive: manifest.archive,
      },
      closure: { id: '21', digest: 'c'.repeat(64) },
      inventory: { id: '22', digest: 'd'.repeat(64) },
    };
    const job = (index: number, attempt: number, start: number, id: number) => ({
      id,
      run_id: 123,
      run_attempt: attempt,
      head_sha: workflowHead,
      name:
        'Native Rust workspace tests / ' +
        (index === 0 ? 'Compile workspace test closure' : `Execute partition ${index}`),
      status: 'completed',
      conclusion: 'success',
      started_at: date(start),
      completed_at: date(start + 30),
      steps: [
        {
          name:
            index === 0
              ? 'Preserve independent inventory and phase evidence'
              : 'Preserve partition identity and phase evidence',
          number: 8,
          status: 'completed',
          conclusion: 'success',
          started_at: date(start + 20),
          completed_at: date(start + 25),
        },
      ],
    });
    const first = [
      job(0, 1, 10, 100),
      ...Array.from({ length: k }, (_, i) => job(i + 1, 1, 100 + i, 101 + i)),
    ];
    first[rerun].conclusion = 'failure';
    const second = first.map((j, i) =>
      i === rerun
        ? job(rerun, 2, 3620, 200 + rerun)
        : { ...structuredClone(j), id: j.id + 100, run_attempt: 2 }
    );
    const jobs = new Map([
      [1, first],
      [2, second],
    ]);
    const artifact = (
      id: number,
      name: string,
      selected: ReturnType<typeof job>,
      digest: string
    ) => ({
      id,
      name,
      expired: false,
      size_in_bytes: 500,
      digest: `sha256:${digest}`,
      created_at: selected.steps[0].completed_at,
      workflow_run: { id: 123, head_sha: workflowHead },
    });
    const metadata = new Map<string, unknown>();
    metadata.set(
      'actions/artifacts/21',
      artifact(21, 'workspace-closure-123-1', first[0], receipt.closure.digest)
    );
    metadata.set(
      'actions/artifacts/22',
      artifact(22, 'workspace-producer-123-1', first[0], receipt.inventory.digest)
    );
    for (let i = 1; i <= k; i++) {
      const e = i === rerun ? '2' : '1';
      const name = resultArtifactName(i, machine(), e);
      metadata.set(`actions/runs/123/artifacts?name=${name}&per_page=2`, {
        total_count: 1,
        artifacts: [artifact(30 + i, name, i === rerun ? second[i] : first[i], 'e'.repeat(64))],
      });
    }
    const calls: string[] = [];
    const read = (resource: string): unknown => {
      calls.push(resource);
      const match = /^actions\/runs\/123\/attempts\/(\d+)(?:\/jobs\?per_page=100&page=(\d))?$/.exec(
        resource
      );
      if (match) {
        const e = Number(match[1]);
        if (!match[2])
          return {
            id: 123,
            run_attempt: e,
            head_sha: workflowHead,
            run_started_at: date((e - 1) * 3600),
          };
        const rows = jobs.get(e) ?? [];
        return structuredClone({
          total_count: rows.length,
          jobs: rows.slice((Number(match[2]) - 1) * 100, Number(match[2]) * 100),
        });
      }
      const row = metadata.get(resource);
      if (!row) throw Error(`Unexpected request: ${resource}`);
      return structuredClone(row);
    };
    const plan = () => planPartitionRecovery(receipt, context('2'), success, read, workflowHead);
    const results = () =>
      plan().partitions.map((row) => {
        const selected = partitionCases(cases, row.index, k);
        return {
          schema: 2,
          producerIdentity: machine(),
          executionIdentity: machine(row.attempt),
          manifestSha256: hash(raw),
          archive: manifest.archive,
          index: row.index,
          partitions: k,
          exit: 0,
          worldRemoved: true,
          cases: selected,
          log: selected.map((t) => `PASS [ 0.001s] (1/3) ${t.binary} ${t.name}`).join('\n'),
        };
      });
    return { manifest, raw, bytes, receipt, jobs, metadata, calls, read, plan, results, job };
  };

  it('makes no REST read on a single attempt and preserves the exact union summary bytes', () => {
    const f = fixture();
    const plan = planPartitionRecovery(f.receipt, context('1'), success, () => {
      throw Error('REST forbidden');
    });
    expect(plan.partitions.map((p) => p.attempt)).toEqual(['1', '1', '1']);
    const results = f.results().map((r) => ({ ...r, executionIdentity: machine() }));
    expect(JSON.stringify(aggregatePartitions(f.manifest, results, success, plan)) + '\n').toBe(
      '{"passed":6,"ignored":1,"total":7}\n'
    );
    expect(admitManifest(f.receipt, f.raw)).toEqual(f.manifest);
    expect(admitArchive(f.manifest, f.bytes, machine())).toEqual(f.manifest);
  });

  it('admits mixed E1/E2 results only from one successful producer generation', () => {
    const f = fixture();
    const plan = f.plan();
    expect(plan.partitions.map((r) => [r.index, r.attempt, r.jobId, r.artifact?.id])).toEqual([
      [1, '1', 101, '31'],
      [2, '2', 202, '32'],
      [3, '1', 103, '33'],
    ]);
    expect(f.calls).toHaveLength(9);
    expect(aggregatePartitions(f.manifest, f.results(), success, plan)).toEqual({
      passed: 6,
      ignored: 1,
      total: 7,
    });
    expect(() => aggregatePartitions(f.manifest, f.results(), success)).toThrow(
      'execution identity'
    );
  });

  it('binds a four-way recovery to the requested count and requires partition 4 evidence', () => {
    const f = fixture(4, 4);
    for (const [count, error] of [
      [3, 'differs from requested partition count'],
      [5, 'invalid requested partition count'],
      [NaN, 'invalid requested partition count'],
    ] as const) {
      expect(() =>
        planPartitionRecovery(f.receipt, context('2'), success, f.read, workflowHead, count)
      ).toThrow(error);
    }
    expect(f.calls).toEqual([]);
    const plan = planPartitionRecovery(f.receipt, context('2'), success, f.read, workflowHead, 4);
    expect(plan.partitions.map((row) => [row.index, row.attempt, row.artifact?.id])).toEqual([
      [1, '1', '31'],
      [2, '1', '32'],
      [3, '1', '33'],
      [4, '2', '34'],
    ]);
    expect(f.calls).toHaveLength(10);
    const results = f.results();
    expect(aggregatePartitions(f.manifest, results, success, plan)).toEqual({
      passed: 6,
      ignored: 1,
      total: 7,
    });
    expect(() => aggregatePartitions(f.manifest, results.slice(0, 3), success, plan)).toThrow(
      'missing/extra partition result'
    );
    const stale = { ...results[3], executionIdentity: machine('1') };
    expect(() =>
      aggregatePartitions(f.manifest, [...results.slice(0, 3), stale], success, plan)
    ).toThrow('foreign partition execution identity');
    f.jobs.get(2)![4].conclusion = 'failure';
    expect(f.plan).toThrow('latest partition execution failed');
  });

  it('binds all four results in the first attempt with zero REST discovery', () => {
    const f = fixture(4);
    const plan = planPartitionRecovery(
      f.receipt,
      context('1'),
      success,
      () => {
        throw Error('REST forbidden');
      },
      workflowHead,
      4
    );
    expect(plan.partitions.map((row) => row.attempt)).toEqual(['1', '1', '1', '1']);
    const results = f.results().map((result) => ({ ...result, executionIdentity: machine() }));
    expect(aggregatePartitions(f.manifest, results, success, plan).passed).toBe(6);
  });

  it('pins the retained-copy shape from run39060975141 rather than trusting rewritten IDs/attempts', () => {
    const f = fixture(2);
    // Bounded excerpt: attempt2 begins19:19:05, but its copied partition1 still ran19:08:59-19:13:38.
    const original = f.jobs.get(1)![1];
    original.id = 117479323135;
    original.started_at = '2026-10-17T19:08:59Z';
    original.completed_at = '2026-10-17T19:13:38Z';
    original.steps[0].started_at = '2026-10-17T19:13:33Z';
    original.steps[0].completed_at = '2026-10-17T19:13:35Z';
    f.jobs.get(2)![1] = { ...structuredClone(original), id: 117481506661, run_attempt: 2 };
    const artifact = f.metadata.get(
      'actions/runs/123/artifacts?name=workspace-result-1-123-1-1&per_page=2'
    ) as { artifacts: { created_at: string }[] };
    artifact.artifacts[0].created_at = original.steps[0].completed_at;
    const select = () =>
      planPartitionRecovery(
        f.receipt,
        context('2'),
        success,
        (resource) => {
          const data = f.read(resource);
          return resource.endsWith('/attempts/2')
            ? { ...(data as object), run_started_at: '2026-10-17T19:19:05Z' }
            : data;
        },
        workflowHead
      );
    const plan = select();
    expect(plan.partitions[0]).toMatchObject({ attempt: '1', jobId: 117479323135 });
    expect(plan.partitions[0].artifact?.name).toBe('workspace-result-1-123-1-1');
    f.jobs.get(2)![1].steps[0].conclusion = 'failure';
    expect(select).toThrow('fingerprint differs');
  });

  it.each(['failure', 'cancelled', 'skipped', 'in_progress'])(
    'never falls back when the latest real execution is %s',
    (state) => {
      const f = fixture();
      f.jobs.get(2)![2].conclusion = state;
      if (state === 'in_progress') f.jobs.get(2)![2].status = state;
      expect(f.plan).toThrow('latest partition execution');
    }
  );

  it.each(['producer', 'consumers'] as const)(
    'refuses unsuccessful or missing %s outputs before discovery',
    (worker) => {
      const f = fixture();
      for (const status of ['failure', 'skipped', 'cancelled', '', 'unknown'])
        expect(() =>
          planPartitionRecovery(
            f.receipt,
            context('2'),
            { ...success, [worker]: status },
            f.read,
            workflowHead
          )
        ).toThrow();
      expect(f.calls).toEqual([]);
      expect(() => admitProducerReceipt({} as ProducerReceipt, context('2'), 'success')).toThrow(
        'missing producer receipt'
      );
    }
  );

  it('rejects a changed producer generation and unproved retained rows', () => {
    const f = fixture();
    f.jobs.get(2)![0] = f.job(0, 2, 3601, 200);
    expect(f.plan).toThrow('producer generation changed');
    const g = fixture();
    g.jobs.get(1)![0].started_at = date(-10);
    expect(g.plan).toThrow('unproved retained job');
    const h = fixture();
    h.jobs.get(1)![0].conclusion = 'failure';
    expect(h.plan).toThrow('producer job not successful');
  });

  it('allows only the attempt to differ on a consumer machine', () => {
    expect(admitExecutionIdentity(machine(), machine('2'))).toEqual(machine('2'));
    for (const field of [
      'source',
      'run',
      'toolchain',
      'nextest',
      'platform',
      'debug',
      'incremental',
      'workspace',
      'cargo',
      'cargoVersion',
      'rustcVersion',
    ])
      expect(() =>
        admitExecutionIdentity(machine(), { ...machine('2'), [field]: 'foreign' })
      ).toThrow('identity differs');
    for (const attempt of ['0', '4', 'later', '-1'])
      expect(() => admitExecutionIdentity(machine(), machine(attempt))).toThrow();
    expect(() => admitExecutionIdentity(machine('2'), machine('1'), '2')).toThrow(
      'outside producer'
    );
    expect(() => admitExecutionIdentity(machine(), machine('3'), '2')).toThrow('outside producer');
  });

  it('binds the exact manifest, archive, artifact IDs and compiler proof in the receipt', () => {
    const f = fixture();
    expect(admitProducerReceipt(f.receipt, context('2'), 'success')).toEqual(f.receipt);
    expect(() => admitManifest(f.receipt, Buffer.concat([f.raw, Buffer.from(' ')]))).toThrow(
      'manifest hash'
    );
    for (const field of ['source', 'run', 'toolchain', 'workspace'])
      expect(() =>
        admitProducerReceipt(f.receipt, { ...context('2'), [field]: 'foreign' }, 'success')
      ).toThrow('run identity differs');
    for (const mutate of [
      (r: ProducerReceipt) => {
        r.proof.archive.sha256 = 'wrong';
      },
      (r: ProducerReceipt) => {
        r.proof.manifestSha256 = '';
      },
      (r: ProducerReceipt) => {
        r.inventory.id = r.closure.id;
      },
      (r: ProducerReceipt) => {
        r.closure.id = '0';
      },
      (r: ProducerReceipt) => {
        r.inventory.digest = '';
      },
    ]) {
      const receipt = structuredClone(f.receipt);
      mutate(receipt);
      expect(() => admitProducerReceipt(receipt, context('2'), 'success')).toThrow();
    }
    expect(() => admitProducerReceipt(f.receipt, context('4'), 'success')).toThrow('attempt bound');
  });

  it.each(['expired', 'source', 'run', 'digest', 'name', 'time', 'size'])(
    'refuses %s producer artifacts',
    (kind) => {
      const f = fixture();
      const record = f.metadata.get('actions/artifacts/21') as Record<string, unknown>;
      if (kind === 'expired') record.expired = true;
      if (kind === 'source') record.workflow_run = { id: 123, head_sha: source };
      if (kind === 'run') record.workflow_run = { id: 999, head_sha: workflowHead };
      if (kind === 'digest') record.digest = 'sha256:' + 'f'.repeat(64);
      if (kind === 'name') record.name = 'workspace-closure-123-2';
      if (kind === 'time') record.created_at = date(3601);
      if (kind === 'size') record.size_in_bytes = 0;
      expect(f.plan).toThrow();
    }
  );

  it('refuses missing/duplicate result artifacts and duplicate or ambiguous jobs', () => {
    const f = fixture();
    f.metadata.set('actions/runs/123/artifacts?name=workspace-result-2-123-1-2&per_page=2', {
      total_count: 0,
      artifacts: [],
    });
    expect(f.plan).toThrow('missing/duplicate partition artifact');
    const g = fixture();
    g.jobs.get(2)!.push(g.jobs.get(2)![2]);
    expect(g.plan).toThrow('duplicate/invalid job');
    const h = fixture();
    h.jobs.get(2)!.push({ ...h.jobs.get(2)![2], id: 299 });
    expect(h.plan).toThrow('duplicate workspace job label');
    const j = fixture();
    j.jobs.get(2)![2].name += ' extra';
    expect(j.plan).toThrow('ambiguous workspace job label');
  });

  it('bounds complete two-page discovery to14 reads and refuses truncation/changing counts', () => {
    const f = fixture();
    const third = f.jobs
      .get(2)!
      .map((j) => ({ ...structuredClone(j), id: j.id + 100, run_attempt: 3 }));
    f.jobs.set(3, third);
    for (const [e, rows] of f.jobs)
      for (let i = rows.length; i < 101; i++)
        rows.push({ ...f.job(1, e, 100, e * 1000 + i), name: `unrelated-${i}` });
    const plan = planPartitionRecovery(f.receipt, context('3'), success, f.read, workflowHead);
    expect(plan.partitions.map((r) => r.attempt)).toEqual(['1', '2', '1']);
    expect(f.calls).toHaveLength(14);
    for (const kind of ['count', 'short', 'cap']) {
      const g = fixture();
      const read = (resource: string): unknown => {
        if (resource.includes('/jobs?'))
          return kind === 'cap'
            ? { total_count: 201, jobs: [] }
            : kind === 'short'
              ? { total_count: 10, jobs: [] }
              : resource.endsWith('page=1')
                ? {
                    total_count: 101,
                    jobs: Array.from({ length: 100 }, (_, i) => ({
                      ...g.job(1, 1, 100, 1000 + i),
                      name: `unrelated-${i}`,
                    })),
                  }
                : { total_count: 100, jobs: [] };
        return g.read(resource);
      };
      expect(() =>
        planPartitionRecovery(g.receipt, context('2'), success, read, workflowHead)
      ).toThrow();
    }
  });

  it('refuses foreign attempts and newer results cannot bypass execution or union validation', () => {
    const f = fixture();
    expect(() =>
      planPartitionRecovery(
        f.receipt,
        context('2'),
        success,
        (resource) =>
          resource.endsWith('/attempts/2')
            ? { id: 999, run_attempt: 2, head_sha: workflowHead, run_started_at: date(3600) }
            : f.read(resource),
        workflowHead
      )
    ).toThrow('foreign attempt run');
    const plan = f.plan();
    const results = f.results();
    results[1].executionIdentity.attempt = '1';
    expect(() => aggregatePartitions(f.manifest, results, success, plan)).toThrow(
      'execution identity'
    );
    for (const kind of ['missing', 'retained', 'overlap', 'manifest', 'archive', 'execution']) {
      const rows = f.results();
      if (kind === 'missing') rows.pop();
      if (kind === 'retained') rows[0].worldRemoved = false;
      if (kind === 'overlap') rows[0].cases = rows[1].cases;
      if (kind === 'manifest') rows[0].manifestSha256 = 'f'.repeat(64);
      if (kind === 'archive') rows[0].archive = { ...rows[0].archive, bytes: 1 };
      if (kind === 'execution') rows[0].log = '';
      expect(() => aggregatePartitions(f.manifest, rows, success, plan)).toThrow();
    }
    const badPlan = structuredClone(plan);
    badPlan.partitions.pop();
    expect(() => aggregatePartitions(f.manifest, f.results(), success, badPlan)).toThrow(
      'incomplete partition selection'
    );
  });

  it('uses one GET-only20-call/90-second port and rejects arbitrary transport paths', () => {
    const calls: string[][] = [];
    let now = 0;
    const read = createRecoveryReader(
      'pj-tmt/tmt',
      (program, args, options) => {
        expect(program).toBe('gh');
        expect(options.timeoutMs).toBeGreaterThan(0);
        calls.push(args);
        return '{}';
      },
      () => now
    );
    for (let i = 0; i < 20; i++) read('actions/runs/123/attempts/1');
    expect(() => read('actions/runs/123/attempts/1')).toThrow('request bound');
    expect(calls).toHaveLength(20);
    expect(calls.every((a) => a[1] === '--method' && a[2] === 'GET')).toBe(true);
    const invalid = createRecoveryReader('pj-tmt/tmt', () => {
      throw Error('transport must not execute');
    });
    for (const route of [
      '../issues/1',
      'actions/runs/123/cancel',
      'actions/runs/123/attempts/1/jobs?per_page=100&page=3',
    ])
      expect(() => invalid(route)).toThrow('unexpected recovery metadata path');
    now = 90_001;
    const expired = createRecoveryReader(
      'pj-tmt/tmt',
      () => '{}',
      () => now
    );
    now += 90_000;
    expect(() => expired('actions/runs/123/attempts/1')).toThrow('deadline');
  });
});

describe('workspace nextest list bounds', () => {
  it.each(['cargo-nextest', '/opt/fixture/cargo'])(
    'returns successful list output unchanged through %s',
    async (program) => {
      const root = mkdtempSync(path.join(tmpdir(), 'workspace-list-success-'));
      try {
        let observed = 0;
        const spawn = ((_program: string, _args: string[], options: { timeout?: number }) => {
          observed = options.timeout ?? 0;
          return { status: 0, signal: null, stdout: '{"rust-suites":{}}', stderr: '' };
        }) as unknown as typeof spawnSync;
        expect(
          await runWorkspacePhase(root, 'future-list-label', program, ['nextest', 'list'], {
            spawn,
          })
        ).toBe('{"rust-suites":{}}');
        expect(observed).toBe(60_000);
        expect(JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'))).toMatchObject([
          { phase: 'future-list-label', exit: 0, timeoutMs: 60_000, errorCode: null },
        ]);
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    }
  );

  it('uses a real OS timeout through the spawn port and preserves the failure evidence', async () => {
    const root = mkdtempSync(path.join(tmpdir(), 'workspace-list-real-timeout-'));
    try {
      const spawn = ((
        _program: string,
        _args: string[],
        options: Parameters<typeof spawnSync>[2]
      ) => {
        expect(options?.timeout).toBe(60_000);
        return spawnSync(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], {
          ...options,
          timeout: 250,
        });
      }) as typeof spawnSync;
      await expect(
        runWorkspacePhase(root, 'downloaded-extract-list', 'cargo-nextest', ['nextest', 'list'], {
          spawn,
        })
      ).rejects.toThrow('Workspace phase downloaded-extract-list timed out after 60000 ms');
      expect(JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'))).toMatchObject([
        { timeoutMs: 60_000, errorCode: 'ETIMEDOUT', signal: 'SIGTERM', exit: null },
      ]);
      expect(existsSync(path.join(root, 'downloaded-extract-list.log'))).toBe(true);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it.each([
    ['compile-inventory', 'cargo', ['test', '--workspace']],
    ['archive', 'cargo-nextest', ['nextest', 'archive']],
    ['nextest-execution', 'cargo-nextest', ['nextest', 'run']],
  ])('keeps the existing long bound for %s', async (phase, program, args) => {
    const root = mkdtempSync(path.join(tmpdir(), 'workspace-other-phase-'));
    try {
      let observed = 0;
      const spawn = ((_program: string, _args: string[], options: { timeout?: number }) => {
        observed = options.timeout ?? 0;
        return { status: 0, signal: null, stdout: 'complete', stderr: '' };
      }) as unknown as typeof spawnSync;
      expect(await runWorkspacePhase(root, phase, program, args, { spawn })).toBe('complete');
      expect(observed).toBe(18 * 60_000);
      expect(
        JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'))[0].errorCode
      ).toBeNull();
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('forwards non-timeout spawn errors without relabelling or retrying them', async () => {
    const root = mkdtempSync(path.join(tmpdir(), 'workspace-phase-spawn-error-'));
    try {
      const failure = Object.assign(new Error('missing executable'), { code: 'ENOENT' });
      let calls = 0;
      const spawn = (() => {
        calls++;
        return {
          status: null,
          signal: null,
          stdout: '',
          stderr: 'original diagnostic',
          error: failure,
        };
      }) as unknown as typeof spawnSync;
      await expect(
        runWorkspacePhase(root, 'nextest-inventory', 'cargo-nextest', ['nextest', 'list'], {
          spawn,
        })
      ).rejects.toBe(failure);
      expect(calls).toBe(1);
      expect(JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'))[0].errorCode).toBe(
        'ENOENT'
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it.each(['nextest-inventory', 'partition-list-1', 'downloaded-extract-list'])(
    'bounds %s and preserves the named timeout and original output',
    async (phase) => {
      const root = mkdtempSync(path.join(tmpdir(), 'workspace-list-timeout-'));
      const failure = Object.assign(new Error('spawnSync cargo-nextest ETIMEDOUT'), {
        code: 'ETIMEDOUT',
      });
      try {
        let observed = 0;
        const spawn = ((_program: string, _args: string[], options: { timeout?: number }) => {
          observed = options.timeout ?? 0;
          return {
            status: null,
            signal: 'SIGTERM',
            stdout: 'partial list output',
            stderr: 'original list diagnostic',
            error: failure,
          };
        }) as unknown as typeof spawnSync;
        const execution = runWorkspacePhase(
          root,
          phase,
          'cargo-nextest',
          ['nextest', 'list', '--message-format', 'json'],
          { spawn }
        );
        await expect(execution).rejects.toThrow(
          `Workspace phase ${phase} timed out after 60000 ms`
        );
        await expect(execution).rejects.toHaveProperty('cause', failure);
        expect(observed).toBe(60_000);
        expect(readFileSync(path.join(root, `${phase}.log`), 'utf8')).toBe(
          'partial list outputoriginal list diagnostic'
        );
        expect(JSON.parse(readFileSync(path.join(root, 'phases.json'), 'utf8'))).toMatchObject([
          { phase, timeoutMs: 60_000, errorCode: 'ETIMEDOUT', signal: 'SIGTERM', exit: null },
        ]);
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    }
  );
});
