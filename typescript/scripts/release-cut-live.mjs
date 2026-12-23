import { declarationMarker } from './release-declaration.mjs';
// Trusted-main adapter: the cut planner remains pure; only this owner drafts and dispatches.
import assert from 'node:assert/strict';
import { appendFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { readReleaseSourceAtRef } from './release-source-at-ref.mjs';
import { componentOfProduct, releasePolicy } from './native-release-policy.mjs';
import { COLAB_MAX_ATTEMPT, isColabCutRun } from './publication-gates.mjs';
import { retryReleaseRead, unreadableAnswer } from './release-read-retry.mjs';
import { isAlphaVersion } from './release-versions.mjs';
import { planReleaseCuts } from './release-cut.mjs';
import { createReleaseReader, readCutMetadata } from './release-cut-read.mjs';
import { runPackedCommand } from './packed-command.mjs';

const ROOT = fileURLToPath(new URL('../../', import.meta.url));
const SHA = /^[a-f0-9]{40}$/;

function isNewerReleasePush(push, head, currentId) {
  return (
    Number.isSafeInteger(push?.id) &&
    push.id > currentId &&
    push.path === '.github/workflows/release.yml' &&
    push.event === 'push' &&
    push.head_branch === 'main' &&
    push.head_sha === head &&
    (push.status === 'completed'
      ? push.conclusion === 'success'
      : ['queued', 'in_progress', 'pending', 'waiting', 'requested'].includes(push.status) &&
        push.conclusion === null)
  );
}

/** REST only, with one shared deadline/request budget including metadata pagination. */
export function createCutClient(
  { repository, token, ref, pushRunId, observe },
  execute = runPackedCommand
) {
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository ?? '') || !token)
    throw new Error('Release cut needs repository and draft-visible credentials.');
  let requests = 0;
  let reconciliationReads = 0;
  // MEASURED incident: 67 s to first draft, then ~28 s/row. MODELED six-row
  // provision with the earlier-run lookup, dispatch and readback: 67 + 3*5.6 + 6*28 = 251.8 s,
  // 78.2 s margin, 30 s read-only reserve = 360 s.
  // Normal six-row REST work <= 2 + 60 + 2 + 3 + 6*5 = 97; reserve three of 180 calls.
  const deadline = Date.now() + 360_000;
  const command = (executable, args, options, reconciliation = false) => {
    const stage = reconciliation ? 'reconciliation' : 'normal';
    const limit = reconciliation ? 180 : 177;
    const end = deadline - (reconciliation ? 0 : 30_000);
    if (requests >= limit || Date.now() >= end || (reconciliation && reconciliationReads >= 3))
      throw new Error(`Live cut REST budget exceeded (${stage}; ${requests}/180 calls).`);
    requests += 1;
    if (reconciliation) reconciliationReads += 1;
    const started = Date.now();
    try {
      return execute(executable, args, {
        ...options,
        timeoutMs: Math.min(options.timeoutMs, end - started),
      });
    } finally {
      const method = args[args.indexOf('--method') + 1];
      observe?.({
        kind: 'rest',
        stage,
        request: requests,
        method,
        route: args[1],
        elapsedMs: Date.now() - started,
      });
    }
  };
  const api = (path, method = 'GET', fields = [], reconciliation = false, timeoutMs = 10_000) => {
    if (method !== 'GET' && ref !== 'refs/heads/main')
      throw new Error('Release cut writes are main-only.');
    const output = command(
      'gh',
      ['api', `repos/${repository}/${path}`, '--method', method, ...fields],
      {
        cwd: ROOT,
        env: { ...process.env, GH_TOKEN: token },
        timeoutMs,
      },
      reconciliation
    );
    return output.trim() ? JSON.parse(output) : null;
  };
  const main = () => {
    const sha = api('git/ref/heads/main')?.object?.sha;
    if (typeof sha !== 'string' || !SHA.test(sha))
      throw new Error('Main ref has no exact cut SHA.');
    return sha;
  };
  const isPush = Number.isSafeInteger(pushRunId) && pushRunId > 0;
  const supersedingPush = (head) => {
    const page = api(
      `actions/workflows/release.yml/runs?event=push&branch=main&head_sha=${head}&per_page=1`
    );
    const push = page?.workflow_runs?.[0];
    if (!isNewerReleasePush(push, head, pushRunId))
      throw new Error(`Colab dispatch refused: no newer main release push for ${head}.`);
    return { head, pushRunId: push.id };
  };
  return {
    main,
    metadata: (cut) =>
      readCutMetadata({ repository, cut, token, draftVisibility: 'trusted' }, command),
    release: (id) => {
      if (!Number.isSafeInteger(id) || id <= 0) throw new Error('Invalid draft identity.');
      return api(`releases/${id}`);
    },
    tagged: (tag) => {
      const refs = api(`git/matching-refs/tags/${encodeURIComponent(tag)}`);
      if (!Array.isArray(refs) || refs.some((row) => typeof row.ref !== 'string'))
        throw new Error('Incomplete tag discovery.');
      return refs.some((row) => row.ref === `refs/tags/${tag}`);
    },
    draft: ({ tag, cut, body, product }) => {
      const policy = releasePolicy(product);
      const fields = [
        '-f',
        `tag_name=${tag}`,
        '-f',
        `target_commitish=${cut}`,
        '-f',
        `name=${tag}`,
        '-f',
        `body=${body}`,
        '-F',
        'draft=true',
        '-F',
        `prerelease=${policy.prerelease}`,
        '-f',
        'make_latest=false',
      ];
      let unreadable = 'no release identity';
      try {
        const created = api('releases', 'POST', fields);
        if (Number.isSafeInteger(created?.id)) return created;
      } catch (error) {
        if (!unreadableAnswer(error)) throw error;
        unreadable = error.message.split('\n', 1)[0];
      }
      // The draft may exist. Read it by exact tag, and never send a second create in this run.
      let found;
      try {
        found = createReleaseReader({ repository, token }, (executable, args, options) =>
          command(executable, args, options)
        ).byTag(tag);
      } catch (error) {
        throw new Error(
          `Draft create unanswered (${unreadable}); readback failed: ${error.message.split('\n', 1)[0]}`
        );
      }
      if (!found)
        throw new Error(`Draft create unanswered (${unreadable}); no draft ${tag} exists.`);
      return found;
    },
    dispatchColab: (cut, { componentSpecs = false } = {}) => {
      if (!SHA.test(cut)) throw new Error('Colab dispatch requires the captured main SHA.');
      // Avoid starting a doomed browser run if main moved during planning.
      if (isPush) {
        const head = main();
        if (head !== cut) return supersedingPush(head);
      }
      // A batch run (colab-batch.mjs) or an earlier cut may already prove this commit. Component
      // specs are not part of it, so a cut that needs them runs its own.
      if (!componentSpecs) {
        const [earlier] = api(
          'actions/workflows/colab-browser.yml/runs?branch=main&event=workflow_dispatch&per_page=30'
        )
          .workflow_runs.filter((run) => isColabCutRun(run, cut))
          .sort((left, right) => right.id - left.id);
        if (
          earlier &&
          (earlier.status !== 'completed' ||
            (earlier.conclusion === 'success' && earlier.run_attempt <= COLAB_MAX_ATTEMPT))
        )
          return earlier.id;
      }
      // Main supplies the workflow. The release_cut input pins every browser checkout.
      const id = api('actions/workflows/colab-browser.yml/dispatches', 'POST', [
        '-f',
        'ref=main',
        '-f',
        `inputs[release_cut]=${cut}`,
        ...(componentSpecs ? ['-f', 'inputs[component_specs]=true'] : []),
        '-F',
        'return_run_details=true',
      ])?.workflow_run_id;
      if (!Number.isSafeInteger(id) || id < 1)
        throw new Error('Colab dispatch returned no run ID.');
      // A newly created run can be readable before its identity fields settle.
      // Re-read until the deadline (#8062); retry reads only, never the dispatch or the captured
      // cut. A run whose fields never match is refused with the last read's reason.
      const end = Date.now() + 15_000;
      return retryReleaseRead(
        () => {
          const remaining = end - Date.now();
          if (remaining <= 0) throw new Error(`Colab run ${id} readback deadline exceeded.`);
          const run = api(`actions/runs/${id}`, 'GET', [], false, Math.min(10_000, remaining));
          if (Date.now() >= end) throw new Error(`Colab run ${id} readback deadline exceeded.`);
          if (run?.id === id && isColabCutRun(run, cut)) return id;
          throw new Error(`Colab run ${id} does not match main cut ${cut}.`);
        },
        {
          label: 'Colab dispatch readback',
          // 8 reads, 1 + 6 x 2 s apart, fill the 15 s deadline without spinning.
          attempts: 8,
          maxDelay: 2_000,
          retryIf: (_failure, delay) => Date.now() + delay < end,
        }
      );
    },
    dispatch: (product, tag) => {
      if (!tag || !tag.startsWith(releasePolicy(product).tagPrefix))
        throw new Error('Dispatch needs its allocated product tag.');
      api('actions/workflows/native-release.yml/dispatches', 'POST', [
        '-f',
        'ref=main',
        '-f',
        `inputs[product]=${product}`,
        '-f',
        'inputs[prepare]=false',
        '-f',
        `inputs[tag]=${tag}`,
      ]);
    },
    reconcileDispatch: ({ id, row, body, startedAt }) => {
      const draft = api(`releases/${id}`, 'GET', [], true);
      verifiedDraft(draft, row, body);
      assert.equal(draft.id, id, 'Cut draft identity changed.');
      // GitHub timestamps have whole-second precision and creation can finish
      // after our POST aborts. Read since its floored start, not a client-abort cap.
      const lower = Math.floor(startedAt / 1000) * 1000;
      const since = `>=${new Date(lower).toISOString()}`;
      const evidence = api(
        `actions/workflows/native-release.yml/runs?event=workflow_dispatch&branch=main&per_page=100&created=${encodeURIComponent(since)}`,
        'GET',
        [],
        true
      );
      const readAt = Date.now();
      assert.ok(
        Number.isSafeInteger(evidence?.total_count) &&
          evidence.total_count >= 0 &&
          Array.isArray(evidence.workflow_runs) &&
          evidence.total_count === evidence.workflow_runs.length &&
          evidence.total_count <= 100,
        'Incomplete dispatch run listing.'
      );
      const runs = evidence.workflow_runs;
      assert.ok(
        runs.every(
          (run) =>
            Number.isSafeInteger(run.id) &&
            run.id > 0 &&
            typeof run.created_at === 'string' &&
            Number.isFinite(Date.parse(run.created_at))
        ) && new Set(runs.map((run) => run.id)).size === runs.length,
        'Invalid dispatch run identities.'
      );
      const matched = runs.filter(
        (run) =>
          run.event === 'workflow_dispatch' &&
          run.head_branch === 'main' &&
          run.path === '.github/workflows/native-release.yml' &&
          run.display_title === `Native release: ${row.tag}` &&
          Date.parse(run.created_at) >= lower &&
          Date.parse(run.created_at) <= readAt &&
          run.html_url === `https://github.com/${repository}/actions/runs/${run.id}`
      );
      assert.equal(
        matched.length,
        1,
        'Dispatch is uncertain: expected exactly one matching native run.'
      );
      return { runId: matched[0].id, runUrl: matched[0].html_url };
    },
  };
}

export function cutDraftBody(row) {
  if (!SHA.test(row.cut ?? '') || !row.notes || !row.commits?.length)
    throw new Error('A cut draft requires notes and releasable source commits.');
  return `${row.notes}\n\nRelease cut: ${row.cut}\n${declarationMarker(row.declaration)}`;
}

function verifiedDraft(release, row, body) {
  assert.ok(Number.isSafeInteger(release?.id) && release.id > 0, 'Missing created draft identity.');
  assert.equal(release.draft, true, 'Cut is no longer a draft.');
  assert.equal(release.tag_name, row.tag, 'Cut draft tag changed.');
  assert.equal(release.target_commitish, row.cut, 'Cut draft target changed.');
  assert.equal(release.body, body, 'Cut draft notes changed.');
}

/** Drafts survive dispatch failure. Existing held/failed drafts are never automatically retried. */
export async function runReleaseCuts({
  client,
  git,
  live = false,
  deferred = false,
  date,
  product,
  version,
  root = ROOT,
  observe,
}) {
  const timed = async (stage, read) => {
    const started = Date.now();
    try {
      return await read();
    } finally {
      observe?.({ kind: 'phase', stage, elapsedMs: Date.now() - started });
    }
  };
  const originalGit = git;
  git = (args) => {
    const started = Date.now();
    try {
      return originalGit(args);
    } finally {
      observe?.({ kind: 'git', operation: args[0], elapsedMs: Date.now() - started });
    }
  };
  // A deferred checkout already captured main. A second read could pair
  // these scripts with a newer component map that they cannot interpret.
  const cut = await timed('capture-main', () =>
    deferred ? git(['rev-parse', '--verify', 'HEAD^{commit}']) : client.main()
  );
  if (!SHA.test(cut)) throw new Error('Expected an exact main commit for the release cut.');
  git(['fetch', '--quiet', 'origin', 'main', '--tags']);
  git(['merge-base', '--is-ancestor', cut, 'refs/remotes/origin/main']);
  const { map, workspace } = await timed('source', () =>
    readReleaseSourceAtRef(cut, {
      root,
      warm: true,
      ...(observe
        ? {
            execute: (program, args, options) => {
              const started = Date.now();
              try {
                return runPackedCommand(program, args, options);
              } finally {
                observe({
                  kind: 'source-command',
                  program,
                  operation: args[0],
                  elapsedMs: Date.now() - started,
                });
              }
            },
          }
        : {}),
    })
  );
  if (
    product &&
    (!componentOfProduct(map, product).package ||
      componentOfProduct(map, product).release === false)
  )
    throw new Error(`Cut selection names an unreleased component ${product}.`);
  if (version && !product) throw new Error('An explicit cut version needs exactly one product.');
  const versions = version ? { [product]: version } : {};
  const metadata = await timed('catalogue', () => client.metadata(cut));
  const cutDate = date ?? metadata.capturedAt?.slice(0, 10);
  const plan = await timed('initial-plan', () =>
    planReleaseCuts({ metadata, map, workspace, git, date: cutDate, versions })
  );
  if (plan.unavailable) throw new Error(plan.unavailable);
  // One browser proof per captured SHA, shared by every proposed product.
  // A dry or unchanged cut must not start any workflow.
  let colabRunId;
  const proposed = plan.components.filter(
    (row) => row.status === 'proposed' && (!product || product === row.product)
  );
  if (live && proposed.length) {
    // An alpha cut proves the real flows only; any other version keeps the component specs too.
    const componentSpecs = proposed.some((row) => !isAlphaVersion(row.version));
    const dispatch = await timed('dispatch-colab', () =>
      client.dispatchColab(cut, { componentSpecs })
    );
    if (typeof dispatch !== 'number') {
      git(['fetch', '--quiet', '--no-tags', 'origin', 'main']);
      if (git(['rev-parse', '--verify', 'refs/remotes/origin/main']) !== dispatch.head)
        throw new Error(`Colab superseding head ${dispatch.head} does not match current main.`);
      git(['merge-base', '--is-ancestor', cut, dispatch.head]);
      observe?.({ kind: 'superseded', cut, ...dispatch });
      return { ...plan, mode: 'superseded', supersededBy: dispatch, actions: [] };
    }
    colabRunId = dispatch;
    observe?.({ kind: 'colab', cut, runId: colabRunId });
  }
  const actions = [];
  let rowStarted;
  let rowStage;
  const record = (action) => {
    actions.push(action);
    observe?.({ kind: 'row', stage: rowStage, ...action, elapsedMs: Date.now() - rowStarted });
  };
  for (const row of plan.components) {
    if (product && row.product !== product) continue;
    rowStarted = Date.now();
    rowStage = 'selection';
    if (row.status !== 'proposed') {
      record({ product: row.product, status: row.status, reason: row.reason });
      continue;
    }
    try {
      // release-cut workflow concurrency serializes allocators. Reuse the captured
      // view plus our returned mutations; publication never frees a reserved number.
      rowStage = 'revalidate';
      const checked = await timed(`revalidate:${row.product}`, () =>
        planReleaseCuts({
          metadata,
          map,
          workspace,
          git,
          date: cutDate,
          versions,
          product: row.product,
        })
      );
      if (checked.unavailable) throw new Error(checked.unavailable);
      const current = checked.components.find((item) => item.product === row.product);
      if (!current) throw new Error('Component disappeared from the updated captured plan.');
      if (current.status !== 'proposed') {
        record({ product: row.product, status: current.status, reason: current.reason });
        continue;
      }
      // Our earlier allocations must not change this product's captured proposal.
      assert.deepEqual(current, row, 'Release state changed; recompute the cut on the next run.');
      rowStage = 'tag-before-create';
      if (client.tagged(row.tag))
        throw new Error('Cut tag already exists; refusing an unverified source.');
      const body = cutDraftBody(row);
      if (live) {
        rowStage = 'create';
        const created = client.draft({ product: row.product, tag: row.tag, cut, body });
        verifiedDraft(created, row, body);
        metadata.releases.push(created);
        // This exact-ID read proves the persisted identity/body/target before dispatch;
        // it is not a second catalogue snapshot and does not reselect a frozen CLI.
        rowStage = 'verify-draft';
        verifiedDraft(client.release(created.id), row, body);
        rowStage = 'tag-before-dispatch';
        if (client.tagged(row.tag))
          throw new Error('Draft unexpectedly has a tag before publication.');
        rowStage = 'dispatch';
        const startedAt = Date.now();
        try {
          await timed(`dispatch:${row.product}`, () => client.dispatch(row.product, row.tag));
        } catch (error) {
          // A timeout or HTTP 5xx can follow an accepted POST. A known
          // rejection/budget refusal is still failed, and never gets another POST.
          if (
            !unreadableAnswer(error) &&
            !/ETIMEDOUT|ECONNRESET|EPIPE|timed? out|uncertain dispatch|socket hang up|HTTP 5\d\d\b/i.test(
              error.message
            )
          )
            throw error;
          let evidence;
          let reason = error.message.split('\n', 1)[0];
          try {
            if (!client.reconcileDispatch) throw new Error('Dispatch read-back is unavailable.');
            evidence = await timed(`reconcile:${row.product}`, () =>
              client.reconcileDispatch({ id: created.id, row, body, startedAt })
            );
          } catch (readError) {
            reason += `; ${readError.message.split('\n', 1)[0]}`;
          }
          record({
            product: row.product,
            status: 'dispatch-uncertain',
            tag: row.tag,
            cut,
            reconciled: Boolean(evidence),
            ...evidence,
            reason,
          });
          continue;
        }
      }
      record({
        product: row.product,
        status: live ? 'created' : 'would-create',
        tag: row.tag,
        cut,
      });
    } catch (error) {
      // Report an uncertain POST once; never retry a create/dispatch inside this run.
      record({ product: row.product, status: 'failed', reason: error.message.split('\n', 1)[0] });
    }
  }
  return {
    ...plan,
    ...(colabRunId ? { colabRunId } : {}),
    mode: live ? 'live' : 'dry-run',
    actions,
  };
}

/** Reconciled transport uncertainty is complete, so the tick must not see a failed cut run. */
export function cutExitCode(result) {
  return result.actions.some(
    (action) =>
      action.status === 'failed' || (action.status === 'dispatch-uncertain' && !action.reconciled)
  )
    ? 1
    : 0;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    if (process.argv.length !== 2) throw new Error('Usage: release-cut-live.mjs');
    const observe = (entry) => console.error(`Release cut: ${JSON.stringify(entry)}`);
    const client = createCutClient({
      repository: process.env.GITHUB_REPOSITORY,
      token: process.env.GH_TOKEN,
      ref: process.env.GITHUB_REF,
      pushRunId:
        process.env.GITHUB_EVENT_NAME === 'push' ? Number(process.env.GITHUB_RUN_ID) : undefined,
      observe,
    });
    const git = (args) => runPackedCommand('git', args, { cwd: ROOT, env: process.env }).trimEnd();
    if (
      (process.env.PRODUCT || process.env.VERSION) &&
      process.env.GITHUB_EVENT_NAME !== 'workflow_dispatch'
    )
      throw new Error('Product/version selection requires an owner-dispatched cut.');
    const result = await runReleaseCuts({
      client,
      git,
      observe,
      live: process.env.LIVE === 'true',
      deferred: process.env.DEFERRED === 'true',
      product: process.env.PRODUCT || undefined,
      version: process.env.VERSION || undefined,
    });
    console.log(JSON.stringify(result, null, 2));
    if (process.env.GITHUB_STEP_SUMMARY) {
      const newer = result.supersededBy;
      const summary = newer
        ? `Superseded by main push ${newer.pushRunId} at ${newer.head} (Colab dispatch skipped). No drafts created.`
        : result.colabRunId
          ? `Colab dispatch: ${result.colabRunId}`
          : '';
      appendFileSync(
        process.env.GITHUB_STEP_SUMMARY,
        `## Release cuts (${result.mode})\n\nCut: ${result.cut}\n\n${summary}\n\n${result.actions.map((a) => `- ${a.product}: ${a.status}${a.reason ? ` — ${a.reason}` : ''}`).join('\n')}\n`
      );
    }
    process.exitCode = cutExitCode(result);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
