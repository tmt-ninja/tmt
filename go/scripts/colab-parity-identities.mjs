import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  ACCEPTANCE_SHARDS,
  acceptanceShardFiles,
  listAcceptanceFiles,
} from '../../typescript/scripts/colab-acceptance-shards.mjs';

const app = fileURLToPath(new URL('../../extensions/tmt-colab/typescript/app/', import.meta.url));
export const acceptanceCasesPerShard = [43, 123, 47, 46];
const declaredSkip = JSON.stringify([
  'acceptance/ask.spec.ts',
  '',
  'Ask agent real-binary acceptance (#1110)',
  'a held grant shows held until local approval, then accepted (waits for a Remote-provided hold fixture; held is covered by unit tests)',
]);

function requireShape(ok, message) {
  if (!ok) throw new Error(message);
}

function read(file, label) {
  try {
    return JSON.parse(readFileSync(file, 'utf8'));
  } catch {
    throw new Error('Missing or malformed ' + label);
  }
}

export function identities(report, execution) {
  const root = report.config?.rootDir;
  requireShape(typeof root === 'string' && isAbsolute(root), 'Missing Playwright root directory');
  requireShape(Array.isArray(report.errors) && !report.errors.length, 'Playwright reported run errors');
  requireShape(Array.isArray(report.suites) && report.suites.length, 'Missing or empty Playwright suites');
  const cases = new Map();
  const files = new Set();

  function visit(suite, parents) {
    requireShape(typeof suite.title === 'string', 'Missing suite title');
    for (const spec of suite.specs ?? []) {
      requireShape(typeof spec.file === 'string' && typeof spec.title === 'string', 'Missing spec identity');
      const file = relative(app, resolve(root, spec.file));
      requireShape(/^acceptance\/[a-z0-9-]+\.spec\.ts$/.test(file), 'Unexpected acceptance spec path');
      requireShape(Array.isArray(spec.tests) && spec.tests.length, 'Spec has no project test cases');
      files.add(file);
      for (const test of spec.tests) {
        requireShape(typeof test.projectName === 'string', 'Missing project identity');
        const identity = JSON.stringify([file, test.projectName, ...parents, spec.title]);
        requireShape(!cases.has(identity), 'Duplicate Playwright case identity');
        const expected = identity === declaredSkip ? 'skipped' : 'passed';
        requireShape(test.expectedStatus === expected, 'Unexpected declared Playwright outcome');
        if (execution) {
          requireShape(
            test.status === (expected === 'passed' ? 'expected' : 'skipped') &&
              Array.isArray(test.results) &&
              test.results.length === 1 &&
              test.results[0].status === expected &&
              test.results[0].retry === 0,
            'Missing, failed, flaky, or unexpectedly skipped Playwright execution'
          );
        }
        cases.set(identity, expected);
      }
    }
    for (const child of suite.suites ?? []) visit(child, [...parents, child.title]);
  }

  // The first suite title is the file label, already captured in the path.
  for (const suite of report.suites) {
    const before = cases.size;
    visit(suite, []);
    requireShape(cases.size > before, 'Playwright listed a zero-case spec file');
  }
  return { cases, files };
}

function equalSets(expected, actual, label) {
  requireShape(expected.size === actual.size && [...expected].every((item) => actual.has(item)), label);
}

function plan(discovery, shard) {
  const { cases, files } = identities(discovery, false);
  const allFiles = new Set(listAcceptanceFiles().map((file) => 'acceptance/' + file));
  const assignments = acceptanceCasesPerShard.map((_, index) => acceptanceShardFiles(index + 1, ACCEPTANCE_SHARDS));
  const assigned = assignments.flat();
  requireShape(assigned.length === new Set(assigned).size, 'Acceptance shards overlap');
  equalSets(allFiles, new Set(assigned), 'Acceptance shard assignments differ from the source spec inventory');
  equalSets(allFiles, files, 'Playwright discovery differs from the source spec inventory');

  const selected = assignments.map((paths) => {
    const byFile = new Set(paths);
    return [...cases.keys()].filter((identity) => byFile.has(JSON.parse(identity)[0])).sort();
  });
  const foundCounts = selected.map((items) => items.length);
  requireShape(
    foundCounts.every((count, index) => count === acceptanceCasesPerShard[index]),
    'Acceptance counts changed to ' + foundCounts.join('/') +
      '. Inspect the Playwright discovery list, then update counts in go/scripts/colab-parity-identities.mjs.'
  );
  requireShape(cases.has(declaredSkip), 'The exact declared acceptance skip was not discovered');
  requireShape(selected[shard - 1], 'Invalid acceptance shard');
  return selected[shard - 1];
}

export function verify(expected, report, receipt) {
  requireShape(receipt.state === 'completed' && receipt.exitCode === 0, 'Acceptance child did not complete successfully');
  requireShape(Array.isArray(expected) && expected.length > 0, 'Missing or empty identity plan');
  const selected = new Set(expected);
  requireShape(selected.size === expected.length, 'Duplicate case identity in the plan');
  const { cases } = identities(report, true);
  equalSets(selected, new Set(cases.keys()), 'Executed acceptance identities differ from discovery');
  const skipped = cases.has(declaredSkip) ? 1 : 0;
  const passed = cases.size - skipped;
  requireShape(
    report.stats?.expected === passed && report.stats?.skipped === skipped &&
      report.stats?.unexpected === 0 && report.stats?.flaky === 0,
    'Playwright totals differ from the exact acceptance evidence'
  );
  return {
    passed,
    skipped,
    identities: cases.size,
    identitySha256: createHash('sha256').update(JSON.stringify([...cases.keys()].sort())).digest('hex'),
  };
}

if (process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1])) {
  try {
    const [command, file, report, receipt] = process.argv.slice(2);
    if (command === 'plan') {
      console.log(JSON.stringify(plan(read(file, 'discovery report'), Number(report))));
    } else if (command === 'verify') {
      const execution = read(receipt, 'execution receipt');
      const proof = verify(read(file, 'identity plan'), read(report, 'test report'), execution);
      console.log(JSON.stringify({
        ...proof,
        arm: process.env.PARITY_ARM,
        shard: Number(process.env.PARITY_SHARD) || undefined,
        sha: process.env.GITHUB_SHA,
        runId: process.env.GITHUB_RUN_ID,
        exitCode: execution.exitCode,
      }));
    } else {
      throw new Error('Expected plan or verify');
    }
  } catch (error) {
    // Raw report excerpts and attachment paths remain private.
    console.error(error.message);
    process.exitCode = 1;
  }
}
