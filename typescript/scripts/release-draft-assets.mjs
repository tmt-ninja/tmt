#!/usr/bin/env node
// The draft release carries the state of its own build, so a release run can be replaced,
// cancelled or repeated without losing or duplicating work:
//   check         does the draft still need a build?          (todo=true|false, awaiting=true|false)
//   attach        upload the verified bundle, marker last
//   sign-record   sign the stored record and attach its .sig before publication (#8009)
//   record-failure  upload verification-failed.json with the run URL
// Publication is not done here: a draft that carries the bundle marker is complete, and
// `release-publish.mjs` publishes it once the gates passed.
import { createReleaseReader } from './release-cut-read.mjs';
import { retryReleaseRead } from './release-read-retry.mjs';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  appendFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import {
  archivePrefix,
  productOfTag,
  releaseFlags,
  releasePolicy,
  DIGEST_PRICING,
  digestPricingBytes,
} from './native-release-policy.mjs';
import { BUNDLE_ASSET, FAILURE_ASSET, HOLD_ASSET } from './plan-release-builds.mjs';

import {
  createReleaseRecord,
  parseReleaseRecord,
  readIndexKeys,
  releaseRecordBytes,
  RELEASE_RECORD,
  RELEASE_TARGETS,
  RECORD_LIMIT,
  SIGNATURE_LIMIT,
  SIGNING_KEY_ENV,
  requireSigningPreflight,
  SIGNING_PREFLIGHT_WORKFLOW,
  signaturePath,
  takeIndexSigner,
  verifyIndexSignature,
} from './release-index.mjs';

const MANIFEST = 'dist-manifest.json';
const DIGEST_ATTEMPTS = 5;

/** The files a product's release carries besides the marker, from the final cargo-dist manifest. */
export function bundleFiles(product, manifest, tag) {
  if (manifest.announcement_tag !== tag) {
    throw new Error(`The bundle is for ${manifest.announcement_tag}, not for ${tag}.`);
  }
  const archives = Object.entries(manifest.artifacts ?? {})
    .filter(([, artifact]) => artifact.kind === 'executable-zip')
    .map(([name]) => name)
    .sort();
  if (archives.length !== RELEASE_TARGETS.length) {
    throw new Error(`Expected three archives in the bundle of ${tag}, found ${archives.length}.`);
  }
  const expected = new Set(
    RELEASE_TARGETS.map((target) => `${archivePrefix(product)}-${target}.tar.gz`)
  );
  for (const name of archives) {
    if (!expected.has(name)) {
      throw new Error(`Unexpected archive ${name} in the ${product} bundle.`);
    }
  }
  return [
    ...archives,
    MANIFEST,
    ...(product === 'cli' ? ['tmt-installer.sh', 'install.sh'] : []),
    ...(product === 'digest' ? [DIGEST_PRICING.asset] : []),
  ];
}

const sha256Bytes = (bytes) => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
const sha256 = (file) => sha256Bytes(readFileSync(file));

function requireDraft(release, tag) {
  if (!release) throw new Error(`There is no release ${tag}.`);
  if (release.tag_name !== tag) throw new Error(`Release identity differs from ${tag}.`);
  if (release.draft !== true) {
    throw new Error(`Release ${tag} is published; nothing can be attached to it.`);
  }
  return release;
}

const assetsOf = (release) => release.assets ?? [];
const hasAsset = (release, name) => assetsOf(release).some((asset) => asset.name === name);

/**
 * Whether the draft still needs a build. A bundle means it is complete, and `awaiting` says that
 * a complete draft carries no hold and waits for its gates and its publication; a failure marker
 * parks it, and a retry removes the marker so that this run owns the draft again.
 */
export function checkDraft({ api, tag, retry = false }) {
  const release = requireDraft(api.readRelease(tag), tag);
  if (hasAsset(release, BUNDLE_ASSET)) {
    return {
      todo: false,
      awaiting: !hasAsset(release, HOLD_ASSET),
      reason: 'it already carries a bundle',
    };
  }
  if (hasAsset(release, FAILURE_ASSET)) {
    if (!retry) {
      return {
        todo: false,
        awaiting: false,
        reason: 'its failure is recorded; retry it by dispatch',
      };
    }
    for (const asset of assetsOf(release).filter(({ name }) => name === FAILURE_ASSET)) {
      api.deleteAsset(asset.id);
    }
  }
  return { todo: true, awaiting: false, reason: '' };
}

/**
 * Uploads the verified bundle to the draft: the product's archives, final manifest and
 * installers first, their digests checked against the local bytes, and the marker last, so a
 * draft that has the marker has everything. Stale files of an interrupted upload are replaced.
 */
export function attachBundle({ api, product, tag, directory, sleep = () => {} }) {
  if (productOfTag(tag) !== product) {
    throw new Error(`Tag ${tag} is not a ${product} tag.`);
  }
  const release = requireDraft(api.readRelease(tag), tag);
  if (hasAsset(release, BUNDLE_ASSET)) throw new Error(`Draft ${tag} already carries a bundle.`);

  const manifest = JSON.parse(readFileSync(path.join(directory, MANIFEST), 'utf8'));
  const names = bundleFiles(product, manifest, tag);
  const marker = path.join(directory, BUNDLE_ASSET);
  const expectedMarker = JSON.stringify({
    ...releasePolicy(product),
    flags: releaseFlags(product),
  });
  if (!existsSync(marker) || readFileSync(marker, 'utf8').trim() !== expectedMarker) {
    throw new Error(`${BUNDLE_ASSET} does not match the ${product} publication policy.`);
  }
  if (product === 'digest') {
    const pricing = digestPricingBytes(api.readPricing(release.target_commitish));
    writeFileSync(path.join(directory, DIGEST_PRICING.asset), pricing);
  }
  for (const name of names) {
    if (!existsSync(path.join(directory, name))) throw new Error(`The bundle has no ${name}.`);
  }

  const preparedRecord = createReleaseRecord({
    product,
    tag,
    releaseId: release.id,
    sourceSha: release.target_commitish,
    directory,
  });
  const upload = (name) => {
    for (const stale of assetsOf(release).filter((asset) => asset.name === name)) {
      api.deleteAsset(stale.id);
    }
    api.upload(release, name, path.join(directory, name));
  };
  for (const name of names) upload(name);

  const storedAssets = (selectedNames) => {
    for (let attempt = 1; attempt <= DIGEST_ATTEMPTS; attempt += 1) {
      const current = requireDraft(api.readRelease(tag), tag);
      if (current.id !== release.id || current.target_commitish !== release.target_commitish)
        throw new Error(`Draft ${tag} identity changed during upload.`);
      const selected = selectedNames.map((name) => {
        const matches = assetsOf(current).filter((asset) => asset.name === name);
        if (matches.length > 1) throw new Error(`Draft ${tag} has duplicate ${name}.`);
        return matches[0];
      });
      if (selected.every((asset) => asset?.digest)) return selected;
      if (attempt === DIGEST_ATTEMPTS) {
        const missing = selectedNames.filter((_, index) => !selected[index]?.digest);
        throw new Error(`GitHub reports no digest for ${missing.join(', ')}.`);
      }
      sleep(2000);
    }
  };
  const uploaded = storedAssets(names);
  names.forEach((name, index) => {
    const local = sha256(path.join(directory, name));
    if (uploaded[index].digest !== local) {
      throw new Error(`${name} was stored as ${uploaded[index].digest}, expected ${local}.`);
    }
  });
  for (const asset of [preparedRecord.manifest, ...Object.values(preparedRecord.archives)]) {
    if (uploaded.find(({ name }) => name === asset.name)?.digest !== `sha256:${asset.sha256}`)
      throw new Error(`Stored ${asset.name} differs from the prepared record.`);
  }
  const record = releaseRecordBytes(preparedRecord);
  writeFileSync(path.join(directory, RELEASE_RECORD), record);
  upload(RELEASE_RECORD);
  const stored = storedAssets([RELEASE_RECORD]);
  if (stored[0].digest !== `sha256:${createHash('sha256').update(record).digest('hex')}`)
    throw new Error(`Stored ${RELEASE_RECORD} digest mismatch.`);
  const downloaded = api.downloadAsset(stored[0].id);
  if (Buffer.byteLength(downloaded) > RECORD_LIMIT || !Buffer.from(downloaded).equals(record))
    throw new Error(`Stored ${RELEASE_RECORD} bytes mismatch.`);
  upload(BUNDLE_ASSET);
  return { uploaded: [...names, RELEASE_RECORD, BUNDLE_ASSET] };
}

/** The record's detached signature, a release asset next to it (#8009). */
export const RECORD_SIGNATURE = signaturePath(RELEASE_RECORD);

/**
 * Signs the complete draft's stored record and attaches `tmt-release-record.json.sig` before
 * publication, since a published immutable release takes no more assets. The record must be the
 * one `attach` stored for this exact draft: its digest, identity and every asset it names are
 * checked against the draft first. Signing is deterministic, so a rerun finds identical bytes.
 * Any failure leaves the draft unsigned, and `publish` refuses a draft without the signature.
 */
export function signDraftRecord({ api, product, tag, directory, signer, sleep = () => {} }) {
  if (productOfTag(tag) !== product) throw new Error(`Tag ${tag} is not a ${product} tag.`);
  const release = requireDraft(api.readRelease(tag), tag);
  if (!hasAsset(release, BUNDLE_ASSET)) throw new Error(`Draft ${tag} has no complete bundle.`);
  const only = (name) => {
    const matches = assetsOf(release).filter((asset) => asset.name === name);
    if (matches.length !== 1) throw new Error(`Draft ${tag} needs exactly one ${name}.`);
    return matches[0];
  };
  const stored = only(RELEASE_RECORD);
  const bytes = Buffer.from(api.downloadAsset(stored.id));
  if (bytes.length > RECORD_LIMIT || sha256Bytes(bytes) !== stored.digest)
    throw new Error(`Stored ${RELEASE_RECORD} bytes differ from their digest.`);
  const record = parseReleaseRecord(bytes);
  if (
    record.product !== product ||
    record.tag !== tag ||
    record.releaseId !== release.id ||
    record.sourceSha !== release.target_commitish
  )
    throw new Error(`Stored ${RELEASE_RECORD} names another release than draft ${tag}.`);
  for (const asset of [record.manifest, ...Object.values(record.archives)]) {
    const draft = only(asset.name);
    if (draft.digest !== `sha256:${asset.sha256}` || draft.size !== asset.size)
      throw new Error(`Draft ${asset.name} differs from the stored record.`);
  }
  const signature = signer.sign('record', bytes);
  const existing = assetsOf(release).filter(({ name }) => name === RECORD_SIGNATURE);
  if (
    existing.length === 1 &&
    Buffer.from(api.downloadAsset(existing[0].id, SIGNATURE_LIMIT)).equals(signature)
  )
    return { keyId: signer.keyId, uploaded: false };
  for (const stale of existing) api.deleteAsset(stale.id);
  const file = path.join(directory, RECORD_SIGNATURE);
  writeFileSync(file, signature);
  api.upload(release, RECORD_SIGNATURE, file);
  for (let attempt = 1; attempt <= DIGEST_ATTEMPTS; attempt += 1) {
    const current = requireDraft(api.readRelease(tag), tag);
    if (current.id !== release.id || current.target_commitish !== release.target_commitish)
      throw new Error(`Draft ${tag} identity changed during signing.`);
    const uploaded = assetsOf(current).filter(({ name }) => name === RECORD_SIGNATURE);
    if (uploaded.length === 1 && uploaded[0].digest) {
      const readback = Buffer.from(api.downloadAsset(uploaded[0].id, SIGNATURE_LIMIT));
      if (uploaded[0].digest !== sha256Bytes(signature) || !readback.equals(signature))
        throw new Error(`Stored ${RECORD_SIGNATURE} bytes mismatch.`);
      verifyIndexSignature({
        kind: 'record',
        bytes,
        signatureBytes: readback,
        keys: signer.keys,
        requireActive: true,
      });
      return { keyId: signer.keyId, uploaded: true };
    }
    if (attempt === DIGEST_ATTEMPTS)
      throw new Error(`GitHub reports no single digest for ${RECORD_SIGNATURE}.`);
    sleep(2000);
  }
}

/** Parks the draft: uploads which run failed and on what, unless the draft is already complete. */
export function recordFailure({ api, tag, runUrl, sha, jobs, now = new Date() }) {
  const release = requireDraft(api.readRelease(tag), tag);
  if (hasAsset(release, BUNDLE_ASSET)) return { recorded: false };
  return writeFailure({ api, release, tag, runUrl, sha, jobs, now });
}

function writeFailure({ api, release, tag, runUrl, sha, jobs, now }) {
  const directory = mkdtempSync(path.join(os.tmpdir(), 'release-failure-'));
  try {
    const file = path.join(directory, FAILURE_ASSET);
    writeFileSync(
      file,
      `${JSON.stringify({ tag, sha, runUrl, failedJobs: jobs, recordedAt: now.toISOString() }, null, 2)}\n`
    );
    for (const stale of assetsOf(release).filter(({ name }) => name === FAILURE_ASSET)) {
      api.deleteAsset(stale.id);
    }
    api.upload(release, FAILURE_ASSET, file);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
  return { recorded: true };
}

/** An exhausted plan cannot use the stale list to decide where to attach its failure. */
function recordPlanFailure({ api, tag, runUrl }) {
  const release = requireDraft(api.readRelease(tag), tag);
  const sha = release.target_commitish;
  if (!/^[0-9a-f]{40}$/.test(sha)) throw new Error(`Draft ${tag} has no exact target commit.`);
  if ([BUNDLE_ASSET, HOLD_ASSET, FAILURE_ASSET].some((name) => hasAsset(release, name)))
    return { recorded: false };
  return writeFailure({
    api,
    release,
    tag,
    runUrl,
    sha,
    jobs: ['Plan the draft releases to build or publish'],
    now: new Date(),
  });
}

/**
 * Parks the complete bundle of a draft: uploads which gate held its publication, why, and which
 * run. A draft that is not complete has nothing to hold, and a draft that already has a marker
 * gets the new one in its place (the gate that failed last is the one to release).
 */
export function recordHold({ api, tag, hold, now = new Date() }) {
  const release = requireDraft(api.readRelease(tag), tag);
  if (!hasAsset(release, BUNDLE_ASSET)) throw new Error(`Draft ${tag} has no bundle to hold.`);
  const directory = mkdtempSync(path.join(os.tmpdir(), 'release-hold-'));
  try {
    const file = path.join(directory, HOLD_ASSET);
    writeFileSync(
      file,
      `${JSON.stringify({ tag, ...hold, recordedAt: now.toISOString() }, null, 2)}\n`
    );
    for (const stale of assetsOf(release).filter(({ name }) => name === HOLD_ASSET)) {
      api.deleteAsset(stale.id);
    }
    api.upload(release, HOLD_ASSET, file);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

/** Removes the hold marker of a draft, if it has one. Returns whether there was one. */
export function clearHold({ api, tag }) {
  const release = requireDraft(api.readRelease(tag), tag);
  const markers = assetsOf(release).filter(({ name }) => name === HOLD_ASSET);
  for (const marker of markers) api.deleteAsset(marker.id);
  return markers.length > 0;
}

/** The hold marker of a draft (its gate and reason), or null. `download` returns an asset's text. */
export function readHold({ api, tag, download }) {
  const marker = assetsOf(requireDraft(api.readRelease(tag), tag)).find(
    ({ name }) => name === HOLD_ASSET
  );
  return marker ? JSON.parse(download(marker)) : null;
}

/**
 * Drops the accounts that no caller reads, about 60% of the listing, before the output is buffered.
 * A page that is no list becomes `{}`, which the reader refuses. Unchanged, the string "[]" would
 * read as an empty list, because gh prints a string without its quotes.
 */
const LEAN_PAGE = 'if type == "array" then map(del(.author, .assets[]?.uploader)) else {} end';

// Use links only as consistency evidence. Requests always use our own repository route.
function listingLinks(headers, size) {
  const links = headers.match(/^link:.*$/gim) ?? [];
  const pages = new Map();
  if (!links.length) return pages;
  for (const [, href, relation] of links[0].matchAll(/<([^>]+)>;\s*rel="([^"]+)"/g)) {
    const query = new URL(href).searchParams;
    const page = Number(query.get('page'));
    if (
      pages.has(relation) ||
      query.get('per_page') !== String(size) ||
      !Number.isSafeInteger(page) ||
      page < 1
    )
      throw new Error('Invalid release listing pagination.');
    pages.set(relation, page);
  }
  if (links.length !== 1 || !pages.size) throw new Error('Invalid release listing pagination.');
  return pages;
}

// With one row per page, the last page number is the exact visible release count.
// Compare it and the first ID across the traversal. A removal can shift an unread
// row past an offset without duplicating any ID or changing the 100-row page count.
function listingBoundary({ rows, links }) {
  if (!links.size) return { count: rows.length, first: rows[0]?.id };
  const count = links.get('last');
  if (rows.length !== 1 || !count || count < 2 || (links.has('next') && links.get('next') !== 2))
    throw new Error('Invalid release listing count.');
  return { count, first: rows[0].id };
}

function listReleases(gh, repository, sleep) {
  const started = performance.now();
  const remaining = () => Math.floor(150_000 - (performance.now() - started));
  const get = (page, size) => {
    const label = size === 1 ? 'Release listing page 1 (count)' : `Release listing page ${page}`;
    const route = `repos/${repository}/releases?per_page=${size}&page=${page}`;
    try {
      const result = retryReleaseRead(
        () => {
          const timeout = Math.min(10_000, remaining());
          if (timeout <= 0) throw new Error('Release listing deadline exceeded.');
          const output = gh(['api', route, '--include', '--jq', LEAN_PAGE], timeout);
          const boundary = /\r?\n\r?\n/.exec(output);
          if (!boundary || !/^HTTP\/\S+ 200(?: |\r?\n)/.test(output) || !output.endsWith('\n'))
            throw new Error('The release listing is cut off.');
          const body = output.slice(boundary.index + boundary[0].length);
          return {
            headers: output.slice(0, boundary.index),
            rows: JSON.parse(body),
            bytes: Buffer.byteLength(body),
          };
        },
        { label, sleep, retryIf: (_failure, delay) => remaining() > delay }
      );
      if (!Array.isArray(result.rows)) throw new Error('A page of the release listing is no list.');
      if (
        result.rows.length > size ||
        result.rows.some((row) => !Number.isSafeInteger(row?.id) || row.id <= 0)
      )
        throw new Error('Invalid release listing records.');
      return { rows: result.rows, bytes: result.bytes, links: listingLinks(result.headers, size) };
    } catch (failure) {
      throw new Error(`${label}: ${failure.message}`, { cause: failure });
    }
  };
  for (let attempt = 1; attempt <= 3; attempt++) {
    const releases = readListing(get);
    if (remaining() <= 0) throw new Error('Release listing deadline exceeded.');
    if (releases) {
      const seconds = ((performance.now() - started) / 1000).toFixed(1);
      process.stderr.write(`Release listing took ${seconds} s.\n`);
      return releases;
    }
    if (attempt < 3)
      process.stderr.write(`Release listing changed during read ${attempt}/3. Reading afresh.\n`);
  }
  throw new Error('Release listing kept changing during all three reads.');
}

// Only a change of count or first ID warrants a fresh read. A short page or an ID
// repeated across pages can also mean an incomplete response, so check the boundary
// before discarding this traversal. Malformed responses and read failures still throw.
function readListing(get) {
  const { count, first } = listingBoundary(get(1, 1));
  if (count > 10_000) throw new Error('Release listing exceeds 100 pages.');
  const changed = () => {
    const end = listingBoundary(get(1, 1));
    return end.count !== count || end.first !== first;
  };
  const releases = [];
  const ids = new Set();
  let bytes = 0;
  const last = Math.ceil(count / 100);
  for (let page = 1; page <= last; page++) {
    const result = get(page, 100);
    bytes += result.bytes;
    if (bytes > 64 * 1024 * 1024) throw new Error('Release listing exceeds 64 MiB.');
    const next = result.links.get('next');
    if (next !== undefined && (next !== page + 1 || result.rows.length !== 100))
      throw new Error(`Invalid release listing pagination on page ${page}.`);
    const pageIds = new Set(result.rows.map((row) => row.id));
    if (pageIds.size !== result.rows.length) throw new Error(`Duplicate release on page ${page}.`);
    if (
      next !== (page < last ? page + 1 : undefined) ||
      (result.links.has('last') && result.links.get('last') !== last) ||
      result.rows.length !== Math.min(100, count - releases.length)
    ) {
      if (changed()) return null;
      throw new Error(`Release listing page ${page} has changed or is incomplete.`);
    }
    if (page === 1 && result.rows[0].id !== first) return null;
    for (const row of result.rows) {
      if (ids.has(row.id)) {
        if (changed()) return null;
        throw new Error(`Duplicate release on page ${page}.`);
      }
      ids.add(row.id);
      releases.push(row);
    }
  }
  return last > 1 && changed() ? null : releases;
}

/**
 * `gh api` for one repository. gh may write notices to stderr on success, which
 * `runPackedCommand` would reject, so this runs it under its own bound and reads the status.
 */
export function ghApi({ repository, env = process.env, spawn = spawnSync, sleep }) {
  const gh = (args, timeout = 60_000, maxBuffer = 64 * 1024 * 1024) => {
    const result = spawn('gh', args, {
      env,
      encoding: 'utf8',
      timeout,
      maxBuffer,
    });
    if (result.error) throw result.error;
    if (result.status !== 0) {
      throw new Error(
        `gh ${args.slice(0, 3).join(' ')} failed with ${result.status}: ${result.stderr}`
      );
    }
    return result.stdout;
  };
  const reader = createReleaseReader(
    { repository, token: env.GH_TOKEN, sleep },
    (_command, args, options) => gh(args, options.timeoutMs, 2 * 1024 * 1024)
  );
  return {
    readRelease: (tag) => reader.byTag(tag),
    listReleases: () => listReleases(gh, repository, sleep),
    upload: (release, name, file) =>
      gh(
        [
          'api',
          '--method',
          'POST',
          '-H',
          'Content-Type: application/octet-stream',
          `https://uploads.github.com/repos/${repository}/releases/${release.id}/assets?name=${encodeURIComponent(name)}`,
          '--input',
          file,
        ],
        300_000
      ),
    readPricing: (sha) => {
      if (!/^[a-f0-9]{40}$/.test(sha ?? ''))
        throw new Error('Digest pricing source needs an exact commit SHA.');
      const file = retryReleaseRead(
        () =>
          JSON.parse(
            gh(
              ['api', `repos/${repository}/contents/${DIGEST_PRICING.source}?ref=${sha}`],
              60_000,
              2 * DIGEST_PRICING.limit
            )
          ),
        { label: 'Digest pricing source', sleep }
      );
      // Retry acquisition/JSON failures only; invalid or oversized source data refuses once.
      if (
        file?.type !== 'file' ||
        file.path !== DIGEST_PRICING.source ||
        file.encoding !== 'base64' ||
        typeof file.content !== 'string' ||
        !Number.isSafeInteger(file.size) ||
        file.size < 0 ||
        file.size > DIGEST_PRICING.limit
      )
        throw new Error('Invalid or oversized Digest pricing source.');
      const content = file.content.replace(/[\r\n]/g, '');
      const bytes = Buffer.from(content, 'base64');
      if (bytes.length !== file.size || bytes.toString('base64') !== content)
        throw new Error('Invalid Digest pricing source encoding.');
      return digestPricingBytes(bytes);
    },
    downloadAsset: (id, limit = RECORD_LIMIT) => {
      if (!Number.isSafeInteger(id) || id <= 0)
        throw new Error('Record readback requires an asset ID.');
      return gh(
        [
          'api',
          '--allow-escape-sequences',
          '-H',
          'Accept: application/octet-stream',
          `repos/${repository}/releases/assets/${id}`,
        ],
        60_000,
        limit
      );
    },
    deleteAsset: (id) =>
      gh(['api', '--method', 'DELETE', `repos/${repository}/releases/assets/${id}`]),
    latestPreflightRun: () =>
      retryReleaseRead(
        () =>
          JSON.parse(
            gh([
              'api',
              `repos/${repository}/actions/workflows/${SIGNING_PREFLIGHT_WORKFLOW}/runs?branch=main&event=workflow_dispatch&status=completed&per_page=1`,
            ])
          ).workflow_runs?.[0],
        { label: 'Signing preflight run', sleep }
      ),
  };
}

function main(argv) {
  const [command, ...rest] = argv;
  const { values } = parseArgs({
    args: rest,
    options: {
      product: { type: 'string' },
      tag: { type: 'string' },
      directory: { type: 'string' },
      retry: { type: 'boolean', default: false },
      'run-url': { type: 'string' },
      sha: { type: 'string' },
      jobs: { type: 'string', default: '' },
      // Fixture-only pinned key list for tooling tests; no workflow passes it.
      'index-keys': { type: 'string' },
    },
  });
  if (!values.tag) throw new Error('--tag is required.');
  const repository = process.env.GITHUB_REPOSITORY;
  if (!repository) throw new Error('GITHUB_REPOSITORY is not set.');
  // Only `sign-record` takes the key, before any child process starts; every command drops it.
  const signer =
    command === 'sign-record'
      ? takeIndexSigner({
          env: process.env,
          readKeys: () => readIndexKeys({ file: values['index-keys'] }),
        })
      : null;
  delete process.env[SIGNING_KEY_ENV];
  const api = ghApi({ repository });
  if (command === 'check') {
    const { todo, awaiting, reason } = checkDraft({
      api,
      tag: values.tag,
      retry: values.retry,
    });
    process.stderr.write(
      `${values.tag}: ${todo ? 'needs a build' : awaiting ? 'complete, waits for its publication' : `skipped, ${reason}`}.\n`
    );
    const lines = `todo=${todo}\nawaiting=${awaiting}\n`;
    if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, lines);
    else process.stdout.write(lines);
  } else if (command === 'attach') {
    if (!values.product || !values.directory)
      throw new Error('attach needs --product and --directory.');
    const { uploaded } = attachBundle({
      api,
      product: values.product,
      tag: values.tag,
      directory: values.directory,
      sleep: (milliseconds) =>
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds),
    });
    process.stderr.write(`Attached to ${values.tag}: ${uploaded.join(', ')}.\n`);
  } else if (command === 'sign-record') {
    if (!values.product || !values.directory)
      throw new Error('sign-record needs --product and --directory.');
    const preflight = requireSigningPreflight(api.latestPreflightRun());
    process.stderr.write(`Signing preflight passed: ${preflight}.\n`);
    mkdirSync(values.directory, { recursive: true });
    const { keyId, uploaded } = signDraftRecord({
      api,
      product: values.product,
      tag: values.tag,
      directory: values.directory,
      signer,
      sleep: (milliseconds) =>
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds),
    });
    process.stderr.write(
      `${RECORD_SIGNATURE} for ${values.tag} with key ${keyId}: ${uploaded ? 'attached' : 'already attached'}.\n`
    );
  } else if (command === 'record-failure') {
    if (!values['run-url'] || !values.sha)
      throw new Error('record-failure needs --run-url and --sha.');
    const { recorded } = recordFailure({
      api,
      tag: values.tag,
      runUrl: values['run-url'],
      sha: values.sha,
      jobs: values.jobs.split(',').filter(Boolean),
    });
    process.stderr.write(
      recorded
        ? `Recorded the failure on ${values.tag}.\n`
        : `${values.tag} is complete; nothing recorded.\n`
    );
  } else if (command === 'record-plan-failure') {
    if (!values['run-url']) throw new Error('record-plan-failure needs --run-url.');
    const { recorded } = recordPlanFailure({ api, tag: values.tag, runUrl: values['run-url'] });
    process.stderr.write(
      recorded
        ? `Recorded the planning failure on ${values.tag}.\n`
        : `Draft ${values.tag} already has a release marker; nothing recorded.\n`
    );
  } else {
    throw new Error(
      'Usage: release-draft-assets.mjs <check|attach|sign-record|record-failure|record-plan-failure> --tag <tag> ...'
    );
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    main(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}
