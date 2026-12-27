#!/usr/bin/env node
// Main runs the full Pages suite once per batch of merges (#8829). The quiet signal is main's own
// CI: the newest push run has finished and is the head's, so no merge came while it waited and
// ran. A push no longer cancels the run before it (#9007), so an older finished run says nothing.
// Nothing is stored: the tested commits are read back from the release-pinned Pages runs, so a
// delayed or lost event loses no merge. A batch run is the same dispatch a release cut makes, and
// a cut reuses it (release-cut-live.mjs).
//   node colab-batch.mjs   (GH_TOKEN, GITHUB_REPOSITORY, GITHUB_REF; run on a full main checkout)
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { appendFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { colabRunSha, latestFullRun } from './publication-gates.mjs';
import { createCutClient } from './release-cut-live.mjs';

const ROOT = fileURLToPath(new URL('../../', import.meta.url));
/** The longest the first untested merge waits for a quiet main. */
export const BATCH_LIMIT_MS = 60 * 60_000;
/** How far back main is searched for the last tested commit. */
export const BATCH_HISTORY = 100;
const UNTESTING = new Set(['cancelled', 'skipped', 'startup_failure']);

/**
 * `history` is main's first-parent commits, newest first, as `{ sha }`. `runs` are the
 * release-dispatched Pages runs, `pushes` the newest push CI runs of main, and `affects(base, head)`
 * whether that range selects a Pages browser suite.
 */
export function decideColabBatch({ history, runs, pushes, affects, now }) {
  const wait = (reason) => ({ action: 'wait', reason });
  const pinned = runs.filter((run) => colabRunSha(run));
  if (pinned.some((run) => run.status !== 'completed'))
    return wait('a full run is in progress; the next event follows up');
  const tested = new Set(
    pinned.filter((run) => !UNTESTING.has(run.conclusion)).map((run) => colabRunSha(run))
  );
  const found = history.findIndex((commit) => tested.has(commit.sha));
  // With no tested commit in reach, everything read counts as untested.
  const untested = history.slice(0, found < 0 ? history.length - 1 : found).reverse();
  if (!untested.length) return wait('the head has its full run');
  const base = history[untested.length].sha;
  const head = history[0].sha;
  if (!affects(base, head)) return wait('no untested merge affects the Pages browser suites');
  const [newest] = [...pushes].sort((left, right) => right.id - left.id);
  const quiet =
    newest?.head_sha === head && newest.status === 'completed' && newest.conclusion !== 'cancelled';
  const dispatch = (reason) => ({ action: 'dispatch', sha: head, reason });
  if (quiet) return dispatch('main is quiet: the head has a finished CI run');
  // Oldest first, stopping at the first merge that needs the suites.
  let parent = base;
  let first = untested.at(-1);
  for (const commit of untested) {
    if (affects(parent, commit.sha)) {
      first = commit;
      break;
    }
    parent = commit.sha;
  }
  // A commit's own time is when the merge queue built it, long before it landed when the queue is
  // slow. It landed with the first push whose run has it or a later commit as head.
  const carriers = new Set(
    history.slice(0, history.indexOf(first) + 1).map((commit) => commit.sha)
  );
  const landed = Math.min(
    ...pushes.filter((run) => carriers.has(run.head_sha)).map((run) => Date.parse(run.created_at))
  );
  return now - landed >= BATCH_LIMIT_MS
    ? dispatch(`${first.sha.slice(0, 8)} has waited ${BATCH_LIMIT_MS / 60_000} minutes`)
    : wait('main is still moving');
}

/**
 * What the tracking issue says while the newest finished full run is red, or '' when it is not.
 * `lineage(sha)` is main's first-parent commits from that one down, as `{ sha, subject }`.
 */
export function redColabReport({ runs, lineage }) {
  const red = latestFullRun(runs);
  if (!red || red.conclusion === 'success') return '';
  const sha = colabRunSha(red);
  const green = new Set(
    runs.filter((run) => run.conclusion === 'success').map((run) => colabRunSha(run))
  );
  const history = lineage(sha);
  const found = history.findIndex((commit) => green.has(commit.sha));
  const merged = history.slice(0, found < 0 ? history.length : found);
  const pulls = merged.flatMap((commit) => commit.subject.match(/\(#(\d+)\)$/)?.[1] ?? []);
  const since = found < 0 ? 'No green full run is in reach.' : `Last green: ${history[found].sha}.`;
  return [
    `The full Pages run of ${sha} is red: ${red.html_url}/attempts/${red.run_attempt}`,
    `${since} Merged since: ${pulls.map((number) => `#${number}`).join(', ') || 'no pull request found'}.`,
    'Pages is held. Other products are held unless every failure is proven outside their scope.',
  ].join('\n');
}

function main(environment) {
  const { GITHUB_REPOSITORY: repository, GH_TOKEN: token, GITHUB_REF: ref } = environment;
  // ci-scope.mjs writes its evidence table to standard error, which belongs in the job log.
  const run = (program, args, env = environment) =>
    execFileSync(program, args, {
      cwd: ROOT,
      env,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'inherit'],
      timeout: 300_000,
      maxBuffer: 16 * 1024 * 1024,
    }).trim();
  const list = (route) =>
    JSON.parse(run('gh', ['api', `repos/${repository}/actions/workflows/${route}`])).workflow_runs;
  const lineage = (sha) =>
    run('git', [
      'log',
      '--first-parent',
      `--max-count=${BATCH_HISTORY + 1}`,
      '--format=%H%x09%s',
      sha,
    ])
      .split('\n')
      .map((line) => {
        const [commit, ...subject] = line.split('\t');
        return { sha: commit, subject: subject.join('\t') };
      });
  // The pull-request selection of ci-scope.mjs, over one range of main.
  const affects = (base, head) =>
    /^colab_(harness|app|served|acceptance)=true$/m.test(
      run(process.execPath, ['typescript/scripts/ci-scope.mjs', base, head], {
        ...environment,
        GITHUB_STEP_SUMMARY: '',
      })
    );
  const runs = list('page-browser.yml/runs?branch=main&event=workflow_dispatch&per_page=30');
  const history = lineage('HEAD');
  const decision = decideColabBatch({
    history,
    runs,
    pushes: list('ci.yml/runs?branch=main&event=push&per_page=30'),
    affects,
    now: Date.now(),
  });
  const lines = [`Pages batch: ${decision.action}: ${decision.reason}`];
  if (decision.action === 'dispatch') {
    const id = createCutClient({ repository, token, ref }).dispatchColab(decision.sha);
    lines.push(`Full run ${id} of ${decision.sha}.`);
  }
  console.log(lines.join('\n'));
  if (environment.GITHUB_STEP_SUMMARY)
    appendFileSync(environment.GITHUB_STEP_SUMMARY, `${lines.join('\n\n')}\n`);
  const red = redColabReport({ runs, lineage });
  if (environment.GITHUB_OUTPUT) {
    const end = randomUUID();
    appendFileSync(environment.GITHUB_OUTPUT, `red<<${end}\n${red}\n${end}\n`);
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    main(process.env);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
