import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { Downloads } from '../src/downloads.js';
import { prepareExport } from '../src/export.js';
import type { ExportAttachment } from '../src/export-attachments.js';
import { META_POLICY, THEME_SWITCH, standaloneDocument, usesDesign } from '../src/standalone.js';
import { UTILITIES_ONLY } from '../src/page-runtime.js';

import { fixture, gathered, input } from './export-input.js';
const utf8 = (value: string) => new TextEncoder().encode(value);
const bytes = async (blob: Blob) => new Uint8Array(await blob.arrayBuffer());
const sha = (value: Uint8Array) => createHash('sha256').update(value).digest('hex');
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('exports a kept whiteboard with its things, its look and its pictures, and never without them', async () => {
  const view = {
    ...input(),
    source: '',
    pageType: 'blocks' as const,
    blocks: {},
    board: { page: '1'.repeat(8) + '-1111-4111-8111-111111111111', conversation: 'chat' },
    attachmentEntries: [],
  };
  await expect(prepareExport(view)).rejects.toThrow();
  const id = 'a'.repeat(64);
  const bundle = await prepareExport({
    ...view,
    boardCopy: {
      items: { b: { kind: 'picture', file: id }, a: { kind: 'box', at: [1, 2, 3, 4] } },
      look: utf8('look'),
      pictures: [{ id, kind: 'image/png', bytes: utf8('picture') }],
    },
  });
  expect(bundle.files.map(({ name }) => name)).toEqual([
    'blocks.json',
    'board.json',
    'board.png',
    `board/${id}.png`,
    'conversations.json',
    'conversations.md',
    'manifest.json',
  ]);
  expect(new TextDecoder().decode(await bytes(bundle.blob('board.json')))).toBe(
    `{"a":{"at":[1,2,3,4],"kind":"box"},"b":{"file":"${id}","kind":"picture"}}`,
  );
  const manifest = JSON.parse(new TextDecoder().decode(await bytes(bundle.blob('manifest.json'))));
  expect(manifest.files[2]).toMatchObject({ name: 'board.png', derivedFrom: 'board.json' });
  expect(bundle.downloadName(`board/${id}.png`)).toBe(`${id}.png`);
});

it('exports a shell as canonical shell.json with its type, without a fabricated page.html', async () => {
  const view = {
    ...input(),
    source: '',
    pageType: 'shell' as const,
    shell: { version: 1 as const, items: {}, order: [] },
    attachmentEntries: [],
  };
  const bundle = await prepareExport(view);
  expect(bundle.files.map(({ name }) => name)).toEqual([
    'shell.json',
    'conversations.json',
    'conversations.md',
    'manifest.json',
  ]);
  const shell = await bytes(bundle.blob('shell.json'));
  expect(new TextDecoder().decode(shell)).toBe('{"items":{},"order":[],"version":1}');
  const manifest = JSON.parse(new TextDecoder().decode(await bytes(bundle.blob('manifest.json'))));
  expect(manifest.pageType).toBe('shell');
  expect(manifest.files[0]).toEqual({
    name: 'shell.json',
    sizeBytes: shell.length,
    sha256: sha(shell),
  });
  expect(() => bundle.blob('page.html')).toThrow();
});

it('exports a page of blocks as blocks.json and a rendering derived from it', async () => {
  const id = '10000000-0000-4000-8000-000000000001';
  const blocks = {
    [id]: {
      type: 'paragraph',
      parent: 'root',
      pos: 'V',
      props: {},
      text: { s: 'Ship <it> & go', marks: [] },
    },
  };
  const bundle = await prepareExport({
    ...input(),
    source: '',
    pageType: 'blocks' as const,
    blocks,
    attachmentEntries: [],
  });
  expect(bundle.files.map(({ name }) => name)).toEqual([
    'blocks.json',
    'page.html',
    'conversations.json',
    'conversations.md',
    'manifest.json',
  ]);
  const json = await bytes(bundle.blob('blocks.json'));
  expect(JSON.parse(new TextDecoder().decode(json))).toEqual(blocks);
  const html = await bytes(bundle.blob('page.html'));
  expect(new TextDecoder().decode(html)).toBe(
    '<style>@layer tmt-starter{section{margin:0 0 16px}section>:last-child{margin-bottom:0}section[data-topic]{padding:12px 16px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:12px;background:var(--tmt-ui-surface-topic,#f6f4ef)}h2[data-topic]::before{content:"Topic";display:inline-block;margin-inline-end:8px;padding:0 6px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:6px;font-size:13px;font-weight:500;line-height:1.4;vertical-align:middle}li.list-indent-gap{list-style:none}li.todo{list-style-type:"\\2610  "}li.done{list-style-type:"\\2611  "}}</style>\n<p>Ship &lt;it&gt; &amp; go</p>\n',
  );
  const manifest = JSON.parse(new TextDecoder().decode(await bytes(bundle.blob('manifest.json'))));
  expect(manifest.pageType).toBe('blocks');
  expect(manifest.files[1]).toEqual({
    name: 'page.html',
    sizeBytes: html.length,
    sha256: sha(html),
    derivedFrom: 'blocks.json',
  });
  expect(manifest.files[0].derivedFrom).toBeUndefined();
});

it('exports retained legacy HTML byte for byte, including an empty source', async () => {
  for (const source of ['', '<p>café 🐈</p>\r\n']) {
    const bundle = await prepareExport({
      ...input(),
      source,
      pageType: 'blocks',
      blocks: {},
      convertedAt: 123,
      attachmentEntries: [],
    });
    expect(await bytes(bundle.blob('legacy.html'))).toEqual(utf8(source));
    const manifest = JSON.parse(
      new TextDecoder().decode(await bytes(bundle.blob('manifest.json'))),
    );
    expect(
      manifest.files.find((file: { name: string }) => file.name === 'legacy.html'),
    ).toMatchObject({
      sizeBytes: utf8(source).length,
      sha256: sha(utf8(source)),
    });
  }
});

it('exports a page with work as work.json right after its HTML, byte for byte like native', async () => {
  const bundle = await prepareExport({ ...input(), work: structuredClone(fixture.work) });
  expect(bundle.files.map(({ name }) => name).slice(0, 4)).toEqual([
    'page.html',
    'work.json',
    'conversations.json',
    'conversations.md',
  ]);
  const work = await bytes(bundle.blob('work.json'));
  const manifest = await bytes(bundle.blob('manifest.json'));
  expect(work).toEqual(utf8(fixture.workJson));
  expect(manifest).toEqual(utf8(fixture.manifestWorkUtf8));
  expect(sha(manifest)).toBe(fixture.manifestWorkSha256);
  expect(bundle.files[1]).toEqual({ name: 'work.json', sizeBytes: work.length, sha256: sha(work) });
  // The input is copied before any await: a later change to it cannot alter the bundle.
  const view = { ...input(), work: structuredClone(fixture.work) };
  const pending = prepareExport(view);
  view.work.tasks['T-1'].title = 'Changed after the call';
  expect(await bytes((await pending).blob('work.json'))).toEqual(utf8(fixture.workJson));
});

it('freezes the editable creator and raw question registry with the captured export', async () => {
  const corpus = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/question-metadata-v1.json', import.meta.url),
      'utf8',
    ),
  );
  const creator = structuredClone(
    corpus.cases.find(
      (entry: { kind: string; valid: boolean }) => entry.kind === 'creator' && entry.valid,
    ).value,
  );
  const questions = structuredClone(
    corpus.cases.find(
      (entry: { kind: string; valid: boolean; value: unknown[] }) =>
        entry.kind === 'questions' && entry.valid && entry.value.length > 0,
    ).value,
  );
  const expected = { creator: structuredClone(creator), questions: structuredClone(questions) };
  const pending = prepareExport({ ...input(), creator, questions });
  creator.agent.name = 'Changed after capture';
  questions[0].state = 'handled';
  const manifest = JSON.parse(
    new TextDecoder().decode(await bytes((await pending).blob('manifest.json'))),
  );
  expect(manifest.creator).toEqual(expected.creator);
  expect(manifest.questions).toEqual(expected.questions);
  expect(manifest.originalAuthor).toBe(fixture.input.originalAuthor);
  expect(manifest.questionStates).toBeUndefined();
});

it('matches the shared native bundle byte for byte, including exact order and large decimals', async () => {
  const bundle = await prepareExport(input());
  const html = await bytes(bundle.blob('page.html'));
  const json = await bytes(bundle.blob('conversations.json'));
  const markdown = await bytes(bundle.blob('conversations.md'));
  const manifest = await bytes(bundle.blob('manifest.json'));
  expect(html).toEqual(utf8(fixture.input.source));
  expect(json).toEqual(utf8(fixture.conversationsJson));
  expect(markdown).toEqual(utf8(fixture.conversationsMarkdown));
  expect(manifest).toEqual(utf8(fixture.manifestUtf8));
  expect(sha(manifest)).toBe(fixture.manifestSha256);
  // Included attachments publish between the page files and the manifest, in listed order.
  const included = fixture.input.attachments.filter((row: { file?: string }) => row.file);
  expect(included.length).toBe(2);
  const attachmentFiles = included.map((row: { file: string; sha256: string }) => {
    const raw = Uint8Array.from(Buffer.from(fixture.input.attachmentBytes[row.file], 'base64url'));
    expect(sha(raw)).toBe(row.sha256);
    return { name: row.file, sizeBytes: raw.length, sha256: row.sha256 };
  });
  expect(bundle.files).toEqual([
    { name: 'page.html', sizeBytes: html.length, sha256: sha(html) },
    { name: 'conversations.json', sizeBytes: json.length, sha256: sha(json) },
    { name: 'conversations.md', sizeBytes: markdown.length, sha256: sha(markdown) },
    ...attachmentFiles,
    { name: 'manifest.json', sizeBytes: manifest.length, sha256: sha(manifest) },
  ]);
  for (const file of attachmentFiles)
    expect(sha(await bytes(bundle.blob(file.name)))).toBe(file.sha256);
  // Unavailable and missing entries disclose nothing: no file, no digest.
  expect(bundle.attachments.filter((item) => item.file === undefined).map((i) => i.state)).toEqual([
    'missing',
    'unavailable',
    'unavailable',
    'unavailable',
    'unavailable',
  ]);
  // Runtime key insertion order must not change the wire order.
  const reordered = input();
  reordered.membershipHead = {
    statementHash: reordered.membershipHead.statementHash,
    revision: reordered.membershipHead.revision,
  };
  if (reordered.creationRecipient)
    reordered.creationRecipient = {
      agentId: reordered.creationRecipient.agentId,
      machineId: reordered.creationRecipient.machineId,
    };
  reordered.own = Object.fromEntries(Object.entries(reordered.own).reverse());
  const other = await prepareExport(reordered);
  for (const name of ['conversations.json', 'conversations.md', 'manifest.json'] as const)
    expect(await bytes(other.blob(name))).toEqual(await bytes(bundle.blob(name)));
});

it('adds the standalone copy of a page that opts in, byte for byte like native, and leaves page.html alone', async () => {
  const vector = fixture.standalone;
  expect(META_POLICY).toBe(vector.policy);
  expect(THEME_SWITCH).toBe(vector.themeSwitch);
  const bundle = await prepareExport({
    ...input(),
    source: vector.source,
    standalone: { runtime: vector.runtime },
  });
  const file = await bytes(bundle.blob('page.standalone.html'));
  const manifest = await bytes(bundle.blob('manifest.json'));
  expect(file).toEqual(utf8(vector.fileUtf8));
  expect(sha(file)).toBe(vector.fileSha256);
  expect(manifest).toEqual(utf8(vector.manifestUtf8));
  expect(sha(manifest)).toBe(vector.manifestSha256);
  // The admitted source is untouched, and the copy sits right after it.
  expect(await bytes(bundle.blob('page.html'))).toEqual(utf8(vector.source));
  expect(bundle.files.slice(0, 4).map(({ name }) => name)).toEqual([
    'page.html',
    'page.standalone.html',
    'conversations.json',
    'conversations.md',
  ]);
  expect(bundle.files[1]).toEqual({
    name: 'page.standalone.html',
    sizeBytes: file.length,
    sha256: sha(file),
    derivedFrom: 'page.html',
  });
  expect(bundle.standalone).toEqual({ included: true });
  expect(new TextDecoder().decode(file)).toContain(`<script>${vector.themeSwitch}</script>`);
  // Work follows the HTML, then the copy.
  const withWork = await prepareExport({
    ...input(),
    work: structuredClone(fixture.work),
    standalone: { runtime: vector.runtime },
  });
  expect(withWork.files.slice(0, 3).map(({ name }) => name)).toEqual([
    'page.html',
    'work.json',
    'page.standalone.html',
  ]);
});

it('exports a template page with its rule comments as written and no rule tag (#6333)', async () => {
  // Rule tags are the frame's, drawn for the owner only: the export carries the source's comments
  // and nothing the frame draws, in page.html and in the standalone copy.
  const source = `<!-- rule: one row per merged item -->\n${fixture.standalone.source}`;
  const bundle = await prepareExport({
    ...input(),
    source,
    standalone: { runtime: fixture.standalone.runtime },
  });
  expect(await bytes(bundle.blob('page.html'))).toEqual(utf8(source));
  const copy = new TextDecoder().decode(await bytes(bundle.blob('page.standalone.html')));
  expect(copy).toContain('<!-- rule: one row per merged item -->');
  expect(copy).not.toContain('data-colab-rule');
  expect(copy).not.toContain('rule 1 ·');
});

it('adds the standalone copy of a plain page, a design-system page and one that also asks for React, byte for byte like native', async () => {
  // Every page compiles Tailwind's utilities with no preflight unless it asks for React (#6077).
  expect(UTILITIES_ONLY).toBe(fixture.standalonePlain.utilitiesOnly);
  for (const vector of [
    fixture.standalonePlain,
    fixture.standaloneDesign,
    fixture.standaloneBoth,
  ]) {
    expect(usesDesign(vector.source)).toBe(vector !== fixture.standalonePlain);
    const design = 'design' in vector ? vector.design : undefined;
    const bundle = await prepareExport({
      ...input(),
      source: vector.source,
      standalone: {
        runtime: vector.runtime,
        ...(design ? { design } : {}),
      },
    });
    const file = await bytes(bundle.blob('page.standalone.html'));
    const manifest = await bytes(bundle.blob('manifest.json'));
    expect(file).toEqual(utf8(vector.fileUtf8));
    expect(sha(file)).toBe(vector.fileSha256);
    expect(manifest).toEqual(utf8(vector.manifestUtf8));
    expect(sha(manifest)).toBe(vector.manifestSha256);
    expect(await bytes(bundle.blob('page.html'))).toEqual(utf8(vector.source));
    expect(bundle.standalone).toEqual({ included: true });
  }
});

it('adds the standalone copy of a page that pins a design system, its blocks inert and escaped, byte for byte like native', async () => {
  const vector = fixture.standaloneDesignSystem;
  const bundle = await prepareExport({
    ...input(),
    source: vector.source,
    standalone: { design: vector.design, designSystem: vector.designSystem },
  });
  const file = await bytes(bundle.blob('page.standalone.html'));
  const manifest = await bytes(bundle.blob('manifest.json'));
  expect(file).toEqual(utf8(vector.fileUtf8));
  expect(sha(file)).toBe(vector.fileSha256);
  expect(manifest).toEqual(utf8(vector.manifestUtf8));
  expect(sha(manifest)).toBe(vector.manifestSha256);
  expect(bundle.standalone).toEqual({ included: true });
  // The copy's policy is today's, byte for byte: the binder needs no new source.
  expect(vector.fileUtf8).toContain(`content="${META_POLICY}"`);
  // A page that asks for the runtime as well gets no runtime script of its own: the binder runs it.
  const both = standaloneDocument(vector.source, {
    runtime: { script: 'window.own={};', style: '@theme inline{}' },
    design: vector.design,
    designSystem: vector.designSystem,
  });
  expect(both).toBe(vector.fileUtf8);
  // A chunk or binder that could leave its element, or a pin that could leave its attribute, is refused.
  for (const designSystem of [
    { ...vector.designSystem, binder: 'a</script>' },
    { ...vector.designSystem, chunks: [{ name: 'base', text: '<!-- a' }] },
    { ...vector.designSystem, chunks: [{ name: 'ba"se', text: 'a' }] },
    { ...vector.designSystem, pin: 'tmt-gui" onload="x' },
    { ...vector.designSystem, theme: 'a</style>' },
  ])
    expect(standaloneDocument(vector.source, { design: vector.design, designSystem })).toEqual({
      reason: 'runtime-unusable',
    });
});

it('ignores obsolete binary fields and emits only the pinned scripts', async () => {
  const base = fixture.standaloneDesignSystem;
  const designSystem = { ...base.designSystem, terminal: 'a</script>' };
  const bundle = await prepareExport({
    ...input(),
    source: base.source,
    standalone: { design: base.design, designSystem },
  });
  const file = await bytes(bundle.blob('page.standalone.html'));
  expect(file).toEqual(utf8(base.fileUtf8));
  expect(sha(file)).toBe(base.fileSha256);
});

it('decides the design system the way the shared marker vectors say', () => {
  const vectors = JSON.parse(
    readFileSync(
      new URL('../../../contracts/vectors/design-marker-v1.json', import.meta.url),
      'utf8',
    ),
  );
  expect(vectors.cases.length).toBeGreaterThanOrEqual(20);
  for (const row of vectors.cases) expect(usesDesign(row.source), row.name).toBe(row.usesDesign);
});

it('names why a design-system page got no copy and refuses a design text that could leave its element', async () => {
  const source = fixture.standaloneDesign.source;
  const unavailable = await prepareExport({
    ...input(),
    source,
    standalone: { reason: 'design-unavailable' },
  });
  expect(unavailable.standalone).toEqual({ included: false, reason: 'design-unavailable' });
  expect(() => unavailable.blob('page.standalone.html')).toThrow();
  for (const design of [
    { script: 'a</script><b>', style: '' },
    { script: '<!-- a', style: '' },
    { script: '', style: 'a</STYLE >' },
    { script: '', style: '<!-- a' },
  ]) {
    const refused = await prepareExport({ ...input(), source, standalone: { design } });
    expect(refused.standalone).toEqual({ included: false, reason: 'design-unusable' });
    expect(refused.files.some((file) => file.name === 'page.standalone.html')).toBe(false);
  }
  // The runtime's refusal keeps its own reason.
  const runtime = await prepareExport({
    ...input(),
    source,
    standalone: {
      runtime: { script: 'a</script>', style: '' },
      design: fixture.standaloneDesign.design,
    },
  });
  expect(runtime.standalone).toEqual({ included: false, reason: 'runtime-unusable' });
});

it('names why an opted-in page got no copy and never changes any other export', async () => {
  const plain = await prepareExport(input());
  expect(plain.standalone).toBeUndefined();
  expect(plain.files.some((file) => file.derivedFrom !== undefined)).toBe(false);
  const unavailable = await prepareExport({
    ...input(),
    standalone: { reason: 'runtime-unavailable' },
  });
  expect(unavailable.standalone).toEqual({ included: false, reason: 'runtime-unavailable' });
  expect(() => unavailable.blob('page.standalone.html')).toThrow();
  // Without a copy the export is byte for byte the plain one, manifest included.
  expect(await bytes(unavailable.blob('manifest.json'))).toEqual(
    await bytes(plain.blob('manifest.json')),
  );
  for (const runtime of [
    { script: 'a</script><b>', style: '' },
    { script: 'a</SCRIPT >', style: '' },
    { script: '<!-- a', style: '' },
    { script: '', style: 'a</style>' },
    { script: '', style: 'a</STYLE >' },
    { script: '', style: '<!-- a' },
  ]) {
    const refused = await prepareExport({ ...input(), standalone: { runtime } });
    expect(refused.standalone).toEqual({ included: false, reason: 'runtime-unusable' });
    expect(refused.files.map(({ name }) => name)).toEqual(plain.files.map(({ name }) => name));
  }
  // A shell has no HTML to derive from, whatever the caller passes.
  const shell = await prepareExport({
    ...input(),
    source: '',
    pageType: 'shell' as const,
    shell: { version: 1 as const, items: {}, order: [] },
    attachmentEntries: [],
    standalone: { runtime: { script: 'x', style: 'y' } },
  });
  expect(shell.standalone).toBeUndefined();
  expect(shell.files.map(({ name }) => name)).not.toContain('page.standalone.html');
});

it('exports only verified, in-scope conversations and keeps display text from forging structure', async () => {
  const conversations = JSON.parse(fixture.conversationsJson);
  // The foreign-page thread, the keyless writer and the forged ask are absent.
  const ids = conversations.threads.map((thread: { id: string }) => thread.id.slice(-2));
  expect(ids).toEqual(['02', '17', '18']);
  expect(
    conversations.asks.map((ask: { operationId: string }) => ask.operationId.slice(-2)),
  ).toEqual(['09', '19']);
  for (const raw of ['\u0000', '\u202e', '\r'])
    expect(fixture.conversationsMarkdown).not.toContain(raw);
  // Without a historical key a writer's records disappear; a wrong key drops its signed ask.
  const keyless = input();
  delete keyless.signingKeys['00000000-0000-4000-8000-000000000014'];
  const withoutW2 = JSON.parse(
    new TextDecoder().decode(
      await bytes((await prepareExport(keyless)).blob('conversations.json')),
    ),
  );
  expect(withoutW2.threads.map((thread: { id: string }) => thread.id.slice(-2))).toEqual(['02']);
  // Only Ben's two comments remain: the one written before sequences existed reads as 0.
  expect(
    withoutW2.threads[0].comments.map((comment: { id: string; sequence: string }) => [
      comment.id.slice(-2),
      comment.sequence,
    ]),
  ).toEqual([
    ['40', '0'],
    ['03', '2'],
  ]);
  expect(withoutW2.asks).toHaveLength(1);
  const swapped = input();
  const [first, second] = Object.keys(swapped.signingKeys);
  [swapped.signingKeys[first], swapped.signingKeys[second]] = [
    swapped.signingKeys[second],
    swapped.signingKeys[first],
  ];
  const wrongKeys = JSON.parse(
    new TextDecoder().decode(
      await bytes((await prepareExport(swapped)).blob('conversations.json')),
    ),
  );
  // Each ask verifies only under its own writer's key: swapped keys drop both real asks and
  // admit only the one that W1's key actually signed.
  expect(wrongKeys.asks.map((ask: { operationId: string }) => ask.operationId.slice(-2))).toEqual([
    '22',
  ]);
});

it('copies a committed view before hashing and exposes only immutable files', async () => {
  const value = input(),
    pending = prepareExport(value);
  if (value.creationRecipient)
    value.creationRecipient.agentId = '50000000-0000-1000-8000-000000000099';
  value.source = 'new live source';
  value.title = 'new title';
  value.epoch = '7';
  value.membershipHead.revision = '9';
  value.membershipHead.statementHash = 'f'.repeat(64);
  value.exportedAtMs++;
  for (const roots of Object.values(value.own)) roots.threads = {};
  Object.values(value.signingKeys).forEach((key) => key.fill(0));
  const bundle = await pending;
  expect(await bytes(bundle.blob('manifest.json'))).toEqual(utf8(fixture.manifestUtf8));
  expect(await bytes(bundle.blob('conversations.json'))).toEqual(utf8(fixture.conversationsJson));
  const copy = await bytes(bundle.blob('page.html'));
  copy.fill(0);
  expect(await bytes(bundle.blob('page.html'))).toEqual(utf8(fixture.input.source));
  expect(Object.isFrozen(bundle.files)).toBe(true);
  expect(bundle.files.every(Object.isFrozen)).toBe(true);
});

it('exports empty source/title without renderer HTML or unrelated fields', async () => {
  const value = input();
  delete value.creationRecipient;
  value.source = '';
  value.title = '';
  value.own = {};
  value.signingKeys = {};
  value.attachmentEntries = [];
  const bundle = await prepareExport(value);
  expect((await bytes(bundle.blob('page.html'))).length).toBe(0);
  const m = JSON.parse(await bundle.blob('manifest.json').text());
  expect(m.title).toBe('');
  expect(m.files.map((file: { name: string }) => file.name)).toEqual([
    'page.html',
    'conversations.json',
    'conversations.md',
  ]);
  expect(m.files[0]).toEqual({ name: 'page.html', sizeBytes: 0, sha256: sha(new Uint8Array()) });
  expect(Object.keys(m)).toEqual([
    'format',
    'version',
    'spaceId',
    'pageId',
    'title',
    'originalAuthor',
    'publisherAgent',
    'exportedAtMs',
    'membershipHead',
    'epoch',
    'plaintext',
    'discussions',
    'attachments',
    'files',
  ]);
  expect(m.attachments).toEqual([]);
  expect(m.plaintext).toBe(true);
  expect(m.discussions).toEqual({
    included: true,
    scope: 'current-epoch',
    format: 'tmt-colab-conversations',
    version: 1,
  });
});

it('rejects malformed scope/decimal/hash/Unicode/time and oversized source before downloads', async () => {
  for (const change of [
    { epoch: '01' },
    { pageId: '../page' },
    { spaceId: 'bad' },
    { exportedAtMs: -1 },
    { exportedAtMs: Number.MAX_SAFE_INTEGER + 1 },
    { source: '\ud800' },
    { source: 'x'.repeat(2 * 1024 * 1024 + 1) },
    { membershipHead: { revision: '0', statementHash: 'a'.repeat(64) } },
    { membershipHead: { revision: '1', statementHash: 'A'.repeat(64) } },
    { own: { writer: 'not roots' } as never },
  ])
    await expect(prepareExport({ ...input(), ...change })).rejects.toThrow();
});

function browser(throwClick = false) {
  const anchor = {
    href: '',
    download: '',
    hidden: false,
    click: vi.fn(() => {
      if (throwClick) throw new Error('refused');
    }),
    remove: vi.fn(),
  };
  vi.stubGlobal('document', { createElement: vi.fn(() => anchor), body: { append: vi.fn() } });
  const create = vi
    .spyOn(URL, 'createObjectURL')
    .mockReturnValueOnce('blob:first')
    .mockReturnValueOnce('blob:second');
  const revoke = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
  return { anchor, create, revoke };
}
it('requests literal filenames and revokes every parent URL after handoff or close', async () => {
  vi.useFakeTimers();
  const b = browser(),
    downloads = new Downloads(await prepareExport(input()));
  downloads.request('page.html');
  expect(b.anchor.download).toBe('page.html');
  expect(b.anchor.href).toBe('blob:first');
  expect(b.anchor.remove).toHaveBeenCalledOnce();
  expect(b.revoke).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(1000);
  expect(b.revoke).toHaveBeenCalledWith('blob:first');
  downloads.request('manifest.json');
  expect(b.anchor.download).toBe('manifest.json');
  downloads.close();
  downloads.close();
  expect(b.revoke).toHaveBeenCalledWith('blob:second');
  await vi.runAllTimersAsync();
  expect(b.revoke).toHaveBeenCalledTimes(2);
  expect(() => downloads.request('page.html')).toThrow();
});
it('failed download handoff revokes the URL and removes its anchor', async () => {
  const b = browser(true),
    downloads = new Downloads(await prepareExport(input()));
  expect(() => downloads.request('page.html')).toThrow('refused');
  expect(b.revoke).toHaveBeenCalledOnce();
  expect(b.anchor.remove).toHaveBeenCalledOnce();
  downloads.close();
  expect(b.revoke).toHaveBeenCalledOnce();
});

it('omits unknown creation and latest labels and freezes known labels before hashing', async () => {
  const legacy = input();
  delete legacy.originalAuthor;
  delete legacy.publisherAgent;
  const unknown = JSON.parse(
    new TextDecoder().decode(await bytes((await prepareExport(legacy)).blob('manifest.json'))),
  );
  expect(unknown).not.toHaveProperty('originalAuthor');
  expect(unknown).not.toHaveProperty('publisherAgent');
  const known = input();
  const pending = prepareExport(known);
  known.originalAuthor = 'later mutation';
  known.publisherAgent = 'later mutation';
  const frozen = JSON.parse(
    new TextDecoder().decode(await bytes((await pending).blob('manifest.json'))),
  );
  expect(frozen.originalAuthor).toBe(fixture.input.originalAuthor);
  expect(frozen.publisherAgent).toBe(fixture.input.publisherAgent);
});

it('refuses attachment entries whose bytes, state or reason disagree before any download', async () => {
  const [included, , missing, denied] = gathered();
  const bad: ExportAttachment[][] = [
    [{ ...included, bytes: included.bytes!.slice(1) }],
    [{ ...included, bytes: undefined }],
    [{ ...included, reason: 'denied' }],
    [{ ...missing, bytes: new Uint8Array(7) }],
    [{ ...missing, reason: 'denied' }],
    [{ ...denied, reason: undefined }],
    [included, included],
    [{ ...included, attachmentId: 'not-an-id' }],
  ];
  for (const attachmentEntries of bad)
    await expect(prepareExport({ ...input(), attachmentEntries })).rejects.toThrow();
});

it('copies attachment bytes before hashing and names an attachment download by its own filename', async () => {
  const value = input();
  const source = value.attachmentEntries.find((entry) => entry.bytes)!;
  const frozen = source.bytes!.slice();
  const pending = prepareExport(value);
  source.bytes!.fill(0);
  const bundle = await pending;
  const file = `attachments/${source.attachmentId}`;
  expect(await bytes(bundle.blob(file))).toEqual(frozen);
  expect(bundle.downloadName(file)).toBe(source.filename);
  expect(bundle.downloadName('page.html')).toBe('page.html');
  expect(() => bundle.blob('attachments/00000000-0000-4000-8000-000000000023')).toThrow();
});
