import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { acceptanceCasesPerShard, declaredSkipCount } from './colab-parity-identities.mjs';

const suites = ['native', 'e2e'];

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function read(file, label) {
  try {
    return JSON.parse(readFileSync(file, 'utf8'));
  } catch {
    throw new Error('Missing or malformed ' + label);
  }
}

function requireLegs(directory, names) {
  const actual = readdirSync(directory, { withFileTypes: true });
  check(
    actual.length === names.length && actual.every((entry) => entry.isDirectory() && names.includes(entry.name)),
    'Missing or extra matrix evidence artifact'
  );
}

function context(proof, arm) {
  check(
    /^[a-f0-9]{40}$/.test(process.env.GITHUB_SHA ?? '') &&
      typeof process.env.GITHUB_RUN_ID === 'string' &&
      /^\d+$/.test(process.env.GITHUB_RUN_ID) &&
      proof.arm === arm &&
      proof.sha === process.env.GITHUB_SHA &&
      proof.runId === process.env.GITHUB_RUN_ID &&
      proof.exitCode === 0,
    'Invalid matrix key, run provenance, or child exit'
  );
}

function caseKeys(cases, suite) {
  check(Array.isArray(cases) && cases.length > 0 && cases.every((row) =>
    Array.isArray(row) && row.length === 2 &&
    typeof row[0] === 'string' && row[0].startsWith('test/' + suite + '/') &&
    typeof row[1] === 'string' && row[1].length > 0
  ), 'Invalid TypeScript case inventory for ' + suite);
  return cases.map((row) => JSON.stringify(row)).sort();
}

// Whole-file shards per suite, as go.yml's TYPESCRIPT_SHARDS and leg matrix.
const typescriptShards = { native: 3, e2e: 4 };

function verifyTypeScript(directory, planPath) {
  const shardsOf = (suite) => [...Array(typescriptShards[suite]).keys()];
  const name = (suite, shard) => 'typescript-executable-parity-' + suite + '-go-' + shard;
  const plan = read(planPath, 'TypeScript inventory plan');
  check(plan.sha === process.env.GITHUB_SHA && plan.runId === process.env.GITHUB_RUN_ID &&
    /^sha256:[a-f0-9]{64}$/.test(plan.imageId ?? '') &&
    /^[a-f0-9]{64}$/.test(plan.fixturesSha256 ?? ''), 'Invalid TypeScript plan provenance or inputs');
  requireLegs(directory, suites.flatMap((suite) => shardsOf(suite).map((shard) => name(suite, shard))));
  for (const suite of suites) {
    const inventory = plan.suites?.[suite]?.cases;
    const expected = caseKeys(inventory, suite);
    const shards = shardsOf(suite);
    const assignments = plan.suites[suite].shards;
    check(Array.isArray(assignments) && assignments.length === shards.length &&
      assignments.every((files) => Array.isArray(files) && files.length > 0), 'Missing TypeScript file assignment for ' + suite);
    const assigned = assignments.flat();
    const files = new Set(inventory.map(([file]) => file));
    check(assigned.length === files.size && new Set(assigned).size === files.size &&
      assigned.every((file) => files.has(file)), 'Missing or duplicate TypeScript files in ' + suite);

    const union = [];
    for (const shard of shards) {
      const leg = name(suite, shard);
      const dir = join(directory, leg);
      const proof = read(join(dir, 'typescript-proof.json'), leg + ' identity proof');
      context(proof, 'go');
      const shardFiles = new Set(assignments[shard]);
      const selected = caseKeys(inventory.filter(([file]) => shardFiles.has(file)), suite);
      const passed = caseKeys(proof.passedCases, suite);
      check(proof.suite === suite && proof.shard === shard &&
        proof.imageId === plan.imageId && proof.fixturesSha256 === plan.fixturesSha256 &&
        proof.selected === selected.length && proof.passed === passed.length &&
        JSON.stringify(passed) === JSON.stringify(selected), 'Incomplete or duplicate TypeScript cases in ' + leg);
      union.push(...passed);
    }
    check(JSON.stringify(union.sort()) === JSON.stringify(expected),
      'TypeScript shard union differs from the full inventory for ' + suite);
    console.log('TypeScript ' + suite + ': ' + expected.length + ' exact passing cases on Go.');
  }
}

function verifyColab(directory, count) {
  const expectedCounts = acceptanceCasesPerShard(count);
  const name = (shard) => 'colab-parity-proof-' + shard + '-go';
  requireLegs(directory, expectedCounts.map((_, index) => name(index + 1)));
  let totalSkips = 0;
  let discoverySha256;
  for (const [index, expected] of expectedCounts.entries()) {
    const shard = index + 1;
    const dir = join(directory, name(shard));
    const proof = read(join(dir, 'reports', 'go-identity-proof.json'), 'Colab identity proof');
    context(proof, 'go');
    const verdict = read(join(dir, 'go', 'colab-acceptance-results', 'outcomes.json'), 'Colab accepted execution report');
    check(proof.shard === shard &&
      proof.identities === expected &&
      Number.isInteger(proof.skipped) && proof.skipped >= 0 && proof.skipped <= declaredSkipCount &&
      proof.passed === expected - proof.skipped &&
      verdict.run?.status === 'passed' &&
      Array.isArray(verdict.tests) &&
      verdict.tests.length === expected &&
      verdict.tests.filter((row) => row.outcome === 'expected').length === proof.passed &&
      verdict.tests.filter((row) => row.outcome === 'skipped').length === proof.skipped &&
      /^[a-f0-9]{64}$/.test(proof.identitySha256 ?? ''), 'Incomplete Colab case proof');
    // Each leg proved its subset of the same complete discovery. The
    // planner checks that the file partitions are disjoint and exhaustive.
    check(/^[a-f0-9]{64}$/.test(proof.discoverySha256 ?? ''), 'Missing Colab discovery digest');
    discoverySha256 ??= proof.discoverySha256;
    check(discoverySha256 === proof.discoverySha256, 'Colab legs discovered different case inventories');
    totalSkips += proof.skipped;
    console.log('Colab shard ' + shard + ': ' + proof.passed + ' exact passes and ' + proof.skipped + ' declared skips.');
  }
  check(totalSkips === declaredSkipCount, 'Expected exactly ' + declaredSkipCount + ' declared Colab skips');
}

try {
  const [mode, directory, plan] = process.argv.slice(2);
  if (mode === 'typescript') verifyTypeScript(directory, plan);
  else if (mode === 'colab') verifyColab(directory, Number(plan));
  else throw new Error('Expected typescript or colab proof mode');
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
