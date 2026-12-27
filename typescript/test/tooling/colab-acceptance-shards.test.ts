import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import model from '../../../extensions/tmt-colab/typescript/app/acceptance/shard-weights.json' with { type: 'json' };
import { describe, expect, it } from 'vite-plus/test';
import {
  ACCEPTANCE_SHARDS,
  acceptanceShardFiles,
  listAcceptanceFiles,
  loadShardWeights,
  SMOKE_CASES,
  smokeSelection,
  splitAcceptanceFiles,
} from '../../scripts/colab-acceptance-shards.mjs';

const { acceptanceDeadline } = await import(
  new URL('../../scripts/colab-acceptance-run.mjs', import.meta.url).href
);
const { runPackedCommand } = await import(
  new URL('../../scripts/packed-command.mjs', import.meta.url).href
);
const repository = fileURLToPath(new URL('../../../', import.meta.url));
const acceptance = 'extensions/tmt-colab/typescript/app/acceptance';

describe('Pages acceptance shards', () => {
  const files = listAcceptanceFiles();
  it('requires an explicit publication hold decision for every acceptance spec', async () => {
    const { SPEC_HOLDS } = await import(
      new URL('../../scripts/publication-colab.mjs', import.meta.url).href
    );
    for (const file of files) {
      const holds = SPEC_HOLDS['acceptance/' + file];
      expect(holds, file).toContain('page');
      if (holds.length > 1) expect(holds, file).toContain('remote');
    }
  });
  const weights = loadShardWeights();
  const sorted = (list: readonly string[]) => [...list].sort();

  it('puts every spec file in exactly one shard, for any shard count', () => {
    expect(files.length).toBeGreaterThan(30);
    for (const count of [1, 2, 3, 5]) {
      const shards = splitAcceptanceFiles(files, count, weights);
      expect(shards, `count ${count}`).toHaveLength(count);
      expect(sorted(shards.flatMap((shard) => shard.files)), `count ${count}`).toEqual(files);
    }
    // The split CI actually runs, as the filters Playwright takes.
    const filters = Array.from({ length: ACCEPTANCE_SHARDS }, (_, index) =>
      acceptanceShardFiles(index + 1, ACCEPTANCE_SHARDS)
    );
    expect(sorted(filters.flat())).toEqual(files.map((file) => `acceptance/${file}`));
    expect(ACCEPTANCE_SHARDS).toBe(8);
  });

  it('finds every spec file Playwright would run, with none hidden in a subdirectory', () => {
    const tracked = runPackedCommand('git', ['ls-files', '-z', '--', acceptance], {
      cwd: repository,
      env: process.env,
    })
      .split('\0')
      .filter((file: string) => file.endsWith('.spec.ts'));
    expect(tracked.map((file: string) => path.relative(acceptance, file)).sort()).toEqual(files);
  });

  it('is deterministic and keeps each shard sorted by name', () => {
    const once = splitAcceptanceFiles(files, 2, weights);
    expect(splitAcceptanceFiles([...files].reverse(), 2, weights)).toEqual(once);
    for (const shard of once) expect(shard.files).toEqual(sorted(shard.files));
  });

  it('balances the measured weights, which Playwright by-count sharding did not', () => {
    for (const [count, bound] of [
      [2, 1.05],
      [3, 1.5],
    ] as const) {
      const seconds = splitAcceptanceFiles(files, count, weights).map((shard) => shard.seconds);
      expect(Math.max(...seconds) / Math.min(...seconds), `count ${count}`).toBeLessThan(bound);
    }
    expect(model.modelErrorSeconds).toBeGreaterThanOrEqual(0);
    const split = splitAcceptanceFiles(files, ACCEPTANCE_SHARDS, weights);
    for (const [index, shard] of split.entries()) {
      const cutoff = acceptanceDeadline(1, index + 1) / 1000 - 1;
      const elapsed =
        model.setupSeconds + model.jobOverheadSeconds + shard.seconds + model.modelErrorSeconds;
      expect(
        cutoff - elapsed,
        `Shard ${index + 1}: refit the weights or add a shard`
      ).toBeGreaterThanOrEqual(120);
      expect(acceptanceShardFiles(index + 1, ACCEPTANCE_SHARDS)).toEqual(
        shard.files.map((file) => `acceptance/${file}`)
      );
    }
  });

  it('gives a file with no weight the default weight and still places it', () => {
    const withNew = [...files, 'brand-new.spec.ts'];
    const shards = splitAcceptanceFiles(withNew, 2, weights);
    expect(sorted(shards.flatMap((shard) => shard.files))).toEqual(sorted(withNew));
    const total = shards.reduce((sum, shard) => sum + shard.seconds, 0);
    const known = files.reduce(
      (sum, file) => sum + (weights.files[file] ?? weights.defaultSeconds),
      0
    );
    expect(total).toBe(known + weights.defaultSeconds);
  });

  it('keeps no weight for a file that no longer exists and refuses unusable weights', () => {
    expect(Object.keys(weights.files).filter((file) => !files.includes(file))).toEqual([]);
    expect(() => loadShardWeights('{"defaultSeconds":0,"files":{}}')).toThrow(/positive/);
    expect(() => loadShardWeights('{"defaultSeconds":5,"files":{"a.spec.ts":-1}}')).toThrow(
      /positive/
    );
    expect(() => splitAcceptanceFiles(files, 0, weights)).toThrow(/positive integer/);
    expect(() => acceptanceShardFiles(9, 8)).toThrow(/between 1 and/);
  });

  it('names one existing case per smoke flow and filters to exactly those', () => {
    const { files: chosen, grep } = smokeSelection();
    expect(chosen).toEqual([
      'acceptance/open-launch.spec.ts',
      'acceptance/page-save.spec.ts',
      'acceptance/discussion.spec.ts',
      'acceptance/ask.spec.ts',
      'acceptance/short-links.spec.ts',
    ]);
    const pattern = new RegExp(grep);
    for (const [file, title] of SMOKE_CASES) {
      // Playwright greps "project path describe title", the path from the config's directory.
      expect(`acceptance acceptance/${file} Some describe (#1) ${title}`).toMatch(pattern);
      expect(`acceptance acceptance/${file} ${title}`).toMatch(pattern);
      expect(`acceptance acceptance/${file} ${title} on a phone`).not.toMatch(pattern);
      expect(`acceptance acceptance/other-${file} ${title}`).not.toMatch(pattern);
    }
    const [file, title] = SMOKE_CASES[0];
    for (const source of [
      '',
      `test('${title}', a);\ntest('${title}', b);`,
      `test('${title} x', a)`,
    ])
      expect(() => smokeSelection([[file, title]], () => source)).toThrow('exactly once');
  });

  it('is what the workflow runs, and its command line carries no unquoted path', () => {
    const workflow = readFileSync(
      path.join(repository, '.github/workflows/page-browser.yml'),
      'utf8'
    );
    // The listing is assigned first under `set -e`, so a failing script fails the step, and an empty
    // list is refused: with no filters Playwright would run the whole suite in every shard.
    expect(workflow).toContain('set -euo pipefail\n');
    expect(workflow).toContain(
      'shard_files="$(node scripts/colab-acceptance-shards.mjs ${{ matrix.shard }} 8)"'
    );
    const acceptanceJob = workflow.split('\n  colab-acceptance:\n')[1];
    expect(acceptanceJob).toContain('read -r -a files <<< "$shard_files"');
    expect(acceptanceJob).toContain('if [ "${#files[@]}" -eq 0 ]; then');
    expect(files.every((file) => /^[a-z0-9-]+\.spec\.ts$/.test(file))).toBe(true);
  });
});
