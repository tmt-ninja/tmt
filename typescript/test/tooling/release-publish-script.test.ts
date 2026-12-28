import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';
import { checkReleaseParity } from '../../scripts/release-parity.mjs';

const script = fileURLToPath(new URL('../../scripts/release-publish.mjs', import.meta.url));
const componentMap = fileURLToPath(new URL('../../../.github/components.json', import.meta.url));

import { declarationMarker } from '../../scripts/release-declaration.mjs';
import { writeRecordFixture, RECORD_TARGETS } from '../support/release-record-fixture.js';
import { keyList, throwawayKey } from '../support/release-index-keys.js';
import { parseIndexKeys, SIGNING_KEY_ENV, takeIndexSigner } from '../../scripts/release-index.mjs';

const SHA = 'a'.repeat(40);
const TAG = 'v5.0.0-alpha.9';
const ASSETS = [
  'release-publication.json',
  'dist-manifest.json',
  ...RECORD_TARGETS.map((target) => `tmt-cli-${target}.tar.gz`),
  'tmt-release-record.json',
  'tmt-release-record.json.sig',
];

let root: string;
let sharedKey: ReturnType<typeof throwawayKey>;
let sharedKeyList: ReturnType<typeof keyList>;
let sharedAssetBytes: Record<string, string>;
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'release-publish-'));
  // Only executable bytes and immutable signed fixture bytes are shared; mutation remains in each scenario's own directory.
  writeExecutable(path.join(root, 'gh'), FAKE_GH, 0o755);
  writeFileSync(path.join(root, 'fake-gh-preload.cjs'), FAKE_GH_PRELOAD);
  sharedKey = throwawayKey();
  sharedKeyList = keyList(sharedKey.entry);
  const fixture = writeRecordFixture(
    path.join(root, 'shared-record-fixture'),
    'cli',
    TAG,
    false,
    takeIndexSigner({
      env: { [SIGNING_KEY_ENV]: sharedKey.pem },
      readKeys: () => parseIndexKeys(sharedKeyList),
    })
  );
  sharedAssetBytes = Object.fromEntries(
    ASSETS.map((name) => [
      name,
      name === 'release-publication.json' ? name : fixture.bytes(name).toString(),
    ])
  );
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

/** Preload that serves the exact same fake gh at the spawnSync boundary without a Node startup per call. */
const FAKE_GH_PRELOAD = `
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const childProcess = require('node:child_process');
const realSpawnSync = childProcess.spawnSync;
function runFakeGh(args, opts) {
  const env = (opts && opts.env) || process.env;
  const stateFile = env.FAKE_GH_STATE || process.env.FAKE_GH_STATE;
  const state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
  fs.appendFileSync(state.calls, JSON.stringify(args) + '\\n');
  if (env.TMT_RELEASE_SIGNING_KEY !== undefined || process.env.TMT_RELEASE_SIGNING_KEY !== undefined) {
    fs.appendFileSync(state.calls, JSON.stringify(['LEAKED-SIGNING-KEY']) + '\\n');
  }
  let stdout = '';
  let stderr = '';
  let status = 0;
  const out = (value) => { stdout += typeof value === 'string' ? value : JSON.stringify(value); };
  const fail = (message) => { stderr += message; status = 1; };
  const [command, sub] = args;
  if (command === 'api') {
    const url = args[1];
    if (url.includes('/git/') || url.includes('/contents/')) {
      const body = args.includes('--input') ? JSON.parse(String((opts && opts.input) ?? '')) : null;
      const reply = (data, code = 200) => out('HTTP/2.0 ' + code + ' Status\\ncontent-type: application/json\\n\\n' + JSON.stringify(data));
      state.indexFiles ??= {}; state.indexBlobs ??= {};
      const save = () => fs.writeFileSync(stateFile, JSON.stringify(state));
      if (url.endsWith('/git/ref/heads/release-index')) reply({object:{type:'commit',sha:'b'.repeat(40)}});
      else if (url.includes('/git/commits/') && !body) reply({tree:{sha:'c'.repeat(40)}});
      else if (url.includes('/contents/')) {
        const file=url.split('/contents/')[1].split('?')[0]; const content=state.indexFiles[file];
        if(content===undefined) {reply({message:'Not Found'},404); status = 1;}
        else reply({type:'file',encoding:'base64',size:Buffer.from(content,'base64').length,content});
      } else if (url.endsWith('/git/blobs')) {
        const sha=crypto.createHash('sha1').update(body.content).digest('hex');
        state.indexBlobs[sha]=body.content; save(); reply({sha},201);
      } else if (url.endsWith('/git/trees')) {state.indexTree=body.tree; save(); reply({sha:'d'.repeat(40)},201);}
      else if (url.endsWith('/git/commits')) reply({sha:'e'.repeat(40)},201);
      else if (url.endsWith('/git/refs/heads/release-index')) {
        if(state.indexRefusal) {reply({message:'Forbidden'},403); status = 1;}
        else if(state.indexRefResponses?.length) {const response=state.indexRefResponses.shift(); save(); reply({message:response.message},response.status); status = 1;}
        else {for(const entry of state.indexTree) state.indexFiles[entry.path]=state.indexBlobs[entry.sha]; save(); reply({sha:body.sha});}
      } else fail('unexpected index call: ' + url);
    }
    else if (url === 'graphql') {
      if (state.listingFails) fail('HTTP 502: upstream unavailable');
      else {
        const tag = args.find((arg) => arg.startsWith('tag=')).slice(4);
        const releases = state.releaseListings?.length ? state.releaseListings.shift() : state.drafts.length ? state.drafts : state.published ? [state.published] : [];
        const release = releases.find((row) => row.tag_name === tag);
        fs.writeFileSync(stateFile, JSON.stringify(state));
        out({data:{repository:{release:release ? {databaseId:release.id,tagName:tag} : null}}});
      }
    }
    else if (new RegExp('/releases/[0-9]+$').test(url)) {
      const id = Number(url.split('/').at(-1));
      const releases = state.drafts.length ? state.drafts : state.published ? [state.published] : [];
      const release = releases.find((row) => row.id === id);
      release ? out(release) : fail('HTTP 404');
    }
    else if (args.includes('--paginate')) {
      if (state.listingFails) fail('HTTP 502: upstream unavailable');
      else {
        const releases = state.releaseListings?.length ? state.releaseListings.shift() : state.drafts.length ? state.drafts : state.published ? [state.published] : [];
        fs.writeFileSync(stateFile, JSON.stringify(state)); out(JSON.stringify(releases) + String.fromCharCode(10));
      }
    }
    else if (url.includes('/releases/tags/')) state.published ? out(state.published) : fail('HTTP 404');
    else if (url.includes('/releases/') && args.includes('PATCH')) { state.latest = state.published; fs.writeFileSync(stateFile, JSON.stringify(state)); out(state.latest); }
    else if (url.endsWith('/releases/latest')) state.latest ? out(state.latest) : fail('HTTP 404');
    else if (url.includes('/compare/')) {
      const floor = url.split('/compare/')[1].split('...')[0];
      out({status: floor === state.tagCommit ? 'identical' : 'ahead', base_commit:{sha:floor}, merge_base_commit:{sha:floor}});
    }
    else if (url.includes('/commits/')) state.tagCommit ? out({ sha: state.tagCommit }) : fail('HTTP 404');
    else if (url.includes('/issues?state=open')) out(state.openIssues ?? []);
    else if (url.endsWith('/issues') && args.includes('POST')) {
      if (state.issueFails) fail('HTTP 403');
      else out({ number: 77 });
    }
    else if (url.endsWith('/comments') && args.includes('POST')) out({ id: 1 });
    else fail('unexpected api call: ' + url);
  } else if (command === 'release' && sub === 'edit') {
    if (state.editFails) fail('HTTP 422');
    else {
      const tag = args[2];
      state.drafts = state.drafts.map(release => release.tag_name === tag ? { ...release, draft: false } : release);
      state.published = state.drafts.find(release => release.tag_name === tag);
      fs.writeFileSync(stateFile, JSON.stringify(state));
    }
  } else if (command === 'release' && sub === 'download') {
    if (state.downloadFails) fail('HTTP 502');
    else {
      const directory = args[args.indexOf('--dir') + 1];
      for (const name of state.assetNames) fs.writeFileSync(path.join(directory, name), state.assetBytes[name] ?? name);
    }
  } else if (command === 'release' && sub === 'verify') {
    if (state.attestationFails) fail('attestation not found');
  } else if (command === 'release' && sub === 'verify-asset') {
    if ((state.badAssets ?? []).includes(path.basename(args[3]))) fail('does not contain subject');
    else if ((state.missingAssets ?? []).includes(path.basename(args[3]))) fail('no attestations found for tag ' + args[2] + ' (sha1:' + state.tagCommit + ')');
  } else {
    fail('unexpected gh call: ' + args.join(' '));
  }
  const encoding = opts && opts.encoding;
  return {
    pid: 0,
    output: [null, encoding ? stdout : Buffer.from(stdout), encoding ? stderr : Buffer.from(stderr)],
    stdout: encoding ? stdout : Buffer.from(stdout),
    stderr: encoding ? stderr : Buffer.from(stderr),
    status,
    signal: null,
  };
}
childProcess.spawnSync = function patchedSpawnSync(program, args, opts) {
  if (program === 'gh') return runFakeGh(args ?? [], opts);
  return realSpawnSync.apply(this, arguments);
};
require('node:module').syncBuiltinESMExports();
`;

/** A fake `gh` that answers from a state file and records every call. */
const FAKE_GH = `#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const state = JSON.parse(fs.readFileSync(process.env.FAKE_GH_STATE, 'utf8'));
const args = process.argv.slice(2);
fs.appendFileSync(state.calls, JSON.stringify(args) + '\\n');
// No child process may inherit the release signing key (#8009).
if (process.env.TMT_RELEASE_SIGNING_KEY !== undefined) fs.appendFileSync(state.calls, JSON.stringify(['LEAKED-SIGNING-KEY']) + '\\n');
const out = (value) => process.stdout.write(typeof value === 'string' ? value : JSON.stringify(value));
const fail = (message) => { process.stderr.write(message); process.exit(1); };
const [command, sub] = args;
if (command === 'api') {
  const url = args[1];
  if (url.includes('/git/') || url.includes('/contents/')) {
    const body = args.includes('--input') ? JSON.parse(fs.readFileSync(0, 'utf8')) : null;
    const reply = (data, status=200) => out('HTTP/2.0 ' + status + ' Status\\ncontent-type: application/json\\n\\n' + JSON.stringify(data));
    state.indexFiles ??= {}; state.indexBlobs ??= {};
    const save = () => fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state));
    if (url.endsWith('/git/ref/heads/release-index')) reply({object:{type:'commit',sha:'b'.repeat(40)}});
    else if (url.includes('/git/commits/') && !body) reply({tree:{sha:'c'.repeat(40)}});
    else if (url.includes('/contents/')) {
      const file=url.split('/contents/')[1].split('?')[0]; const content=state.indexFiles[file];
      if(content===undefined) {reply({message:'Not Found'},404); process.exitCode=1;}
      else reply({type:'file',encoding:'base64',size:Buffer.from(content,'base64').length,content});
    } else if (url.endsWith('/git/blobs')) {
      const sha=require('node:crypto').createHash('sha1').update(body.content).digest('hex');
      state.indexBlobs[sha]=body.content; save(); reply({sha},201);
    } else if (url.endsWith('/git/trees')) {state.indexTree=body.tree; save(); reply({sha:'d'.repeat(40)},201);}
    else if (url.endsWith('/git/commits')) reply({sha:'e'.repeat(40)},201);
    else if (url.endsWith('/git/refs/heads/release-index')) {
      if(state.indexRefusal) {reply({message:'Forbidden'},403); process.exitCode=1;}
      else if(state.indexRefResponses?.length) {const response=state.indexRefResponses.shift(); save(); reply({message:response.message},response.status); process.exitCode=1;}
      else {for(const entry of state.indexTree) state.indexFiles[entry.path]=state.indexBlobs[entry.sha]; save(); reply({sha:body.sha});}
    } else fail('unexpected index call: ' + url);
  }
  else if (url === 'graphql') {
    if (state.listingFails) fail('HTTP 502: upstream unavailable');
    const tag = args.find((arg) => arg.startsWith('tag=')).slice(4);
    const releases = state.releaseListings?.length ? state.releaseListings.shift() : state.drafts.length ? state.drafts : state.published ? [state.published] : [];
    const release = releases.find((row) => row.tag_name === tag);
    fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state));
    out({data:{repository:{release:release ? {databaseId:release.id,tagName:tag} : null}}});
  }
  else if (new RegExp('/releases/[0-9]+$').test(url)) {
    const id = Number(url.split('/').at(-1));
    const releases = state.drafts.length ? state.drafts : state.published ? [state.published] : [];
    const release = releases.find((row) => row.id === id);
    release ? out(release) : fail('HTTP 404');
  }
  else if (args.includes('--paginate')) {
    if (state.listingFails) fail('HTTP 502: upstream unavailable');
    const releases = state.releaseListings?.length ? state.releaseListings.shift() : state.drafts.length ? state.drafts : state.published ? [state.published] : [];
    fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state)); out(JSON.stringify(releases) + String.fromCharCode(10));
  }
  else if (url.includes('/releases/tags/')) state.published ? out(state.published) : fail('HTTP 404');
  else if (url.includes('/releases/') && args.includes('PATCH')) { state.latest = state.published; fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state)); out(state.latest); }
  else if (url.endsWith('/releases/latest')) state.latest ? out(state.latest) : fail('HTTP 404');
  else if (url.includes('/compare/')) {
    const floor = url.split('/compare/')[1].split('...')[0];
    out({status: floor === state.tagCommit ? 'identical' : 'ahead', base_commit:{sha:floor}, merge_base_commit:{sha:floor}});
  }
  else if (url.includes('/commits/')) state.tagCommit ? out({ sha: state.tagCommit }) : fail('HTTP 404');
  else if (url.includes('/issues?state=open')) out(state.openIssues ?? []);
  else if (url.endsWith('/issues') && args.includes('POST')) {
    if (state.issueFails) fail('HTTP 403');
    out({ number: 77 });
  }
  else if (url.endsWith('/comments') && args.includes('POST')) out({ id: 1 });
  else fail('unexpected api call: ' + url);
} else if (command === 'release' && sub === 'edit') {
  if (state.editFails) fail('HTTP 422');
  const tag = args[2];
  state.drafts = state.drafts.map(release => release.tag_name === tag ? { ...release, draft: false } : release);
  state.published = state.drafts.find(release => release.tag_name === tag);
  fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state));
} else if (command === 'release' && sub === 'download') {
  if (state.downloadFails) fail('HTTP 502');
  const directory = args[args.indexOf('--dir') + 1];
  for (const name of state.assetNames) fs.writeFileSync(path.join(directory, name), state.assetBytes[name] ?? name);
} else if (command === 'release' && sub === 'verify') {
  if (state.attestationFails) fail('attestation not found');
} else if (command === 'release' && sub === 'verify-asset') {
  if ((state.badAssets ?? []).includes(path.basename(args[3]))) fail('does not contain subject');
  if ((state.missingAssets ?? []).includes(path.basename(args[3]))) fail('no attestations found for tag ' + args[2] + ' (sha1:' + state.tagCommit + ')');
} else {
  fail('unexpected gh call: ' + args.join(' '));
}
`;

const release = (overrides: Record<string, unknown> = {}) => ({
  id: 1,
  draft: false,
  immutable: true,
  prerelease: false,
  tag_name: TAG,
  target_commitish: SHA,
  created_at: '2026-09-30T01:00:00Z',
  assets: ASSETS.map((name, index) => ({ id: index + 1, name })),
  ...overrides,
});

interface Scenario {
  drafts?: unknown[];
  releaseListings?: unknown[][];
  listingFails?: boolean;
  published?: unknown;
  latest?: unknown;
  tagCommit?: string | null;
  editFails?: boolean;
  downloadFails?: boolean;
  attestationFails?: boolean;
  badAssets?: string[];
  missingAssets?: string[];
  openIssues?: { number: number; title: string }[];
  issueFails?: boolean;
  sourceRoot?: string;
  indexRefusal?: boolean;
  indexRefResponses?: { status: number; message: string }[];
  /** Run without the signing key in the environment (the fail-closed path). */
  withoutSigningKey?: boolean;
  /** Exercise the real external fake `gh` binary on PATH instead of the in-process preload. */
  realGh?: boolean;
}

function scenario(options: Scenario = {}, retrySleepMs?: number) {
  const directory = mkdtempSync(path.join(root, 'case-'));
  const bin = path.join(directory, 'bin');
  mkdirSync(bin);
  const ghFile = path.join(bin, 'gh');
  symlinkSync(path.join(root, 'gh'), ghFile);
  if (options.sourceRoot)
    writeExecutable(
      path.join(bin, 'git'),
      `#!/usr/bin/env node
const { spawnSync } = require('node:child_process');
const result = spawnSync('git', process.argv.slice(2), { cwd: ${JSON.stringify(options.sourceRoot)}, env: {...process.env, PATH: ${JSON.stringify(process.env.PATH)}} });
if (result.stdout) process.stdout.write(result.stdout);
if (result.stderr) process.stderr.write(result.stderr);
process.exit(result.status ?? 1);
`,
      0o755
    );
  const calls = path.join(directory, 'calls');
  writeFileSync(calls, '');
  // Reuse the suite's read-only throwaway key and signed record fixture; each scenario keeps its own writable keysFile and state.
  const key = sharedKey;
  const keysFile = path.join(directory, 'index-keys.json');
  writeFileSync(keysFile, sharedKeyList);
  symlinkSync(path.join(root, 'shared-record-fixture'), path.join(directory, 'record-fixture'));
  const assetBytes = sharedAssetBytes;
  const stateFile = path.join(directory, 'state.json');
  writeFileSync(
    stateFile,
    JSON.stringify({
      calls,
      assetNames: ASSETS,
      assetBytes,
      drafts: [],
      published: release(),
      latest: release(),
      tagCommit: SHA,
      ...options,
    })
  );
  const output = path.join(directory, 'output');
  const summary = path.join(directory, 'summary');
  writeFileSync(output, '');
  writeFileSync(summary, '');
  return {
    directory,
    keysFile,
    run(args: string[], repository = 'wkh237/tmt') {
      if (['index', 'backfill'].includes(args[0])) args = [...args, '--index-keys', keysFile];
      // Normal scenarios keep the literal CLI entry. Retry scenarios call that
      // same owner with a short sleep adapter; attempt counts and gates stay real.
      const entry =
        retrySleepMs === undefined
          ? [script, ...args]
          : [
              '--input-type=module',
              '-e',
              `import { runPublishCli } from ${JSON.stringify(pathToFileURL(script).href)};
               runPublishCli(process.argv.slice(1), process.env, {
                 sleep: () => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ${retrySleepMs})
               });`,
              ...args,
            ];
      const preload = options.realGh ? [] : ['--require', path.join(root, 'fake-gh-preload.cjs')];
      const result = spawnSync('node', [...preload, ...entry], {
        encoding: 'utf8',
        env: {
          PATH: `${bin}${path.delimiter}${process.env.PATH}`,
          GITHUB_REPOSITORY: repository,
          GITHUB_SERVER_URL: 'https://github.com',
          GITHUB_RUN_ID: '42',
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: summary,
          FAKE_GH_STATE: stateFile,
          ...(options.withoutSigningKey ? {} : { [SIGNING_KEY_ENV]: key.pem }),
        },
        timeout: 30_000,
      });
      return {
        status: result.status,
        stderr: result.stderr,
        output: readFileSync(output, 'utf8'),
        summary: readFileSync(summary, 'utf8'),
      };
    },
    calls: () =>
      readFileSync(calls, 'utf8')
        .split('\n')
        .filter(Boolean)
        .map((line) => JSON.parse(line) as string[]),
  };
}

const draft = (tag: string, names: string[], overrides: Record<string, unknown> = {}) =>
  release({
    tag_name: tag,
    draft: true,
    immutable: false,
    assets: names.map((name, index) => ({ id: index + 1, name })),
    ...overrides,
  });

describe('release-publish.mjs publish', () => {
  const publish = ['publish', '--product', 'cli', '--tag', TAG];

  it('publishes a complete draft with one gh release edit carrying the CLI policy', () => {
    const { run, calls } = scenario({ drafts: [draft(TAG, ASSETS)] });
    const result = run(publish);
    expect(result.status).toBe(0);
    expect(result.output).toBe('published=true\n');
    expect(result.summary).toContain('--draft=false --prerelease=false --latest=false');
    expect(calls().filter(([command, sub]) => command === 'release' && sub === 'edit')).toEqual([
      [
        'release',
        'edit',
        TAG,
        '--repo',
        'wkh237/tmt',
        '--draft=false',
        '--prerelease=false',
        '--latest=false',
      ],
    ]);
  });

  it('retries an absent exact draft identity, then publishes once', () => {
    const candidate = draft(TAG, ASSETS);
    const fixture = scenario({ drafts: [candidate], releaseListings: [[], [candidate]] }, 1);
    expect(fixture.run(publish)).toMatchObject({ status: 0, output: 'published=true\n' });
    const calls = fixture.calls();
    const edit = calls.findIndex(([command, sub]) => command === 'release' && sub === 'edit');
    expect(edit).toBeGreaterThan(0);
    expect(calls.slice(0, edit).filter((args) => args[1] === 'graphql')).toHaveLength(2);
    expect(calls.filter(([command, sub]) => command === 'release' && sub === 'edit')).toHaveLength(
      1
    );
  });

  it('does not turn failed exact discovery into absence or add retries beyond acquisition', () => {
    const fixture = scenario({ drafts: [draft(TAG, ASSETS)], listingFails: true }, 1);
    const result = fixture.run(publish);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('HTTP 502: upstream unavailable');
    expect(result.stderr).not.toContain(`there is no release ${TAG}`);
    expect(fixture.calls().filter((args) => args[1] === 'graphql')).toHaveLength(3);
    expect(fixture.calls().some(([command, sub]) => command === 'release' && sub === 'edit')).toBe(
      false
    );
  });

  it('refuses after three absent exact identities without reading unrelated drafts', () => {
    const older = draft('tmt-ops-v0.1.0-alpha.2', ASSETS, { created_at: '2026-09-29T01:00:00Z' });
    const newer = draft('tmt-remote-v0.1.0-alpha.3', ASSETS, {
      created_at: '2026-09-30T01:00:00Z',
    });
    const fixture = scenario(
      {
        drafts: [draft(TAG, ASSETS)],
        releaseListings: [[], [older], [older, release({ tag_name: 'v5.0.0-alpha.8' }), newer]],
      },
      1
    );
    const result = fixture.run(publish);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(`Not publishing: there is no release ${TAG}.`);
    expect(result.stderr).toContain('Exact tag discovery returned no release.');
    expect(result.stderr).not.toContain('newest draft tags:');
    expect(fixture.calls().filter((args) => args[1] === 'graphql')).toHaveLength(3);
    expect(fixture.calls().some(([command, sub]) => command === 'release' && sub === 'edit')).toBe(
      false
    );
  });

  it('publishes an extension as a prerelease that is never the latest release', () => {
    const tag = 'tmt-ops-v0.1.0-alpha.2';
    const source = mkdtempSync(path.join(root, 'extension-source-'));
    mkdirSync(path.join(source, '.github'));
    writeFileSync(
      path.join(source, '.github/components.json'),
      JSON.stringify({
        components: {
          cli: { owns: ['rust'], package: 'tmt-cli' },
          ops: {
            owns: ['extensions/ops'],
            package: 'tmt-ops',
            requiresCliSha: 'b'.repeat(40),
            uses: [],
          },
        },
      })
    );
    const git = (args: string[]) => {
      const result = spawnSync('git', args, { cwd: source, encoding: 'utf8' });
      expect(result.status, result.stderr).toBe(0);
      return result.stdout.trim();
    };
    git(['init', '-q']);
    git(['add', '.']);
    git([
      '-c',
      'user.name=Release fixture',
      '-c',
      'user.email=fixture@example.test',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-qm',
      'test: publication source fixture\n\nCo-authored-by: Codex <codex@openai.com>',
    ]);
    const cut = git(['rev-parse', 'HEAD']);
    const record = {
      schema: 1,
      cut,
      product: 'ops',
      cli: { tag: TAG, version: '5.0.0-alpha.9', sha: cut },
    };
    const { run, calls, directory } = scenario({
      drafts: [
        draft(tag, ASSETS, { target_commitish: cut, body: declarationMarker(record) }),
        release({ id: 2, target_commitish: cut }),
      ],
      tagCommit: cut,
      sourceRoot: source,
    });
    const map = JSON.parse(readFileSync(componentMap, 'utf8'));
    map.components.ops.release = false;
    const blocked = path.join(directory, 'blocked-components.json');
    writeFileSync(blocked, JSON.stringify(map));
    expect(run(['publish', '--product', 'ops', '--tag', tag, '--components', blocked]).status).toBe(
      1
    );
    expect(calls().some(([, sub]) => sub === 'edit')).toBe(false);
    const published = run(['publish', '--product', 'ops', '--tag', tag]);
    expect(published.status, published.stderr).toBe(0);
    expect(calls().find(([, sub]) => sub === 'edit')).toEqual([
      'release',
      'edit',
      tag,
      '--repo',
      'wkh237/tmt',
      '--draft=false',
      '--prerelease=true',
      '--latest=false',
    ]);
  });

  it.each([
    ['is held', [...ASSETS, 'publication-held.json'], 'is held'],
    ['has a recorded failure', [...ASSETS, 'verification-failed.json'], 'recorded failure'],
    ['has no bundle', ['dist-manifest.json'], 'no verified bundle'],
  ])('refuses, and runs no gh release edit, for a draft that %s', (_name, names, message) => {
    const { run, calls } = scenario({ drafts: [draft(TAG, names)] });
    const result = run(publish);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('Not publishing:');
    expect(result.stderr).toContain(message);
    expect(calls().filter((args) => args[1] === 'graphql')).toHaveLength(1);
    expect(result.output).toBe('');
    expect(calls().some(([, sub]) => sub === 'edit')).toBe(false);
  });

  it('refuses a draft of another product and an unknown draft', () => {
    const { run, calls } = scenario({ drafts: [draft(TAG, ASSETS)] }, 1);
    expect(run(['publish', '--product', 'digest', '--tag', TAG]).stderr).toContain(
      'is not a digest release tag'
    );
    expect(run(['publish', '--product', 'cli', '--tag', 'v5.0.0-alpha.99']).stderr).toContain(
      'there is no release v5.0.0-alpha.99'
    );
    expect(calls().some(([, sub]) => sub === 'edit')).toBe(false);
  });

  it.each(['v5.0.0', 'v5.0.0-beta.1', 'v5.0.0-rc.1'])(
    'never publishes the release %s, which is not an alpha, however complete its draft',
    (tag) => {
      const { run, calls } = scenario({ drafts: [draft(tag, ASSETS)] });
      const result = run(['publish', '--product', 'cli', '--tag', tag]);
      expect(result.status).toBe(1);
      expect(result.stderr).toContain(`Not publishing: ${tag} is not an alpha release`);
      expect(calls().filter((args) => args[1] === 'graphql')).toHaveLength(1);
      expect(result.output).toBe('');
      expect(calls().some(([, sub]) => sub === 'edit')).toBe(false);
    }
  );

  it('never publishes a component that the component map does not release', () => {
    const fake = scenario({ drafts: [draft(TAG, ASSETS)] });
    const map = JSON.parse(readFileSync(componentMap, 'utf8')) as {
      components: Record<string, { release?: boolean }>;
    };
    map.components.cli.release = false;
    const parked = path.join(fake.directory, 'components.json');
    writeFileSync(parked, JSON.stringify(map));
    const result = fake.run([...publish, '--components', parked]);
    expect(fake.calls().filter((args) => args[1] === 'graphql')).toHaveLength(1);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('cli is not released (release: false');
    expect(fake.calls().some(([, sub]) => sub === 'edit')).toBe(false);
    // The committed map releases it, which the other tests rely on.
    expect(fake.run(publish).status).toBe(0);
  });

  it('fails, without an output, when gh cannot publish', () => {
    const { run } = scenario({ drafts: [draft(TAG, ASSETS)], editFails: true });
    const result = run(publish);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('gh release edit failed: HTTP 422');
    expect(result.output).toBe('');
  });

  it('needs a product and a tag, and knows two commands', () => {
    const { run } = scenario();
    expect(run(['publish', '--tag', TAG]).stderr).toContain('--product is required');
    expect(run(['bogus', '--product', 'cli', '--tag', TAG]).stderr).toContain(
      'Usage: release-publish.mjs publish|verify'
    );
  });
});

describe('release-publish.mjs verify', () => {
  const verify = (directory: string, ...extra: string[]) => [
    'verify',
    '--product',
    'cli',
    '--tag',
    TAG,
    '--directory',
    path.join(directory, 'published'),
    '--run-url',
    'https://github.com/wkh237/tmt/actions/runs/42',
    '--attempts',
    '1',
    ...extra,
  ];

  it('passes a public, immutable release whose attestation covers every asset, and opens no issue', () => {
    const fake = scenario();
    const result = fake.run(verify(fake.directory));
    expect(result.status).toBe(0);
    expect(result.summary).not.toContain('FAILED');
    expect(result.summary).toContain('- passed `attestation`: gh release verify passed');
    expect(result.summary).toContain(
      '- passed `assets`: gh release verify-asset passed for 7 assets'
    );
    expect(fake.calls().some(([, endpoint]) => endpoint.includes('/issues'))).toBe(false);
  });

  it('opens an issue and fails the run when an asset does not verify', () => {
    const fake = scenario({ badAssets: ['dist-manifest.json'] });
    const result = fake.run(verify(fake.directory));
    expect(result.status).toBe(1);
    expect(result.summary).toContain('- FAILED `assets`');
    expect(result.summary).toContain('dist-manifest.json: does not contain subject');
    expect(result.stderr).toContain('Opened issue #77.');
    const created = fake
      .calls()
      .find((call) => call[1] === 'repos/wkh237/tmt/issues' && call.includes('POST'));
    expect(created).toContain('title=Release v5.0.0-alpha.9 failed its post-publication checks');
    const body = created?.find((arg) => arg.startsWith('body='))?.slice(5);
    expect(body).toContain('dist-manifest.json: does not contain subject');
    expect(body).toContain('Run: https://github.com/wkh237/tmt/actions/runs/42');
    expect(body).toContain('Nothing was rolled back');
  });

  it('keeps a missing asset lookup a hard failure at the configured attempt bound', () => {
    const fake = scenario({ missingAssets: ['tmt-cli-aarch64-apple-darwin.tar.gz'] });
    const result = fake.run(verify(fake.directory));
    expect(result.status).toBe(1);
    expect(result.summary).toContain(
      `- FAILED \`assets\`: gh release verify-asset failed for tmt-cli-aarch64-apple-darwin.tar.gz: no attestations found for tag ${TAG} (sha1:${SHA})`
    );
    expect(result.stderr).not.toContain('Retrying in');
    expect(result.stderr).toContain('Opened issue #77.');
    expect(fake.calls().filter(([, sub]) => sub === 'verify-asset')).toHaveLength(ASSETS.length);
  });

  it('checks every published asset with gh release verify-asset', () => {
    const fake = scenario();
    expect(fake.run(verify(fake.directory)).status).toBe(0);
    const verified = fake
      .calls()
      .filter(([, sub]) => sub === 'verify-asset')
      .map((call) => path.basename(call[3] as string));
    expect(verified).toEqual(ASSETS);
    const download = fake.calls().find(([, sub]) => sub === 'download');
    expect(download).toEqual([
      'release',
      'download',
      TAG,
      '--repo',
      'wkh237/tmt',
      '--dir',
      path.join(fake.directory, 'published'),
    ]);
    expect(existsSync(path.join(fake.directory, 'published', 'dist-manifest.json'))).toBe(true);
  });

  it('comments on the issue that is already open instead of opening another', () => {
    const title = 'Release v5.0.0-alpha.9 failed its post-publication checks';
    const fake = scenario({ attestationFails: true, openIssues: [{ number: 12, title }] });
    const result = fake.run(verify(fake.directory));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('Commented on issue #12.');
    const calls = fake.calls();
    expect(
      calls.some((call) => call[1] === 'repos/wkh237/tmt/issues' && call.includes('POST'))
    ).toBe(false);
    expect(calls.find((call) => call[1] === 'repos/wkh237/tmt/issues/12/comments')).toContain(
      'POST'
    );
  });

  it('fails the run for a release that is not immutable, a tag on another commit or a wrong latest', () => {
    for (const [name, options, expected] of [
      ['not immutable', { published: release({ immutable: false }) }, '`immutable`'],
      ['tag on another commit', { tagCommit: 'b'.repeat(40) }, '`tag`'],
      ['another latest', { latest: release({ tag_name: 'v5.0.0-alpha.8' }) }, '`flags`'],
    ] as const) {
      const fake = scenario(options);
      const result = fake.run(verify(fake.directory));
      expect(result.status, name).toBe(1);
      expect(result.summary, name).toContain(`- FAILED ${expected}`);
    }
  });

  it('still fails the run when the failure cannot be reported as an issue', () => {
    const fake = scenario({ attestationFails: true, issueFails: true });
    const result = fake.run(verify(fake.directory));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('The failure could not be reported as an issue');
  });

  it('refuses a number of attempts that is not a positive whole number', () => {
    const fake = scenario();
    const arguments_ = verify(fake.directory);
    arguments_[arguments_.indexOf('--attempts') + 1] = '0';
    expect(fake.run(arguments_).stderr).toContain('--attempts must be a positive whole number');
  });
});

describe('release-publish.mjs report', () => {
  const report = (directory: string) => [
    'report',
    '--product',
    'cli',
    '--tag',
    TAG,
    '--directory',
    path.join(directory, 'smoke-failures'),
    '--run-url',
    'https://github.com/wkh237/tmt/actions/runs/42',
  ];
  const leave = (directory: string, target: string, content: string) => {
    const folder = path.join(directory, 'smoke-failures', `smoke-failures-cli-${TAG}-${target}`);
    mkdirSync(folder, { recursive: true });
    writeFileSync(path.join(folder, 'smoke-result.json'), content);
  };
  const issueBody = (calls: string[][]) => {
    const created = calls.find(
      (call) => call[1] === 'repos/wkh237/tmt/issues' && call.includes('POST')
    );
    return created?.find((arg) => arg.startsWith('body='))?.slice(5) ?? '';
  };

  it('opens the issue of the post-publication checks with each host’s failed checks', () => {
    const fake = scenario();
    leave(
      fake.directory,
      'aarch64-apple-darwin',
      JSON.stringify({
        target: 'aarch64-apple-darwin',
        failed: [{ check: 'tmt upgrade', reason: 'it reports 5.0.0-alpha.8, not 5.0.0-alpha.9' }],
      })
    );
    leave(
      fake.directory,
      'x86_64-unknown-linux-musl',
      JSON.stringify({
        target: 'x',
        failed: [{ check: 'install', reason: 'the installer exited 7' }],
      })
    );
    const result = fake.run(report(fake.directory));
    expect(result.status).toBe(0);
    expect(result.stderr).toContain('Opened issue #77.');
    expect(result.summary).toContain('- FAILED `install (x86_64-unknown-linux-musl)`');
    const calls = fake.calls();
    const created = calls.find(
      (call) => call[1] === 'repos/wkh237/tmt/issues' && call.includes('POST')
    );
    expect(created).toContain('title=Release v5.0.0-alpha.9 failed its post-publication checks');
    const body = issueBody(calls);
    expect(body).toContain(
      '- `tmt upgrade (aarch64-apple-darwin)`: it reports 5.0.0-alpha.8, not 5.0.0-alpha.9'
    );
    expect(body).toContain('- `install (x86_64-unknown-linux-musl)`: the installer exited 7');
    expect(body).toContain('Run: https://github.com/wkh237/tmt/actions/runs/42');
    expect(body).toContain('Nothing was rolled back');
    // It reports only: no release is read, edited or verified.
    expect(calls.filter(([command]) => command === 'release')).toEqual([]);
  });

  it('comments on the issue that is already open', () => {
    const title = 'Release v5.0.0-alpha.9 failed its post-publication checks';
    const fake = scenario({ openIssues: [{ number: 12, title }] });
    leave(
      fake.directory,
      'aarch64-apple-darwin',
      JSON.stringify({ failed: [{ check: 'a', reason: 'b' }] })
    );
    const result = fake.run(report(fake.directory));
    expect(result.stderr).toContain('Commented on issue #12.');
    expect(
      fake.calls().some((call) => call[1] === 'repos/wkh237/tmt/issues' && call.includes('POST'))
    ).toBe(false);
  });

  it('still reports a failure when no result file can be read, and keeps text to one line', () => {
    const none = scenario();
    expect(none.run(report(none.directory)).status).toBe(0);
    expect(issueBody(none.calls())).toContain(
      '- `public install`: a host failed and no details were kept; see the run'
    );
    const broken = scenario();
    leave(broken.directory, 'aarch64-apple-darwin', '{not json');
    broken.run(report(broken.directory));
    expect(issueBody(broken.calls())).toContain(
      '- `public install (aarch64-apple-darwin)`: its result file could not be read; see the run'
    );
    const unruly = scenario();
    leave(
      unruly.directory,
      'aarch64-apple-darwin',
      JSON.stringify({
        failed: [{ check: 'install', reason: `first\nsecond\u0007 ${'x'.repeat(900)}` }],
      })
    );
    unruly.run(report(unruly.directory));
    const reason =
      /`install \(aarch64-apple-darwin\)`: (.*)/.exec(issueBody(unruly.calls()))?.[1] ?? '';
    expect(reason.startsWith('first second')).toBe(true);
    expect(reason.length).toBeLessThanOrEqual(500);
  });

  it('fails the run when the issue cannot be opened, and needs a directory', () => {
    const fake = scenario({ issueFails: true });
    leave(
      fake.directory,
      'aarch64-apple-darwin',
      JSON.stringify({ failed: [{ check: 'a', reason: 'b' }] })
    );
    const result = fake.run(report(fake.directory));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('The failure could not be reported as an issue');
    expect(fake.run(['report', '--product', 'cli', '--tag', TAG]).stderr).toContain(
      'report needs --directory'
    );
  });
});

describe('release-publish.mjs index entry', () => {
  it('signs the pointer, never hands the key to a child process, and fails closed without it', () => {
    const fixture = scenario({ realGh: true });
    const args = [
      'index',
      '--product',
      'cli',
      '--tag',
      TAG,
      '--directory',
      path.join(fixture.directory, 'record-fixture'),
    ];
    expect(fixture.run(args, 'tmt-ninja/tmt').status).toBe(0);
    expect(fixture.calls().flat()).not.toContain('LEAKED-SIGNING-KEY');
    const blobs = fixture.calls().filter((call) => call[1] === 'repos/tmt-ninja/tmt/git/blobs');
    expect(blobs).toHaveLength(2);
    // Every non-signing command drops the key before its first child process as well.
    expect(
      fixture.run(['verify', '--product', 'cli', '--tag', TAG, '--directory', fixture.directory])
    ).toBeDefined();
    expect(fixture.calls().flat()).not.toContain('LEAKED-SIGNING-KEY');
    for (const [options, message] of [
      [{ withoutSigningKey: true }, 'TMT_RELEASE_SIGNING_KEY is missing'],
    ] as const) {
      const refused = scenario(options);
      const result = refused.run(args, 'tmt-ninja/tmt');
      expect(result).toMatchObject({ status: 1, stderr: expect.stringContaining(message) });
      expect(refused.calls()).toEqual([]);
    }
    // A key that is not the pinned active key refuses before any read or write.
    const foreign = scenario();
    writeFileSync(foreign.keysFile, keyList(throwawayKey().entry));
    expect(foreign.run(args, 'tmt-ninja/tmt')).toMatchObject({
      status: 1,
      stderr: expect.stringContaining('is not the active pinned index key'),
    });
    expect(foreign.calls()).toEqual([]);
  });

  it('reads the actual verified directory, writes only a non-force pointer and is idempotent', () => {
    const fixture = scenario();
    const args = [
      'index',
      '--product',
      'cli',
      '--tag',
      TAG,
      '--directory',
      path.join(fixture.directory, 'record-fixture'),
    ];
    expect(fixture.run(args, 'tmt-ninja/tmt')).toMatchObject({
      status: 0,
      summary: expect.stringContaining('Release index advanced'),
    });
    expect(fixture.run(args, 'tmt-ninja/tmt')).toMatchObject({
      status: 0,
      summary: expect.stringContaining('Release index unchanged'),
    });
    const writes = fixture.calls().filter((args) => args.includes('--input'));
    expect(writes.map((args) => args[1])).toEqual([
      'repos/tmt-ninja/tmt/git/blobs',
      'repos/tmt-ninja/tmt/git/blobs',
      'repos/tmt-ninja/tmt/git/trees',
      'repos/tmt-ninja/tmt/git/commits',
      'repos/tmt-ninja/tmt/git/refs/heads/release-index',
    ]);
    expect(fixture.calls().some((args) => args[0] === 'release')).toBe(false);
  });
  it('preserves a write refusal and refuses absent directory bytes before any branch mutation', () => {
    const fixture = scenario({ indexRefusal: true });
    const args = [
      'index',
      '--product',
      'cli',
      '--tag',
      TAG,
      '--directory',
      path.join(fixture.directory, 'record-fixture'),
    ];
    expect(fixture.run(args, 'tmt-ninja/tmt')).toMatchObject({
      status: 1,
      stderr: expect.stringContaining('Index ref update failed (403)'),
    });
    const absent = scenario();
    expect(
      absent.run([...args.slice(0, -1), path.join(absent.directory, 'absent')], 'tmt-ninja/tmt')
        .status
    ).toBe(1);
    expect(absent.calls().some((args) => args.includes('--input'))).toBe(false);
  });
  it.each([
    [409, 'Update is not a fast forward'],
    [422, 'Update is not a fast forward'],
    [409, 'Reference cannot be updated'],
    [422, 'Reference cannot be updated'],
  ])('re-reads and retries a concurrent ref collision (%i: %s)', (status, message) => {
    const fixture = scenario({ indexRefResponses: [{ status, message }] });
    expect(
      fixture.run(
        [
          'index',
          '--product',
          'cli',
          '--tag',
          TAG,
          '--directory',
          path.join(fixture.directory, 'record-fixture'),
        ],
        'tmt-ninja/tmt'
      )
    ).toMatchObject({ status: 0, summary: expect.stringContaining('Release index advanced') });
    const endpoints = fixture.calls().map((args) => args[1]);
    const refUpdate = 'repos/tmt-ninja/tmt/git/refs/heads/release-index';
    const firstUpdate = endpoints.indexOf(refUpdate);
    expect(endpoints.filter((endpoint) => endpoint === refUpdate)).toHaveLength(2);
    expect(endpoints.slice(firstUpdate + 1, firstUpdate + 3)).toEqual([
      'repos/tmt-ninja/tmt/git/ref/heads/release-index',
      `repos/tmt-ninja/tmt/git/commits/${'b'.repeat(40)}`,
    ]);
    expect(
      endpoints.filter((endpoint) => endpoint === 'repos/tmt-ninja/tmt/git/commits')
    ).toHaveLength(2);
  });

  it('exhausts exactly five consecutive concurrent ref collisions', () => {
    const fixture = scenario({
      indexRefResponses: Array.from({ length: 5 }, () => ({
        status: 422,
        message: 'Reference cannot be updated',
      })),
    });
    expect(
      fixture.run(
        [
          'index',
          '--product',
          'cli',
          '--tag',
          TAG,
          '--directory',
          path.join(fixture.directory, 'record-fixture'),
        ],
        'tmt-ninja/tmt'
      )
    ).toMatchObject({
      status: 1,
      stderr: expect.stringContaining('Release index non-force race budget exhausted (5 attempts)'),
    });
    expect(
      fixture
        .calls()
        .filter((args) => args[1] === 'repos/tmt-ninja/tmt/git/refs/heads/release-index')
    ).toHaveLength(5);
    expect(
      fixture
        .calls()
        .filter((args) => args[1] === 'repos/tmt-ninja/tmt/git/ref/heads/release-index')
    ).toHaveLength(5);
  });

  it.each([
    [422, 'Validation Failed'],
    [409, 'Conflict'],
    [403, 'Reference cannot be updated'],
    [500, 'Update is not a fast forward'],
  ])('does not retry another ref-update failure (%i: %s)', (status, message) => {
    const fixture = scenario({ indexRefResponses: [{ status, message }] });
    expect(
      fixture.run(
        [
          'index',
          '--product',
          'cli',
          '--tag',
          TAG,
          '--directory',
          path.join(fixture.directory, 'record-fixture'),
        ],
        'tmt-ninja/tmt'
      )
    ).toMatchObject({
      status: 1,
      stderr: expect.stringContaining(`Index ref update failed (${status}): ${message}`),
    });
    expect(
      fixture
        .calls()
        .filter((args) => args[1] === 'repos/tmt-ninja/tmt/git/refs/heads/release-index')
    ).toHaveLength(1);
  });

  it('records #3106 missing-draft discovery policy in the pre-merge tooling suite', () => {
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
    const manifest = JSON.parse(read('.github/release-parity.json'));
    expect(manifest.incidents['3106']).toEqual({
      release: {
        workflow: 'native-release.yml',
        job: 'publish',
        step: 'id:publish',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-publish-script.test.ts'],
        },
      ],
    });
    expect(() => checkReleaseParity(manifest, { read })).not.toThrow();
    delete manifest.incidents['3106'];
    expect(() => checkReleaseParity(manifest, { read })).toThrow(
      'release incidents: unmapped 3106'
    );
  });

  it('records #3036 ref-collision retry policy in the pre-merge tooling suite', () => {
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
    const manifest = JSON.parse(read('.github/release-parity.json'));
    expect(manifest.incidents['3036']).toEqual({
      release: {
        workflow: 'native-release.yml',
        job: 'release-index',
        step: 'name:Advance the verified release index',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-publish-script.test.ts'],
        },
      ],
    });
    expect(() => checkReleaseParity(manifest, { read })).not.toThrow();
    delete manifest.incidents['3036'];
    expect(() => checkReleaseParity(manifest, { read })).toThrow(
      'release incidents: unmapped 3036'
    );
  });

  it('prints actual newest historical identity for operator review without writes', () => {
    const fixture = scenario();
    expect(
      fixture.run(['backfill-inventory', '--product', 'cli', '--channel', 'alpha']).status
    ).toBe(0);
    expect(fixture.calls().some((args) => args.includes('--input'))).toBe(false);
  });
});
