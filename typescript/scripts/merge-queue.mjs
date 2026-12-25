// The light merge queue refuses a pull request whose green run is too old (#9238). ci-scope.mjs
// owns the setting and what the queue runs.
import { appendFileSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { mainQueueIsLight } from './ci-scope.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { pendingQueueSubjects } from './pr-title-check.mjs';
import { retryReleaseRead } from './release-read-retry.mjs';
import { storesWithNewMigrations } from './schema-numbers.mjs';

const ROOT = fileURLToPath(new URL('../../', import.meta.url));
const MAIN = 'refs/remotes/origin/main';
const SHA = /^[a-f0-9]{40}$/;
const MAX_AGE_MS = 48 * 60 * 60 * 1000;
/** GitHub builds a pull request's merge commit shortly before it creates the run. */
const MERGE_COMMIT_MARGIN_MS = 60 * 1000;

/**
 * Why the last green run of a pull request no longer counts, or ''. A pull request's CI tests its
 * merge with main as main was when the run was created; a rerun repeats that same commit.
 */
export function staleReason({ head, runs, now, git }) {
  const green = runs
    .filter(
      (run) =>
        run?.head_sha === head &&
        run.event === 'pull_request' &&
        run.path === '.github/workflows/ci.yml' &&
        run.status === 'completed' &&
        run.conclusion === 'success'
    )
    .map((run) => Date.parse(run.created_at))
    .filter(Number.isFinite);
  if (green.length === 0) return 'its head has no green CI run';
  const created = Math.max(...green);
  if (now - created > MAX_AGE_MS) return 'its last green CI run is older than two days';
  const before = new Date(created - MERGE_COMMIT_MARGIN_MS).toISOString();
  const tested = git(['rev-list', '-1', '--first-parent', `--before=${before}`, MAIN]).trim();
  if (!SHA.test(tested)) throw new Error(`Main has no commit before ${before}.`);
  const stores = storesWithNewMigrations(git, tested, MAIN);
  return stores.length > 0
    ? `main has a new migration (${stores.join(', ')}) since its last green CI run`
    : '';
}

export function stalePullRequests({ pulls, rest, git, now = Date.now() }) {
  return pulls.flatMap(({ number }) => {
    const head = rest(`pulls/${number}`)?.head?.sha;
    if (!SHA.test(head ?? '')) throw new Error(`Pull request #${number} has no readable head.`);
    const listed = rest(
      `actions/workflows/ci.yml/runs?event=pull_request&head_sha=${head}&per_page=20`
    )?.workflow_runs;
    if (!Array.isArray(listed)) throw new Error(`The CI runs of #${number} are unreadable.`);
    const reason = staleReason({ head, runs: listed, now, git });
    return reason ? [{ number, reason }] : [];
  });
}

function main(args) {
  if (args.length !== 1 || args[0] !== 'fresh') throw new Error('Usage: merge-queue.mjs fresh');
  const git = (command) => runPackedCommand('git', command, { cwd: ROOT });
  if (!mainQueueIsLight(git)) {
    process.stdout.write('The merge queue is full: it runs every selected test itself.\n');
    return;
  }
  const event = JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, 'utf8'));
  const pulls = pendingQueueSubjects({
    event,
    reader: { git: (command) => git(command).trim() },
  });
  const rest = (route) =>
    retryReleaseRead(
      () =>
        JSON.parse(
          runPackedCommand('gh', ['api', `repos/${process.env.GITHUB_REPOSITORY}/${route}`], {
            cwd: ROOT,
            env: process.env,
            timeoutMs: 30_000,
          })
        ),
      { label: route.split('?')[0] }
    );
  const stale = stalePullRequests({ pulls, rest, git });
  const report = stale.length
    ? stale
        .map(
          ({ number, reason }) =>
            `Pull request #${number} cannot merge: ${reason}. Rebase it on main and push; when its CI is green, queue it again.\n`
        )
        .join('')
    : `The green CI runs of ${pulls.length} queued pull request(s) are recent enough.\n`;
  process.stdout.write(report);
  if (process.env.GITHUB_STEP_SUMMARY)
    appendFileSync(process.env.GITHUB_STEP_SUMMARY, `### Queued pull requests\n\n${report}`);
  if (stale.length) process.exitCode = 1;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    main(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`Merge queue: ${error.message}\n`);
    process.exitCode = 1;
  }
}
