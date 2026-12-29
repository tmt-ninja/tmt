#!/usr/bin/env node
// The gates a complete draft release passes before anything may publish it, in order:
//   channel       the release is an alpha (`X.Y.Z-alpha.N`); any other version is the owner's to publish
//   commit        the release's commit is on main and its pull request passed the required checks
//   main          the release's commit has its own finished green full run on main (main-verification.mjs)
//   immutability  the repository's newest published release is immutable, so the setting is on
//   monotonic     the release is newer than every published release of its product
//   migration     no breaking change since the last published release, and outside the alpha channel
//                 no new SQLite migration (an alpha publishes its migrations, which are forward-only)
//   page          the pinned cut and any newer full red have no failure affecting this product.
//                 Only complete, identified acceptance case failures can narrow a hold.
//   upgrade       the upgrade from the last published release was proven (native-release-upgrade.yml)
// A failed gate holds the draft: `publication-held.json` on the draft says which gate, why and
// which run, and the draft is neither built again nor published until the owner publishes it by
// hand or releases the hold by dispatch, which skips only the gate named in the marker (never
// `channel`: a release that is not an alpha is published by hand, with the owner's explicit OK).
//   node publication-gates.mjs dry --product P --tag SYNTHETIC_TAG --sha SHA [--on-main]
//        evaluates the early gates for a rehearsal's candidate without a draft: it reads published
//        releases and git history only, records no hold and publishes nothing. `commit` runs only
//        with --on-main (a pull request's merge commit is not on main yet).
//        A rehearsal also looks up and reports the candidate's full main run and Pages browser run,
//        never holding on them: it runs beside the first and has no dispatch of the second.
//   node publication-gates.mjs early --product P --tag TAG [--release-hold]
//   node publication-gates.mjs page --product P --tag TAG --sha SHA --started EARLY_COMPLETION_MS
//        waits, to a bounded deadline, for the draft commit's release-dispatched Pages browser run to finish
//        and writes its verdict as `page_result` and `page_reason` for `finish`.
//   node publication-gates.mjs finish --product P --tag TAG --sha SHA --page-result R --page-reason TEXT \
//        --upgrade-result R --upgrade-outcome O [--upgrade-reason TEXT] [--skip GATE]
// Both run with a token that can see drafts, so they run this repository's main and only read the
// release commit's data through git and the API, never its code.
import { spawnSync } from 'node:child_process';
import { appendFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { readFailureReports, unaffectedByFailure } from './publication-colab.mjs';
import {
  declaresMinimumCli,
  declarationAncestry,
  gitDeclarationAncestry,
  declarationSource,
  readDeclarationMarker,
  resolveDeclaration,
  verifyDeclaration,
} from './release-declaration.mjs';
import { readReleaseSourceAtRef } from './release-source-at-ref.mjs';
import {
  checkMainRun,
  mainJobsRoute,
  mainRunsRoute,
  readJobPage,
  readRuns,
} from './main-verification.mjs';
import { componentOfProduct, productOfTag } from './native-release-policy.mjs';
import { reconcilePublishedTags } from './release-tag-refs.mjs';
import { BUNDLE_ASSET, FAILURE_ASSET, HOLD_ASSET } from './plan-release-builds.mjs';
import { clearHold, ghApi, readHold, recordHold } from './release-draft-assets.mjs';
import {
  compareVersions,
  isAlphaVersion,
  publishedReleases,
  versionOfTag,
} from './release-versions.mjs';

/** The required contexts of `main`, which the pull request of the release commit must have passed. */
export const REQUIRED_CONTEXTS = [
  'Code quality',
  'Unit tests',
  'Docker E2E',
  'Native package matrix',
];
/** The gates that need no proof run, cheapest first. */
export const EARLY_GATES = ['channel', 'commit', 'main', 'immutability', 'monotonic', 'migration'];
/** The gate a hold release never skips: publishing a non-alpha release is the owner's act. */
export const UNSKIPPABLE_GATE = 'channel';
/** The gates `finish` decides, from the outcomes of the jobs that ran them. */
export const FINISH_GATES = ['page', 'upgrade'];
export const GATES = [...EARLY_GATES, ...FINISH_GATES];

const pass = (reason = '') => ({ ok: true, reason });
const fail = (reason) => ({ ok: false, reason });
const short = (sha) => sha.slice(0, 8);

/**
 * The standing authorization covers alpha releases only. A stable version or another pre-release
 * label (beta, rc) passes every other gate and must still not publish without the owner.
 */
export function checkChannel({ product, tag }) {
  const version = versionOfTag(tag, product);
  return isAlphaVersion(version)
    ? pass(`${version} is an alpha release`)
    : fail(
        `${tag} is not an alpha release (X.Y.Z-alpha.N); only alpha releases publish automatically, any other the owner publishes by hand`
      );
}

/**
 * `pullRequest` is the merged pull request that produced the commit, with its head commit;
 * `checkRuns` are the check runs of that head. The latest completed run of a context counts, so
 * a re-run that passed replaces the failed one before it. Only `Unit tests` may be scope-skipped:
 * `Native package matrix` validates its exact selected/unselected result in the same Actions suite.
 */
export function checkCommit({ sha, onMain, pullRequest, checkRuns }) {
  if (!onMain) return fail(`commit ${short(sha)} is not on main`);
  if (!pullRequest) return fail(`no merged pull request produced commit ${short(sha)}`);
  const latestRuns = Object.fromEntries(
    REQUIRED_CONTEXTS.map((context) => [
      context,
      checkRuns
        .filter((run) => run.name === context && run.status === 'completed')
        .sort((left, right) => Date.parse(right.completed_at) - Date.parse(left.completed_at))[0],
    ])
  );
  for (const context of REQUIRED_CONTEXTS) {
    const latest = latestRuns[context];
    if (!latest) {
      return fail(`required check "${context}" did not complete on #${pullRequest.number}`);
    }
    if (latest.conclusion !== 'success') {
      const matrix = latestRuns['Native package matrix'];
      // A bare skip is not selection evidence. The existing aggregate fails on selected skips,
      // failures, cancellations and missing results; never borrow its proof from another suite
      // or from before this skipped job completed (including a partial workflow rerun).
      if (
        context === 'Unit tests' &&
        latest.conclusion === 'skipped' &&
        matrix?.conclusion === 'success' &&
        latest.app?.slug === 'github-actions' &&
        matrix.app?.slug === 'github-actions' &&
        Number.isSafeInteger(latest.check_suite?.id) &&
        latest.check_suite.id > 0 &&
        latest.check_suite.id === matrix.check_suite?.id &&
        Date.parse(matrix.completed_at) >= Date.parse(latest.completed_at)
      ) {
        continue;
      }
      return fail(`required check "${context}" ${latest.conclusion} on #${pullRequest.number}`);
    }
  }
  return latestRuns['Unit tests'].conclusion === 'skipped'
    ? pass(
        `#${pullRequest.number} satisfied ${REQUIRED_CONTEXTS.join(', ')}; Unit tests scope-skipped, validated by Native package matrix`
      )
    : pass(`#${pullRequest.number} passed ${REQUIRED_CONTEXTS.join(', ')}`);
}

/**
 * The setting itself is not readable by the workflow token, so the newest published release of
 * the repository stands for it: it shows that immutability was on when that release was made.
 */
export function checkImmutability({ releases }) {
  const [newest] = releases
    .filter((release) => release.draft !== true)
    .sort((left, right) => Date.parse(right.published_at) - Date.parse(left.published_at));
  if (!newest) return fail('no published release shows that release immutability is on');
  return newest.immutable === true
    ? pass(`${newest.tag_name} is immutable`)
    : fail(`the newest published release ${newest.tag_name} is not immutable`);
}

/** Stable latest remains monotonic; alpha tags are unique and converge latest separately. */
export function checkMonotonic({ releases, product, tag }) {
  if (isAlphaVersion(versionOfTag(tag, product))) {
    return releases.some((release) => release.draft !== true && release.tag_name === tag)
      ? fail(`${tag} is already published`)
      : pass('unique alpha tag; latest selection is verified independently');
  }
  const [newest] = publishedReleases(releases, product);
  if (!newest) return pass('no published release of the product yet');
  return compareVersions(versionOfTag(tag, product), versionOfTag(newest.tag_name, product)) > 0
    ? pass(`newer than ${newest.tag_name}`)
    : fail(`${newest.tag_name} is already published and is not older than ${tag}`);
}

/** Count the Go ledger or a historical Rust list, skipping nested values, strings and comments. */
export function countMigrations(source) {
  const start =
    /^var migrationNames = \[\.\.\.\]string\{/m.exec(source) ??
    /\bconst\s+MIGRATIONS\s*:[^=]*=\s*&\[/.exec(source);
  if (!start) return 0;
  let depth = 1;
  let count = 0;
  let pending = false;
  for (let index = start.index + start[0].length; index < source.length; index += 1) {
    const char = source[index];
    const next = source[index + 1];
    if (char === '/' && next === '/') {
      while (index < source.length && source[index] !== '\n') index += 1;
    } else if (char === '/' && next === '*') {
      index = source.indexOf('*/', index + 2);
      if (index < 0) throw new Error('An unterminated comment in the migration list.');
      index += 1;
    } else if (char === '"') {
      pending = true;
      for (index += 1; index < source.length && source[index] !== '"'; index += 1) {
        if (source[index] === '\\') index += 1;
      }
    } else if ('([{'.includes(char)) {
      pending = true;
      depth += 1;
    } else if (')]}'.includes(char)) {
      depth -= 1;
      if (depth === 0) return pending ? count + 1 : count;
    } else if (char === ',' && depth === 1) {
      if (pending) count += 1;
      pending = false;
    } else if (!/\s/.test(char)) {
      pending = true;
    }
  }
  throw new Error('The migration list is not closed.');
}

/** A conventional-commit `!` after the type or scope, or a `BREAKING CHANGE:` footer. */
export function isBreaking({ subject, body = '', breaking = false }) {
  return breaking || /^[a-z]+(\([^)]*\))?!:/.test(subject) || /^BREAKING[ -]CHANGE:/m.test(body);
}

/**
 * Holds a release that carries a breaking change, and outside the alpha channel one that carries
 * a new migration: `counts` are the entries of each of the component's migration files at the
 * candidate's commit and at its newest published ancestor release (`previous.counts`), `commits` the
 * release's own commits. An alpha publishes its migrations, which are forward-only, so it only
 * reports them.
 */
export function checkMigration({ files, counts, previous, commits, alpha = false }) {
  if (!previous) return pass('the first release of the product: nothing to compare with');
  const added = files.find((file) => counts[file] > (previous.counts[file] ?? 0));
  const growth = added
    ? `${added} has ${counts[added]} migrations, ${previous.counts[added] ?? 0} in ${previous.tag}`
    : '';
  if (added && !alpha) return fail(growth);
  const breaking = commits.find(isBreaking);
  if (breaking)
    return fail(`commit ${short(breaking.sha)} is a breaking change: ${breaking.subject}`);
  return pass(
    added
      ? `${growth}; an alpha publishes its migrations, and no commit is a breaking change`
      : `no new migration and no breaking change since ${previous.tag}`
  );
}

/**
 * The gate of the upgrade proof, from the result of `native-release-upgrade.yml`: it proved the
 * upgrade, found nothing to upgrade from, or could not run at this commit (`reason` then says why,
 * verbatim, so the owner sees it).
 */
export function checkUpgrade({ result, outcome, reason = '', url = '' }) {
  if (outcome === 'predates') return fail(reason);
  if (result === 'success' && outcome === 'nothing') {
    return pass('the first release of the product: nothing to upgrade from');
  }
  if (result === 'success' && outcome === 'proved') return pass('the upgrade proof passed');
  // `reason` is the cause the failed hosts' logs name, when there is one; the run is always cited.
  const detail = [reason, url && (reason ? `(${url})` : url)].filter(Boolean).join(' ');
  return fail(`the upgrade proof ${result}${detail ? `: ${detail}` : ''}`);
}

export const COLAB_WORKFLOW = '.github/workflows/page-browser.yml';
/** A tracked flake gets one rerun (attempt 2); a run that needed more does not publish. */
export const COLAB_MAX_ATTEMPT = 2;
/** How long the gate waits for a Pages run still going; the window starts when early gates finish. */
export const COLAB_WAIT_MS = 30 * 60_000;

// The pinned title identifies the input checked against HEAD in every release job.
// head_sha identifies the workflow definition on main, which can advance after capture.
export function isColabCutRun(run, sha) {
  return (
    /^[a-f0-9]{40}$/.test(sha) &&
    Number.isSafeInteger(run?.id) &&
    run.id > 0 &&
    run.event === 'workflow_dispatch' &&
    run.head_branch === 'main' &&
    run.path === COLAB_WORKFLOW &&
    typeof run.head_sha === 'string' &&
    /^[a-f0-9]{40}$/.test(run.head_sha) &&
    run.display_title === `Pages pinned release cut ${sha}`
  );
}

/** The commit a release-pinned run tests, or '' for any other run. */
export function colabRunSha(run) {
  const sha = /([a-f0-9]{40})$/.exec(run?.display_title ?? '')?.[1];
  return sha && isColabCutRun(run, sha) ? sha : '';
}

/** The newest finished full run of any commit: a release cut's or a batch's (colab-batch.mjs). */
export function latestFullRun(runs) {
  return runs
    .filter(
      (run) =>
        colabRunSha(run) &&
        run.status === 'completed' &&
        !['cancelled', 'skipped', 'startup_failure'].includes(run.conclusion)
    )
    .sort((left, right) => right.id - left.id)[0];
}

/**
 * The jobs every release cut runs (page-browser.yml), by their check names. A run can conclude
 * `success` with a skipped job, so each must be there and have succeeded. The app component specs
 * are not one of them: an alpha cut does not run them.
 */
const acceptanceJobs = [1, 2, 3, 4, 5, 6, 7, 8].map(
  (shard) => `Pages real-binary acceptance (Chromium, shard ${shard}/8)`
);
export const COLAB_CUT_JOBS = [
  'Select affected Pages browser checks',
  'Pages browser (Chromium, Firefox; WebKitGTK refusal)',
  'Pages real executables (built once)',
  'Pages native served specs (Chromium)',
  ...acceptanceJobs,
];

/** The first cut job that is not there exactly once and successful, or '' when all are. */
export function colabJobProblem(jobs) {
  for (const name of COLAB_CUT_JOBS) {
    const found = jobs.filter((job) => job.name === name);
    if (found.length !== 1) return `${found.length ? 'repeats' : 'has no'} job "${name}"`;
    if (found[0].conclusion !== 'success') return `job "${name}" concluded ${found[0].conclusion}`;
  }
  return '';
}

/**
 * The newest release-dispatched Pages browser run of the release commit decides. `pending` means it is
 * still going; the caller waits or gives up at its deadline. `readJobs` lists the jobs of the
 * attempt that is being judged.
 */
export function checkColabRun({ runs, sha, readJobs, product, readOutcomes }) {
  const own = runs.filter((run) => isColabCutRun(run, sha)).sort((a, b) => b.id - a.id);
  if (!own.length) return fail(`no release-dispatched Pages browser run exists for ${short(sha)}`);
  const run = own[0];
  const attempt = Number(run.run_attempt);
  const named = `${run.html_url} (attempt ${attempt})`;
  if (run.status !== 'completed')
    return { ok: false, pending: true, reason: `${named} is ${run.status}` };
  const exemption = (candidate) => {
    if (candidate.conclusion !== 'failure' || !product) return {};
    if (
      !Number.isSafeInteger(candidate.run_attempt) ||
      candidate.run_attempt < 1 ||
      candidate.run_attempt > COLAB_MAX_ATTEMPT
    )
      return { reason: 'invalid run attempt' };
    return unaffectedByFailure({
      product,
      run: candidate,
      sha: colabRunSha(candidate),
      required: COLAB_CUT_JOBS,
      shards: acceptanceJobs,
      readJobs,
      readOutcomes,
    });
  };
  const hold = (text, reason) => fail(reason ? `${text}. No exemption: ${reason}` : text);
  if (!Number.isSafeInteger(attempt) || attempt < 1 || attempt > COLAB_MAX_ATTEMPT)
    return fail(`${named} passed only after more than the one rerun a tracked flake gets`);
  let reason = `${named} passed`;
  if (run.conclusion === 'success') {
    const problem = colabJobProblem(readJobs(run));
    if (problem) return fail(`${named} ${problem}`);
  } else {
    const { files, reason: refusal } = exemption(run);
    if (!files) return hold(`${named} concluded ${run.conclusion}`, refusal);
    reason = `${named} failed outside ${product} in ${files}`;
  }
  const later = latestFullRun(runs);
  if (later.id > run.id && later.conclusion !== 'success') {
    const { files, reason: refusal } = exemption(later);
    if (!files) return hold(`${reason}, but a later full run is red: ${later.html_url}`, refusal);
    reason += `. Later ${later.html_url} (attempt ${later.run_attempt}) failed outside ${product} in ${files}`;
  }
  return pass(reason);
}

/** Always read the verdict. The deadline limits waiting for pending evidence only. */
export function waitForColabRun({
  read,
  readJobs,
  product,
  readOutcomes,
  sha,
  deadline,
  now = Date.now,
  sleep,
  intervalMs = 60_000,
}) {
  for (;;) {
    let outcome;
    try {
      outcome = checkColabRun({ runs: read(), sha, readJobs, product, readOutcomes });
    } catch (error) {
      outcome = { ok: false, pending: true, reason: `the run lookup failed: ${error.message}` };
    }
    if (!outcome.pending) return outcome;
    if (now() + intervalMs > deadline)
      return fail(`${outcome.reason} at the ${Math.round(COLAB_WAIT_MS / 60_000)}-minute deadline`);
    sleep(intervalMs);
  }
}

/** The verdict `finish` receives from the preceding Pages step. */
export function checkColab({ result, reason = '' }) {
  if (result === 'success') return pass(reason);
  if (result === 'failure') return fail(reason || 'the Pages browser run did not pass');
  return fail('the Pages browser gate did not run');
}

const readColabRuns = (repository) =>
  ghJson([
    'api',
    `repos/${repository}/actions/workflows/page-browser.yml/runs?branch=main&event=workflow_dispatch&per_page=100`,
  ]).workflow_runs;
const readColabJobs = (repository) => (run) => {
  const page = ghJson([
    'api',
    `repos/${repository}/actions/runs/${run.id}/attempts/${run.run_attempt}/jobs?per_page=100`,
  ]);
  if (page.total_count !== page.jobs.length) throw new Error('Incomplete Pages job listing.');
  return page.jobs;
};
const readMainVerification = (repository, sha) =>
  checkMainRun({
    runs: readRuns(ghJson(['api', `repos/${repository}/${mainRunsRoute(sha)}`])),
    sha,
    readJobs: (run) => readJobPage(ghJson(['api', `repos/${repository}/${mainJobsRoute(run)}`])),
  });
const sleepSync = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
const oneLine = (text) => text.replace(/[\r\n]+/g, ' ').slice(0, 900);

/**
 * Runs the named gates in order and stops at the first that fails. `skip` names the one gate a
 * hold release does not run. `checks` maps a gate to a function, so evidence is only gathered
 * for gates that run.
 */
export function runGates({ order, checks, skip = '' }) {
  const results = [];
  for (const gate of order) {
    if (gate === skip) {
      results.push({ gate, ok: true, skipped: true, reason: 'skipped by the hold release' });
      continue;
    }
    const outcome = checks[gate]();
    results.push({ gate, ...outcome });
    if (!outcome.ok) return { held: { gate, reason: outcome.reason }, results };
  }
  return { held: null, results };
}

/** Markdown for the run summary. */
export function renderGateSummary({ tag, results, held, dry = false }) {
  const lines = [`### Publication gates${dry ? ' (dry run)' : ''} for \`${tag}\``, ''];
  for (const { gate, ok, skipped, reason } of results) {
    lines.push(
      `- ${skipped ? 'skipped' : ok ? 'passed' : 'FAILED'} \`${gate}\`${reason ? `: ${reason}` : ''}`
    );
  }
  lines.push(
    '',
    dry
      ? held
        ? `**Would hold** at \`${held.gate}\`: ${held.reason}. Nothing was recorded.`
        : 'Every gate passed; nothing was recorded or published.'
      : held
        ? `**Held** at \`${held.gate}\`: ${held.reason}. It carries \`${HOLD_ASSET}\` until it is published by hand or the hold is released by dispatch.`
        : results.some(({ gate }) => gate === 'page')
          ? 'Every gate passed. The next step publishes the release.'
          : 'Early gates passed. Publication still requires the final decision.'
  );
  return `${lines.join('\n')}\n`;
}

// ---- evidence, gathered from git and the GitHub API --------------------------------------

function spawn(command, args, options = {}) {
  const result = spawnSync(command, args, {
    encoding: 'utf8',
    timeout: 120_000,
    maxBuffer: 64 * 1024 * 1024,
    ...options,
  });
  if (result.error) throw result.error;
  return result;
}
const git = (args, input) => {
  const result = spawn('git', args, { input, timeout: args[0] === 'fetch' ? 30_000 : 120_000 });
  if (result.status !== 0)
    throw new Error(`git ${args[0]} failed: ${result.stderr.trim()}`, {
      cause: { status: result.status },
    });
  return result.stdout;
};
const ghJson = (args) => {
  const result = spawn('gh', args);
  if (result.status !== 0) throw new Error(`gh ${args[0]} failed: ${result.stderr.trim()}`);
  return JSON.parse(result.stdout);
};

const GO_LEDGER = 'go/internal/adapters/storage/migration_names.go';
const RUST_LEDGER = 'rust/crates/tmt-adapters/src/storage/migrations.rs';

function fileCount(sha, file, historical) {
  if (file === GO_LEDGER) {
    // A previous CLI cut can predate the Go ledger. Never substitute the
    // historical list for a missing or malformed candidate.
    const ledger =
      historical && spawn('git', ['cat-file', '-e', `${sha}:${file}`]).status !== 0
        ? RUST_LEDGER
        : file;
    const count = countMigrations(git(['show', `${sha}:${ledger}`]));
    if (!count) throw new Error(`Missing migration list in ${ledger} at ${sha}`);
    return count;
  }
  const result = spawn('git', ['show', `${sha}:${file}`]);
  return result.status === 0 ? countMigrations(result.stdout) : 0;
}

async function earlyChecks({ product, tag, release, releases, repository }) {
  // Only early and dry gates need the conventional commit parser and cut history.
  const { releaseCommits, releaseCutHistory } = await import('./release-cut.mjs');
  // Freeze metadata once, then import only its missing published refs before
  // declaration ancestry caches or migration history can observe stale tags.
  reconcilePublishedTags(
    releases
      .filter((row) => row.draft !== true && productOfTag(row.tag_name))
      .map((row) => row.tag_name),
    git
  );
  const sha = release.target_commitish;
  // Compatibility is a preflight, never a hold-skippable publication permission.
  if (declaresMinimumCli(product)) {
    const context = {
      map: declarationSource(sha),
      product,
      cut: sha,
      releases,
      observeCli: declarationAncestry({ repository }),
    };
    const record =
      release.draft === undefined
        ? resolveDeclaration({ ...context, observeCli: gitDeclarationAncestry(git) })
        : readDeclarationMarker(release.body);
    verifyDeclaration({ ...context, record });
  }
  return {
    channel: () => checkChannel({ product, tag }),
    commit: () => {
      const onMain = spawn('git', ['merge-base', '--is-ancestor', sha, 'HEAD']).status === 0;
      const pulls = onMain ? ghJson(['api', `repos/${repository}/commits/${sha}/pulls`]) : [];
      const pullRequest = pulls.find((pull) => pull.merged_at && pull.merge_commit_sha === sha);
      const checkRuns = pullRequest
        ? ghJson([
            'api',
            '--paginate',
            '--slurp',
            `repos/${repository}/commits/${pullRequest.head.sha}/check-runs`,
          ]).flatMap((page) => page.check_runs)
        : [];
      return checkCommit({
        sha,
        onMain,
        pullRequest: pullRequest && { number: pullRequest.number, head: pullRequest.head.sha },
        checkRuns,
      });
    },
    main: () => readMainVerification(repository, sha),
    immutability: () => checkImmutability({ releases }),
    monotonic: () => checkMonotonic({ releases, product, tag }),
    migration: () => {
      const { map, workspace } = readReleaseSourceAtRef(sha, {
        root: process.cwd(),
        warm: true,
        product,
      });
      const component = componentOfProduct(map, product);
      const alpha = isAlphaVersion(versionOfTag(tag, product));
      const previousCut = releaseCutHistory({
        releases,
        map,
        product,
        cut: sha,
        git,
        excludeTag: tag,
      }).previous;
      const count = (at) =>
        Object.fromEntries(
          component.migrations.map((file) => [file, fileCount(at, file, at !== sha)])
        );
      if (!previousCut) {
        return checkMigration({
          files: component.migrations,
          counts: {},
          previous: null,
          commits: [],
          alpha,
        });
      }
      const previousSha = previousCut.sha;
      return checkMigration({
        files: component.migrations,
        counts: count(sha),
        previous: { tag: previousCut.tag, counts: count(previousSha) },
        commits: releaseCommits(
          {
            from: previousSha,
            to: sha,
            product,
            map,
            workspace,
          },
          git
        ),
        alpha,
      });
    },
  };
}

function assetText({ repository }) {
  return (asset) => {
    const result = spawn('gh', [
      'api',
      '--allow-escape-sequences',
      '-H',
      'Accept: application/octet-stream',
      `repos/${repository}/releases/assets/${asset.id}`,
    ]);
    if (result.status !== 0) throw new Error(`gh could not read ${asset.name}: ${result.stderr}`);
    return result.stdout;
  };
}

function output(environment, values) {
  const text = Object.entries(values)
    .map(([key, value]) => `${key}=${value}\n`)
    .join('');
  if (environment.GITHUB_OUTPUT) appendFileSync(environment.GITHUB_OUTPUT, text);
  else process.stdout.write(text);
}

function report(environment, text) {
  process.stderr.write(text);
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, text);
}

async function main(argv, environment) {
  const [command, ...rest] = argv;
  const { values } = parseArgs({
    args: rest,
    options: {
      product: { type: 'string' },
      tag: { type: 'string' },
      rerun: { type: 'boolean', default: false },
      'rerun-gate': { type: 'string', default: '' },
      'release-hold': { type: 'boolean', default: false },
      started: { type: 'string' },
      'page-result': { type: 'string', default: '' },
      'page-reason': { type: 'string', default: '' },
      'upgrade-result': { type: 'string', default: '' },
      'upgrade-outcome': { type: 'string', default: '' },
      'upgrade-reason': { type: 'string', default: '' },
      skip: { type: 'string', default: '' },
      sha: { type: 'string', default: '' },
      'on-main': { type: 'boolean', default: false },
    },
  });
  for (const name of ['product', 'tag']) {
    if (!values[name]) throw new Error(`--${name} is required.`);
  }
  const repository = environment.GITHUB_REPOSITORY;
  if (!repository) throw new Error('GITHUB_REPOSITORY is not set.');
  const browserEvidence = {
    product: values.product,
    readJobs: readColabJobs(repository),
    readOutcomes: (run, shards) => readFailureReports(repository, run, colabRunSha(run), shards),
  };
  if (command === 'dry') {
    if (!values.sha) throw new Error('--sha is required.');
    // Rehearse the mandatory source requirement without a draft or publication rights.
    if (values.product === 'digest') ghApi({ repository }).readPricing(values.sha);
    const { held, results } = runGates({
      order: EARLY_GATES.filter(
        (gate) => gate !== 'main' && (gate !== 'commit' || values['on-main'])
      ),
      checks: await earlyChecks({
        product: values.product,
        tag: values.tag,
        release: { target_commitish: values.sha },
        releases: ghApi({ repository }).listReleases(),
        repository,
      }),
    });
    report(environment, renderGateSummary({ tag: values.tag, results, held, dry: true }));
    // A rehearsal runs beside the candidate's full main run and has no release dispatch of its own:
    // report both lookups, never hold on them.
    const lookups = {
      main: () => readMainVerification(repository, values.sha),
      page: () =>
        checkColabRun({
          runs: readColabRuns(repository),
          sha: values.sha,
          ...browserEvidence,
        }),
    };
    for (const [gate, look] of Object.entries(lookups)) {
      let outcome;
      try {
        outcome = look();
      } catch (error) {
        outcome = fail(`the run lookup failed: ${error.message}`);
      }
      report(
        environment,
        `- reported, never held in a rehearsal: \`${gate}\` ${outcome.ok ? 'would pass' : outcome.pending ? 'still running' : 'would hold'}: ${outcome.reason}\n`
      );
    }
    if (held)
      throw new Error(`The rehearsal would hold ${values.tag} at ${held.gate}: ${held.reason}`);
    return;
  }
  if (command === 'page') {
    // Use the early gate's draft identity instead of enumerating releases a second time.
    // Finish independently re-reads the draft before accepting a pass.
    const sha = values.sha;
    const started = Number(values.started);
    const outcome =
      !/^[0-9a-f]{40}$/.test(sha) ||
      !Number.isSafeInteger(started) ||
      started <= 0 ||
      started > Date.now()
        ? fail('missing or invalid early Pages gate evidence')
        : waitForColabRun({
            read: () => readColabRuns(repository),
            ...browserEvidence,
            sha,
            deadline: started + COLAB_WAIT_MS,
            sleep: sleepSync,
          });
    report(
      environment,
      `Pages browser gate for \`${values.tag}\` (${short(sha)}): ${outcome.ok ? 'passed' : 'FAILED'}: ${outcome.reason}\n`
    );
    output(environment, {
      page_result: outcome.ok ? 'success' : 'failure',
      page_reason: oneLine(outcome.reason),
    });
    return;
  }
  const runUrl = `${environment.GITHUB_SERVER_URL ?? 'https://github.com'}/${repository}/actions/runs/${environment.GITHUB_RUN_ID ?? ''}`;
  const api = ghApi({ repository });
  // Early gates compare publications. Finish needs only the current draft.
  const releases = command === 'early' ? api.listReleases() : null;
  const release = releases
    ? releases.find((candidate) => candidate.tag_name === values.tag)
    : api.readRelease(values.tag);
  if (!release) throw new Error(`There is no release ${values.tag}.`);
  if (release.draft !== true) throw new Error(`Release ${values.tag} is already published.`);
  const sha = release.target_commitish;
  // Re-read the durable hold at each job boundary; never clear a different release or gate.
  const rerunHold = (gate = '') => {
    const hold = readHold({ api, tag: values.tag, download: assetText({ repository }) });
    const names = new Set((release.assets ?? []).map(({ name }) => name));
    if (
      !names.has(BUNDLE_ASSET) ||
      names.has(FAILURE_ASSET) ||
      !hold ||
      hold.tag !== values.tag ||
      hold.sha !== sha ||
      !GATES.includes(hold.gate) ||
      (gate && hold.gate !== gate)
    ) {
      throw new Error(
        'Rerun gate or marker mismatch; requires a matching bundled hold with a known gate, tag and commit. The hold is unchanged.'
      );
    }
    return hold;
  };

  if (command === 'early') {
    if (values.rerun && values['release-hold'])
      throw new Error('Rerun and release-hold are separate runs.');
    let skip = '';
    let rerunGate = '';
    if (values.rerun) {
      rerunGate = rerunHold().gate;
    }
    if (values['release-hold']) {
      const hold = readHold({ api, tag: values.tag, download: assetText({ repository }) });
      if (!hold) throw new Error(`Draft ${values.tag} carries no ${HOLD_ASSET} to release.`);
      if (hold.gate === UNSKIPPABLE_GATE) {
        throw new Error(
          `Draft ${values.tag} is held by the ${UNSKIPPABLE_GATE} gate: a release that is not an alpha is published by hand, with the owner's explicit OK, never by releasing the hold.`
        );
      }
      skip = hold.gate;
    }
    const { held, results } = runGates({
      order: EARLY_GATES,
      checks: await earlyChecks({
        product: values.product,
        tag: values.tag,
        release,
        releases,
        repository,
      }),
      skip: EARLY_GATES.includes(skip) ? skip : '',
    });
    if (held && !values.rerun) recordHold({ api, tag: values.tag, hold: { sha, ...held, runUrl } });
    report(environment, renderGateSummary({ tag: values.tag, results, held }));
    output(environment, {
      held: held?.gate ?? '',
      skip,
      ...(values.rerun ? { rerun_gate: rerunGate } : {}),
      ...(!held && skip !== 'page' ? { page_sha: sha, page_started: Date.now() } : {}),
    });
  } else if (command === 'finish') {
    const rerunGate = values['rerun-gate'];
    if (rerunGate) {
      if (values.skip) throw new Error('Rerun cannot skip a gate; the hold is unchanged.');
      rerunHold(rerunGate);
    }
    const { held, results } = runGates({
      order: FINISH_GATES,
      checks: {
        page: () =>
          values.sha !== sha || !/^[0-9a-f]{40}$/.test(sha)
            ? fail('Pages evidence does not match the draft commit')
            : checkColab({ result: values['page-result'], reason: values['page-reason'] }),
        upgrade: () =>
          checkUpgrade({
            result: values['upgrade-result'],
            outcome: values['upgrade-outcome'],
            reason: values['upgrade-reason'],
            url: runUrl,
          }),
      },
      skip: FINISH_GATES.includes(values.skip) ? values.skip : '',
    });
    if (held) {
      if (!rerunGate) recordHold({ api, tag: values.tag, hold: { sha, ...held, runUrl } });
    } else clearHold({ api, tag: values.tag });
    report(environment, renderGateSummary({ tag: values.tag, held, results }));
    output(environment, { held: held?.gate ?? '' });
  } else {
    throw new Error('Usage: publication-gates.mjs dry|early|page|finish --product P --tag TAG ...');
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    await main(process.argv.slice(2), process.env);
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}
