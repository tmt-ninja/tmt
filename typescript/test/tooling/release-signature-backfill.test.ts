import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeEach, describe, expect, it } from 'vite-plus/test';
import {
  backfillRecordSignatures,
  downloadPublic,
  renderSummary,
} from '../../scripts/release-signature-backfill.mjs';
import {
  ghIndexApi,
  parseIndexKeys,
  RELEASE_RECORD,
  requirePublishedRecord,
  verifyIndexSignature,
  type IndexSigner,
  type SignatureIndexApi,
} from '../../scripts/release-index.mjs';
import type { DraftAsset, DraftRelease } from '../../scripts/release-draft-assets.mjs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { keyList, throwawayKey, throwawaySigner } from '../support/release-index-keys.js';
import { writeRecordFixture } from '../support/release-record-fixture.js';

const script = fileURLToPath(
  new URL('../../scripts/release-signature-backfill.mjs', import.meta.url)
);
const root = mkdtempSync(path.join(os.tmpdir(), 'signature-backfill-'));
afterAll(() => rmSync(root, { recursive: true, force: true }));

const sha256 = (bytes: Buffer) => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
const blobSha = (bytes: Buffer) =>
  createHash('sha1').update(`blob ${bytes.length}\0`).update(bytes).digest('hex');

/** A published immutable release whose assets and record agree, before any signing. */
function legacyRelease(tag: string, { product = 'cli', historical = false, renamed = false } = {}) {
  const directory = mkdtempSync(path.join(root, 'release-'));
  const fixture = writeRecordFixture(directory, product, tag, historical);
  const recordBytes = renamed
    ? Buffer.from(
        fixture.bytes(RELEASE_RECORD).toString().replaceAll('tmt-ninja/tmt', 'pj-tmt/tmt')
      )
    : fixture.bytes(RELEASE_RECORD);
  const assets: DraftAsset[] = [
    fixture.record.manifest,
    ...Object.values(fixture.record.archives),
  ].map(({ name, size, sha256: hash }, index) => ({
    id: index + 1,
    name,
    size,
    digest: `sha256:${hash}`,
  }));
  assets.push({
    id: 99,
    name: RELEASE_RECORD,
    size: recordBytes.length,
    digest: sha256(recordBytes),
  });
  const release = {
    id: fixture.record.releaseId,
    tag_name: tag,
    target_commitish: fixture.record.sourceSha,
    draft: false,
    immutable: true,
    assets,
  } as unknown as DraftRelease & { assets: DraftAsset[] };
  return { release, recordBytes };
}

/** An in-memory index branch. `races` makes that many branch updates lose to another writer. */
function indexFixture({ races = 0 } = {}) {
  const documents = new Map<string, Buffer>();
  const commits: { tip: string; paths: string[]; message: string }[] = [];
  let number = 1;
  let pending: { path: string; bytes: Buffer }[] = [];
  const api: SignatureIndexApi = {
    readTip: () => ({ sha: String(number).padStart(40, '0'), tree: 'b'.repeat(40) }),
    listRecordSignatures: () =>
      new Map([...documents].map(([file, bytes]) => [file, blobSha(bytes)])),
    createSignatureCommit: (tip, entries, message) => {
      commits.push({ tip: tip.sha, paths: entries.map((entry) => entry.path), message });
      pending = entries;
      return 'c'.repeat(40);
    },
    advance: () => {
      number += 1;
      if (races > 0) {
        races -= 1;
        return 'race';
      }
      for (const { path: file, bytes } of pending) documents.set(file, bytes);
      return 'updated';
    },
  };
  return { api, documents, commits };
}

describe('record signature backfill (#8009)', () => {
  let signer: IndexSigner;
  beforeEach(() => {
    ({ signer } = throwawaySigner());
  });

  function world(releases: ReturnType<typeof legacyRelease>[], options = {}) {
    const index = indexFixture(options);
    const urls: string[] = [];
    const download = async (url: string) => {
      urls.push(url);
      const record = releases.find(
        ({ release }) =>
          url ===
          `https://github.com/tmt-ninja/tmt/releases/download/${release.tag_name}/${RELEASE_RECORD}`
      );
      if (record) return record.recordBytes;
      const file =
        /^https:\/\/raw\.githubusercontent\.com\/tmt-ninja\/tmt\/[0-9a-f]{40}\/(records\/.+)$/.exec(
          url
        )?.[1];
      const bytes = file && index.documents.get(file);
      if (!bytes) throw new Error(`unexpected ${url}`);
      return bytes;
    };
    const run = (input = {}) =>
      backfillRecordSignatures({
        product: 'cli',
        releases: releases.map(({ release }) => release),
        indexApi: index.api,
        keys: signer.keys,
        signer,
        download,
        sleep: () => {},
        ...input,
      });
    return { ...index, urls, run };
  }

  it('signs the exact published bytes of every legacy record in one commit, sidecars only', async () => {
    const releases = [
      legacyRelease('v5.0.0-alpha.9'),
      legacyRelease('v5.0.0-alpha.8', { historical: true, renamed: true }),
    ];
    const signed = legacyRelease('v5.0.0-alpha.10');
    signed.release.assets.push({ id: 100, name: `${RELEASE_RECORD}.sig` });
    const recordless = legacyRelease('v5.0.0-alpha.1');
    recordless.release.assets.splice(0);
    const draft = legacyRelease('v5.0.0-alpha.11');
    Object.assign(draft.release, { draft: true });
    const other = legacyRelease('tmt-ops-v0.1.0-alpha.1', { product: 'ops' });
    const { run, documents, commits } = world([...releases, signed, recordless, draft, other]);

    expect(await run()).toEqual({
      product: 'cli',
      published: 4,
      withoutRecord: 1,
      signedAsset: 1,
      legacy: 2,
      existing: 0,
      tags: ['v5.0.0-alpha.9', 'v5.0.0-alpha.8'],
      tip: '0'.repeat(39) + '2',
      written: true,
    });
    expect(commits).toEqual([
      {
        tip: '0'.repeat(39) + '1',
        paths: ['records/v5.0.0-alpha.9.json.sig', 'records/v5.0.0-alpha.8.json.sig'],
        message: 'Backfill 2 cli record signatures',
      },
    ]);
    expect(documents.size).toBe(2);
    for (const { release, recordBytes } of releases)
      expect(
        verifyIndexSignature({
          kind: 'record',
          bytes: recordBytes,
          signatureBytes: documents.get(`records/${release.tag_name}.json.sig`)!,
          keys: signer.keys,
          requireActive: true,
        })
      ).toBe(signer.keyId);
  });

  it.each([true, false])(
    'reads the branch back after an unanswered update (applied: %s)',
    async (applied) => {
      const { run, api, documents, commits } = world([legacyRelease('v5.0.0-alpha.9')]);
      const advance = api.advance;
      let answered = false;
      api.advance = (commit) => {
        if (answered) return advance(commit);
        answered = true;
        if (applied) advance(commit);
        return 'unknown';
      };
      expect(await run()).toMatchObject({ written: true });
      expect(commits).toHaveLength(applied ? 1 : 2);
      expect(documents.size).toBe(1);
    }
  );

  it('keeps sidecars that verify, writes only the missing ones, then changes nothing', async () => {
    const releases = [legacyRelease('v5.0.0-alpha.9'), legacyRelease('v5.0.0-alpha.8')];
    const { run, documents, commits } = world(releases);
    const kept = signer.sign('record', releases[1].recordBytes);
    documents.set('records/v5.0.0-alpha.8.json.sig', kept);
    expect(await run()).toMatchObject({ existing: 1, tags: ['v5.0.0-alpha.9'], written: true });
    expect(documents.get('records/v5.0.0-alpha.8.json.sig')).toBe(kept);
    expect(await run()).toMatchObject({ existing: 2, tags: [], written: false });
    expect(commits).toHaveLength(1);
  });

  it('refuses an existing sidecar that does not verify, in a dry run too', async () => {
    const releases = [legacyRelease('v5.0.0-alpha.9'), legacyRelease('v5.0.0-alpha.8')];
    const { run, documents, commits } = world(releases);
    for (const wrong of [
      signer.sign('record', releases[0].recordBytes),
      signer.sign('pointer', releases[1].recordBytes),
      throwawaySigner().signer.sign('record', releases[1].recordBytes),
      Buffer.from('{}'),
    ]) {
      documents.set('records/v5.0.0-alpha.8.json.sig', wrong);
      await expect(run()).rejects.toThrow('records/v5.0.0-alpha.8.json.sig');
      await expect(run({ signer: null })).rejects.toThrow('nothing is written');
    }
    expect(commits).toEqual([]);
  });

  it('signs and writes nothing in a dry run', async () => {
    const { run, documents, commits } = world([legacyRelease('v5.0.0-alpha.9')]);
    const result = await run({ signer: null });
    expect(result).toMatchObject({ legacy: 1, tags: ['v5.0.0-alpha.9'], written: false });
    expect(documents.size + commits.length).toBe(0);
    const summary = renderSummary(result, { dryRun: true });
    expect(summary).toContain('dry run, nothing signed or written');
    expect(summary).toContain('| Sidecars to write | 1 |');
    expect(renderSummary({ ...result, written: true }, { dryRun: false })).toContain(
      '| Sidecars written | 1 |'
    );
  });

  it('refuses the whole run when one record disagrees with its release', async () => {
    const good = legacyRelease('v5.0.0-alpha.9');
    const bad = legacyRelease('v5.0.0-alpha.8');
    Object.assign(bad.release, { id: 2 });
    const { run, commits } = world([good, bad]);
    await expect(run()).rejects.toThrow(
      /Record check failed for 1 of 2; nothing is written:\nv5\.0\.0-alpha\.8: .* re-derived/
    );
    expect(commits).toEqual([]);
  });

  it('re-reads the tip after a lost race, and stops after five', async () => {
    const releases = [legacyRelease('v5.0.0-alpha.9')];
    const raced = world(releases, { races: 2 });
    expect(await raced.run()).toMatchObject({ written: true });
    expect(raced.commits.map(({ tip }) => Number(tip))).toEqual([1, 2, 3]);
    const lost = world(releases, { races: 9 });
    await expect(lost.run()).rejects.toThrow('race budget exhausted (5 attempts)');
    expect(lost.commits).toHaveLength(5);
    expect(lost.documents.size).toBe(0);
  });

  it('fails when the branch does not serve the bytes it wrote', async () => {
    const { run, api } = world([legacyRelease('v5.0.0-alpha.9')]);
    api.listRecordSignatures = () => new Map();
    await expect(run()).rejects.toThrow('records/v5.0.0-alpha.9.json.sig readback failed');
  });
});

describe('a published record re-derived from its release', () => {
  it('accepts current, renamed and four-target records', () => {
    for (const options of [{}, { renamed: true }, { historical: true }]) {
      const { release, recordBytes } = legacyRelease('v5.0.0-alpha.9', options);
      expect(requirePublishedRecord({ product: 'cli', release, recordBytes }).tag).toBe(
        'v5.0.0-alpha.9'
      );
    }
  });

  it('refuses any difference in identity, assets, state or bytes', () => {
    const refuses = (
      change: (release: any) => void,
      message: string | RegExp,
      edit = (bytes: Buffer) => bytes
    ) => {
      const { release, recordBytes } = legacyRelease('v5.0.0-alpha.9');
      const published = edit(recordBytes);
      const stored = release.assets.find(({ name }) => name === RELEASE_RECORD)!;
      Object.assign(stored, { size: published.length, digest: sha256(published) });
      change(release);
      expect(() =>
        requirePublishedRecord({ product: 'cli', release, recordBytes: published })
      ).toThrow(message);
    };
    const asset = (release: any, name: string) =>
      release.assets.find((entry: DraftAsset) => entry.name === name);
    const archive = 'tmt-cli-aarch64-apple-darwin.tar.gz';
    refuses((release) => (release.id = 2), 're-derived');
    refuses((release) => (release.target_commitish = 'b'.repeat(40)), 're-derived');
    refuses((release) => (release.tag_name = 'v5.0.0-alpha.7'), 're-derived');
    refuses(
      (release) => (asset(release, archive).digest = `sha256:${'0'.repeat(64)}`),
      're-derived'
    );
    refuses((release) => (asset(release, 'dist-manifest.json').size += 1), 're-derived');
    refuses((release) => (asset(release, archive).digest = null), 'SHA-256');
    refuses(
      (release) => release.assets.splice(release.assets.indexOf(asset(release, archive)), 1),
      'all three supported'
    );
    refuses((release) => release.assets.push({ ...asset(release, archive) }), 'duplicate assets');
    refuses((release) => (release.immutable = false), 'not immutable');
    refuses((release) => (release.draft = true), 'not immutable');
    refuses((release) => (asset(release, RELEASE_RECORD).digest = 'sha256:0'), 'stored digest');
    // Additive or reordered content parses, but it is not the record publication derived.
    refuses(
      () => {},
      're-derived',
      (bytes) => Buffer.from(`${JSON.stringify({ ...JSON.parse(bytes.toString()), extra: 1 })}\n`)
    );
  });
});

describe('record signature index commits', () => {
  const sha = 'a'.repeat(40);
  const http = (status: number, data: unknown) => ({
    status: status < 300 ? 0 : 1,
    stdout: `HTTP/2.0 ${status} Status\r\n\r\n${JSON.stringify(data)}`,
    stderr: '',
  });

  it('chains bounded inline trees into one commit on the captured parent', () => {
    const calls: { endpoint: string; input: any }[] = [];
    const api = ghIndexApi({
      repository: 'tmt-ninja/tmt',
      spawn: (_command, args, options) => {
        const input = JSON.parse((options as { input?: string }).input ?? 'null');
        calls.push({ endpoint: args[1], input });
        return http(201, { sha: String(calls.length).repeat(40) });
      },
    });
    const entries = Array.from({ length: 101 }, (_, index) => ({
      path: `records/v5.0.0-alpha.${index}.json.sig`,
      bytes: Buffer.from(`{"n":${index}}\n`),
    }));
    expect(api.createSignatureCommit({ sha, tree: sha }, entries, 'Backfill')).toBe('3'.repeat(40));
    expect(calls.map(({ endpoint }) => endpoint.split('/git/')[1])).toEqual([
      'trees',
      'trees',
      'commits',
    ]);
    expect(calls[0].input.base_tree).toBe(sha);
    expect(calls[0].input.tree).toHaveLength(100);
    expect(calls[1].input).toEqual({
      base_tree: '1'.repeat(40),
      tree: [{ path: entries[100].path, mode: '100644', type: 'blob', content: '{"n":100}\n' }],
    });
    expect(calls[2].input).toEqual({ message: 'Backfill', tree: '2'.repeat(40), parents: [sha] });
    for (const file of ['channels/cli/alpha.json.sig', 'records/v5.0.0.json', 'records/../x.sig'])
      expect(() =>
        api.createSignatureCommit(
          { sha, tree: sha },
          [{ path: file, bytes: entries[0].bytes }],
          'x'
        )
      ).toThrow('record sidecars only');
    expect(() => api.createSignatureCommit({ sha, tree: sha }, [], 'x')).toThrow('sidecars only');
  });

  it('lists only record sidecars and refuses a truncated tree', () => {
    const tree = [
      { path: 'records', type: 'tree', sha },
      { path: 'channels/cli/alpha.json.sig', type: 'blob', sha },
      { path: 'records/v5.0.0-alpha.9.json', type: 'blob', sha },
      { path: 'records/v5.0.0-alpha.9.json.sig', type: 'blob', sha },
    ];
    const list = (truncated: boolean) =>
      ghIndexApi({
        repository: 'tmt-ninja/tmt',
        spawn: () => http(200, { truncated, tree }),
      }).listRecordSignatures({ sha, tree: sha });
    expect([...list(false)]).toEqual([['records/v5.0.0-alpha.9.json.sig', sha]]);
    expect(() => list(true)).toThrow('incomplete');
  });
});

describe('public record downloads', () => {
  it('retries a failed read and bounds the body', async () => {
    const sleeps: number[] = [];
    const sleep = async (milliseconds: number) => void sleeps.push(milliseconds);
    const responses = [new Response('', { status: 503 }), new Response('bytes')];
    const get = async () => responses.shift()!;
    expect(await downloadPublic('https://x.test/a', 5, { fetch: get, sleep })).toEqual(
      Buffer.from('bytes')
    );
    expect(sleeps).toEqual([1000]);
    await expect(
      downloadPublic('https://x.test/a', 4, { fetch: async () => new Response('bytes'), sleep })
    ).rejects.toThrow('https://x.test/a: more than 4 bytes');
  });
});

describe('release-signature-backfill.mjs', () => {
  function cli(args: string[], conclusion: string, env: Record<string, string> = {}) {
    const directory = mkdtempSync(path.join(root, 'cli-'));
    const calls = path.join(directory, 'calls');
    writeFileSync(calls, '');
    // The fake gh records its tokens and whether the key reached it, never the key.
    writeExecutable(
      path.join(directory, 'gh'),
      `#!/usr/bin/env node
const args = process.argv.slice(2);
const url = args.find((arg) => arg.startsWith('repos/'));
require('node:fs').appendFileSync(${JSON.stringify(calls)}, [process.env.GH_TOKEN, 'TMT_RELEASE_SIGNING_KEY' in process.env || 'RELEASE_INDEX_TOKEN' in process.env, url].join(' ') + '\\n');
const http = (data) => process.stdout.write('HTTP/2.0 200 OK\\r\\n\\r\\n' + JSON.stringify(data));
const sha = 'a'.repeat(40);
if (url.includes('/runs?')) process.stdout.write(JSON.stringify({ workflow_runs: [{ status: 'completed', conclusion: ${JSON.stringify(conclusion)}, head_branch: 'main', event: 'workflow_dispatch', path: '.github/workflows/release-signing-preflight.yml', html_url: 'https://example.test/run/9' }] }));
else if (url.includes('/releases?')) process.stdout.write('HTTP/2.0 200 OK\\r\\n\\r\\n[]\\n');
else if (url.includes('/git/ref/')) http({ object: { type: 'commit', sha } });
else if (url.includes('/git/commits/')) http({ tree: { sha } });
else http({ truncated: false, tree: [] });
`,
      0o755
    );
    const { pem, entry } = throwawayKey();
    const keys = path.join(directory, 'keys.json');
    writeFileSync(keys, keyList(entry));
    expect(parseIndexKeys(readFileSync(keys))).toHaveLength(1);
    const result = spawnSync('node', [script, ...args, '--index-keys', keys], {
      encoding: 'utf8',
      env: {
        PATH: `${directory}${path.delimiter}${process.env.PATH}`,
        GITHUB_REPOSITORY: 'tmt-ninja/tmt',
        GH_TOKEN: 'job',
        TMT_RELEASE_SIGNING_KEY: pem,
        ...env,
      },
      timeout: 10_000,
    });
    return { ...result, calls: readFileSync(calls, 'utf8').trim().split('\n').filter(Boolean) };
  }

  it('refuses before any release read unless the latest signing preflight succeeded', () => {
    const result = cli(['--product', 'cli'], 'failure', { RELEASE_INDEX_TOKEN: 'app' });
    expect(result.status).toBe(1);
    expect(result.stderr).toBe(
      'The latest completed release-signing-preflight.yml run on main did not succeed (https://example.test/run/9); nothing is signed or written\n'
    );
    expect(result.calls).toHaveLength(1);
  });

  it('uses the App token for the index alone and never passes the key on', () => {
    const result = cli(['--product', 'cli'], 'success', { RELEASE_INDEX_TOKEN: 'app' });
    expect(result.stderr).toContain('| Sidecars written | 0 |');
    expect(result.status).toBe(0);
    expect(result.calls.map((line) => line.split(' ').slice(0, 2).join(' '))).toEqual([
      'job false',
      'job false',
      'app false',
      'app false',
      'app false',
    ]);
  });

  it('needs the App token and the key to write, and neither for a dry run', () => {
    const noToken = cli(['--product', 'cli'], 'success');
    expect(noToken.stderr).toBe('RELEASE_INDEX_TOKEN is missing; nothing is signed or written\n');
    const noKey = cli(['--product', 'cli'], 'success', { TMT_RELEASE_SIGNING_KEY: '' });
    expect(noKey.stderr).toBe('TMT_RELEASE_SIGNING_KEY is missing; nothing is signed or written\n');
    expect([noToken.status, noKey.status, noToken.calls.length, noKey.calls.length]).toEqual([
      1, 1, 0, 0,
    ]);
    const dry = cli(['--product', 'cli', '--dry-run'], 'failure', { TMT_RELEASE_SIGNING_KEY: '' });
    expect(dry.status).toBe(0);
    expect(dry.calls.every((line) => line.startsWith('job false'))).toBe(true);
    expect(cli(['--product', 'nope'], 'success').stderr).toContain('Unknown native product: nope');
  });
});
