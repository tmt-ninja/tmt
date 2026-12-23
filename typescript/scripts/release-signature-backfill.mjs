#!/usr/bin/env node
// The one-time backfill of record signatures (#8009). Releases published before index signing carry
// `tmt-release-record.json` without a `.sig`, and an immutable release takes no more assets, so
// their sidecars go to `records/<tag>.json.sig` on `release-index`: no record copy, no pointer.
//   --product <p> --dry-run   check every record and list the tags; takes no key, writes nothing
//   --product <p>             sign them with the active pinned key, in one non-force commit
// Every record is checked against its release first, and one mismatch refuses the whole run.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { appendFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { releasePolicy } from './native-release-policy.mjs';
import { ghApi, RECORD_SIGNATURE } from './release-draft-assets.mjs';
import {
  ghIndexApi,
  readIndexKeys,
  RECORD_LIMIT,
  RELEASE_RECORD,
  requirePublishedRecord,
  requireSigningPreflight,
  signaturePath,
  SIGNATURE_LIMIT,
  SIGNING_KEY_ENV,
  takeIndexSigner,
  verifyIndexSignature,
} from './release-index.mjs';
import { retryReleaseRead } from './release-read-retry.mjs';
import { publishedReleases } from './release-versions.mjs';

const REPOSITORY = 'tmt-ninja/tmt';
const CONCURRENCY = 16;
const DOWNLOAD_ATTEMPTS = 3;
const UPDATE_ATTEMPTS = 5;

const recordUrl = (tag) =>
  `https://github.com/${REPOSITORY}/releases/download/${tag}/${RELEASE_RECORD}`;
const sidecarPath = (tag) => signaturePath(`records/${tag}.json`);
/** A commit names immutable bytes, so no cache can serve an older sidecar. */
const sidecarUrl = (commit, tag) =>
  `https://raw.githubusercontent.com/${REPOSITORY}/${commit}/${sidecarPath(tag)}`;
const blobSha = (bytes) =>
  createHash('sha1').update(`blob ${bytes.length}\0`).update(bytes).digest('hex');
const hasAsset = (release, name) => (release.assets ?? []).some((asset) => asset.name === name);

/** Public bytes by URL, outside the API quota, bounded while streaming and retried on failure. */
export async function downloadPublic(
  url,
  limit,
  {
    fetch: get = fetch,
    sleep = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds)),
  } = {}
) {
  for (let attempt = 1; ; attempt += 1) {
    try {
      const response = await get(url, { signal: AbortSignal.timeout(20_000) });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const chunks = [];
      let size = 0;
      for await (const chunk of response.body) {
        size += chunk.length;
        if (size > limit) throw new Error(`more than ${limit} bytes`);
        chunks.push(chunk);
      }
      return Buffer.concat(chunks);
    } catch (failure) {
      if (attempt >= DOWNLOAD_ATTEMPTS) throw new Error(`${url}: ${failure.message}`);
      await sleep(1000 * 2 ** (attempt - 1));
    }
  }
}

/** Runs `work` on every item, a bounded number at a time; every failure refuses the whole run. */
async function everyItem(items, label, work) {
  const results = new Array(items.length);
  const failures = [];
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const index = next;
      next += 1;
      try {
        results[index] = await work(items[index]);
      } catch (failure) {
        failures.push(failure.message);
      }
    }
  };
  await Promise.all(Array.from({ length: CONCURRENCY }, worker));
  if (failures.length)
    throw new Error(
      `${label} failed for ${failures.length} of ${items.length}; nothing is written:\n${failures.slice(0, 20).join('\n')}`
    );
  return results;
}

/**
 * Checks the unsigned records of `product` and writes the sidecars that `release-index` lacks.
 * Without a `signer` it is a dry run. An existing sidecar that verifies is kept; one that does
 * not refuses the run. A raced branch update re-reads the tip and applies the same signatures.
 */
export async function backfillRecordSignatures({
  product,
  releases,
  indexApi,
  keys,
  signer = null,
  download = downloadPublic,
  sleep,
}) {
  const published = publishedReleases(releases, product);
  const recorded = published.filter((release) => hasAsset(release, RELEASE_RECORD));
  const legacy = recorded.filter((release) => !hasAsset(release, RECORD_SIGNATURE));
  const records = await everyItem(legacy, 'Record check', async (release) => {
    const tag = release.tag_name;
    const bytes = await download(recordUrl(tag), RECORD_LIMIT);
    requirePublishedRecord({ product, release, recordBytes: bytes });
    return { tag, path: sidecarPath(tag), bytes };
  });
  // `sign` verifies each signature against the pinned keys before it returns it.
  const signed = new Map(
    signer ? records.map(({ tag, bytes }) => [tag, signer.sign('record', bytes)]) : []
  );
  const result = {
    product,
    published: published.length,
    withoutRecord: published.length - recorded.length,
    signedAsset: recorded.length - legacy.length,
    legacy: legacy.length,
  };
  for (let attempt = 1; attempt <= UPDATE_ATTEMPTS; attempt += 1) {
    const tip = indexApi.readTip();
    const listed = indexApi.listRecordSignatures(tip);
    const existing = records.filter(({ path: file }) => listed.has(file));
    await everyItem(existing, 'Existing sidecar check', async ({ tag, bytes }) => {
      const signatureBytes = await download(sidecarUrl(tip.sha, tag), SIGNATURE_LIMIT);
      try {
        verifyIndexSignature({ kind: 'record', bytes, signatureBytes, keys });
      } catch (failure) {
        throw new Error(`${sidecarPath(tag)}: ${failure.message}`);
      }
    });
    const missing = records.filter(({ path: file }) => !listed.has(file));
    const outcome = {
      ...result,
      existing: existing.length,
      tags: missing.map(({ tag }) => tag),
      tip: tip.sha,
      written: false,
    };
    if (!signer || missing.length === 0) return outcome;
    const entries = missing.map(({ tag, path: file }) => ({ path: file, bytes: signed.get(tag) }));
    const commit = indexApi.createSignatureCommit(
      tip,
      entries,
      `Backfill ${entries.length} ${product} record signatures`
    );
    const advanced = indexApi.advance(commit);
    if (advanced === 'race') continue;
    if (advanced === 'unknown') {
      const stored = indexApi.listRecordSignatures(indexApi.readTip());
      if (!entries.every(({ path: file }) => stored.has(file))) continue;
    }
    const readback = retryReleaseRead(
      () => {
        const current = indexApi.readTip();
        const stored = indexApi.listRecordSignatures(current);
        for (const { path: file, bytes } of entries)
          assert(stored.get(file) === blobSha(bytes), `${file} readback failed`);
        return current;
      },
      { label: 'Record signature readback', sleep }
    );
    return { ...outcome, tip: readback.sha, written: true };
  }
  throw new Error(`Release index non-force race budget exhausted (${UPDATE_ATTEMPTS} attempts)`);
}

export function renderSummary(result, { dryRun }) {
  const rows = [
    ['Published releases', result.published],
    ['Without a record (left alone)', result.withoutRecord],
    [`With a \`${RECORD_SIGNATURE}\` asset`, result.signedAsset],
    ['Legacy records checked', result.legacy],
    ['Sidecars already on the index, verified', result.existing],
    [dryRun ? 'Sidecars to write' : 'Sidecars written', result.tags.length],
  ];
  return [
    `### Record signature backfill: ${result.product}${dryRun ? ' (dry run, nothing signed or written)' : ''}`,
    '',
    '| | Count |',
    '| --- | ---: |',
    ...rows.map(([label, count]) => `| ${label} | ${count} |`),
    '',
    `\`release-index\` at \`${result.tip}\`.`,
    '',
  ].join('\n');
}

async function main(argv, environment) {
  const { values } = parseArgs({
    args: argv,
    options: {
      product: { type: 'string' },
      'dry-run': { type: 'boolean', default: false },
      // Fixture-only pinned key list for tooling tests; no workflow passes it.
      'index-keys': { type: 'string' },
    },
  });
  if (!values.product)
    throw new Error('Usage: release-signature-backfill.mjs --product <product> [--dry-run]');
  releasePolicy(values.product);
  const repository = environment.GITHUB_REPOSITORY;
  assert.equal(repository, REPOSITORY, 'Record signature backfill repository mismatch');
  const dryRun = values['dry-run'];
  const readKeys = () => readIndexKeys({ file: values['index-keys'], env: environment });
  // The key leaves the environment before any child process starts.
  const signer = dryRun ? null : takeIndexSigner({ env: environment, readKeys });
  delete environment[SIGNING_KEY_ENV];
  // Only index requests use the App token; release and preflight reads keep the job's own.
  const { RELEASE_INDEX_TOKEN: indexToken, ...readEnvironment } = environment;
  delete environment.RELEASE_INDEX_TOKEN;
  const api = ghApi({ repository, env: readEnvironment });
  if (signer) {
    assert(indexToken, 'RELEASE_INDEX_TOKEN is missing; nothing is signed or written');
    const preflight = requireSigningPreflight(api.latestPreflightRun());
    process.stderr.write(`Signing preflight passed: ${preflight}.\n`);
  }
  const result = await backfillRecordSignatures({
    product: values.product,
    releases: api.listReleases(),
    indexApi: ghIndexApi({
      repository,
      env: signer ? { ...readEnvironment, GH_TOKEN: indexToken } : readEnvironment,
    }),
    keys: signer ? signer.keys : readKeys(),
    signer,
  });
  const summary = renderSummary(result, { dryRun });
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, summary);
  process.stderr.write(summary);
  if (result.tags.length) process.stdout.write(`${result.tags.join('\n')}\n`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2), process.env).catch((error) => {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  });
}
