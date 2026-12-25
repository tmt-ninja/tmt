// The one reader of main's full verification for releases (#9238). A commit is verified when its
// own push run of ci.yml finished green, including the job that ci-scope.mjs `gate-main` decides:
// `MAIN_FULL_JOBS` there owns what "full" means. A result never counts for another commit, so a
// commit whose waiting run a newer push replaced stays unverified.
export const MAIN_WORKFLOW = '.github/workflows/ci.yml';
/** The job of ci.yml that succeeds only with the complete main inventory. */
export const MAIN_FULL_JOB = 'Complete trusted-main verification';
/** How far back a cut looks for a verified commit, in first-parent commits and in green runs. */
export const MAIN_HISTORY = 300;
export const MAIN_GREEN_RUNS = 100;
/** Green runs without a complete inventory are not expected; a cut reads the jobs of a few only. */
const JOB_READS = 3;

const SHA = /^[a-f0-9]{40}$/;
const fail = (reason, more = {}) => ({ ok: false, reason, ...more });

/** A push run of main's CI for exactly this commit; no pull request, merge group or dispatch. */
export function isMainRun(run, sha) {
  return (
    SHA.test(sha) &&
    Number.isSafeInteger(run?.id) &&
    run.id > 0 &&
    run.event === 'push' &&
    run.head_branch === 'main' &&
    run.path === MAIN_WORKFLOW &&
    run.head_sha === sha
  );
}

function completeProblem(jobs) {
  const found = jobs.filter((job) => job.name === MAIN_FULL_JOB);
  if (found.length !== 1) return `${found.length ? 'repeats' : 'has no'} job "${MAIN_FULL_JOB}"`;
  return found[0].conclusion === 'success'
    ? ''
    : `job "${MAIN_FULL_JOB}" concluded ${found[0].conclusion ?? 'nothing'}`;
}

/** The newest full run of the commit decides; `readJobs` lists the jobs of its latest attempt. */
export function checkMainRun({ runs, sha, readJobs }) {
  const [run] = runs.filter((row) => isMainRun(row, sha)).sort((a, b) => b.id - a.id);
  if (!run) return fail(`main has no full run of ${sha.slice(0, 8)}`);
  const named = `${run.html_url} (attempt ${run.run_attempt})`;
  if (run.status !== 'completed') return fail(`${named} is ${run.status}`, { pending: true });
  if (run.conclusion !== 'success') return fail(`${named} concluded ${run.conclusion}`);
  const problem = completeProblem(readJobs(run));
  return problem ? fail(`${named} ${problem}`) : { ok: true, reason: `${named} passed` };
}

/** The newest commit of `history` (main's first parents, newest first) that is verified, or null. */
export function newestVerifiedCommit({ history, runs, readJobs }) {
  const green = new Set(
    runs
      .filter(
        (run) =>
          isMainRun(run, run.head_sha) && run.status === 'completed' && run.conclusion === 'success'
      )
      .map((run) => run.head_sha)
  );
  return (
    history
      .filter((sha) => green.has(sha))
      .slice(0, JOB_READS)
      .find((sha) => checkMainRun({ runs, sha, readJobs }).ok) ?? null
  );
}

/** REST routes under `repos/<repository>/`, shared by the cut and the publication gate. */
export const mainRunsRoute = (sha) =>
  `actions/workflows/ci.yml/runs?event=push&branch=main&head_sha=${sha}&per_page=100`;
export const greenMainRunsRoute = `actions/workflows/ci.yml/runs?event=push&branch=main&status=success&per_page=${MAIN_GREEN_RUNS}`;
export const mainJobsRoute = (run) =>
  `actions/runs/${run.id}/attempts/${run.run_attempt}/jobs?per_page=100`;

export function readRuns(page) {
  if (!Array.isArray(page?.workflow_runs)) throw new Error('Incomplete main run listing.');
  return page.workflow_runs;
}
export function readJobPage(page) {
  if (!Array.isArray(page?.jobs) || page.total_count !== page.jobs.length)
    throw new Error('Incomplete main job listing.');
  return page.jobs;
}
