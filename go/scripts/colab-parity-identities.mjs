import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  listAcceptanceFiles,
  loadShardWeights,
  splitAcceptanceFiles,
} from '../../typescript/scripts/colab-acceptance-shards.mjs';

const app = fileURLToPath(new URL('../../extensions/tmt-colab/typescript/app/', import.meta.url));
export function acceptanceCasesPerShard(count) {
  // go.yml's four-shard split uses colab-browser.yml's weights, refitted for its eight shards
  // (#7481). Counts come from Playwright discovery including agent pages and Related navigation.
  if (count === 4) return [110, 38, 58, 52];
  if (count === 6) return [63, 14, 43, 36, 68, 34];
  throw new Error('Expected four or six Colab acceptance shards');
}

export function acceptancePartitions(count) {
  acceptanceCasesPerShard(count);
  // Run 47939380732, using the slower arm's reported case seconds per file.
  const weights = count === 6
    ? loadShardWeights(readFileSync(new URL('./colab-parity-shard-weights.json', import.meta.url), 'utf8'))
    : undefined;
  return splitAcceptanceFiles(listAcceptanceFiles(), count, weights)
    .map(({ files }) => files.map((file) => 'acceptance/' + file));
}
// Each declared skip is keyed to its exact case and to the annotation that
// skips it. mockup-load.spec.ts (#7456) measures only when COLAB_PERF_DIR
// names its output, which no CI job sets, so both arms skip it alike.
const mockupLoad = 'Set COLAB_PERF_DIR to measure';
const declaredSkips = new Map([
  [['acceptance/ask.spec.ts', 'acceptance', 'Ask agent real-binary acceptance (#1110)',
    'a held grant shows held until local approval, then accepted (waits for a Remote-provided hold fixture; held is covered by unit tests)'],
  { type: 'fixme' }],
  [['acceptance/mockup-load.spec.ts', 'acceptance', 'a page of 1 mockup: open, open again and full screen'],
    { type: 'skip', description: mockupLoad }],
  [['acceptance/mockup-load.spec.ts', 'acceptance', 'a page of 5 mockups: open, open again and full screen'],
    { type: 'skip', description: mockupLoad }],
].map(([identity, reason]) => [JSON.stringify(identity), reason]));

// How many acceptance cases every complete run skips on each arm.
export const declaredSkipCount = declaredSkips.size;

function declaredSkip(identity, annotations) {
  const reason = declaredSkips.get(identity);
  return reason !== undefined && Array.isArray(annotations) &&
    annotations.some((note) => note?.type === reason.type && note?.description === reason.description);
}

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
        const expected = declaredSkip(identity, test.annotations) ? 'skipped' : 'passed';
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

function identityDigest(items) {
  return createHash('sha256').update(JSON.stringify([...items].sort())).digest('hex');
}

export function plan(discovery, shard, count) {
  const { cases, files } = identities(discovery, false);
  const allFiles = new Set(listAcceptanceFiles().map((file) => 'acceptance/' + file));
  const expectedCounts = acceptanceCasesPerShard(count);
  const assignments = acceptancePartitions(count);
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
    foundCounts.every((found, index) => found === expectedCounts[index]),
    'Acceptance counts for ' + count + ' shards changed to ' + foundCounts.join('/') +
      '. Inspect the Playwright discovery list, then update counts in go/scripts/colab-parity-identities.mjs.'
  );
  for (const identity of declaredSkips.keys()) {
    requireShape(cases.get(identity) === 'skipped', 'A declared acceptance skip was not discovered with its reason');
  }
  requireShape(selected[shard - 1], 'Invalid acceptance shard');
  return { selected: selected[shard - 1], discoverySha256: identityDigest(cases.keys()) };
}

export function verify(expected, report, receipt) {
  requireShape(receipt.state === 'completed' && receipt.exitCode === 0, 'Acceptance child did not complete successfully');
  requireShape(Array.isArray(expected) && expected.length > 0, 'Missing or empty identity plan');
  const selected = new Set(expected);
  requireShape(selected.size === expected.length, 'Duplicate case identity in the plan');
  const { cases } = identities(report, true);
  equalSets(selected, new Set(cases.keys()), 'Executed acceptance identities differ from discovery');
  const skipped = [...cases.values()].filter((expected) => expected === 'skipped').length;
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
    identitySha256: identityDigest(cases.keys()),
  };
}

if (process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1])) {
  try {
    const [command, file, report, receipt] = process.argv.slice(2);
    if (command === 'files') {
      const files = acceptancePartitions(Number(report))[Number(file) - 1];
      requireShape(files?.length, 'Invalid or empty acceptance shard');
      console.log(files.join(' '));
    } else if (command === 'plan') {
      console.log(JSON.stringify(plan(read(file, 'discovery report'), Number(report), Number(receipt))));
    } else if (command === 'verify') {
      const execution = read(receipt, 'execution receipt');
      const { selected, discoverySha256 } = read(file, 'identity plan');
      requireShape(/^[a-f0-9]{64}$/.test(discoverySha256 ?? ''), 'Missing discovery digest');
      const proof = verify(selected, read(report, 'test report'), execution);
      console.log(JSON.stringify({
        ...proof,
        discoverySha256,
        arm: process.env.PARITY_ARM,
        shard: Number(process.env.PARITY_SHARD) || undefined,
        sha: process.env.GITHUB_SHA,
        runId: process.env.GITHUB_RUN_ID,
        exitCode: execution.exitCode,
      }));
    } else {
      throw new Error('Expected files, plan, or verify');
    }
  } catch (error) {
    // Raw report excerpts and attachment paths remain private.
    console.error(error.message);
    process.exitCode = 1;
  }
}
