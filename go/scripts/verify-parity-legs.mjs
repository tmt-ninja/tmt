import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { acceptanceCasesPerShard } from './colab-parity-identities.mjs';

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

function verifyTypeScript(directory) {
  const name = (suite, arm) => 'typescript-executable-parity-' + suite + '-' + arm;
  requireLegs(directory, suites.flatMap((suite) => arms.map((arm) => name(suite, arm))));
  for (const suite of suites) {
    const proofs = arms.map((arm) => {
      const dir = join(directory, name(suite, arm));
      const proof = read(join(dir, 'typescript-proof.json'), 'TypeScript identity proof');
      context(proof, arm);
      check(proof.suite === suite && Number.isSafeInteger(proof.selected) &&
        proof.selected > 0 && proof.passed === proof.selected &&
        /^[a-f0-9]{64}$/.test(proof.manifestSha256 ?? ''), 'Incomplete TypeScript case proof');
      if (arm === 'go') verifySQLite(join(dir, 'mixed-sqlite.json'));
      return proof;
    });
    check(proofs[0].manifestSha256 === proofs[1].manifestSha256 &&
      proofs[0].selected === proofs[1].selected, 'TypeScript arm manifests differ');
    console.log('TypeScript ' + suite + ': ' + proofs[0].selected + ' exact passing cases on each arm.');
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

function verifyColab(directory) {
  const shards = acceptanceCasesPerShard.map((_, index) => index + 1);
  const name = (shard, arm) => 'colab-parity-proof-' + shard + '-' + arm;
  requireLegs(directory, shards.flatMap((shard) => arms.map((arm) => name(shard, arm))));
  let totalSkips = 0;
  for (const shard of shards) {
    const proofs = arms.map((arm) => {
      const dir = join(directory, name(shard, arm));
      const proof = read(join(dir, 'reports', arm + '-identity-proof.json'), 'Colab identity proof');
      context(proof, arm);
      const verdict = read(join(dir, arm, 'colab-acceptance-results', 'outcomes.json'), 'Colab accepted execution report');
      const expected = acceptanceCasesPerShard[shard - 1];
      check(proof.shard === shard &&
        proof.identities === expected &&
        (proof.skipped === 0 || proof.skipped === 1) &&
        proof.passed === expected - proof.skipped &&
        verdict.run?.status === 'passed' &&
        Array.isArray(verdict.tests) &&
        verdict.tests.length === expected &&
        verdict.tests.filter((row) => row.outcome === 'expected').length === proof.passed &&
        verdict.tests.filter((row) => row.outcome === 'skipped').length === proof.skipped &&
        /^[a-f0-9]{64}$/.test(proof.identitySha256 ?? ''), 'Incomplete Colab case proof');
      return proof;
    });
    check(proofs[0].identitySha256 === proofs[1].identitySha256 &&
      proofs[0].skipped === proofs[1].skipped, 'Colab arm identities or skips differ');
    totalSkips += proofs[0].skipped;
    console.log('Colab shard ' + shard + ': ' + proofs[0].passed + ' exact passes and ' +
      proofs[0].skipped + ' declared skips on each arm.');
    reportCompanionHashes(shard, arms.map((arm) => join(directory, name(shard, arm))));
  }
  check(totalSkips === 1, 'Expected exactly one declared Colab skip per arm');
}

try {
  const [mode, directory] = process.argv.slice(2);
  if (mode === 'typescript') verifyTypeScript(directory);
  else if (mode === 'colab') verifyColab(directory);
  else throw new Error('Expected typescript or colab proof mode');
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
