/**
 * When a workflow run that can wait gives way: the one queue limit and how it is measured.
 * The Repeat runs workflow asks before its ten runs. `runner-queue.mjs give-way <workflow file>`
 * asks for a whole run started by hand and writes `busy` as a step output; the workflow then
 * cancels its run, so that it ends as neither passed nor failed.
 */
import { spawnSync } from 'node:child_process';
import { appendFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/** At this many queued jobs the runners belong to others. */
export const QUEUE_LIMIT = 60;
const STALE_MS = 24 * 60 * 60 * 1000;
const RUNS_READ = 80;

/** Queued jobs of queued and running workflow runs, counted only up to the limit. */
export function waitingJobs(api, now) {
  const runs = ['queued', 'in_progress']
    .flatMap((status) => api(`actions/runs?status=${status}&per_page=100`).workflow_runs)
    // GitHub leaves dead runs `queued` for weeks.
    .filter((run) => now - Date.parse(run.created_at) <= STALE_MS);
  let waiting = 0;
  for (const run of runs.slice(0, RUNS_READ)) {
    if (waiting >= QUEUE_LIMIT) break;
    const { jobs } = api(`actions/runs/${run.id}/jobs?per_page=100`);
    waiting += jobs.filter((job) => job.status === 'queued').length;
    if (!jobs.length && run.status === 'queued') waiting += 1;
  }
  return waiting;
}

/** The command that starts a workflow. A branch name is a stranger's text: only a plain one. */
export function startCommand(workflow, branch = '', { ignoreQueue = true } = {}) {
  const ref = /^\w[\w./-]*$/.test(branch) ? branch : '<branch>';
  const command = `gh workflow run ${workflow} --repo tmt-ninja/tmt --ref ${ref}`;
  return ignoreQueue ? `${command} -f ignore_queue=true` : command;
}

/** Whether a run started by hand gives way, and what to tell the person who started it. */
export function giveWay(workflow, branch, api, now) {
  let waiting;
  try {
    waiting = waitingJobs(api, now);
  } catch (error) {
    // An unreadable queue is no reason to withhold the tests someone asked for.
    const reason = error.message.split('\n', 1)[0];
    return {
      busy: false,
      message: `The runner queue is unreadable, so the run goes on: ${reason}`,
    };
  }
  if (waiting < QUEUE_LIMIT)
    return { busy: false, message: `${waiting} jobs wait for a runner (limit ${QUEUE_LIMIT}).` };
  return {
    busy: true,
    message:
      `Nothing was tested, neither passed nor failed: ${waiting} or more jobs wait for a runner ` +
      `(limit ${QUEUE_LIMIT}), so this run is cancelled.\n` +
      `To start it later: ${startCommand(workflow, branch, { ignoreQueue: false })}\n` +
      `To run it now however many jobs wait: ${startCommand(workflow, branch)}`,
  };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [mode, workflow] = process.argv.slice(2);
  const env = process.env;
  if (mode === 'give-way' && workflow) {
    const api = (route) => {
      const result = spawnSync('gh', ['api', `repos/${env.GITHUB_REPOSITORY}/${route}`], {
        encoding: 'utf8',
        maxBuffer: 64 * 1024 * 1024,
        timeout: 30_000,
      });
      if (result.status !== 0)
        throw new Error(`gh api failed: ${result.error?.message ?? result.stderr}`);
      return JSON.parse(result.stdout);
    };
    const { busy, message } = giveWay(workflow, env.GITHUB_REF_NAME, api, Date.now());
    console.log(busy ? `::warning title=Not run::${message.replaceAll('\n', '%0A')}` : message);
    if (env.GITHUB_STEP_SUMMARY)
      appendFileSync(env.GITHUB_STEP_SUMMARY, `${message.replaceAll('\n', '\n\n')}\n`);
    if (env.GITHUB_OUTPUT) appendFileSync(env.GITHUB_OUTPUT, `busy=${busy}\n`);
  } else {
    console.error('usage: runner-queue.mjs give-way <workflow file>');
    process.exitCode = 2;
  }
}
