import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import {
  enqueueDeferred,
  mainCadence,
  releaseMode,
  resumeDeferred,
} from '../../scripts/release-mode.mjs';

const script = fileURLToPath(new URL('../../scripts/release-mode.mjs', import.meta.url));
const MAIN = 'refs/heads/main';
const BRANCH = 'refs/heads/feature';

describe('release run mode', () => {
  it.each(['workflow_run', 'schedule'])('makes %s live on main with no App dependency', (event) => {
    expect(releaseMode({ event, ref: MAIN }).live).toBe(true);
  });
  it('lets a dispatch choose without silently falling back', () => {
    expect(releaseMode({ event: 'workflow_dispatch', ref: MAIN, dryRun: 'true' }).live).toBe(false);
    expect(releaseMode({ event: 'workflow_dispatch', ref: MAIN, dryRun: 'false' }).live).toBe(true);
  });
  it('is live only on main for every supported event', () => {
    for (const ref of [BRANCH, 'refs/pull/1/merge', 'refs/tags/v1', '', undefined]) {
      for (const event of ['workflow_run', 'schedule', 'workflow_dispatch']) {
        expect(() => releaseMode({ event, ref, dryRun: 'false' })).toThrow(
          'only allowed on refs/heads/main'
        );
      }
    }
    expect(releaseMode({ event: 'workflow_dispatch', ref: BRANCH, dryRun: 'true' }).live).toBe(
      false
    );
  });
  it('refuses a dispatch without a boolean dry_run and unsupported events', () => {
    for (const dryRun of [undefined, '', 'yes', 'True'])
      expect(() => releaseMode({ event: 'workflow_dispatch', ref: MAIN, dryRun })).toThrow(
        'needs dry_run to be true or false'
      );
    for (const event of ['push', 'pull_request', 'merge_group', ''])
      expect(() => releaseMode({ event, ref: MAIN })).toThrow('does not start on');
  });
});

const NOW = Date.parse('2026-10-04T12:00:00Z');
const cadenceInputs = { repository: 'pj-tmt/tmt', token: 'test-token', runId: '999', now: NOW };
function workflowRun(id = 1, ageMinutes = 10, event = 'schedule') {
  return {
    id,
    event,
    head_branch: 'main',
    status: 'completed',
    conclusion: 'success' as string | null,
    run_attempt: 1,
    run_started_at: new Date(NOW - ageMinutes * 60_000).toISOString(),
    display_title: 'Release cut (live dispatch)',
  };
}
function pushJobs(admitted: boolean) {
  return {
    total_count: 1,
    jobs: [
      {
        name: 'Cut releases from main',
        steps: [{ name: 'Admit live release cut', conclusion: admitted ? 'success' : 'skipped' }],
      },
    ],
  };
}

describe('push cut cadence admission', () => {
  function gate(runs: ReturnType<typeof workflowRun>[], jobs = pushJobs(true)) {
    const calls: string[] = [];
    const mode = mainCadence(cadenceInputs, (executable, args, options) => {
      expect(executable).toBe('gh');
      expect(args.slice(-2)).toEqual(['--method', 'GET']);
      expect(options.env.GH_TOKEN).toBe('test-token');
      calls.push(args[1]);
      return JSON.stringify(
        args[1].includes('/jobs?') ? jobs : { total_count: runs.length, workflow_runs: runs }
      );
    });
    return { mode, calls };
  }

  it.each(['schedule', 'workflow_dispatch', 'workflow_run'])(
    'skips after a recent live %s cut',
    (event) => {
      expect(gate([workflowRun(1, 54, event)]).mode).toEqual({ live: false, reason: 'cadence' });
    }
  );
  it.each([55, 56, 120])('admits a push when the last live start is %s minutes old', (age) => {
    expect(gate([workflowRun(1, age)]).mode.live).toBe(true);
  });
  it('admits the first cut and excludes the current run from its own history', () => {
    expect(gate([]).mode.live).toBe(true);
    expect(gate([workflowRun(999, 0, 'workflow_run')]).mode.live).toBe(true);
  });
  it('does not count dry dispatches or pushes skipped by cadence', () => {
    const dry = {
      ...workflowRun(2, 1, 'workflow_dispatch'),
      display_title: 'Release cut (dry dispatch)',
    };
    expect(gate([dry, workflowRun(3, 60, 'workflow_run')]).mode.live).toBe(true);
    const skipped = gate([workflowRun(4, 1, 'workflow_run')], pushJobs(false));
    expect(skipped.mode.live).toBe(true);
    expect(skipped.calls[1]).toContain('actions/runs/4/attempts/1/jobs?');
    // A skipped push cannot hide an earlier live cut still inside the interval.
    expect(
      gate([workflowRun(4, 1, 'workflow_run'), workflowRun(5, 30)], pushJobs(false)).mode.live
    ).toBe(false);
  });
  it('counts failed admitted attempts, but not a pending run that has not started', () => {
    expect(gate([{ ...workflowRun(), conclusion: 'failure' }]).mode.live).toBe(false);
    expect(gate([{ ...workflowRun(), status: 'queued' }]).mode.live).toBe(true);
  });
  it('fails closed on unknown recent dispatch mode, but not expired legacy history', () => {
    const legacy = { ...workflowRun(1, 1, 'workflow_dispatch'), display_title: 'Release' };
    expect(() => gate([legacy])).toThrow('no dry/live mode evidence');
    expect(gate([{ ...legacy, run_started_at: workflowRun(1, 60).run_started_at }]).mode.live).toBe(
      true
    );
  });
  it('does not depend on API ordering to find a recent live cut', () => {
    expect(gate([workflowRun(1, 70), workflowRun(2, 5)]).mode.live).toBe(false);
  });
  it('fails closed on REST errors, including admission job reads', () => {
    expect(() =>
      mainCadence(cadenceInputs, () => {
        throw new Error('API unavailable');
      })
    ).toThrow('Release cadence history unavailable; refusing live main cut: API unavailable');
    expect(() =>
      mainCadence(cadenceInputs, (_exe, args) => {
        if (args[1].includes('/jobs?')) throw new Error('job API unavailable');
        return JSON.stringify({
          total_count: 1,
          workflow_runs: [workflowRun(1, 1, 'workflow_run')],
        });
      })
    ).toThrow('refusing live main cut: job API unavailable');
  });
  it.each([
    {},
    { total_count: 1, workflow_runs: [] },
    { total_count: 0, workflow_runs: [workflowRun()] },
    { total_count: 2, workflow_runs: [workflowRun(1, 60), workflowRun(1, 60)] },
    { total_count: 1, workflow_runs: [{ ...workflowRun(), run_started_at: null }] },
  ])('refuses malformed or incomplete history: %j', (response) => {
    expect(() => mainCadence(cadenceInputs, () => JSON.stringify(response))).toThrow(
      'refusing live main cut'
    );
  });
  it('fails closed when a recent push has no admission job evidence', () => {
    expect(() => gate([workflowRun(1, 1, 'workflow_run')], { total_count: 0, jobs: [] })).toThrow(
      'no cut admission evidence'
    );
  });
  it('does not count a cancelled push with a complete zero-job attempt', () => {
    const cancelled = { ...workflowRun(1, 1, 'workflow_run'), conclusion: 'cancelled' };
    const empty = { total_count: 0, jobs: [] };
    expect(gate([cancelled], empty).mode).toEqual({
      live: true,
      reason: 'cadence elapsed',
    });
    // No-job evidence cannot hide another admitted cut inside the cadence window.
    expect(gate([cancelled, workflowRun(2, 30)], empty).mode).toEqual({
      live: false,
      reason: 'cadence',
    });
  });
  it.each([true, false])(
    'uses admission evidence for a cancelled push whose cut job was admitted: %s',
    (admitted) => {
      const cancelled = { ...workflowRun(1, 1, 'workflow_run'), conclusion: 'cancelled' };
      expect(gate([cancelled], pushJobs(admitted)).mode.live).toBe(!admitted);
    }
  );
  it.each(['success', 'failure', null])(
    'refuses a zero-job push whose conclusion is %s',
    (conclusion) => {
      expect(() =>
        gate([{ ...workflowRun(1, 1, 'workflow_run'), conclusion }], { total_count: 0, jobs: [] })
      ).toThrow('no cut admission evidence');
    }
  );
  it.each([
    { total_count: 2, jobs: [...pushJobs(true).jobs, ...pushJobs(true).jobs] },
    { total_count: 1, jobs: [{ ...pushJobs(true).jobs[0], name: 'An unrelated job' }] },
    { total_count: 1, jobs: [] },
    { total_count: 0, jobs: pushJobs(true).jobs },
  ])('refuses ambiguous or incomplete jobs even for a cancelled push: %j', (jobs) => {
    expect(() =>
      gate([{ ...workflowRun(1, 1, 'workflow_run'), conclusion: 'cancelled' }], jobs)
    ).toThrow('refusing live main cut');
  });
  it.each([425, 10_000, 100_000])(
    'does not acquire %s accumulated historical runs',
    (historicalCount) => {
      const calls: string[] = [];
      const mode = mainCadence(cadenceInputs, (_exe, args) => {
        calls.push(args[1]);
        // An unbounded request receives the accumulated history and must fail this control.
        const bounded = decodeURIComponent(args[1]).includes('created=>=2026-10-04T09:00:00.000Z');
        return JSON.stringify({
          total_count: bounded ? 1 : historicalCount,
          workflow_runs: [workflowRun(1, 60)],
        });
      });
      expect(mode.live).toBe(true);
      expect(calls).toHaveLength(1);
    }
  );
  it('follows all pages within the creation window to find a recent start', () => {
    const calls: string[] = [];
    const old = Array.from({ length: 100 }, (_, i) => workflowRun(i + 1, 60));
    const mode = mainCadence(cadenceInputs, (_exe, args) => {
      calls.push(args[1]);
      return JSON.stringify({
        total_count: 101,
        workflow_runs: args[1].endsWith('page=1') ? old : [workflowRun(101, 5)],
      });
    });
    expect(mode.live).toBe(false);
    expect(calls).toHaveLength(2);
    expect(calls[1]).toContain('page=2');
    expect(
      calls.every((call) => decodeURIComponent(call).includes('created=>=2026-10-04T09:00:00.000Z'))
    ).toBe(true);
  });
});

describe('release-mode.mjs', () => {
  function run(environment: Record<string, string>, response?: object | 'error') {
    const directory = mkdtempSync(path.join(os.tmpdir(), 'release-mode-'));
    try {
      const output = path.join(directory, 'output');
      const summary = path.join(directory, 'summary');
      writeFileSync(output, '');
      writeFileSync(summary, '');
      if (response)
        writeExecutable(
          path.join(directory, 'gh'),
          `#!${process.execPath}\n${response === 'error' ? "process.stderr.write('API unavailable\\n'); process.exit(1);" : `console.log(${JSON.stringify(JSON.stringify(response))});`}\n`,
          0o700
        );

      const result = spawnSync('node', [script], {
        encoding: 'utf8',
        env: {
          PATH: `${directory}${path.delimiter}${process.env.PATH ?? ''}`,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: summary,
          ...environment,
        },
        timeout: 10_000,
      });
      return {
        status: result.status,
        stderr: result.stderr,
        output: readFileSync(output, 'utf8'),
        summary: readFileSync(summary, 'utf8'),
      };
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  }

  it.each(['schedule'])('reports automatic %s as live', (event) => {
    const result = run({ EVENT: event, REF: MAIN });
    expect(result.status).toBe(0);
    expect(result.output).toBe('live=true\nreason=hourly cuts and recovery\ndry=false\n');
  });

  it('exits successfully as cadence with no live admission output', () => {
    const result = run(
      {
        EVENT: 'workflow_run',
        REF: MAIN,
        GITHUB_REPOSITORY: 'pj-tmt/tmt',
        GH_TOKEN: 'secret',
        GITHUB_RUN_ID: '999',
      },
      {
        total_count: 1,
        workflow_runs: [{ ...workflowRun(), run_started_at: new Date().toISOString() }],
      }
    );
    expect(result.status).toBe(0);
    expect(result.output).toBe('live=false\nreason=cadence\ndry=false\n');
    expect(result.summary).toContain('Release cut skipped: cadence');
  });
  it('fails closed without any admission output when the REST command fails', () => {
    const result = run(
      {
        EVENT: 'workflow_run',
        REF: MAIN,
        GITHUB_REPOSITORY: 'pj-tmt/tmt',
        GH_TOKEN: 'secret',
        GITHUB_RUN_ID: '999',
      },
      'error'
    );
    expect(result.status).toBe(1);
    expect(result.output).toBe('');
    expect(result.stderr).toContain('refusing live main cut');
    expect(result.stderr).not.toContain('secret');
  });
  it('leaves schedule and manual dispatch independent of cadence API availability', () => {
    for (const environment of [
      { EVENT: 'schedule', REF: MAIN, DRY_RUN: '' },
      { EVENT: 'workflow_dispatch', REF: MAIN, DRY_RUN: 'false' },
      { EVENT: 'workflow_dispatch', REF: MAIN, DRY_RUN: 'true' },
    ]) {
      expect(run(environment, 'error').status).toBe(0);
    }
  });

  it('never reads or prints the App credentials, even when they reach its environment', () => {
    const result = run({
      EVENT: 'schedule',
      REF: MAIN,
      APP_ID: '12345',
      APP_KEY: 'key-material',
      RELEASE_APP_ID: '12345',
      RELEASE_APP_PRIVATE_KEY: 'key-material',
    });
    expect(result.output).toBe('live=true\nreason=hourly cuts and recovery\ndry=false\n');
    expect(result.stderr + result.summary).not.toContain('key-material');
    expect(result.stderr + result.summary).not.toContain('12345');
  });

  it('reports the mode in the run summary and fails a live run that is not allowed', () => {
    const dry = run({ EVENT: 'workflow_dispatch', REF: BRANCH, DRY_RUN: 'true' });
    expect(dry.status).toBe(0);
    expect(dry.summary).toBe('Dry release run: a dry run was requested.\n');
    const elsewhere = run({
      EVENT: 'workflow_dispatch',
      REF: BRANCH,
      DRY_RUN: 'false',
    });
    expect(elsewhere.status).toBe(1);
    expect(elsewhere.output).toBe('');
    expect(elsewhere.stderr).toContain(`not on ${BRANCH}`);
  });
});

describe('deferred release cadence', () => {
  const historyInputs = { ...cadenceInputs, repository: 'tmt-ninja/tmt' };
  const workflowPath = '.github/workflows/release.yml';
  const time = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
  const origin = {
    ...workflowRun(10, 56, 'workflow_run'),
    path: workflowPath,
    created_at: time(56),
  };
  const deferred = {
    ...workflowRun(999, 54, 'workflow_dispatch'),
    path: workflowPath,
    created_at: time(55),
    display_title: 'Release cut (deferred 10/1)',
    actor: { login: 'github-actions[bot]' },
    status: 'in_progress',
    conclusion: null,
  };
  const originInput = {
    ...historyInputs,
    runId: '10',
    attempt: '1',
    event: 'workflow_run',
    ref: MAIN,
  };
  const resumeInput = { ...historyInputs, attempt: '1', origin: '10/1' };
  const originJob = {
    name: 'Cut releases from main',
    conclusion: 'success',
    steps: [
      {
        name: 'Decide whether this run changes anything',
        conclusion: 'success',
        completed_at: time(55),
      },
      { name: 'Admit live release cut', conclusion: 'skipped' },
      { name: 'Request deferred release cut', conclusion: 'success' },
    ],
  };
  const admitted = (minutes: number) => ({
    name: 'Cut releases from main',
    status: 'completed',
    steps: [{ name: 'Admit live release cut', conclusion: 'success', started_at: time(minutes) }],
  });
  function fixture() {
    const state = {
      runs: [origin, deferred] as ReturnType<typeof workflowRun>[],
      visible: true,
      exposeOnDispatch: true,
      hiddenReads: 0,
      missingJobs: 0,
      jobsReads: 0,
      jobsStatus: 404,
      timer: 55,
      branches: [{ type: 'branch', name: 'main' }],
      unreadable: '',
      posts: 0,
      jobs: new Map<string, object[]>([['10/1', [originJob]]]),
    };
    const execute = (_executable: string, args: string[]) => {
      const route = args[1].replace('repos/tmt-ninja/tmt/', '').split('?')[0];
      if (route === state.unreadable) throw new Error('API unavailable');
      if (route === 'environments/release-deferred')
        return JSON.stringify({
          name: 'release-deferred',
          can_admins_bypass: false,
          protection_rules: [
            { type: 'wait_timer', wait_timer: state.timer },
            { type: 'branch_policy' },
          ],
          deployment_branch_policy: { protected_branches: false, custom_branch_policies: true },
        });
      if (route.endsWith('/deployment-branch-policies'))
        return JSON.stringify({
          total_count: state.branches.length,
          branch_policies: state.branches,
        });
      if (route.endsWith('/dispatches')) {
        expect(args).toContain('POST');
        expect(args).toContain('ref=main');
        expect(args).toContain('inputs[deferred_origin]=10/1');
        expect(
          args.some((arg, index) => arg === '-F' && args[index + 1] === 'return_run_details=true')
        ).toBe(true);
        state.posts++;
        state.visible = state.exposeOnDispatch;
        return '{"workflow_run_id":999}';
      }
      if (route === 'actions/workflows/release.yml/runs') {
        const hidden = !state.visible || (state.posts > 0 && state.hiddenReads-- > 0);
        const runs = hidden ? state.runs.filter(({ id }) => id !== 999) : state.runs;
        return JSON.stringify({ total_count: runs.length, workflow_runs: runs });
      }
      const request = /^actions\/runs\/(\d+)\/attempts\/(\d+)(\/jobs)?$/.exec(route);
      if (!request) throw new Error(`Unexpected fixture route: ${route}`);
      const [, id, attempt, jobs] = request;
      if (jobs) {
        state.jobsReads++;
        if (state.jobsReads <= state.missingJobs)
          throw new Error('jobs unavailable', {
            cause: { status: 1, stderr: `gh: Not Found (HTTP ${state.jobsStatus})\n` },
          });
        const rows = state.jobs.get(`${id}/${attempt}`) ?? [];
        return JSON.stringify({ total_count: rows.length, jobs: rows });
      }
      return JSON.stringify(state.runs.find((run) => String(run.id) === id));
    };
    return { state, execute };
  }
  const noWait = async () => {};

  it('confirms one dispatch after a cadence skip and admits it after the timer', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    expect(
      mainCadence(originInput, (_command, args) => {
        if (args[1].includes('/workflows/')) {
          return JSON.stringify({ total_count: 1, workflow_runs: [workflowRun(11)] });
        }
        return execute(_command, args);
      })
    ).toEqual({ live: false, reason: 'cadence' });
    expect(await enqueueDeferred(originInput, execute, noWait)).toMatchObject({
      id: 999,
      display_title: 'Release cut (deferred 10/1)',
    });
    expect(await enqueueDeferred({ ...originInput, runId: '12' }, execute, noWait)).toMatchObject({
      id: 999,
      display_title: 'Release cut (deferred 10/1)',
    });
    expect(state.posts).toBe(1);
    expect(resumeDeferred(resumeInput, execute)).toEqual({
      live: true,
      reason: 'deferred cadence elapsed',
    });
  });

  it.each(['workflow_run', 'schedule', 'workflow_dispatch'])(
    'is superseded by a newer admitted %s cut',
    (event) => {
      const { state, execute } = fixture();
      state.runs.push(workflowRun(11, 45, event));
      state.jobs.set('11/1', [admitted(44)]);
      expect(resumeDeferred(resumeInput, execute)).toEqual({ live: false, reason: 'superseded' });
    }
  );

  it('counts deferred admission time for subsequent pushes rather than timer start', () => {
    const { state, execute } = fixture();
    state.runs[1] = {
      ...deferred,
      run_started_at: time(60),
      status: 'completed',
      conclusion: 'success',
    };
    state.jobs.set('999/1', [admitted(1)]);
    expect(mainCadence({ ...historyInputs, runId: '12' }, execute)).toEqual({
      live: false,
      reason: 'cadence',
    });
  });

  it('rejects an early resume independently of the environment', () => {
    const { execute } = fixture();
    expect(() => resumeDeferred({ ...resumeInput, now: NOW - 1 }, execute)).toThrow(
      '55-minute cadence floor'
    );
  });

  it('fails closed on unreadable or wrong environment protection before dispatch or admission', async () => {
    const { state, execute } = fixture();
    state.timer = 54;
    await expect(enqueueDeferred(originInput, execute, noWait)).rejects.toThrow(
      'release-deferred protection'
    );
    expect(() => resumeDeferred(resumeInput, execute)).toThrow('release-deferred protection');
    state.timer = 55;
    state.branches.push({ type: 'tag', name: 'main' });
    expect(() => resumeDeferred(resumeInput, execute)).toThrow('release-deferred protection');
    state.unreadable = 'environments/release-deferred';
    await expect(enqueueDeferred(originInput, execute, noWait)).rejects.toThrow('API unavailable');
    expect(state.posts).toBe(0);
  });

  it('fails closed on missing or unreadable exact-attempt history', () => {
    const { state, execute } = fixture();
    state.runs.push(workflowRun(11, 45, 'workflow_run'));
    expect(() => resumeDeferred(resumeInput, execute)).toThrow('no cut admission evidence');
    state.unreadable = 'actions/runs/10/attempts/1/jobs';
    expect(() => resumeDeferred(resumeInput, execute)).toThrow('API unavailable');
  });

  it('waits out a listing that trails the dispatch, then reports it without dispatching again', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    state.hiddenReads = 6;
    const waits: number[] = [];
    expect(
      await enqueueDeferred(originInput, execute, async (ms: number) => void waits.push(ms))
    ).toMatchObject({ id: 999, display_title: 'Release cut (deferred 10/1)' });
    expect(state.posts).toBe(1);
    expect(waits).toEqual([1_000, 2_000, 3_000, 4_000, 5_000, 10_000]);
  });

  it('shares the visibility backoff between the listing and newly dispatched jobs', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    state.hiddenReads = 1;
    state.missingJobs = 1;
    const waits: number[] = [];
    expect(
      await enqueueDeferred(originInput, execute, async (ms) => void waits.push(ms))
    ).toMatchObject({ id: 999 });
    expect(waits).toEqual([1000, 2000]);
    expect(state.jobsReads).toBe(2);
    expect(state.posts).toBe(1);
  });

  it('names the exact jobs endpoint when its dispatch visibility budget expires', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    state.missingJobs = Infinity;
    const waits: number[] = [];
    await expect(
      enqueueDeferred(originInput, execute, async (ms) => void waits.push(ms))
    ).rejects.toThrow('GET actions/runs/999/attempts/1/jobs still returned HTTP 404');
    expect(waits).toEqual([1000, 2000, 3000, 4000, 5000, 10000, 10000, 10000]);
    expect(state.jobsReads).toBe(9);
    expect(state.posts).toBe(1);
  });

  it('does not retry another run’s jobs 404 during dispatch confirmation', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    state.missingJobs = 1;
    const otherRun = (exe: string, args: string[]) => {
      const response = execute(exe, args);
      if (args.includes('POST')) state.runs.unshift({ ...deferred, id: 998 });
      return response;
    };
    await expect(enqueueDeferred(originInput, otherRun, noWait)).rejects.toThrow(
      'jobs unavailable'
    );
    expect(state.jobsReads).toBe(1);
    expect(state.posts).toBe(1);
  });

  it.each([
    [true, 404],
    [false, 403],
  ] as const)(
    'refuses jobs errors immediately (existing run %s, HTTP %i)',
    async (existing, status) => {
      const { state, execute } = fixture();
      state.visible = existing;
      state.missingJobs = 1;
      state.jobsStatus = status;
      await expect(enqueueDeferred(originInput, execute, noWait)).rejects.toThrow(
        'jobs unavailable'
      );
      expect(state.jobsReads).toBe(1);
      expect(state.posts).toBe(existing ? 0 : 1);
    }
  );

  it('reports dispatch confirmation failure without dispatching again', async () => {
    const { state, execute } = fixture();
    state.visible = false;
    state.exposeOnDispatch = false;
    await expect(enqueueDeferred(originInput, execute, noWait)).rejects.toThrow('not visible');
    expect(state.posts).toBe(1);
  });
});
