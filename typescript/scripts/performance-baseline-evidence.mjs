import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

const FILE = '/workspace/typescript/test/e2e/performance-baseline.e2e.test.ts';
const CASE =
  'TMT performance baseline measures fresh CLI processes against observable output, state, and tmux fan-out';
const CLI = '/workspace/go/bin/tmt';

/**
 * The suite skips this case unless TMT_PERFORMANCE_BASELINE=1, and a skipped run exits 0. Require
 * that Vitest's JSON report holds only this case, passed, and that the output holds its one latency
 * report, for the image's own CLI. A second report means a rerun after a failed cleanup.
 */
export function validateBaselineEvidence(result, output) {
  const files = result.testResults ?? [];
  const cases = files.flatMap((file) =>
    (file.assertionResults ?? []).map((test) => [file.name, test.fullName, test.status])
  );
  if (
    result.success !== true ||
    result.numTotalTests !== 1 ||
    result.numPassedTests !== 1 ||
    files.length !== 1 ||
    JSON.stringify(cases) !== JSON.stringify([[FILE, CASE, 'passed']])
  )
    throw new Error(`Expected exactly one passed baseline case, found ${JSON.stringify(cases)}.`);
  const reports = [...output.matchAll(/^TMT_PERFORMANCE_BASELINE (.*)$/gm)];
  if (reports.length !== 1)
    throw new Error(`Expected exactly one latency report, found ${reports.length}.`);
  const report = JSON.parse(reports[0][1]);
  if (
    report.benchmark !== 'tmt-performance-baseline' ||
    report.executables?.cli?.executable !== CLI ||
    report.executables.peer?.executable !== CLI
  )
    throw new Error(`The latency report does not measure ${CLI}.`);
  return `Performance baseline: 1 of 1 case passed with ${CLI}.`;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [result, output] = process.argv.slice(2);
  console.log(
    validateBaselineEvidence(JSON.parse(readFileSync(result, 'utf8')), readFileSync(output, 'utf8'))
  );
}
