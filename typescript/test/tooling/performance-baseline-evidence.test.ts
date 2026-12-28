import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';

const { validateBaselineEvidence } = await import(
  new URL('../../scripts/performance-baseline-evidence.mjs', import.meta.url).href
);
const source = (file: string) => readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');

const cli = { executable: '/workspace/go/bin/tmt', args: [] };
const latency = (executables: object = { cli, peer: cli }) =>
  `TMT_PERFORMANCE_BASELINE ${JSON.stringify({ benchmark: 'tmt-performance-baseline', executables })}`;
const output = (...reports: string[]) =>
  [' RUN  v5', ...reports, ' Tests  1 passed', ''].join('\n');
const result = () => ({
  success: true,
  numTotalTests: 1,
  numPassedTests: 1,
  testResults: [
    {
      name: '/workspace/typescript/test/e2e/performance-baseline.e2e.test.ts',
      assertionResults: [
        {
          fullName:
            'TMT performance baseline measures fresh CLI processes against observable output, state, and tmux fan-out',
          status: 'passed',
        },
      ],
    },
  ],
});

it('accepts the one named case with its one latency report', () => {
  expect(validateBaselineEvidence(result(), output(latency()))).toBe(
    'Performance baseline: 1 of 1 case passed with /workspace/go/bin/tmt.'
  );
});

it.each([
  'no file',
  'no case',
  'skipped',
  'failed',
  'renamed',
  'other file',
  'second case',
  'run error',
])('refuses a result with %s', (kind) => {
  const report = result();
  const [file] = report.testResults;
  const [test] = file.assertionResults;
  if (kind === 'no file') report.testResults = [];
  if (kind === 'no case') file.assertionResults = [];
  if (kind === 'skipped') test.status = 'skipped';
  if (kind === 'failed') test.status = 'failed';
  if (kind === 'renamed') test.fullName += ' again';
  if (kind === 'other file') file.name = file.name.replace('performance-baseline', 'smoke');
  if (kind === 'second case') file.assertionResults.push({ ...test });
  if (kind === 'run error') report.success = false;
  expect(() => validateBaselineEvidence(report, output(latency()))).toThrow(
    'Expected exactly one passed baseline case'
  );
});

it('refuses a missing, repeated, cut or foreign latency report', () => {
  const refuse = (...reports: string[]) =>
    expect(() => validateBaselineEvidence(result(), output(...reports)));
  refuse().toThrow('Expected exactly one latency report, found 0.');
  refuse(latency(), latency()).toThrow('Expected exactly one latency report, found 2.');
  refuse(latency().slice(0, -1)).toThrow(SyntaxError);
  const other = { executable: '/usr/bin/tmt', args: [] };
  refuse(latency({ cli: other, peer: cli })).toThrow('does not measure /workspace/go/bin/tmt');
  refuse(latency({ cli, peer: other })).toThrow('does not measure /workspace/go/bin/tmt');
});

it('names the case that the suite declares, once', () => {
  const suite = source('typescript/test/e2e/performance-baseline.e2e.test.ts');
  const { testResults } = result();
  const [, group] = /baselineSuite\('([^']+)'/.exec(suite)!;
  const titles = [...suite.matchAll(/^ +it\(\n +'([^']+)'/gm)].map((match) => match[1]);
  expect(suite.match(/\bit(?:\.\w+)?\(/g)).toHaveLength(1);
  expect(titles.map((title) => `${group} ${title}`)).toEqual([
    testResults[0].assertionResults[0].fullName,
  ]);
});

it('runs the baseline in one isolated Docker job, on manual dispatches only', () => {
  const workflow = source('.github/workflows/go.yml');
  const job = workflow.split('\n  performance-baseline:\n')[1].split(/\n {2}[a-z-]+:\n/)[0];
  expect(job.match(/^ {4}if: .*$/gm)).toEqual([
    "    if: ${{ github.event_name == 'workflow_dispatch' && !inputs.release_prepare }}",
  ]);
  expect(job).not.toMatch(/continue-on-error|\n {4}strategy:|TMT_TEST_CLI/);
  const order = [
    '--file typescript/test/e2e/Dockerfile .\n',
    'set -euo pipefail\n',
    'docker run --rm --init --network none \\\n',
    '--env TMT_PERFORMANCE_BASELINE=1 ',
    '--config test/e2e/vitest.config.ts test/e2e/performance-baseline.e2e.test.ts \\\n',
    '--reporter=default --reporter=json --outputFile.json=/evidence/results.json 2>&1 | tee "$evidence/output.log"\n',
    'node typescript/scripts/performance-baseline-evidence.mjs "$evidence/results.json" "$evidence/output.log" |',
  ].map((part) => job.indexOf(part));
  expect(order[0]).toBeGreaterThan(0);
  expect(order).toEqual([...order].sort((left, right) => left - right));
  expect(workflow.split('TMT_PERFORMANCE_BASELINE')).toHaveLength(2);
});
