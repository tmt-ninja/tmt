import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { acceptanceCasesPerShard, declaredSkipCount } from './colab-parity-identities.mjs';

const arms = ['native', 'go'];
const suites = ['native', 'e2e'];
const companions = ['tmt-remote', 'tmt-colab', 'examples/provider-script-fixture'];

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

// A native TypeScript leg may carry an earlier run's green receipt for the same
// native key (typescript-native-legs.py reuse). It keeps that run's provenance;
// native-reuse.json beside it names the source run and the key it matched.
function reusedNative(dir, proof, plan) {
  if (proof.arm !== 'native' || proof.runId === process.env.GITHUB_RUN_ID) return false;
  const origin = read(join(dir, 'native-reuse.json'), 'native receipt reuse record');
  check(/^[a-f0-9]{40}$/.test(proof.sha ?? '') && /^\d+$/.test(proof.runId ?? '') &&
    proof.exitCode === 0 && origin.sourceRunId === proof.runId &&
    origin.nativeKey === plan.nativeKey && proof.nativeKey === plan.nativeKey,
    'Reused native receipt does not match this run\'s native key');
  return true;
}

function verifySQLite(file) {
  let events;
  try {
    events = readFileSync(file, 'utf8').trim().split('\n').map((line) => JSON.parse(line));
  } catch {
    throw new Error('Missing or malformed mixed SQLite witness');
  }
  const actions = events
    .filter((row) => row.Test === 'TestMixedNativeSQLiteProcess' &&
      ['run', 'pass', 'fail', 'skip'].includes(row.Action))
    .map((row) => row.Action);
  check(actions.length === 2 && actions[0] === 'run' && actions[1] === 'pass',
    'Mixed SQLite proof must run and pass exactly once');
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
  const name = (suite, arm, shard) => 'typescript-executable-parity-' + suite + '-' + arm + '-' + shard;
  const plan = read(planPath, 'TypeScript inventory plan');
  check(plan.sha === process.env.GITHUB_SHA && plan.runId === process.env.GITHUB_RUN_ID &&
    /^sha256:[a-f0-9]{64}$/.test(plan.imageId ?? '') &&
    /^[a-f0-9]{64}$/.test(plan.fixturesSha256 ?? '') &&
    /^[a-f0-9]{64}$/.test(plan.nativeKey ?? ''), 'Invalid TypeScript plan provenance or inputs');
  requireLegs(directory, suites.flatMap((suite) => arms.flatMap((arm) => shardsOf(suite).map((shard) => name(suite, arm, shard)))));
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

    for (const arm of arms) {
      const union = [];
      for (const shard of shards) {
        const leg = name(suite, arm, shard);
        const dir = join(directory, leg);
        const proof = read(join(dir, 'typescript-proof.json'), leg + ' identity proof');
        const reused = reusedNative(dir, proof, plan);
        if (!reused) context(proof, arm);
        const shardFiles = new Set(assignments[shard]);
        const selected = caseKeys(inventory.filter(([file]) => shardFiles.has(file)), suite);
        const passed = caseKeys(proof.passedCases, suite);
        check(proof.suite === suite && proof.shard === shard && proof.nativeKey === plan.nativeKey &&
          (reused || (proof.imageId === plan.imageId && proof.fixturesSha256 === plan.fixturesSha256)) &&
          proof.selected === selected.length && proof.passed === passed.length &&
          JSON.stringify(passed) === JSON.stringify(selected), 'Incomplete or duplicate TypeScript cases in ' + leg);
        if (arm === 'go' && shard === 0) verifySQLite(join(dir, 'mixed-sqlite.json'));
        if (reused) console.log(leg + ': reused the green receipt of run ' + proof.runId + ' (head ' +
          proof.sha + ') for native key ' + plan.nativeKey + '.');
        union.push(...passed);
      }
      check(JSON.stringify(union.sort()) === JSON.stringify(expected),
        'TypeScript shard union differs from the full inventory for ' + suite + ' / ' + arm);
    }
    console.log('TypeScript ' + suite + ': ' + expected.length + ' exact passing cases on each arm.');
  }
}

function companionHashes(directory) {
  try {
    const lines = readFileSync(join(directory, 'reports', 'binaries.sha256'), 'utf8').trim().split('\n');
    return new Map(lines.flatMap((line) => {
      const match = /^([a-f0-9]{64})  ([a-z/\-]+)$/.exec(line);
      return match && companions.includes(match[2]) ? [[match[2], match[1]]] : [];
    }));
  } catch {
    // The reproducibility measurement is diagnostic, independent of the case gate.
    return new Map();
  }
}

function reportCompanionHashes(shard, directories) {
  const [native, go] = directories.map(companionHashes);
  for (const companion of companions) {
    const nativeHash = native.get(companion);
    const goHash = go.get(companion);
    const state = !nativeHash || !goHash ? 'unavailable' : nativeHash === goHash ? 'match' : 'differ';
    console.log('Colab shard ' + shard + ' ' + companion + ' SHA-256: native=' +
      (nativeHash ?? 'unavailable') + ' go=' + (goHash ?? 'unavailable') + ' (' + state + ').');
  }
}

function verifyColab(directory, count) {
  const expectedCounts = acceptanceCasesPerShard(count);
  const shards = expectedCounts.map((_, index) => index + 1);
  const name = (shard, arm) => 'colab-parity-proof-' + shard + '-' + arm;
  requireLegs(directory, shards.flatMap((shard) => arms.map((arm) => name(shard, arm))));
  let totalSkips = 0;
  let discoverySha256;
  for (const shard of shards) {
    const proofs = arms.map((arm) => {
      const dir = join(directory, name(shard, arm));
      const proof = read(join(dir, 'reports', arm + '-identity-proof.json'), 'Colab identity proof');
      context(proof, arm);
      const verdict = read(join(dir, arm, 'colab-acceptance-results', 'outcomes.json'), 'Colab accepted execution report');
      const expected = expectedCounts[shard - 1];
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
      return proof;
    });
    check(proofs[0].identitySha256 === proofs[1].identitySha256 &&
      proofs[0].skipped === proofs[1].skipped, 'Colab arm identities or skips differ');
    totalSkips += proofs[0].skipped;
    console.log('Colab shard ' + shard + ': ' + proofs[0].passed + ' exact passes and ' +
      proofs[0].skipped + ' declared skips on each arm.');
    reportCompanionHashes(shard, arms.map((arm) => join(directory, name(shard, arm))));
  }
  check(totalSkips === declaredSkipCount, 'Expected exactly ' + declaredSkipCount + ' declared Colab skips per arm');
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
