#!/usr/bin/env node
// Cuts after a green main run have hourly admission; schedule and owner dispatch retain their modes.
// Publication authorization remains in the native gates and the release skill.
import { appendFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { setTimeout as pause } from 'node:timers/promises';
import { runPackedCommand } from './packed-command.mjs';

const MAIN = 'refs/heads/main';
const CADENCE_MS = 55 * 60_000;
const HISTORY_WINDOW_MS = 3 * 60 * 60_000;
const VISIBILITY_WAITS_MS = [1_000, 2_000, 3_000, 4_000, 5_000, 10_000, 10_000, 10_000];
const LIVE_ADMISSION = 'Admit live release cut';
const CUT_JOB = 'Cut releases from main';
const MODE_STEP = 'Decide whether this run changes anything';
const ENQUEUE_STEP = 'Request deferred release cut';
const DEFERRED = 'release-cut-deferred-main';
const WORKFLOW = 'actions/workflows/release.yml';
const WORKFLOW_PATH = '.github/workflows/release.yml';
const POSITIVE_ID = /^[1-9]\d*$/;
const ORIGIN = /^([1-9]\d*)\/([1-9]\d*)$/;
const DEFERRED_TITLE = /^Release cut \(deferred ([1-9]\d*\/[1-9]\d*)\)$/;
const ACTIONS_BOT = 'github-actions[bot]';
const NOT_STARTED = ['queued', 'waiting', 'pending', 'requested'];

function requireMain(ref) {
  if (ref !== MAIN) {
    throw new Error(
      `A live release run is only allowed on ${MAIN}, not on ${ref || 'an unknown ref'}.`
    );
  }
}

/** `dryRun` is the dispatch input; it is unset on the other events. */
export function releaseMode({ event, ref, dryRun }) {
  if (event === 'workflow_dispatch') {
    if (dryRun !== 'true' && dryRun !== 'false') {
      throw new Error('A manual release run needs dry_run to be true or false.');
    }
    if (dryRun === 'true') return { live: false, reason: 'a dry run was requested' };
    requireMain(ref);
    return { live: true, reason: 'a live run was requested' };
  }
  if (event === 'schedule' || event === 'workflow_run') {
    requireMain(ref);
    return {
      live: true,
      reason: event === 'schedule' ? 'hourly cuts and recovery' : 'cadence elapsed',
    };
  }
  throw new Error(`A release run does not start on the ${event} event.`);
}

function releaseHistory({ repository, token, runId, now }, execute) {
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository ?? '') || !token || !POSITIVE_ID.test(runId ?? ''))
    throw new Error('Repository, credentials and current run identity are required.');
  if (!Number.isFinite(now)) throw new Error('Invalid cadence clock.');
  let requests = 0;
  const deadline = Date.now() + 180_000;
  const api = (path, method = 'GET', fields = []) => {
    const remaining = deadline - Date.now();
    if (++requests > 180 || remaining <= 0) throw new Error('REST history budget exceeded.');
    return JSON.parse(
      execute('gh', ['api', `repos/${repository}/${path}`, '--method', method, ...fields], {
        cwd: fileURLToPath(new URL('../../', import.meta.url)),
        env: { ...process.env, GH_TOKEN: token },
        timeoutMs: Math.min(10_000, remaining),
      })
    );
  };
  function pages(path, key) {
    const rows = [];
    let total;
    for (let page = 1; ; page++) {
      const result = api(`${path}${path.includes('?') ? '&' : '?'}per_page=100&page=${page}`);
      if (
        !Number.isSafeInteger(result?.total_count) ||
        result.total_count < 0 ||
        !Array.isArray(result[key]) ||
        result[key].length > 100 ||
        (total !== undefined && total !== result.total_count)
      )
        throw new Error('Incomplete or changing REST history.');
      total = result.total_count;
      rows.push(...result[key]);
      if (rows.length === total) return rows;
      if (rows.length > total || result[key].length !== 100)
        throw new Error('Truncated REST history.');
    }
  }
  function runs() {
    const since = encodeURIComponent(`>=${new Date(now - HISTORY_WINDOW_MS).toISOString()}`);
    const rows = pages(`${WORKFLOW}/runs?branch=main&created=${since}`, 'workflow_runs');
    const seen = new Set();
    for (const run of rows) {
      if (!Number.isSafeInteger(run?.id) || run.id <= 0 || seen.has(run.id))
        throw new Error('Invalid or duplicate workflow run identity.');
      seen.add(run.id);
      if (run.head_branch !== 'main') throw new Error('Unexpected branch in main history.');
    }
    return rows;
  }
  const jobs = (id, attempt) => pages(`actions/runs/${id}/attempts/${attempt}/jobs`, 'jobs');
  return { api, runs, jobs };
}

function attemptCount(run) {
  if (!Number.isSafeInteger(run.run_attempt) || run.run_attempt < 1)
    throw new Error(`Run ${run.id} has no attempt identity.`);
  return run.run_attempt;
}

function cutJob(history, run, jobs = history.jobs(run.id, attemptCount(run))) {
  if (run.conclusion === 'cancelled' && jobs.length === 0) return undefined;
  const cut = jobs.filter((job) => job.name === CUT_JOB);
  if (cut.length !== 1 || !Array.isArray(cut[0].steps))
    throw new Error(`Run ${run.id} has no cut admission evidence.`);
  return cut[0];
}

function admittedAt(run, job) {
  if (!job || (job.conclusion === 'skipped' && job.steps.length === 0)) return undefined;
  const steps = job.steps.filter((step) => step.name === LIVE_ADMISSION);
  if (steps.length !== 1 || !['success', 'skipped', 'cancelled'].includes(steps[0].conclusion)) {
    // A cancelled attempt may have stopped before admitting, with no runner or steps.
    if (run.conclusion === 'cancelled' && job.steps.length === 0) return undefined;
    throw new Error(`Run ${run.id} has no conclusive live admission step.`);
  }
  if (steps[0].conclusion !== 'success') return undefined;
  const started = Date.parse(steps[0].started_at);
  if (!Number.isFinite(started)) throw new Error(`Run ${run.id} has no admission timestamp.`);
  return started;
}

function isDeferred(run) {
  return run.event === 'workflow_dispatch' && DEFERRED_TITLE.test(run.display_title ?? '');
}

function requireDeferredIdentity(run) {
  if (
    !isDeferred(run) ||
    run.path !== WORKFLOW_PATH ||
    run.head_branch !== 'main' ||
    run.actor?.login !== ACTIONS_BOT
  )
    throw new Error(`Invalid deferred release identity for run ${run.id}.`);
}

function deferredAdmission(history, run) {
  requireDeferredIdentity(run);
  const first = attemptCount(run) === 1 ? run : history.api(`actions/runs/${run.id}/attempts/1`);
  if (first?.id !== run.id || first.run_attempt !== 1)
    throw new Error(`Missing first-attempt evidence for deferred release run ${run.id}.`);
  const jobs = history.jobs(first.id, 1);
  // A protected wait or a cut still queued behind the current lock owns no admission.
  const cuts = jobs.filter((job) => job.name === CUT_JOB);
  if (
    (cuts.length === 0 && (first.status !== 'completed' || first.conclusion === 'cancelled')) ||
    (cuts.length === 1 && NOT_STARTED.includes(cuts[0].status))
  )
    return undefined;
  return admittedAt(first, cutJob(history, first, jobs));
}

function requireDeferredEnvironment(history) {
  try {
    const route = 'environments/release-deferred';
    const environment = history.api(route);
    const rules = environment?.protection_rules;
    const policy = environment?.deployment_branch_policy;
    const branches = history.api(`${route}/deployment-branch-policies?per_page=2`);
    if (
      environment?.name !== 'release-deferred' ||
      environment.can_admins_bypass !== false ||
      !Array.isArray(rules) ||
      rules.length !== 2 ||
      !rules.some(
        (rule) => rule.type === 'wait_timer' && rule.wait_timer * 60_000 === CADENCE_MS
      ) ||
      !rules.some((rule) => rule.type === 'branch_policy') ||
      policy?.protected_branches !== false ||
      policy.custom_branch_policies !== true ||
      branches?.total_count !== 1 ||
      branches.branch_policies?.length !== 1 ||
      branches.branch_policies[0]?.type !== 'branch' ||
      branches.branch_policies[0]?.name !== 'main'
    )
      throw new Error('expected a 55-minute timer, main-only branch policy and no admin bypass');
  } catch (error) {
    throw new Error(`release-deferred protection could not be verified: ${error.message}`, {
      cause: error,
    });
  }
}

function pendingDeferred(history, { retiringId, dispatchedId, lastRead } = {}) {
  const pending = history.runs().filter((run) => {
    if (run.id === retiringId) return false;
    if (!run.display_title?.startsWith('Release cut (deferred') || run.status === 'completed')
      return false;
    requireDeferredIdentity(run);
    if (attemptCount(run) > 1) return false; // The workflow never starts a second timer.
    if (![...NOT_STARTED, 'in_progress'].includes(run.status))
      throw new Error(`Unknown status for deferred release run ${run.id}.`);
    let jobs;
    try {
      jobs = history.jobs(run.id, 1);
    } catch (error) {
      // The dispatch can appear in the runs list before its first jobs endpoint exists.
      if (
        run.id !== dispatchedId ||
        error.cause?.status !== 1 ||
        !/\(HTTP 404\)/.test(error.cause.stderr)
      )
        throw error;
      if (lastRead)
        throw new Error(
          `GET actions/runs/${run.id}/attempts/1/jobs still returned HTTP 404 after dispatch visibility retries.`,
          { cause: error }
        );
      return false;
    }
    const cut = jobs.filter((job) => job.name === CUT_JOB);
    if (cut.length > 1 || (cut.length === 1 && !Array.isArray(cut[0].steps)))
      throw new Error(`Ambiguous deferred cut evidence for run ${run.id}.`);
    return cut[0]?.status !== 'completed';
  });
  if (pending.length > 1) throw new Error('Ambiguous pending deferred release runs.');
  return pending[0];
}

export async function enqueueDeferred(input, execute = runPackedCommand, delay = pause) {
  const { event, ref, runId, attempt, now = Date.now() } = input;
  requireMain(ref);
  if (event !== 'workflow_run' || !POSITIVE_ID.test(attempt ?? ''))
    throw new Error('Only a green main run with an exact attempt can enqueue a deferred release.');
  const history = releaseHistory({ ...input, now }, execute);
  requireDeferredEnvironment(history);
  const pending = pendingDeferred(history);
  if (pending) return pending;

  return dispatchDeferred(history, `${runId}/${attempt}`, delay);
}

async function dispatchDeferred(history, origin, delay, retiringId) {
  const dispatch = history.api(`${WORKFLOW}/dispatches`, 'POST', [
    '-H',
    'X-GitHub-Api-Version: 2026-03-10',
    '-f',
    'ref=main',
    '-f',
    `inputs[deferred_origin]=${origin}`,
    '-F',
    'return_run_details=true',
  ]);
  if (!Number.isSafeInteger(dispatch?.workflow_run_id) || dispatch.workflow_run_id <= 0)
    throw new Error('Deferred release dispatch did not return a run identity.');
  // Confirm visibility through the same listing that the next serialized skip will use. The
  // runs listing can trail a returned dispatch by well over 3 s (#7392), so reads back off up to
  // ~45 s in all, inside the 180 s REST history budget.
  for (let read = 0; read <= VISIBILITY_WAITS_MS.length; read++) {
    if (read > 0) await delay(VISIBILITY_WAITS_MS[read - 1]);
    const queued = pendingDeferred(history, {
      retiringId,
      dispatchedId: dispatch.workflow_run_id,
      lastRead: read === VISIBILITY_WAITS_MS.length,
    });
    if (!queued) continue;
    if (
      queued.id !== dispatch.workflow_run_id ||
      queued.display_title !== `Release cut (deferred ${origin})`
    )
      throw new Error('Pending deferred release does not match the dispatch.');
    return queued;
  }
  throw new Error(
    `Deferred release run ${dispatch.workflow_run_id} is not visible in pending history.`
  );
}

function cadenceSkip(run, job, now) {
  const mode = job?.steps.filter((step) => step.name === MODE_STEP);
  const admission = job?.steps.filter((step) => step.name === LIVE_ADMISSION);
  const enqueue = job?.steps.filter((step) => step.name === ENQUEUE_STEP);
  const at = Date.parse(mode?.[0]?.completed_at);
  const created = Date.parse(run.created_at);
  if (
    run.path !== WORKFLOW_PATH ||
    run.event !== 'workflow_run' ||
    run.head_branch !== 'main' ||
    run.status !== 'completed' ||
    run.conclusion !== 'success' ||
    job?.conclusion !== 'success' ||
    mode?.length !== 1 ||
    mode[0].conclusion !== 'success' ||
    admission?.length !== 1 ||
    admission[0].conclusion !== 'skipped' ||
    enqueue?.length !== 1 ||
    enqueue[0].conclusion !== 'success' ||
    !Number.isFinite(created) ||
    !Number.isFinite(at) ||
    created > at ||
    at > now
  )
    throw new Error(`Run ${run.id} has no successful cadence-skip evidence.`);
  return { at, created, origin: `${run.id}/${run.run_attempt}` };
}

export async function resumeDeferred(input, execute = runPackedCommand, delay = pause) {
  const { origin, runId, attempt, now = Date.now() } = input;
  const match = ORIGIN.exec(origin ?? '');
  if (!match || attempt !== '1' || match[1] === runId)
    throw new Error('A deferred release requires an exact origin and a first dispatch attempt.');
  const [, originId, originAttempt] = match;
  const history = releaseHistory({ ...input, now }, execute);
  requireDeferredEnvironment(history);
  const current = history.api(`actions/runs/${runId}/attempts/1`);
  requireDeferredIdentity(current);
  if (
    String(current.id) !== runId ||
    current.run_attempt !== 1 ||
    current.display_title !== `Release cut (deferred ${origin})`
  )
    throw new Error('Deferred release run does not match its origin.');
  const first = history.api(`actions/runs/${originId}/attempts/${originAttempt}`);
  if (String(first?.id) !== originId || String(first.run_attempt) !== originAttempt)
    throw new Error('Deferred release origin does not match its attempt.');
  let latest = cadenceSkip(first, cutJob(history, first), now);
  const dispatchedAt = Date.parse(current.created_at);
  if (!Number.isFinite(dispatchedAt) || dispatchedAt < latest.at || dispatchedAt > now)
    throw new Error('Deferred release dispatch does not follow its origin.');
  if (now - latest.at < CADENCE_MS)
    throw new Error('Deferred release resumed before the 55-minute cadence floor.');
  // Leave a full cadence window in which a later run can see this run's admission.
  if (now - latest.created >= HISTORY_WINDOW_MS - CADENCE_MS)
    throw new Error('Deferred release origin is too old for the bounded cadence history.');

  const runs = history.runs();
  if (
    !runs.some((run) => String(run.id) === originId) ||
    !runs.some((run) => String(run.id) === runId)
  )
    throw new Error('Deferred release origin or dispatch is missing from cadence history.');
  // The cut lock serializes admissions and successful joins. REST listing order does not.
  let lastLive = -Infinity;
  for (const run of runs) {
    if (String(run.id) === runId) continue;
    if (!['workflow_run', 'schedule', 'workflow_dispatch'].includes(run.event)) continue;
    if (run.event === 'workflow_dispatch' && run.display_title === 'Release cut (dry dispatch)')
      continue;
    const lastAttempt = attemptCount(run);
    if (isDeferred(run)) {
      const at = deferredAdmission(history, run);
      if (at !== undefined) lastLive = Math.max(lastLive, at);
      continue;
    }
    for (let number = 1; number <= lastAttempt; number++) {
      if (String(run.id) === originId && String(number) === originAttempt) continue;
      const row =
        number === lastAttempt ? run : history.api(`actions/runs/${run.id}/attempts/${number}`);
      if (row?.id !== run.id || row.run_attempt !== number)
        throw new Error(`Missing exact-attempt evidence for run ${run.id}/${number}.`);
      if (NOT_STARTED.includes(row.status)) continue;
      const job = cutJob(history, row);
      const at = admittedAt(row, job);
      if (at !== undefined) lastLive = Math.max(lastLive, at);
      else if (
        row.event === 'workflow_run' &&
        job?.conclusion !== 'skipped' &&
        (row.conclusion === 'success' || job?.conclusion === 'success')
      ) {
        const skip = cadenceSkip(row, job, now);
        if (skip.at > latest.at) latest = skip;
      }
    }
  }
  if (lastLive > now || lastLive === latest.at)
    throw new Error('Ambiguous deferred release admission time.');
  if (lastLive > latest.at) return { live: false, reason: 'superseded' };
  if (now - lastLive >= CADENCE_MS) return { live: true, reason: 'deferred cadence elapsed' };

  // The old timer is spent. Under release-cut, hand off to one protected wait anchored
  // to the latest successful join. The retiring run must not confirm its own replacement.
  if (pendingDeferred(history, { retiringId: current.id }))
    throw new Error('Ambiguous pending deferred release runs.');
  const deferred = await dispatchDeferred(history, latest.origin, delay, current.id);
  return { live: false, reason: 'cadence', deferred };
}

/** REST run titles distinguish dry/live inputs; deferred cuts use their actual admission time. */
export function mainCadence(input, execute = runPackedCommand) {
  const { runId, now = Date.now() } = input;
  try {
    const history = releaseHistory({ ...input, now }, execute);
    for (const run of history.runs()) {
      if (String(run.id) === runId) continue;
      if (!['workflow_run', 'schedule', 'workflow_dispatch'].includes(run.event)) continue;
      if (isDeferred(run)) {
        if (NOT_STARTED.includes(run.status) && attemptCount(run) === 1) continue;
        const admission = deferredAdmission(history, run);
        if (admission !== undefined && now - admission < CADENCE_MS)
          return { live: false, reason: 'cadence' };
        continue;
      }
      if (NOT_STARTED.includes(run.status)) continue;
      const started = Date.parse(run.run_started_at);
      if (!Number.isFinite(started)) throw new Error(`Run ${run.id} has no valid start time.`);
      if (now - started >= CADENCE_MS) continue;
      let live = run.event === 'schedule';
      if (run.event === 'workflow_dispatch') {
        if (run.display_title === 'Release cut (dry dispatch)') continue;
        if (run.display_title !== 'Release cut (live dispatch)')
          throw new Error(`Recent dispatch ${run.id} has no dry/live mode evidence.`);
        live = true;
      }
      if (run.event === 'workflow_run') {
        live = cutJob(history, run)?.steps.some(
          (step) => step.name === LIVE_ADMISSION && step.conclusion === 'success'
        );
      }
      if (live) return { live: false, reason: 'cadence' };
    }
    return { live: true, reason: 'cadence elapsed' };
  } catch (error) {
    throw new Error(
      `Release cadence history unavailable; refusing live main cut: ${error.message}`,
      { cause: error }
    );
  }
}

function reportDeferred(environment, run) {
  const link = `https://github.com/${environment.GITHUB_REPOSITORY}/actions/runs/${run.id}`;
  const line = `Deferred release: [${run.display_title}](${link}) (key \`${DEFERRED}\`).`;
  process.stderr.write(`${line}\n`);
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, `${line}\n`);
}

async function main(environment) {
  const input = {
    event: environment.EVENT,
    ref: environment.REF,
    repository: environment.GITHUB_REPOSITORY,
    token: environment.GH_TOKEN,
    runId: environment.GITHUB_RUN_ID,
    attempt: environment.GITHUB_RUN_ATTEMPT,
  };
  if (process.argv[2] === 'enqueue') {
    reportDeferred(environment, await enqueueDeferred(input));
    return;
  }
  let mode = releaseMode({
    event: environment.EVENT,
    ref: environment.REF,
    dryRun: environment.DRY_RUN,
  });
  if (environment.EVENT === 'workflow_run') {
    mode = mainCadence(input);
  } else if (environment.DEFERRED_ORIGIN) {
    requireMain(input.ref);
    if (
      input.event !== 'workflow_dispatch' ||
      environment.DRY_RUN !== 'true' ||
      environment.PRODUCT !== 'all' ||
      environment.VERSION
    )
      throw new Error('A deferred release cannot take owner cut options.');
    mode = await resumeDeferred({ ...input, origin: environment.DEFERRED_ORIGIN });
    if (mode.deferred) reportDeferred(environment, mode.deferred);
  }
  const { live, reason } = mode;
  const line =
    reason === 'cadence'
      ? 'Release cut skipped: cadence (a live cut started less than 55 minutes ago).'
      : reason === 'superseded'
        ? 'Deferred release cut skipped: a newer live cut was admitted.'
        : `${live ? 'Live' : 'Dry'} release run: ${reason}.`;
  process.stderr.write(`${line}\n`);
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, `${line}\n`);
  const dry = !live && reason === 'a dry run was requested';
  const output = `live=${live}\nreason=${reason}\ndry=${dry}\n`;
  if (environment.GITHUB_OUTPUT) appendFileSync(environment.GITHUB_OUTPUT, output);
  else process.stdout.write(output);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    await main(process.env);
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}
