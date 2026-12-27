/**
 * When a workflow run that can wait gives way: the one queue limit and how it is measured.
 * The Repeat runs workflow asks before its ten runs. `runner-queue.mjs give-way <workflow file>`
 * asks for a whole run started by hand and cancels that run when the queue is too long, so that it
 * ends as neither passed nor failed.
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
  const listed = ['queued', 'in_progress']
    .flatMap((status) => api(`actions/runs?status=${status}&per_page=100`).workflow_runs)
    // GitHub leaves dead runs `queued` for weeks.
    .filter((run) => now - Date.parse(run.created_at) <= STALE_MS);
  // A run that started between the two reads is in both lists.
  const runs = [...new Map(listed.map((run) => [run.id, run])).values()];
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

/**
 * Cancels a run started by hand when the queue is too long. `cancel` throws when GitHub refuses.
 * The message says what then happened, for the person who started the run.
 */
export function giveWay(workflow, branch, { api, cancel, now }) {
  const firstLine = (error) => error.message.split('\n', 1)[0];
  const goesOn = (message) => ({ cancelled: false, message });
  let waiting;
  try {
    waiting = waitingJobs(api, now);
  } catch (error) {
    // An unreadable queue is no reason to withhold the tests someone asked for.
    return goesOn(`The runner queue is unreadable, so the tests run: ${firstLine(error)}`);
  }
  if (waiting < QUEUE_LIMIT)
    return goesOn(`${waiting} jobs wait for a runner (limit ${QUEUE_LIMIT}), so the tests run.`);
  const busy = `${waiting} or more jobs wait for a runner (limit ${QUEUE_LIMIT})`;
  try {
    cancel();
  } catch (error) {
    return goesOn(
      `${busy}, but GitHub did not cancel this run, so the tests run: ${firstLine(error)}`
    );
  }
  return {
    cancelled: true,
    message:
      `Nothing was tested, neither passed nor failed: ${busy}, so this run is cancelled.\n` +
      `To start it later: ${startCommand(workflow, branch, { ignoreQueue: false })}\n` +
      `To run it now however many jobs wait: ${startCommand(workflow, branch)}`,
  };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [mode, workflow] = process.argv.slice(2);
  const env = process.env;
  if (mode === 'give-way' && workflow) {
    const gh = (route, ...options) => {
      const args = ['api', ...options, `repos/${env.GITHUB_REPOSITORY}/${route}`];
      const result = spawnSync('gh', args, {
        encoding: 'utf8',
        maxBuffer: 64 * 1024 * 1024,
        timeout: 30_000,
      });
      if (result.status !== 0)
        throw new Error(`gh api failed: ${result.error?.message ?? result.stderr}`);
      return result.stdout;
    };
    const { cancelled, message } = giveWay(workflow, env.GITHUB_REF_NAME, {
      api: (route) => JSON.parse(gh(route)),
      cancel: () => gh(`actions/runs/${env.GITHUB_RUN_ID}/cancel`, '--silent', '--method', 'POST'),
      now: Date.now(),
    });
    console.log(
      cancelled ? `::warning title=Not run::${message.replaceAll('\n', '%0A')}` : message
    );
    if (env.GITHUB_STEP_SUMMARY)
      appendFileSync(env.GITHUB_STEP_SUMMARY, `${message.replaceAll('\n', '\n\n')}\n`);
    if (env.GITHUB_OUTPUT) appendFileSync(env.GITHUB_OUTPUT, `cancelled=${cancelled}\n`);
  } else {
    console.error('usage: runner-queue.mjs give-way <workflow file>');
    process.exitCode = 2;
  }
}
