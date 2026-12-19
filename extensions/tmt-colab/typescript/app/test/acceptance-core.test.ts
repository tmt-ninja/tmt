import { execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import type { Suite } from '@playwright/test/reporter';
import { expect, it, vi } from 'vite-plus/test';
import CoreGate from '../acceptance/harness/core-gate.js';
import {
  listAcceptanceFiles,
  loadShardWeights,
  longestFirst,
} from '../../../../../typescript/scripts/colab-acceptance-shards.mjs';

type Listing = {
  file?: string;
  suites?: Listing[];
  specs?: { title: string; tests: { projectName: string }[] }[];
};

it('queues whole acceptance files longest first without changing any case', () => {
  const cli = createRequire(import.meta.url).resolve('@playwright/test/cli');
  function discover(ordered: boolean): Listing[] {
    const output = execFileSync(
      process.execPath,
      [
        cli,
        'test',
        '--config',
        'playwright.acceptance.config.ts',
        '--project=acceptance',
        '--list',
        '--reporter=json',
        ordered ? '--workers=2' : '--workers=1',
      ],
      {
        cwd: new URL('../', import.meta.url),
        encoding: 'utf8',
        timeout: 12_000,
        env: {
          ...process.env,
          TMT_ACCEPTANCE_LONGEST_FIRST: ordered ? '1' : '',
          PLAYWRIGHT_JSON_OUTPUT_FILE: '',
          PLAYWRIGHT_JSON_OUTPUT_NAME: '',
        },
      },
    );
    return JSON.parse(output).suites;
  }
  const ordered = discover(true);
  expect(ordered.map((suite) => suite.file)).toEqual(
    longestFirst(listAcceptanceFiles(), loadShardWeights()).map((file) => `acceptance/${file}`),
  );
  const inventory = (suites: Listing[]) =>
    suites
      .map((suite) => [suite.file, journeys(suite)])
      .sort(([a], [b]) => String(a).localeCompare(String(b)));
  expect(inventory(ordered)).toEqual(inventory(discover(false)));
}, 30_000);

function journeys(suite: Listing): { title: string; project: string }[] {
  return [
    ...(suite.specs ?? []).flatMap((spec) =>
      spec.tests.map((test) => ({ title: spec.title, project: test.projectName })),
    ),
    ...(suite.suites ?? []).flatMap(journeys),
  ];
}

it('discovers five shared and five isolated core journeys and rejects incomplete or slow runs', async () => {
  // Use actual discovery, without global setup, native services or a browser.
  const cli = createRequire(import.meta.url).resolve('@playwright/test/cli');
  const listing = execFileSync(
    process.execPath,
    [cli, 'test', '--config', 'playwright.core.config.ts', '--list', '--reporter=json'],
    {
      cwd: new URL('../', import.meta.url),
      encoding: 'utf8',
      env: { ...process.env, PLAYWRIGHT_JSON_OUTPUT_FILE: '', PLAYWRIGHT_JSON_OUTPUT_NAME: '' },
    },
  );
  const cases = journeys(JSON.parse(listing));
  expect(cases).toHaveLength(10);
  for (const project of ['core-pages', 'core-isolated'])
    expect(cases.filter((item) => item.project === project)).toHaveLength(5);

  const passed = { status: 'passed' };
  const tests = cases.map(({ title }) => ({ title, results: [passed] }));
  async function verdict(rows: typeof tests, duration = 270_000) {
    const gate = new CoreGate();
    gate.onBegin({}, { allTests: () => rows } as Suite);
    return (
      (await gate.onEnd({ status: 'passed', startTime: new Date(), duration }))?.status ?? 'passed'
    );
  }
  expect(await verdict(tests)).toBe('passed');
  const error = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    expect(await verdict(tests, 270_001)).toBe('failed');
    expect(await verdict(tests.slice(1))).toBe('failed');
    expect(await verdict([...tests, tests[0]])).toBe('failed');
    for (const results of [[{ status: 'skipped' }], [{ status: 'failed' }, passed]])
      expect(await verdict([{ ...tests[0], results }, ...tests.slice(1)])).toBe('failed');
  } finally {
    error.mockRestore();
  }
});
