import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import { BATCH_LIMIT_MS, decideColabBatch, redColabReport } from '../../scripts/colab-batch.mjs';

const MINUTE = 60_000;
const sha = (n: number) => n.toString(16).padStart(40, '0');
// Commit n merged at minute n; main's history is newest first.
const history = (head: number) =>
  Array.from({ length: head + 1 }, (_, index) => {
    const n = head - index;
    return { sha: sha(n), at: n * MINUTE, subject: `feat: change ${n} (#${100 + n})` };
  });
const run = (id: number, commit: number, fields: Record<string, unknown> = {}) => ({
  id,
  display_title: `Colab pinned release cut ${sha(commit)}`,
  head_sha: sha(commit),
  head_branch: 'main',
  event: 'workflow_dispatch',
  path: '.github/workflows/colab-browser.yml',
  status: 'completed',
  conclusion: 'success',
  run_attempt: 1,
  html_url: `https://github.test/runs/${id}`,
  ...fields,
});
const ci = (conclusion: string | null, status = 'completed') => ({ id: 1, status, conclusion });

// Every commit but the ones in `docs` affects the browser suites.
const decide = ({
  head = 3,
  runs = [run(1, 0)],
  ciRuns = [ci('success')],
  docs = [] as number[],
  minute = undefined as number | undefined,
}) =>
  decideColabBatch({
    history: history(head),
    runs,
    ciRuns,
    now: (minute ?? head) * MINUTE,
    affects: (base, to) => {
      for (let n = parseInt(base, 16) + 1; n <= parseInt(to, 16); n += 1)
        if (!docs.includes(n)) return true;
      return false;
    },
  });
const moving = [ci(null, 'in_progress')];

describe('the Colab batch run decision (#8829)', () => {
  it('runs the newest head once main is quiet, and a failed CI is quiet too', () => {
    expect(decide({})).toMatchObject({ action: 'dispatch', sha: sha(3) });
    expect(decide({ ciRuns: [ci('failure')] })).toMatchObject({ action: 'dispatch' });
  });

  it('waits while main is still moving', () => {
    for (const ciRuns of [moving, [ci('cancelled')], []])
      expect(decide({ ciRuns, minute: 10 })).toEqual({
        action: 'wait',
        reason: 'main is still moving',
      });
  });

  it('runs at the limit, counted from the first untested merge that affects the suites', () => {
    const due = 1 + BATCH_LIMIT_MS / MINUTE;
    expect(decide({ ciRuns: moving, minute: due - 1 }).action).toBe('wait');
    expect(decide({ ciRuns: moving, minute: due })).toMatchObject({
      action: 'dispatch',
      sha: sha(3),
    });
    // A docs-only first merge does not start the clock.
    expect(decide({ ciRuns: moving, docs: [1], minute: due }).action).toBe('wait');
    expect(decide({ ciRuns: moving, docs: [1], minute: due + 1 }).action).toBe('dispatch');
  });

  it('runs nothing when the head is tested or no untested merge affects the suites', () => {
    expect(decide({ runs: [run(1, 3)] }).action).toBe('wait');
    expect(decide({ docs: [1, 2, 3], minute: 1000 }).action).toBe('wait');
  });

  it('leaves one follow-up for merges during a run, never a queue', () => {
    const during = run(2, 1, { status: 'in_progress', conclusion: null });
    expect(decide({ runs: [run(1, 0), during], minute: 1000 })).toMatchObject({ action: 'wait' });
    expect(decide({ runs: [run(1, 0), run(2, 1)] })).toMatchObject({
      action: 'dispatch',
      sha: sha(3),
    });
  });

  it('counts a red run as tested, but not a cancelled one', () => {
    expect(decide({ runs: [run(2, 3, { conclusion: 'failure' })] }).action).toBe('wait');
    expect(decide({ runs: [run(2, 3, { conclusion: 'cancelled' }), run(1, 0)] }).action).toBe(
      'dispatch'
    );
    // A run nobody pinned to a commit proves none.
    expect(decide({ runs: [run(2, 3, { display_title: 'manual' }), run(1, 0)] }).action).toBe(
      'dispatch'
    );
  });

  it('forgets no merge when events are lost, however late the next one comes', () => {
    // Nothing is stored: the same facts give the same answer hours later.
    for (const minute of [3, 3000])
      expect(decide({ minute })).toMatchObject({ action: 'dispatch', sha: sha(3) });
    // No tested commit in reach: everything read is untested.
    expect(decide({ runs: [] })).toMatchObject({ action: 'dispatch', sha: sha(3) });
  });
});

describe('the red batch run report (#8829)', () => {
  const report = (runs: ReturnType<typeof run>[]) =>
    redColabReport({ runs, lineage: (from) => history(parseInt(from, 16)) });

  it('names the pull requests since the last green run', () => {
    const text = report([run(1, 1), run(2, 4, { conclusion: 'failure' })]);
    expect(text).toContain(`${sha(4)} is red: https://github.test/runs/2/attempts/1`);
    expect(text).toContain(`Last green: ${sha(1)}. Merged since: #104, #103, #102.`);
  });

  it('says so when no green run is in reach', () => {
    expect(report([run(2, 1, { conclusion: 'failure' })])).toContain('No green full run');
  });

  it('is silent once a later full run is green', () => {
    expect(report([run(2, 4, { conclusion: 'failure' }), run(3, 5)])).toBe('');
    expect(report([])).toBe('');
  });
});

describe('the quiet signal (#8829)', () => {
  const workflow = (name: string) =>
    readFileSync(new URL(`../../../.github/workflows/${name}.yml`, import.meta.url), 'utf8');

  // The batch run reads "CI finished" as "no merge came": that holds only while a push to main
  // cancels the previous main run.
  it('rests on main CI being cancelled by the next push', () => {
    const concurrency = /^concurrency:\n([\s\S]*?)\n\n/m.exec(workflow('ci'))![1];
    expect(concurrency).toContain(
      "github.event_name == 'push' && github.ref == 'refs/heads/main' && 'ci-main-verification'"
    );
    expect(concurrency).toContain(
      "cancel-in-progress: ${{ github.event_name == 'pull_request' || github.event_name == 'push' }}"
    );
    expect(workflow('colab-batch')).toContain('workflows: [CI, Colab browser verification]');
    expect(workflow('ci')).toMatch(/^name: CI$/m);
  });

  it('runs trusted main code, one decision at a time, with writes only where needed', () => {
    const batch = workflow('colab-batch');
    expect(batch).toContain('head_repository.full_name == github.repository');
    expect(batch).toContain('ref: main\n');
    expect(batch).toContain('group: colab-batch\n      cancel-in-progress: false');
    expect(batch).toContain('permissions: {}');
    expect(batch).not.toContain('pull_request');
    expect(batch).not.toContain('contents: write');
  });
});
