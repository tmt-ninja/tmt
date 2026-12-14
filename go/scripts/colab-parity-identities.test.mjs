import assert from 'node:assert/strict';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { acceptanceCasesPerShard, acceptancePartitions, identities, plan, verify } from './colab-parity-identities.mjs';
import { acceptanceShardFiles, listAcceptanceFiles } from '../../typescript/scripts/colab-acceptance-shards.mjs';

const complete = { state: 'completed', exitCode: 0 };
const held = 'a held grant shows held until local approval, then accepted (waits for a Remote-provided hold fixture; held is covered by unit tests)';
const rootDir = fileURLToPath(new URL('../../extensions/tmt-colab/typescript/app/acceptance/', import.meta.url));

function spec(title, expectedStatus = 'passed', annotations = expectedStatus === 'skipped' ? [{ type: 'fixme' }] : []) {
  return {
    file: 'ask.spec.ts',
    title,
    tests: [{
      projectName: 'acceptance',
      expectedStatus,
      annotations,
      status: expectedStatus === 'skipped' ? 'skipped' : 'expected',
      results: [],
    }],
  };
}

function reports() {
  const discovery = {
    config: { rootDir },
    errors: [],
    suites: [{
      title: 'ask.spec.ts',
      suites: [{
        title: 'Ask agent real-binary acceptance (#1110)',
        specs: [spec('opens the viewer'), spec(held, 'skipped')],
      }],
    }],
  };
  const run = structuredClone(discovery);
  run.stats = { expected: 1, skipped: 1, flaky: 0, unexpected: 0 };
  for (const node of run.suites[0].suites[0].specs) {
    node.tests[0].results = [{ status: node.tests[0].expectedStatus, retry: 0 }];
  }
  return { discovery, run, plan: [...identities(discovery, false).cases.keys()] };
}

test('accepts the full identity plan and counts the declared skip separately', () => {
  const { plan, run } = reports();
  const proof = verify(plan, run, complete);
  assert.deepEqual([proof.identities, proof.passed, proof.skipped], [2, 1, 1]);
  assert.match(proof.identitySha256, /^[a-f0-9]{64}$/);
});

test('refuses missing, extra, renamed, and wrong-project case identities', () => {
  const edits = [
    (specs) => specs.shift(),
    (specs) => specs.push({ ...structuredClone(specs[0]), title: 'extra' }),
    (specs) => { specs[0].title = 'renamed'; },
    (specs) => { specs[0].tests[0].projectName = 'a different project'; },
  ];
  for (const edit of edits) {
    const { plan, run } = reports();
    edit(run.suites[0].suites[0].specs);
    assert.throws(() => verify(plan, run, complete), /differ from discovery/);
  }
});

test('refuses duplicate identities and zero-case files at discovery', () => {
  const { discovery } = reports();
  const group = discovery.suites[0].suites[0];
  group.specs.push(structuredClone(group.specs[0]));
  assert.throws(() => identities(discovery, false), /Duplicate Playwright case/);
  group.specs.pop();
  discovery.suites.push({ title: 'empty.spec.ts', specs: [] });
  assert.throws(() => identities(discovery, false), /zero-case spec file/);
});

test('refuses unexpected skips and a missing declared skip', () => {
  {
    const { plan, run } = reports();
    run.suites[0].suites[0].specs[0].tests[0].expectedStatus = 'skipped';
    assert.throws(() => verify(plan, run, complete), /Unexpected declared/);
  }
  {
    const { plan, run } = reports();
    run.suites[0].suites[0].specs.pop();
    assert.throws(() => verify(plan, run, complete), /differ from discovery/);
  }
});

test('refuses retries and multiple results for the same case', () => {
  for (const results of [
    [{ status: 'passed', retry: 1 }],
    [{ status: 'passed', retry: 0 }, { status: 'passed', retry: 0 }],
  ]) {
    const { plan, run } = reports();
    run.suites[0].suites[0].specs[0].tests[0].results = results;
    assert.throws(() => verify(plan, run, complete), /unexpectedly skipped Playwright execution/);
  }
});

test('refuses an unfinished receipt and a failing child exit', () => {
  const { plan, run } = reports();
  for (const receipt of [{ state: 'running' }, { state: 'completed', exitCode: 1 }]) {
    assert.throws(() => verify(plan, run, receipt), /child did not complete successfully/);
  }
});

test('keeps the shared four-shard assignment and partitions every file once with six', () => {
  assert.deepEqual(acceptancePartitions(4), [1, 2, 3, 4].map((shard) => acceptanceShardFiles(shard, 4)));
  const six = acceptancePartitions(6);
  assert.equal(six.length, 6);
  assert.ok(six.every((files) => files.length));
  assert.deepEqual(six.flat().sort(), listAcceptanceFiles().map((file) => 'acceptance/' + file));
  assert.throws(() => acceptancePartitions(5), /four or six/);
  for (const count of [4, 6]) {
    assert.equal(acceptanceCasesPerShard(count).reduce((sum, cases) => sum + cases, 0), 258);
    assert.throws(() => plan(reports().discovery, 1, count), /differs from the source spec inventory/);
  }
});

test('takes each declared skip only with its exact reason', () => {
  const mockup = (title, annotations) => ({
    title: 'mockup-load.spec.ts',
    specs: [{ ...spec(title, 'skipped', annotations), file: 'mockup-load.spec.ts' }],
  });
  const reason = [{ type: 'skip', description: 'Set COLAB_PERF_DIR to measure' }];
  const { discovery } = reports();
  discovery.suites.push(mockup('a page of 1 mockup: open, open again and full screen', reason));
  assert.deepEqual([...identities(discovery, false).cases.values()], ['passed', 'skipped', 'skipped']);
  for (const annotations of [[], [{ type: 'skip', description: 'another reason' }], [{ type: 'fixme' }]]) {
    const changed = reports().discovery;
    changed.suites.push(mockup('a page of 1 mockup: open, open again and full screen', annotations));
    assert.throws(() => identities(changed, false), /Unexpected declared/);
  }
  const other = reports().discovery;
  other.suites.push(mockup('a page of 2 mockups: open, open again and full screen', reason));
  assert.throws(() => identities(other, false), /Unexpected declared/);
  const held = reports();
  held.run.suites[0].suites[0].specs[1].tests[0].annotations = [];
  assert.throws(() => verify(held.plan, held.run, complete), /Unexpected declared/);
});
