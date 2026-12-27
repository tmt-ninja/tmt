import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import { BATCH_LIMIT_MS, decideColabBatch, redColabReport } from '../../scripts/colab-batch.mjs';

const MINUTE = 60_000;
const sha = (n: number) => n.toString(16).padStart(40, '0');
// Commit n landed on main at minute n; main's history is newest first.
const history = (head: number) =>
  Array.from({ length: head + 1 }, (_, index) => {
    const n = head - index;
    return { sha: sha(n), subject: `feat: change ${n} (#${100 + n})` };
  });
const run = (id: number, commit: number, fields: Record<string, unknown> = {}) => ({
  id,
  display_title: `Pages pinned release cut ${sha(commit)}`,
  head_sha: sha(commit),
  head_branch: 'main',
  event: 'workflow_dispatch',
  path: '.github/workflows/page-browser.yml',
  status: 'completed',
  conclusion: 'success',
  run_attempt: 1,
  html_url: `https://github.test/runs/${id}`,
  ...fields,
});
// The push CI run of commit n, created when it landed.
const push = (n: number, conclusion: string | null = 'success', status = 'completed') => ({
  id: n + 1,
  head_sha: sha(n),
  created_at: new Date(n * MINUTE).toISOString(),
  status,
  conclusion,
});

// Every commit but the ones in `docs` affects the browser suites.
const decide = ({
  head = 3,
  runs = [run(1, 0)],
  last = 'success' as string | null,
  status = 'completed',
  pushed = undefined as number[] | undefined,
  docs = [] as number[],
  later = [] as ReturnType<typeof push>[],
  minute = undefined as number | undefined,
}) =>
  decideColabBatch({
    history: history(head),
    runs,
    // Every commit was its own push unless `pushed` names the pushes' heads.
    pushes: [
      ...(pushed ?? Array.from({ length: head + 1 }, (_, n) => n)).map((n) =>
        n === head ? push(n, last, status) : push(n)
      ),
      ...later,
    ],
    now: (minute ?? head) * MINUTE,
    affects: (base, to) => {
      for (let n = parseInt(base, 16) + 1; n <= parseInt(to, 16); n += 1)
        if (!docs.includes(n)) return true;
      return false;
    },
  });
const moving = { last: null, status: 'in_progress' };

describe('the Pages batch run decision (#8829)', () => {
  it('runs the newest head once main is quiet, and a failed CI is quiet too', () => {
    expect(decide({})).toMatchObject({ action: 'dispatch', sha: sha(3) });
    expect(decide({ last: 'failure' })).toMatchObject({ action: 'dispatch' });
  });

  it('waits while main is still moving', () => {
    for (const state of [moving, { last: 'cancelled' }, { pushed: [] }])
      expect(decide({ ...state, minute: 10 })).toEqual({
        action: 'wait',
        reason: 'main is still moving',
      });
  });

  it('takes no finished run behind the head for quiet (#9007)', () => {
    // Many merges in a row: earlier runs finished, the newest still waits.
    expect(decide({ head: 5, last: null, status: 'pending', minute: 10 }).action).toBe('wait');
    // One merge during a run, pushed after this checkout: the head's finished run is not quiet.
    expect(decide({ later: [push(4, null, 'pending')], minute: 10 }).action).toBe('wait');
    // A red run behind the head, then the head's own result.
    const red = { head: 3, pushed: [0, 2, 3], minute: 10 };
    expect(decide({ ...red, last: null, status: 'in_progress' }).action).toBe('wait');
    expect(decide(red)).toMatchObject({ action: 'dispatch', sha: sha(3) });
  });

  it('runs at the limit, counted from the first untested merge that affects the suites', () => {
    const due = 1 + BATCH_LIMIT_MS / MINUTE;
    expect(decide({ ...moving, minute: due - 1 }).action).toBe('wait');
    expect(decide({ ...moving, minute: due })).toMatchObject({
      action: 'dispatch',
      sha: sha(3),
    });
    // A docs-only first merge does not start the clock.
    expect(decide({ ...moving, docs: [1], minute: due }).action).toBe('wait');
    expect(decide({ ...moving, docs: [1], minute: due + 1 }).action).toBe('dispatch');
  });

  it('counts the limit from the push that landed the merge, not from the commit', () => {
    // Commits 1 to 3 landed together with the push of commit 3.
    const together = { ...moving, pushed: [0, 3] };
    const due = 3 + BATCH_LIMIT_MS / MINUTE;
    expect(decide({ ...together, minute: due - 1 }).action).toBe('wait');
    expect(decide({ ...together, minute: due }).action).toBe('dispatch');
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

  // A push leaves the running main run alone and replaces only the waiting one, so a finished
  // head run means no merge came while it waited and ran.
  it('rests on main CI finishing, with one run waiting per group (#9007)', () => {
    const concurrency = /^concurrency:\n([\s\S]*?)\n\n/m.exec(workflow('ci'))![1];
    expect(concurrency).toContain(
      "github.event_name == 'push' && github.ref == 'refs/heads/main' && 'ci-main-verification'"
    );
    expect(concurrency).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
    expect(workflow('page-batch')).toContain('workflows: [CI, Pages browser verification]');
    expect(workflow('ci')).toMatch(/^name: CI$/m);
  });

  it('binds both scheduled failure selectors and the batch trigger to the live workflows', () => {
    const browser = workflow('page-browser');
    const batch = workflow('page-batch');
    const reporter = workflow('report-scheduled-failure');
    expect(browser).toMatch(/^name: Pages browser verification$/m);
    expect(batch).toMatch(/^name: Pages batch run$/m);
    expect(batch).toContain(
      "github.event.workflow_run.path == '.github/workflows/page-browser.yml'"
    );
    for (const [source, marker] of [
      [browser, 'nightly-colab-stress'],
      [batch, 'colab-batch-red'],
    ]) {
      const title = /^name: (.+)$/m.exec(source)![1];
      expect(source).toContain('uses: ./.github/workflows/report-scheduled-failure.yml');
      const selected = reporter.split('\n').filter((line) => line.trim().startsWith(`'${title}')`));
      expect(selected).toHaveLength(1);
      expect(selected[0]).toContain(`<!-- ${marker} -->`);
    }
  });

  it('runs trusted main code, one decision at a time, with writes only where needed', () => {
    const batch = workflow('page-batch');
    expect(batch).toContain('head_repository.full_name == github.repository');
    expect(batch).toContain('ref: main\n');
    expect(batch).toContain('group: colab-batch\n      cancel-in-progress: false');
    expect(batch).toContain('permissions: {}');
    expect(batch).not.toContain('pull_request');
    expect(batch).not.toContain('contents: write');
  });
});
