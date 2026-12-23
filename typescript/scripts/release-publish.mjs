#!/usr/bin/env node
// Publishes a complete draft release under its product's policy, then checks the published
// release. Publication cannot be undone once release immutability is on, so the two halves
// are separate and strict:
//   publish  re-reads the draft and refuses unless it is an alpha release of a released component
//            (`release: false` parks one) that carries the verified bundle and no hold or failure
//            marker; then one `gh release edit` makes it public with the policy's prerelease and
//            latest flags. The workflow calls it only after every gate passed.
//   verify   reads the published release back: it is public, immutable, carries the policy's flags,
//            its tag is on the release commit, and GitHub's release attestation covers the
//            release and every downloaded asset. A failure opens an issue and fails the run;
//            nothing is rolled back.
//   report   opens that same issue, or comments on it, for the failed checks the public install
//            smoke (`native-release-smoke.yml`) left as data in a directory.
//   node release-publish.mjs publish --product P --tag TAG [--components FILE]
//   node release-publish.mjs verify  --product P --tag TAG --directory DIR [--run-url URL] [--attempts N]
//   node release-publish.mjs report  --product P --tag TAG --directory DIR [--run-url URL]
// Both run with a token that can write, so they run this repository's main and never the
// release commit's code.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { appendFileSync, existsSync, mkdirSync, readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import {
  RELEASE_RECORD,
  RECORD_LIMIT,
  verifyReleaseRecord,
  createReleaseRecord,
  releaseRecordBytes,
  updateReleaseIndex,
  ghIndexApi,
  readIndexKeys,
  signaturePath,
  SIGNATURE_LIMIT,
  SIGNING_KEY_ENV,
  takeIndexSigner,
  verifyIndexSignature,
} from './release-index.mjs';
import { readBoundedFile } from './native-artifact-policy.mjs';
import {
  checkLatestTag,
  isProductReleased,
  productOfTag,
  publishFlags,
  releasePolicy,
  DIGEST_PRICING,
  digestPricingBytes,
} from './native-release-policy.mjs';
import { parseComponentMap } from './ci-scope.mjs';
import { BUNDLE_ASSET, FAILURE_ASSET, HOLD_ASSET } from './plan-release-builds.mjs';
import { ghApi } from './release-draft-assets.mjs';
import {
  InvalidReleaseResponse,
  parseReleaseJson,
  retryReleaseRead,
} from './release-read-retry.mjs';
import {
  declaresMinimumCli,
  declarationAncestry,
  declarationSource,
  readDeclarationMarker,
  readDeclarationReleases,
  verifyDeclaration,
} from './release-declaration.mjs';
import { isAlphaVersion, publishedReleases, versionOfTag } from './release-versions.mjs';

const COMMIT = /^[0-9a-f]{40}$/;
/** The component map of this repository, which decides what is released. */
const COMPONENTS = fileURLToPath(new URL('../../.github/components.json', import.meta.url));
/** GitHub makes the attestation and the immutable state shortly after publication, not atomically. */
const VERIFY_ATTEMPTS = 8;
const VERIFY_WAIT_MS = 15_000;
const VERIFY_LOOKUP_MS = 120_000;
const VERIFY_EXTRA_MS = 300_000;

function verifyDigestPricing({ api, release, sha, readAsset }) {
  const assets = (release.assets ?? []).filter(({ name }) => name === DIGEST_PRICING.asset);
  assert.equal(assets.length, 1, `Release needs exactly one ${DIGEST_PRICING.asset}.`);
  const expected = digestPricingBytes(api.readPricing(sha));
  const actual = digestPricingBytes(readAsset(assets[0]));
  assert.ok(
    actual.equals(expected),
    `${DIGEST_PRICING.asset} differs from ${sha}:${DIGEST_PRICING.source}.`
  );
}

/**
 * Why this draft may not be published now, or an empty string. The workflow publishes only after
 * the gates passed, but publication cannot be undone, so the draft is read again here, and the
 * limits of the standing authorization are enforced here too: only a release of the alpha channel,
 * and only of a component that is released (`released` is false for `release: false`).
 */
export function publishBlocker({ release, product, tag, released = true }) {
  if (productOfTag(tag) !== product) return `${tag} is not a ${product} release tag`;
  if (!isAlphaVersion(versionOfTag(tag, product))) {
    return `${tag} is not an alpha release (X.Y.Z-alpha.N); only the owner publishes any other`;
  }
  if (!released) return `${product} is not released (release: false in .github/components.json)`;
  if (!release) return `there is no release ${tag}`;
  if (release.draft !== true) return `${tag} is already published`;
  const names = new Set((release.assets ?? []).map(({ name }) => name));
  if (!names.has(BUNDLE_ASSET)) return `${tag} has no verified bundle (${BUNDLE_ASSET})`;
  if (names.has(HOLD_ASSET)) return `${tag} is held (${HOLD_ASSET})`;
  if (names.has(FAILURE_ASSET)) return `${tag} carries a recorded failure (${FAILURE_ASSET})`;
  if (!names.has(signaturePath(RELEASE_RECORD)))
    return `${tag} has no signed release record (${signaturePath(RELEASE_RECORD)})`;
  if (!COMMIT.test(release.target_commitish)) {
    return `the target ${release.target_commitish} of ${tag} is not a commit`;
  }
  return '';
}

const githubServerFailure = (failure) =>
  /\bHTTP 5\d\d\b/i.test(String(failure?.message ?? failure));

/** Bounded convergence after publication: never leave a stale max-version decision unchecked. */
export function convergeCliLatest({ api, tag, attempts = 3, wait = () => {} }) {
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    const published = publishedReleases(api.listReleases(), 'cli');
    if (!published.some((release) => release.tag_name === tag)) {
      wait();
      continue;
    }
    const highest = published[0].tag_name;
    if (api.latestRelease()?.tag_name !== highest) {
      try {
        api.setLatest(highest);
      } catch (failure) {
        if (!githubServerFailure(failure) || attempt === attempts - 1) throw failure;
        // The PATCH may have applied. Spend a convergence round and recompute the
        // highest visible version instead of blindly promoting this stale tag again.
        process.stderr.write(
          `Latest correction round ${attempt + 1}/${attempts} failed: ${failure.message}\nRe-reading published CLI versions before another correction.\n`
        );
        wait();
        continue;
      }
    }
    // Another tag may publish between discovery and promotion. Recompute after our write.
    const readbackHighest = publishedReleases(api.listReleases(), 'cli')[0]?.tag_name;
    if (readbackHighest === highest && api.latestRelease()?.tag_name === readbackHighest)
      return highest;
    wait();
  }
  throw new Error('Published CLI latest did not converge to the highest visible version.');
}

/** Publishes the draft with the product's flags. Returns the flags it applied. */
export function publishDraft({
  api,
  product,
  tag,
  released = true,
  wait = () => {},
  sleep,
  declarationEvidence,
}) {
  const missing = `there is no release ${tag}`;
  let absenceFailure;
  const release = retryReleaseRead(
    () => {
      const found = api.readRelease(tag);
      // Only an absent exact identity is transient. No catalogue/dedupe fallback.
      if (!found && publishBlocker({ release: found, product, tag, released }) === missing) {
        absenceFailure = new Error(
          `Not publishing: ${missing}. Exact tag discovery returned no release.`
        );
        throw absenceFailure;
      }
      return found;
    },
    {
      label: 'Publication draft discovery',
      retryIf: (failure) => failure === absenceFailure,
      sleep,
    }
  );
  const blocker = publishBlocker({ release, product, tag, released });
  if (blocker) throw new Error(`Not publishing: ${blocker}.`);
  if (declaresMinimumCli(product)) {
    const evidence = declarationEvidence ?? {
      map: declarationSource(release.target_commitish),
      observeCli: declarationAncestry({ repository: process.env.GITHUB_REPOSITORY }),
    };
    const context = {
      ...evidence,
      record: readDeclarationMarker(release.body),
      product,
      cut: release.target_commitish,
    };
    const releases = readDeclarationReleases({
      ...context,
      readRelease: (tag) => api.readRelease(tag),
    });
    verifyDeclaration({ ...context, releases });
  }
  if (product === 'digest')
    verifyDigestPricing({
      api,
      release,
      sha: release.target_commitish,
      readAsset: (asset) => Buffer.from(api.downloadAsset(asset.id, DIGEST_PRICING.limit)),
    });
  const flags = publishFlags(product).map((flag) =>
    product === 'cli' && flag === '--latest=true' ? '--latest=false' : flag
  );
  api.publish(tag, flags);
  if (product === 'cli') convergeCliLatest({ api, tag, wait });
  return { flags };
}

const pass = (check, reason = '') => ({ check, ok: true, reason });
const fail = (check, reason) => ({ check, ok: false, reason });

/**
 * The checks of the release object itself. `latest` is the repository's latest release (or
 * null) and `tagCommit` the commit the published tag points at.
 */
export function checkPublishedRelease({
  release,
  latest,
  tagCommit,
  product,
  tag,
  highestCliTag = tag,
}) {
  const policy = releasePolicy(product);
  const results = [];
  results.push(
    release.draft === false ? pass('published') : fail('published', `${tag} is still a draft`)
  );
  results.push(
    release.immutable === true
      ? pass('immutable')
      : fail('immutable', `${tag} is not immutable; release immutability may be off`)
  );

  const flags = [];
  if (release.prerelease !== policy.prerelease) {
    flags.push(`prerelease is ${release.prerelease}, the policy says ${policy.prerelease}`);
  }
  if (policy.latest && highestCliTag === tag) {
    if (latest?.tag_name !== tag) {
      flags.push(`the latest release is ${latest?.tag_name ?? 'missing'}, not ${tag}`);
    }
  } else if (latest?.tag_name === tag) {
    flags.push(
      product === 'cli'
        ? `${tag} is still the latest release, though ${highestCliTag} is the highest published`
        : `${tag} became the latest release, which only a CLI release may be`
    );
  } else if (!latest) {
    flags.push('the repository has no latest release, so install.sh would not resolve');
  } else {
    if (product === 'cli' && latest.tag_name !== highestCliTag)
      flags.push(
        `the latest release is ${latest.tag_name}, not highest published ${highestCliTag}`
      );
    try {
      checkLatestTag(latest.tag_name);
    } catch (error) {
      flags.push(error.message);
    }
  }
  results.push(
    flags.length === 0
      ? pass(
          'flags',
          `${policy.prerelease ? 'prerelease' : 'release'}, latest ${policy.latest && highestCliTag === tag}`
        )
      : fail('flags', flags.join('; '))
  );

  results.push(
    tagCommit === release.target_commitish
      ? pass('tag', `${tag} is on ${release.target_commitish.slice(0, 8)}`)
      : fail(
          'tag',
          `${tag} points at ${tagCommit ?? 'nothing'}, not at ${release.target_commitish}`
        )
  );
  results.push(
    (release.assets ?? []).some(({ name }) => name === BUNDLE_ASSET)
      ? pass('bundle', `${BUNDLE_ASSET} is public`)
      : fail('bundle', `${BUNDLE_ASSET} is missing from the published release`)
  );
  return results;
}

/** Runs `attempt` until it is ok, at most `attempts` times, waiting between tries. */
function settle(attempt, { attempts, wait }) {
  let result = attempt();
  for (let count = 1; !result.ok && count < attempts; count += 1) {
    wait();
    result = attempt();
  }
  return result;
}

/**
 * Reads the published release back and returns one result per check. `api` reads the release,
 * the latest release and the tag's commit, downloads the assets and runs GitHub's attestation
 * verification; immutability, `latest` and the release attestation are waited for because GitHub
 * finishes them shortly after publishing.
 */
function verifyPublishedAssets({
  api,
  product,
  tag,
  directory,
  attempts = VERIFY_ATTEMPTS,
  sleep = () => {},
  clock = () => performance.now(),
}) {
  const wait = () => sleep(VERIFY_WAIT_MS);
  const retry = { attempts, wait };
  let remainingAttestationWaits = VERIFY_ATTEMPTS - 1;
  let extraAttestationMs = 0;
  const missing = `no attestations found for tag ${tag}`;
  const missingWithCommit = `${missing} (sha1:`;
  const missingAttestation = ({ output }) =>
    output === missing ||
    output === `no attestations found for release ${tag} in ${api.repository}` ||
    (output.startsWith(missingWithCommit) &&
      /^[a-f0-9]{40}\)$/.test(output.slice(missingWithCommit.length)));

  // Missing lookups share one retry budget; reserve the whole existing lookup bound before
  // waiting. First reads and immutable/latest convergence keep their existing semantics.
  function settleAttestation(read, label) {
    let result = read();
    for (
      let count = 1;
      !result.ok &&
      missingAttestation(result) &&
      count < attempts &&
      remainingAttestationWaits > 0 &&
      extraAttestationMs + VERIFY_WAIT_MS + VERIFY_LOOKUP_MS <= VERIFY_EXTRA_MS;
      count += 1
    ) {
      const started = clock();
      process.stderr.write(
        `${label} attestation attempt ${count}/${attempts} failed: ${result.output}\nRetrying in ${VERIFY_WAIT_MS} ms.\n`
      );
      remainingAttestationWaits -= 1;
      wait();
      result = read();
      extraAttestationMs += clock() - started;
    }
    return result;
  }

  const release = settle(() => {
    const current = api.getRelease(tag);
    return { ok: current?.immutable === true, current };
  }, retry).current;
  if (!release) return { results: [fail('published', `there is no published release ${tag}`)] };

  // GitHub moves `latest` a moment after publishing, like the rest: wait for the state the policy
  // expects before judging it. Another CLI release may publish meanwhile, so as in
  // `convergeCliLatest` the highest version is read again after `latest`, and both are judged
  // from that one observation.
  const highestCli = () =>
    product === 'cli'
      ? (publishedReleases(api.listReleases(), 'cli')[0]?.tag_name ?? null)
      : undefined;
  const observed = settle(() => {
    const before = highestCli();
    const current = api.latestRelease();
    const highest = highestCli();
    return {
      ok:
        product === 'cli'
          ? before === highest && current?.tag_name === highest
          : current?.tag_name !== tag,
      current,
      highest,
    };
  }, retry);
  const tagCommit = api.tagCommit(tag);
  const results = checkPublishedRelease({
    release,
    latest: observed.current,
    highestCliTag: observed.highest,
    tagCommit,
    product,
    tag,
  });

  const attestation = settleAttestation(() => api.verifyRelease(tag), `Release ${tag}`);
  results.push(
    attestation.ok
      ? pass('attestation', 'gh release verify passed')
      : fail('attestation', `gh release verify failed: ${attestation.output}`)
  );

  const downloaded = api.download(tag, directory);
  if (!downloaded.ok) {
    results.push(fail('assets', `the assets could not be downloaded: ${downloaded.output}`));
    return { results, release, tagCommit, downloadFailed: true };
  }
  const names = (release.assets ?? []).map(({ name }) => name);
  const failed = [];
  for (const name of names) {
    // The asset lookup can still be missing after the release lookup succeeds.
    const outcome = settleAttestation(
      () => api.verifyAsset(tag, path.join(directory, name)),
      `Asset ${name}`
    );
    if (!outcome.ok) failed.push(`${name}: ${outcome.output}`);
  }
  results.push(
    failed.length === 0
      ? pass('assets', `gh release verify-asset passed for ${names.length} assets`)
      : fail('assets', `gh release verify-asset failed for ${failed.join('; ')}`)
  );
  return { results, release, tagCommit };
}

/** Every normal verification still requires a release record. */
export function verifyPublication(input) {
  const { results, release, tagCommit, downloadFailed } = verifyPublishedAssets(input);
  if (!release || downloadFailed) return results;
  const { product, tag, directory } = input;
  if (product === 'digest') {
    try {
      verifyDigestPricing({
        api: input.api,
        release,
        sha: tagCommit,
        readAsset: () =>
          readBoundedFile(path.join(directory, DIGEST_PRICING.asset), DIGEST_PRICING.limit),
      });
      results.push(pass('pricing', 'Digest pricing asset equals the tagged source bytes'));
    } catch (error) {
      results.push(fail('pricing', error.message));
    }
  }
  const names = (release.assets ?? []).map(({ name }) => name);
  if (!names.includes(RELEASE_RECORD)) {
    results.push(
      fail('record', `release has no ${RELEASE_RECORD}; pre-record tags are expected to fail here`)
    );
  } else {
    try {
      verifyReleaseRecord({
        recordBytes: readBoundedFile(path.join(directory, RELEASE_RECORD), RECORD_LIMIT),
        product,
        tag,
        releaseId: release.id,
        sourceSha: tagCommit,
        directory,
      });
      results.push(
        pass('record', 'release record matches the verified release and downloaded bytes')
      );
    } catch (error) {
      results.push(fail('record', `release record verification failed: ${error.message}`));
    }
  }
  return results;
}

/**
 * Recheck the same verified directory; no success flag or new handoff document is accepted. The
 * pointer names the release-asset record, so that record's published `.sig` must verify against
 * the pinned keys before the signed pointer is written.
 */
export function writeVerifiedReleaseIndex({ api, indexApi, product, tag, directory, signer }) {
  assert(signer?.keys, 'Release index writes need the index signer; nothing is written unsigned');
  const release = api.getRelease(tag);
  assert(
    release && release.draft === false && release.immutable === true,
    'Index writer needs an immutable published release'
  );
  const sourceSha = api.tagCommit(tag);
  assert(
    release.tag_name === tag && release.target_commitish === sourceSha,
    'Index release/tag identity changed'
  );
  const bytes = readBoundedFile(path.join(directory, RELEASE_RECORD), RECORD_LIMIT);
  verifyReleaseRecord({
    recordBytes: bytes,
    product,
    tag,
    directory,
    releaseId: release.id,
    sourceSha,
  });
  verifyIndexSignature({
    kind: 'record',
    bytes,
    signatureBytes: readBoundedFile(
      path.join(directory, signaturePath(RELEASE_RECORD)),
      SIGNATURE_LIMIT
    ),
    keys: signer.keys,
  });
  return updateReleaseIndex({ api: indexApi, recordBytes: bytes, signer });
}

/** Operator-reviewed selection, not permission to mutate historical release assets. */
export function backfillInventory({ api, product, channel }) {
  assert(channel === 'alpha' || channel === 'stable', 'Backfill needs alpha or stable channel');
  const selected = publishedReleases(api.listReleases(), product).find(
    ({ tag_name }) => isAlphaVersion(versionOfTag(tag_name, product)) === (channel === 'alpha')
  );
  assert(selected, 'No published release for backfill channel');
  const release = api.getRelease(selected.tag_name);
  assert(
    release && release.draft === false && release.tag_name === selected.tag_name,
    'Backfill selection changed'
  );
  const sourceSha = api.tagCommit(selected.tag_name);
  assert(
    Number.isSafeInteger(release.id) && release.id > 0 && COMMIT.test(sourceSha),
    'Backfill needs actual release ID/source'
  );
  return { product, channel, tag: release.tag_name, releaseId: release.id, sourceSha };
}

/** Separate historical entry: shared old gates, then an immutable branch record, never assets. */
export function backfillReleaseIndex({
  api,
  indexApi,
  product,
  channel,
  tag,
  releaseId,
  sourceSha,
  directory,
  attempts,
  sleep,
  clock,
  signer,
}) {
  const expected = { product, channel, tag, releaseId, sourceSha };
  assert.deepEqual(
    backfillInventory({ api, product, channel }),
    expected,
    'Reviewed backfill inventory changed'
  );
  const { results, release, tagCommit } = verifyPublishedAssets({
    api,
    product,
    tag,
    directory,
    attempts,
    sleep,
    clock,
  });
  assert(
    results.every(({ ok }) => ok),
    `Historical publication verification failed: ${results
      .filter(({ ok }) => !ok)
      .map(({ reason }) => reason)
      .join('; ')}`
  );
  assert(
    release.id === releaseId && tagCommit === sourceSha,
    'Verified backfill release identity changed'
  );
  const recordBytes = releaseRecordBytes(
    createReleaseRecord({ product, tag, directory, releaseId, sourceSha }, { historical: true })
  );
  assert.deepEqual(
    backfillInventory({ api, product, channel }),
    expected,
    'Reviewed backfill inventory changed'
  );
  return updateReleaseIndex({ api: indexApi, recordBytes, bootstrap: true, signer });
}

/** The monitor still recognizes historical anonymous rate-limit issues. */
export function postPublicationIssueTitles(tag) {
  return {
    failure: `Release ${tag} failed its post-publication checks`,
    rateLimit: `Release ${tag} public install blocked by GitHub API rate limit`,
  };
}

/** The title and body of the issue a failed check opens. */
export function renderFailureIssue({ tag, results, runUrl }) {
  const failed = results.filter(({ ok }) => !ok);
  const titles = postPublicationIssueTitles(tag);
  return {
    title: titles.failure,
    body: [
      `The release pipeline published \`${tag}\`, and these checks of the published release failed:`,
      '',
      ...failed.map(({ check, reason }) => `- \`${check}\`: ${reason}`),
      '',
      ...(runUrl ? [`Run: ${runUrl}`, ''] : []),
      'Nothing was rolled back: a published release cannot be undone and, with immutability on, its assets and tag cannot be changed. The owner decides whether it stays as it is or a new reviewed version repairs it. Later drafts of the product publish only while their own gates pass, and the immutability gate stops them if the repository setting is off.',
      '',
      'Opened by `typescript/scripts/release-publish.mjs` (the post-publication checks and the public install smoke).',
    ].join('\n'),
  };
}

/** Opens the failure issue, or comments on the one already open for this release. */
export function reportFailure({ api, tag, results, runUrl }) {
  const { title, body } = renderFailureIssue({ tag, results, runUrl });
  const open = api.openIssue(title);
  if (open) {
    api.commentIssue(open, body);
    return { issue: open, created: false };
  }
  return { issue: api.createIssue(title, body), created: true };
}

/**
 * The failed checks the smoke legs left in `directory`, one result each, named with its host. The
 * legs wrote them, from what the installed release printed, so they are data: bounded strings
 * on one line, never trusted beyond the issue text. No file at all (the download of the
 * artifacts failed) still reports a failure, since the run says a leg failed.
 */
export function readSmokeFailures(
  directory,
  { expectedResults = 0, artifactPrefix = 'smoke-failures-' } = {}
) {
  let observed = 0;
  const line = (text) =>
    String(text)
      .replace(/\p{Cc}+/gu, ' ')
      .trim()
      .slice(0, 500);
  const results = [];
  for (const name of existsSync(directory) ? readdirSync(directory).sort() : []) {
    if (!name.startsWith(artifactPrefix)) continue;
    observed += 1;
    const target = name.slice(artifactPrefix.length);
    try {
      const { failed } = JSON.parse(
        readFileSync(path.join(directory, name, 'smoke-result.json'), 'utf8')
      );
      if (!Array.isArray(failed) || failed.length > 10) throw new Error('Invalid smoke failures');
      for (const { check, reason } of failed) {
        if (typeof check !== 'string' || typeof reason !== 'string')
          throw new Error('Invalid smoke failure');
        results.push({
          check: `${line(check)} (${line(target)})`,
          ok: false,
          reason: line(reason),
        });
      }
    } catch {
      results.push({
        check: `public install (${line(target)})`,
        ok: false,
        reason: 'its result file could not be read; see the run',
      });
    }
  }
  if (expectedResults && observed !== expectedResults) {
    results.push({
      check: 'public install evidence',
      ok: false,
      reason: `expected ${expectedResults} host results, found ${observed}; complete smoke evidence is required`,
    });
  }
  return results.length > 0
    ? results
    : [
        {
          check: 'public install',
          ok: false,
          reason: 'a host failed and no details were kept; see the run',
        },
      ];
}

/** Markdown for the run summary. */
export function renderVerifySummary({ tag, results }) {
  const lines = [`### Published release \`${tag}\``, ''];
  for (const { check, ok, reason } of results) {
    lines.push(`- ${ok ? 'passed' : 'FAILED'} \`${check}\`${reason ? `: ${reason}` : ''}`);
  }
  return `${lines.join('\n')}\n`;
}

// ---- GitHub, through gh ------------------------------------------------------------------

/** `gh` for one repository: the draft API of `release-draft-assets.mjs` plus what publishing needs. */
export function ghPublishApi({ repository, env = process.env, spawn = spawnSync, sleep }) {
  const run = (args, timeout = VERIFY_LOOKUP_MS) => {
    const result = spawn('gh', args, {
      env,
      encoding: 'utf8',
      timeout,
      maxBuffer: 64 * 1024 * 1024,
    });
    if (result.error) throw result.error;
    return result;
  };
  const text = (result) => `${result.stdout ?? ''}${result.stderr ?? ''}`.trim();
  const readJson = (endpoint, { optional = false, retryServer = false } = {}) => {
    const label = `gh api GET repos/${repository}/${endpoint}`;
    return retryReleaseRead(
      () => {
        const result = run(['api', `repos/${repository}/${endpoint}`]);
        if (result.status !== 0) {
          if (optional && !(retryServer && githubServerFailure(text(result)))) return null;
          throw new Error(`${label} failed: ${text(result)}`);
        }
        return parseReleaseJson(result.stdout, label);
      },
      {
        label,
        retryIf: (failure) =>
          failure instanceof InvalidReleaseResponse ||
          (retryServer && githubServerFailure(failure)),
        sleep,
      }
    );
  };
  // A write may have applied even when its response was truncated.
  const writeJson = (method, endpoint, fields) => {
    const result = run(['api', `repos/${repository}/${endpoint}`, '--method', method, ...fields]);
    const label = `gh api ${method} repos/${repository}/${endpoint}`;
    if (result.status !== 0) throw new Error(`${label} failed: ${text(result)}`);
    return parseReleaseJson(result.stdout, label);
  };
  const outcome = (result) => ({ ok: result.status === 0, output: text(result) });
  return {
    ...ghApi({ repository, env, spawn, sleep }),
    repository,
    setLatest: (tag) => {
      const release = readJson(`releases/tags/${tag}`);
      if (!Number.isSafeInteger(release.id) || release.draft || productOfTag(tag) !== 'cli')
        throw new Error('Latest correction needs an exact published CLI release.');
      writeJson('PATCH', `releases/${release.id}`, ['-f', 'make_latest=true']);
    },
    publish: (tag, flags) => {
      const result = run(['release', 'edit', tag, '--repo', repository, ...flags]);
      if (result.status !== 0) throw new Error(`gh release edit failed: ${text(result)}`);
    },
    getRelease: (tag) => readJson(`releases/tags/${tag}`, { optional: true }),
    latestRelease: () => readJson('releases/latest', { optional: true, retryServer: true }),
    tagCommit: (tag) => {
      const commit = readJson(`commits/${tag}`, { optional: true });
      return commit === null ? null : commit.sha;
    },
    download: (tag, directory) =>
      outcome(run(['release', 'download', tag, '--repo', repository, '--dir', directory], 600_000)),
    verifyRelease: (tag) => outcome(run(['release', 'verify', tag, '--repo', repository])),
    verifyAsset: (tag, file) =>
      outcome(run(['release', 'verify-asset', tag, file, '--repo', repository])),
    openIssue: (title) => {
      const matches = [];
      for (let page = 1; page <= 10; page += 1) {
        const issues = readJson(`issues?state=open&per_page=100&page=${page}`);
        matches.push(...issues.filter((issue) => !issue.pull_request && issue.title === title));
        if (issues.length < 100) {
          if (matches.length > 1) throw new Error(`Multiple open issues have title ${title}.`);
          return matches[0]?.number ?? null;
        }
      }
      throw new Error('Open-issue discovery exceeded 10 pages.');
    },
    createIssue: (title, body) =>
      writeJson('POST', 'issues', ['-f', `title=${title}`, '-f', `body=${body}`]).number,
    commentIssue: (number, body) =>
      writeJson('POST', `issues/${number}/comments`, ['-f', `body=${body}`]),
  };
}

function output(environment, values) {
  const lines = Object.entries(values)
    .map(([key, value]) => `${key}=${value}\n`)
    .join('');
  if (environment.GITHUB_OUTPUT) appendFileSync(environment.GITHUB_OUTPUT, lines);
  else process.stdout.write(lines);
}

function report(environment, markdown) {
  process.stderr.write(markdown);
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, markdown);
}

function main(argv, environment, { sleep } = {}) {
  const [command, ...rest] = argv;
  const { values } = parseArgs({
    args: rest,
    options: {
      product: { type: 'string' },
      tag: { type: 'string' },
      directory: { type: 'string' },
      'run-url': { type: 'string', default: '' },
      attempts: { type: 'string', default: String(VERIFY_ATTEMPTS) },
      'expected-results': { type: 'string', default: '0' },
      components: { type: 'string', default: COMPONENTS },
      channel: { type: 'string' },
      'release-id': { type: 'string' },
      'source-sha': { type: 'string' },
      // Fixture-only pinned key list for tooling tests; no workflow passes it.
      'index-keys': { type: 'string' },
    },
  });
  for (const name of command === 'backfill-inventory' ? ['product'] : ['product', 'tag']) {
    if (!values[name]) throw new Error(`--${name} is required.`);
  }
  const repository = environment.GITHUB_REPOSITORY;
  if (!repository) throw new Error('GITHUB_REPOSITORY is not set.');
  // The index key leaves the environment before any child process starts; only `index` and
  // `backfill` sign, and they refuse without it.
  const signer = ['index', 'backfill'].includes(command)
    ? takeIndexSigner({
        env: environment,
        readKeys: () => readIndexKeys({ file: values['index-keys'], env: environment }),
      })
    : null;
  delete environment[SIGNING_KEY_ENV];
  const api = ghPublishApi({ repository, sleep });

  if (command === 'backfill-inventory') {
    process.stdout.write(
      `${JSON.stringify(backfillInventory({ api, product: values.product, channel: values.channel }), null, 2)}\n`
    );
  } else if (command === 'index' || command === 'backfill') {
    if (!values.directory) throw new Error(`${command} needs --directory.`);
    if (command === 'backfill') {
      assert(
        !existsSync(values.directory) || readdirSync(values.directory).length === 0,
        'Backfill needs an empty download directory'
      );
      mkdirSync(values.directory, { recursive: true });
    }
    const indexApi = ghIndexApi({ repository, sleep });
    const input = {
      api,
      indexApi,
      signer,
      product: values.product,
      tag: values.tag,
      directory: values.directory,
    };
    const result =
      command === 'index'
        ? writeVerifiedReleaseIndex(input)
        : backfillReleaseIndex({
            ...input,
            channel: values.channel,
            releaseId: Number(values['release-id']),
            sourceSha: values['source-sha'],
            sleep: (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms),
          });
    report(
      environment,
      `Release index ${result.changed ? 'advanced' : 'unchanged'}: ${result.path} at ${result.tip} (${result.attempts} attempts).\n`
    );
  } else if (command === 'publish') {
    const map = parseComponentMap(readFileSync(values.components, 'utf8'));
    const { flags } = publishDraft({
      api,
      product: values.product,
      tag: values.tag,
      released: isProductReleased(map, values.product),
      wait: () => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, VERIFY_WAIT_MS),
      sleep,
    });
    report(
      environment,
      `### Published \`${values.tag}\`\n\nEvery gate passed; it was published with \`${flags.join(' ')}\`. The next job checks the published release.\n`
    );
    output(environment, { published: true });
  } else if (command === 'verify') {
    if (!values.directory) throw new Error('verify needs --directory.');
    const attempts = Number(values.attempts);
    if (!Number.isInteger(attempts) || attempts < 1) {
      throw new Error('--attempts must be a positive whole number.');
    }
    mkdirSync(values.directory, { recursive: true });
    const results = verifyPublication({
      api,
      product: values.product,
      tag: values.tag,
      directory: values.directory,
      attempts,
      sleep: (milliseconds) =>
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds),
    });
    report(environment, renderVerifySummary({ tag: values.tag, results }));
    if (results.some(({ ok }) => !ok)) {
      try {
        const { issue, created } = reportFailure({
          api,
          tag: values.tag,
          results,
          runUrl: values['run-url'],
        });
        process.stderr.write(`${created ? 'Opened' : 'Commented on'} issue #${issue}.\n`);
      } catch (error) {
        process.stderr.write(`The failure could not be reported as an issue: ${error.message}\n`);
      }
      process.exitCode = 1;
    }
  } else if (command === 'report') {
    if (!values.directory) throw new Error('report needs --directory.');
    const expectedResults = Number(values['expected-results']);
    if (!Number.isSafeInteger(expectedResults) || expectedResults < 0 || expectedResults > 10)
      throw new Error('--expected-results must be a whole number from 0 to 10.');
    const results = readSmokeFailures(values.directory, {
      expectedResults,
      artifactPrefix: `smoke-failures-${values.product}-${values.tag}-`,
    });
    report(environment, renderVerifySummary({ tag: values.tag, results }));
    try {
      const { issue, created } = reportFailure({
        api,
        tag: values.tag,
        results,
        runUrl: values['run-url'],
      });
      process.stderr.write(`${created ? 'Opened' : 'Commented on'} issue #${issue}.\n`);
    } catch (error) {
      process.stderr.write(`The failure could not be reported as an issue: ${error.message}\n`);
      process.exitCode = 1;
    }
  } else {
    throw new Error('Usage: release-publish.mjs publish|verify|report --product P --tag TAG ...');
  }
}

/** The CLI owner accepts the same retry sleep port as the acquisition API. */
export function runPublishCli(argv, environment, options = {}) {
  try {
    main(argv, environment, options);
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  runPublishCli(process.argv.slice(2), process.env);
}
