import { describe, expect, it, vi } from 'vite-plus/test';
import type { DesignSystemConfig } from '../../../../../design/systems/compiler.mjs';
import {
  bundleHash,
  checkPageElements,
  DesignDraftError,
  frameDesignSystem,
  noticeFrame,
} from '../src/design-system.js';
import { elements as colabElements } from '../../../contracts/vectors/page-elements-v1.json';
import type { Bundle } from '../../../../../design/systems/compiler.mjs';
import {
  SaveNotApplied,
  SaveOutcomeUnknown,
  SaveRefused,
  SUBPAGE_BATCH_BYTES,
  type SubpageBatchBody,
} from '../src/save.js';
import {
  builtInDesign,
  ensureBuiltInDiscussion,
  findBuiltInDiscussion,
} from '../src/design-built-in.js';
import {
  addDesignLibrary,
  declineLibraryProposal,
  decideProposals,
  adoptDesignSystem,
  createDesignSystem,
  DESIGN_PROJECT,
  listDesignSystems,
  nextVersion,
  compileDraft,
  CREATE_BATCH,
  CREATE_WRITES,
  draftSource,
  designSystemCreation,
  DRAFT_SETTLE_MS,
  pageDesignSystems,
  pinDesignTree,
  publishDesignSystem,
  publishNext,
  readBlock,
  withoutDesignSystems,
  writeBlock,
  writePin,
} from '../src/design-system-pages.js';
import type { PageBinding, PageTransport } from '../src/transport.js';
import type { PageListChange } from '../src/bootstrap.js';
import { PageListFeed } from '../src/page-list-feed.js';
import templateSections from '../../../../../design/systems/tmt-gui/generated/pages.json';

/** #5821 / epic #5866: design systems as ordinary pages, over an in-memory space whose pages
 * hold source, sub-pages and attachments the way the live bindings do. */
/** `summaries` lists each page with the owner's fresh summary: its sub-page count and its parent. */
function space({ summaries = false }: { summaries?: boolean } = {}) {
  const pages = new Map<
    string,
    {
      title: string;
      source: string;
      order: string[];
      projects: string[];
      attachments: { id: string; bytes: Uint8Array }[];
      archived?: boolean;
    }
  >();
  let next = 0;
  // Live views the way a binding publishes them: every edit reaches the page's subscribers.
  const subscribers = new Map<string, Set<(view: { source: string }) => void>>();
  const open = { count: 0, edits: 0, total: 0 };
  // The owner's live page list, read through the browser's own feed as the mounted transport
  // does: a write moves its page's revision and content revision; a membership change (another
  // page created, shared or archived) moves every page's revision and no content revision.
  const revisions = new Map<string, number>();
  let membershipHead = 0;
  let listToken = 0;
  const listWatchers = new Set<(latest: ReadonlyMap<string, string>) => void>();
  const listed = (): PageListChange => ({
    unchanged: false,
    listToken: listToken.toString(16).padStart(64, '0'),
    revisions: new Map(
      [...pages.keys()].map((id) => [id, `v1:${membershipHead}:${revisions.get(id) ?? 0}`]),
    ),
    contents: new Map([...pages.keys()].map((id) => [id, `${revisions.get(id) ?? 0}`])),
  });
  const heldReads = new Set<() => void>();
  const feed = new PageListFeed({
    list: async () => listed(),
    held: (after) =>
      new Promise<PageListChange>((resolve) => {
        if (after !== listed().listToken) return resolve(listed());
        heldReads.add(() => resolve(listed()));
      }),
  });
  const listMoved = () => {
    listToken++;
    const waiting = [...heldReads];
    heldReads.clear();
    for (const answer of waiting) answer();
  };
  const moved = (id: string) => {
    revisions.set(id, (revisions.get(id) ?? 0) + 1);
    listMoved();
  };
  /** A membership change elsewhere in the space: a share, an archive or a new page (#6179). */
  const membership = () => {
    membershipHead++;
    listMoved();
  };
  /** A write no browser binding sees, as `tmt colab page patch` makes on an unopened page. */
  const write = (id: string, source: string) => {
    pages.get(id)!.source = source;
    moved(id);
  };
  const make = (title: string, source = `<h1>${title}</h1>`) => {
    const id = `page-${++next}`;
    pages.set(id, { title, source, order: [], projects: [], attachments: [] });
    return id;
  };
  const binding = (id: string): PageBinding => {
    const page = () => pages.get(id)!;
    return {
      canMetadata: () => true,
      close: () => {
        open.count--;
      },
      subscribe: (publish: (view: { source: string }) => void) => {
        const set = subscribers.get(id) ?? new Set();
        subscribers.set(id, set);
        set.add(publish);
        return () => set.delete(publish);
      },
      // As the binding does, an edit onto a page that moved since `base` merges; here the
      // later write wins.
      edit: async (source: string, base: string) => {
        const merged = base !== page().source;
        page().source = source;
        open.edits++;
        for (const publish of subscribers.get(id) ?? []) publish({ source });
        moved(id);
        return { merged };
      },
      work: async (action: string, body: Record<string, unknown>) => {
        if (action === 'subpage.detach') {
          page().order = page().order.filter((child) => child !== body.pageId);
          return {};
        }
        if (action !== 'subpage.create') throw new Error(action);
        if (body.format !== 'html') throw new Error('Design pages must be created as HTML');
        const child = make(String(body.title));
        page().order.push(child);
        return { childPage: child };
      },
      subpageBatch: async (operationId: string, body: SubpageBatchBody) => {
        if (body.format !== 'html') throw new Error('Design pages must be created as HTML');
        const entries = body.titles.map((title, index) => {
          const source = body.sources?.[index];
          const childPage = make(title, source);
          page().order.push(childPage);
          return {
            operationId: crypto.randomUUID(),
            state: 'committed',
            childPage,
            ...(source !== undefined && { contentRevision: `${revisions.get(childPage) ?? 0}` }),
          };
        });
        return { operationId, state: 'committed', entries, nextIndex: entries.length };
      },
      subpageBatchStatus: async (operationId: string) => ({
        operationId,
        state: 'absent',
        entries: [],
        nextIndex: 0,
      }),
      files: {
        target: () => ({ kind: 'document', source: page().source }),
        add: async (
          stored: { original: { descriptor: { attachmentId: string } } }[],
          update?: { base: string; source: string },
        ) => {
          if (update) expect(page().source).toBe(update.base);
          for (const entry of stored)
            page().attachments.push({
              id: entry.original.descriptor.attachmentId,
              bytes: (entry as unknown as { bytes: Uint8Array }).bytes,
            });
          if (update) write(id, update.source);
        },
        attachments: {
          settle: async () => {},
          upload: async (input: { bytes: Uint8Array }) => ({
            original: { descriptor: { attachmentId: `att-${++next}` } },
            bytes: input.bytes,
          }),
          open: async (_reference: unknown, descriptor: { attachmentId: string }) =>
            page().attachments.find((entry) => entry.id === descriptor.attachmentId)!.bytes,
        },
      },
    } as unknown as PageBinding;
  };
  const summaryOf = (id: string) => {
    const live = pages.get(id)!.order.filter((child) => !pages.get(child)!.archived);
    const parent = [...pages].find(([, page]) => page.order.includes(id));
    return {
      comments: 0,
      waiting: false,
      needsYou: 0,
      ...(live.length && { work: { stage: 'in-progress', done: 0, total: live.length } }),
      ...(parent && { parent: { page: parent[0], index: parent[1].order.indexOf(id) } }),
    };
  };
  const transport = {
    watchPages: (changed: (latest: ReadonlyMap<string, string>) => void) => {
      listWatchers.add(changed);
      const stop = feed.watch(changed);
      return () => {
        listWatchers.delete(changed);
        stop();
      };
    },
    page: async (id: string) => {
      const page = pages.get(id);
      if (!page) throw new Error('Page unavailable');
      open.count++;
      open.total++;
      return {
        id,
        title: page.title,
        source: page.source,
        work: { version: 2, order: [...page.order] },
        binding: binding(id),
        attachments: page.attachments.map((entry) => ({
          attachmentId: entry.id,
          plaintextBytes: String(entry.bytes.length),
        })),
      };
    },
    spaceHome: async () => ({
      title: 'Space',
      projects: [...new Set([...pages.values()].flatMap((page) => page.projects))],
      pages: [...pages].map(([id, page]) => ({
        id,
        title: page.title,
        sharing: 'private',
        projects: [...page.projects],
        ...(page.archived && { archived: true }),
        ...(summaries && { summary: summaryOf(id) }),
      })),
    }),
    management: {
      // Archive as the page list runs it: read, sign, send, verify.
      read: async (pageId: string) => ({ pageId }),
      prepare: async (_view: unknown, selection: unknown) => selection,
      send: async () => ({}),
      verify: async (pending: { operation: string; value: { pageId: string } }) => {
        if (pending.operation === 'page.archive') pages.get(pending.value.pageId)!.archived = true;
      },
      setProjects: async (changes: { pageId: string; projects: string[] }[]) => {
        // As the real client refuses: one request lists its pages in ID order.
        const order = changes.map((change) => change.pageId);
        if (order.join() !== [...order].sort().join())
          throw new Error('Invalid colab-v1 value or proof');
        for (const change of changes) pages.get(change.pageId)!.projects = [...change.projects];
      },
    },
  } as unknown as PageTransport;
  return { pages, make, binding, transport, open, write, listWatchers, membership };
}

it('publishes the exact attached library and leaves the release immutable on later intake', async () => {
  const { pages, make, binding, transport, write } = space();
  const root = make('System');
  const child = make('Component');
  const config: DesignSystemConfig = {
    schema: 1,
    kind: 'design-system',
    name: 'System',
    prefix: 'library',
    runtime: '4',
    version: '1.0.0',
    tokens: { css: '' },
    components: [{ tag: 'widget', page: child }],
    releases: [],
  };
  write(root, writeBlock('', 'design-system', config));
  write(
    child,
    writeBlock('', 'component', {
      schema: 1,
      kind: 'component',
      tag: 'widget',
      props: {},
      slots: ['default'],
      css: '',
      source: 'export default () => () => null;',
    }),
  );
  const old = await publishDesignSystem(
    transport,
    root,
    binding(root),
    pages.get(root)!.source,
    '0.9.0',
    { pinTree: false },
  );
  const fetchOnce = vi.fn(async (pkg: string, exact: string | { readonly range: string }) => {
    const version = String(exact);
    return {
      package: pkg,
      version,
      source: version,
      sourceUrl: `https://esm.sh/${pkg}@${version}?bundle&external=react,react-dom&target=es2022`,
    };
  });
  const owner: PageTransport = { ...transport, intakeDesignLibrary: fetchOnce };
  const reject = () => {
    throw new Error('Unsupported bundle');
  };
  const lowered = (source: string) => `(function(){return {label:${JSON.stringify(source)}};})`;
  const library = { alias: 'first', package: 'clsx', version: '2.1.1' };
  await expect(
    addDesignLibrary(owner, root, library, { lower: reject, peers: () => [] }),
  ).rejects.toThrow('Unsupported bundle');
  expect(pages.get(root)!.attachments).toHaveLength(1);
  await addDesignLibrary(owner, root, library, { lower: lowered, peers: () => [] });
  const draft = readBlock<DesignSystemConfig>(pages.get(root)!.source, 'design-system')!;
  expect(draft.runtime).toBe('5');
  expect(draft.userLibraries).toHaveLength(1);
  expect(draft.userLibraries?.[0]?.sha256).toMatch(/^[a-f0-9]{64}$/);
  write(
    child,
    writeBlock('', 'component', {
      schema: 1,
      kind: 'component',
      tag: 'widget',
      props: {},
      slots: ['default'],
      libraries: ['first'],
      css: '',
      source: 'export default ({libs}) => () => libs.first.label;',
    }),
  );
  const release = await publishDesignSystem(
    owner,
    root,
    binding(root),
    pages.get(root)!.source,
    '1.0.0',
    { pinTree: false },
  );
  expect(release.bundle.userLibraries?.[0]?.script).toBe(lowered(library.version));
  expect(await bundleHash(release.bundle)).toBe(release.bundle.hash);
  await expect(
    addDesignLibrary(
      owner,
      root,
      { ...library, alias: 'duplicate' },
      { lower: lowered, peers: () => [] },
    ),
  ).rejects.toThrow('already stored');
  expect(fetchOnce).toHaveBeenCalledTimes(2);
  await addDesignLibrary(
    owner,
    root,
    { ...library, alias: 'second', version: '2.1.2' },
    { lower: lowered, peers: () => [] },
  );
  const locked = await pageDesignSystems(owner).release(root, {
    version: release.bundle.version,
    hash: release.bundle.hash,
  });
  expect(locked).toEqual(release.bundle);
  expect(
    await pageDesignSystems(owner).release(root, {
      version: old.bundle.version,
      hash: old.bundle.hash,
    }),
  ).toEqual(old.bundle);
  expect(old.bundle.runtime).toBe('4');
  expect(fetchOnce).toHaveBeenCalledTimes(3);
});

// #8033: one confirmation stores a package with the allowlisted peers it imports, each resolved
// once to an exact release, peers first; a release carries them; a stored peer at another
// version refuses the whole intake.
it('stores a library with its peers in one save and publishes them in order', async () => {
  const { pages, make, binding, transport, write } = space();
  const root = make('System');
  const child = make('Component');
  write(
    root,
    writeBlock('', 'design-system', {
      schema: 1,
      kind: 'design-system',
      name: 'System',
      prefix: 'library',
      runtime: '5',
      version: '1.0.0',
      tokens: { css: '' },
      components: [{ tag: 'widget', page: child }],
      releases: [],
    } satisfies DesignSystemConfig),
  );
  let emotion = '11.14.0';
  const download = vi.fn(async (pkg: string, wanted: string | { readonly range: string }) => {
    const version =
      typeof wanted === 'string' ? wanted : pkg === '@emotion/react' ? emotion : '11.14.1';
    return {
      package: pkg,
      version,
      source: pkg,
      sourceUrl: `https://esm.sh/${pkg}@${version}?bundle&external=react,react-dom&target=es2022`,
    };
  });
  const owner: PageTransport = { ...transport, intakeDesignLibrary: download };
  const imports: Record<string, { package: string; range: string }[]> = {
    '@mui/material': [
      { package: '@emotion/styled', range: '^11.3.0' },
      { package: '@emotion/react', range: '^11.5.0' },
    ],
    '@emotion/styled': [{ package: '@emotion/react', range: '^11.0.0-rc.0' }],
  };
  const intake = {
    lower: (source: string) => `(function(){return {name:${JSON.stringify(source)}};})`,
    peers: (source: string) => imports[source] ?? [],
  };
  await addDesignLibrary(
    owner,
    root,
    { alias: 'mui', package: '@mui/material', version: '7.3.4' },
    intake,
  );
  const stored = readBlock<DesignSystemConfig>(
    pages.get(root)!.source,
    'design-system',
  )!.userLibraries!;
  expect(stored.map(({ name, version, peers }) => ({ name, version, peers }))).toEqual([
    { name: 'emotion-react', version: '11.14.0', peers: undefined },
    { name: 'emotion-styled', version: '11.14.1', peers: { '@emotion/react': 'emotion-react' } },
    {
      name: 'mui',
      version: '7.3.4',
      peers: { '@emotion/styled': 'emotion-styled', '@emotion/react': 'emotion-react' },
    },
  ]);
  // Three attachments in the same save, one per library.
  expect(new Set(stored.map((item) => item.attachment)).size).toBe(3);
  write(
    child,
    writeBlock('', 'component', {
      schema: 1,
      kind: 'component',
      tag: 'widget',
      props: {},
      slots: ['default'],
      libraries: ['mui'],
      css: '',
      source: 'export default ({libs}) => () => libs.mui.name;',
    }),
  );
  const release = await publishDesignSystem(
    owner,
    root,
    binding(root),
    pages.get(root)!.source,
    '1.0.0',
    {
      pinTree: false,
    },
  );
  expect(release.bundle.userLibraries?.map((item) => item.name)).toEqual([
    'emotion-react',
    'emotion-styled',
    'mui',
  ]);
  // Another package needing @emotion/react, which now resolves to another release: refused, and
  // nothing new is stored.
  emotion = '11.15.0';
  imports['@acme/ui'] = [{ package: '@emotion/react', range: '^11.5.0' }];
  await expect(
    addDesignLibrary(owner, root, { alias: 'acme', package: '@acme/ui', version: '1.0.0' }, intake),
  ).rejects.toThrow('another version');
  expect(
    readBlock<DesignSystemConfig>(pages.get(root)!.source, 'design-system')!.userLibraries,
  ).toHaveLength(3);
});

// #8034: the owner adds or declines an agent's proposal; adding marks it in the same save as the
// library, declining fetches nothing, and a root keeps 32 decided entries.
it('adds or declines a proposal only through the owner, in the same save', async () => {
  const { pages, make, transport, write } = space();
  const root = make('System');
  const proposal = (id: string, pkg: string, state = 'pending' as const) => ({
    id,
    package: pkg,
    version: '1.0.0',
    proposer: 'gui-1',
    proposedAt: '2026-12-18T00:00:00Z',
    state,
  });
  write(
    root,
    writeBlock('', 'design-system', {
      schema: 1,
      kind: 'design-system',
      name: 'System',
      prefix: 'library',
      runtime: '5',
      version: '1.0.0',
      tokens: { css: '' },
      components: [],
      releases: [],
      libraryProposals: [proposal('p1', 'clsx'), proposal('p2', 'dayjs')],
    } satisfies DesignSystemConfig),
  );
  const download = vi.fn(async (pkg: string, version: string | { readonly range: string }) => ({
    package: pkg,
    version: String(version),
    source: pkg,
    sourceUrl: `https://esm.sh/${pkg}@${String(version)}?bundle&external=react,react-dom&target=es2022`,
  }));
  const owner: PageTransport = { ...transport, intakeDesignLibrary: download };
  const config = () => readBlock<DesignSystemConfig>(pages.get(root)!.source, 'design-system')!;
  await declineLibraryProposal(owner, root, 'p2');
  expect(download).not.toHaveBeenCalled();
  expect(config().libraryProposals!.map((item) => item.state)).toEqual(['pending', 'declined']);
  await expect(declineLibraryProposal(owner, root, 'p2')).rejects.toThrow('no longer pending');
  await addDesignLibrary(
    owner,
    root,
    { alias: 'clsx', package: 'clsx', version: '1.0.0' },
    { lower: () => '(function(){return {};})', peers: () => [] },
  );
  expect(config().libraryProposals!.map((item) => item.state)).toEqual(['added', 'declined']);
  expect(config().userLibraries!.map((item) => item.name)).toEqual(['clsx']);
  // A reader without the owner's binding cannot decline.
  pages.get(root)!.source = writeBlock(pages.get(root)!.source, 'design-system', {
    ...config(),
    libraryProposals: [...config().libraryProposals!, proposal('p3', 'zod')],
  });
  const reader: PageTransport = {
    ...owner,
    page: async (id: string) => {
      const page = await owner.page(id);
      return { ...page, binding: page.binding && { ...page.binding, canMetadata: () => false } };
    },
  };
  await expect(declineLibraryProposal(reader, root, 'p3')).rejects.toThrow('Only the owner');
  expect(config().libraryProposals!.at(-1)!.state).toBe('pending');
});

it('keeps pending proposals and the 32 newest decided ones', () => {
  const entries = Array.from({ length: 40 }, (_, index) => ({
    id: `p${index}`,
    package: `pkg-${index}`,
    version: '1.0.0',
    proposer: 'gui-1',
    proposedAt: '2026-12-18T00:00:00Z',
    state: (index < 35 ? 'declined' : 'pending') as 'declined' | 'pending',
  }));
  const next = decideProposals(entries, (item) => item.id === 'p35', 'added');
  expect(next.filter((item) => item.state === 'pending').map((item) => item.id)).toEqual([
    'p36',
    'p37',
    'p38',
    'p39',
  ]);
  const decided = next.filter((item) => item.state !== 'pending');
  expect(decided).toHaveLength(32);
  expect(decided[0]!.id).toBe('p4');
  expect(decided.at(-1)).toMatchObject({ id: 'p35', state: 'added' });
});

describe('data blocks', () => {
  it('reads, writes and replaces a block and a pin without breaking out of the element', () => {
    const value = { note: '</script><script>alert(1)</script>' };
    const source = writeBlock('<p>Docs</p>', 'component', value);
    expect(source).not.toContain('</script><script>');
    expect(readBlock(source, 'component')).toEqual(value);
    const again = writeBlock(source, 'component', { note: 'x' });
    expect(again.match(/data-tmt-ds="component"/g)).toHaveLength(1);
    expect(readBlock(again, 'component')).toEqual({ note: 'x' });
    expect(readBlock('<p>no block</p>', 'component')).toBeUndefined();
    const pinned = writePin(writePin('<p>x</p>', 'a@0.1.0#sha256-1'), 'a@0.1.1#sha256-2');
    expect(pinned.match(/name="tmt-ds"/g)).toHaveLength(1);
    expect(pinned).toContain('a@0.1.1#sha256-2');
  });

  it('counts the next patch version from the latest release', () => {
    const config = { version: '0.1.0', releases: [] } as unknown as DesignSystemConfig;
    expect(nextVersion(config)).toBe('0.1.0');
    expect(nextVersion({ ...config, releases: [{ version: '0.1.4' }] } as DesignSystemConfig)).toBe(
      '0.1.5',
    );
  });
});

describe('template, publish and the renderer source', () => {
  /** The space's page reads, with each edit taking a moment the way a page connection does. */
  const slowEdits = (transport: PageTransport, edited: (id: string) => void = () => {}) => {
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      const binding = snapshot.binding as { edit: (...args: unknown[]) => Promise<unknown> };
      const edit = binding.edit;
      binding.edit = async (...args) => {
        edited(id);
        await new Promise((resolve) => setTimeout(resolve, 1));
        return edit(...args);
      };
      return snapshot;
    };
  };

  it('makes the pages in template order with their content and writes only the section pages (#8182)', async () => {
    const { pages, make, transport, open } = space();
    make('Home');
    const edited: string[] = [];
    slowEdits(transport, (id) => edited.push(id));
    let writing = false;
    let publishing = false;
    let peak = 0;
    const publishOpened = new Set<string>();
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      if (writing) peak = Math.max(peak, open.count);
      if (publishing) publishOpened.add(id);
      return snapshot;
    };
    const progress: string[] = [];
    const created: number[] = [];
    const rootId = await designSystemCreation(transport, { name: 'Acme', prefix: 'acme' }).run(
      (state) => {
        writing = state.phase === 'pages';
        publishing = state.phase === 'publishing';
        if (state.phase === 'creating') created.push(state.done);
        progress.push(state.phase === 'pages' ? `${state.done}/${state.total}` : state.phase);
      },
    );
    expect(peak).toBe(CREATE_WRITES);
    const sections = templateSections as { title: string; pages: { title: string }[] }[];
    const total =
      sections.length + sections.reduce((sum, section) => sum + section.pages.length, 0);
    expect(progress[0]).toBe('creating');
    expect(created[0]).toBe(0);
    expect(created.at(-1)).toBe(total);
    // Every batch moves the count.
    const steps = [...new Set(created)];
    expect(steps.every((done, index) => !index || done - steps[index - 1]! <= CREATE_BATCH)).toBe(
      true,
    );
    expect(progress).toContain(`0/${sections.length}`);
    expect(progress.at(-2)).toBe(`${sections.length}/${sections.length}`);
    // The pages under a section were made with their content: only the section pages and the root
    // are written afterwards.
    expect(new Set(edited)).toEqual(new Set([rootId, ...pages.get(rootId)!.order]));
    expect(progress.at(-1)).toBe('publishing');
    // The first version compiles from what was just written: publishing opens only the root, and
    // its bundle is the one the pages compile to.
    expect([...publishOpened]).toEqual([rootId]);
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    expect((await compileDraft(transport, rootId, '0.1.0')).hash).toBe(config.releases[0]!.bundle);
    const titles = (ids: string[]) => ids.map((id) => pages.get(id)!.title);
    const root = pages.get(rootId)!;
    expect(titles(root.order)).toEqual(sections.map((section) => section.title));
    root.order.forEach((sectionId, index) => {
      expect(titles(pages.get(sectionId)!.order)).toEqual(
        sections[index]!.pages.map((doc) => doc.title),
      );
      // Each section lists its pages in that order.
      const links = [...pages.get(sectionId)!.source.matchAll(/href="\/p\/([^"]+)"/g)];
      expect(links.map((link) => link[1])).toEqual(pages.get(sectionId)!.order);
      // Every page is written following the draft, so publishing re-walks no page.
      for (const id of [sectionId, ...pages.get(sectionId)!.order])
        expect(pages.get(id)!.source).toContain(`<meta name="tmt-ds" content="${rootId}">`);
    });
  });

  it.each(['committed', 'absent'] as const)(
    'splits a large parent and resumes its uncertain chunk when status is %s',
    async (status) => {
      const { pages, make, transport } = space();
      make('Home');
      const calls: { id: string; titles: readonly string[]; bytes: number }[] = [];
      const outcomes = new Map<
        string,
        Awaited<ReturnType<NonNullable<PageBinding['subpageBatch']>>>
      >();
      const statuses: string[] = [];
      let dropped = false;
      const page = transport.page.bind(transport);
      (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
        const snapshot = await page(id, signal);
        const binding = snapshot.binding;
        if (pages.get(id)?.title === 'Components' && binding?.subpageBatch) {
          const original = binding.subpageBatch.bind(binding);
          binding.subpageBatch = async (operationId, body) => {
            const bytes = new TextEncoder().encode(JSON.stringify(body)).length;
            calls.push({ id: operationId, titles: [...body.titles], bytes });
            const retained = outcomes.get(operationId);
            if (retained) return retained;
            const result = await original(operationId, body);
            outcomes.set(operationId, result);
            if (calls.length === 2 && !dropped) {
              dropped = true;
              throw new SaveOutcomeUnknown(operationId);
            }
            return result;
          };
          binding.subpageBatchStatus = async (operationId) => {
            statuses.push(operationId);
            return status === 'committed'
              ? outcomes.get(operationId)!
              : { operationId, state: 'absent', entries: [], nextIndex: 0 };
          };
        }
        return snapshot;
      };
      const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
      const componentTitles = (templateSections as { title: string; pages: { title: string }[] }[])
        .find((section) => section.title === 'Components')!
        .pages.map((entry) => entry.title);
      await expect(creation.run()).rejects.toBeInstanceOf(SaveOutcomeUnknown);
      expect(calls).toHaveLength(2);
      const count = pages.size;
      await creation.run();
      const uniqueCalls = calls.filter(
        (call, index) => calls.findIndex((item) => item.id === call.id) === index,
      );
      // Each batch holds what the serve admits, and is full: the next page did not fit it.
      for (const call of uniqueCalls) {
        expect(call.bytes).toBeLessThanOrEqual(SUBPAGE_BATCH_BYTES);
        expect(call.titles.length).toBeLessThanOrEqual(CREATE_BATCH);
      }
      expect(Math.min(...uniqueCalls.slice(0, -1).map((call) => call.bytes))).toBeGreaterThan(
        SUBPAGE_BATCH_BYTES * 0.75,
      );
      expect(uniqueCalls.flatMap((call) => call.titles)).toEqual(componentTitles);
      expect(statuses).toContain(calls[1]!.id);
      expect(calls.filter((call) => call.id === calls[1]!.id)).toHaveLength(
        status === 'absent' ? 2 : 1,
      );
      const components = [...pages.values()].find((value) => value.title === 'Components')!;
      expect(components.order.map((id) => pages.get(id)!.title)).toEqual(componentTitles);
      expect(pages.size).toBeGreaterThan(count);
    },
  );

  it('resumes a refused batch with its retained ID and a partially made child', async () => {
    const { pages, make, transport } = space();
    make('Home');
    const sent: string[] = [];
    let partial:
      | {
          parent: string;
          child: string;
          first: Awaited<ReturnType<NonNullable<PageBinding['subpageBatch']>>>;
        }
      | undefined;
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      const binding = snapshot.binding;
      if (binding?.subpageBatch) {
        const original = binding.subpageBatch.bind(binding);
        binding.subpageBatch = async (operationId, body) => {
          if (!body.titles.includes('Foundations')) return original(operationId, body);
          sent.push(operationId);
          if (!partial) {
            const first = await original(operationId, { ...body, titles: body.titles.slice(0, 1) });
            const child = make(body.titles[1]!);
            partial = { parent: id, child, first };
            return { ...first, state: 'rejected', code: 'COLAB_STALE_BASE', childPage: child };
          }
          expect(id).toBe(partial.parent);
          pages.get(id)!.order.push(partial.child);
          const rest = await original(operationId, { ...body, titles: body.titles.slice(2) });
          const entries = [
            ...partial.first.entries,
            {
              operationId: crypto.randomUUID(),
              state: 'committed' as const,
              childPage: partial.child,
            },
            ...rest.entries,
          ];
          return { operationId, state: 'committed', entries, nextIndex: entries.length };
        };
      }
      return snapshot;
    };
    const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
    await expect(creation.run()).rejects.toBeInstanceOf(SaveRefused);
    const madeBeforeRetry = pages.size;
    expect(partial).toBeDefined();
    expect(pages.get(partial!.parent)!.order).not.toContain(partial!.child);
    await creation.run();
    expect(sent).toHaveLength(2);
    expect(sent[1]).toBe(sent[0]);
    expect(pages.get(partial!.parent)!.order.filter((id) => id === partial!.child)).toHaveLength(1);
    expect(pages.size).toBeGreaterThan(madeBeforeRetry);
  });

  it('stops writing after a failed page, names it, and a retry makes no page twice (#6162)', async () => {
    const clean = space();
    clean.make('Home');
    await createDesignSystem(clean.transport, { name: 'Acme', prefix: 'acme' });
    const { pages, make, transport } = space();
    make('Home');
    let writes = 0;
    let failed: string | undefined;
    let startedAfter = 0;
    slowEdits(transport, (id) => {
      if (failed) startedAfter++;
      if (++writes === 2 && !failed) {
        failed = pages.get(id)!.title;
        throw new Error('Socket closed');
      }
    });
    const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
    const refused = await creation.run().catch((error: Error) => error);
    expect(failed).toBeDefined();
    expect((refused as Error).message).toBe(`The ${failed} page was not written: Socket closed`);
    // Only the writes already in flight finish; no new one starts.
    expect(startedAfter).toBeLessThan(CREATE_WRITES);
    const rootId = await creation.run();
    expect(pages.size).toBe(clean.pages.size);
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    expect(config.releases).toHaveLength(1);
    const failedPage = [...pages.values()].find((page) => page.title === failed)!;
    expect(failedPage.source).not.toBe(`<h1>${failed}</h1>`);
  });

  it.each(['root', 'root-detach', 'child'])(
    'resumes an unknown %s operation by its retained identity',
    async (stage) => {
      const { pages, make, transport } = space();
      make('Home');
      const sameName = make('Acme');
      const outcomes = new Map<string, { childPage?: string }>();
      const batchOutcomes = new Map<
        string,
        Awaited<ReturnType<NonNullable<PageBinding['subpageBatch']>>>
      >();
      let failed = false;
      let pending = true;
      const page = transport.page.bind(transport);
      (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
        const snapshot = await page(id, signal);
        const binding = snapshot.binding;
        if (binding?.work) {
          const original = binding.work.bind(binding);
          binding.work = async (action, body, operationId) => {
            const result = await original(action, body, operationId);
            if (operationId) {
              outcomes.set(operationId, result);
              if (
                !failed &&
                ((stage === 'root' && action === 'subpage.create' && body.title === 'Acme') ||
                  (stage === 'root-detach' && action === 'subpage.detach'))
              ) {
                failed = true;
                throw new SaveOutcomeUnknown(operationId);
              }
            }
            return result;
          };
          binding.workStatus = async (operationId) => {
            if (pending) {
              pending = false;
              throw new SaveOutcomeUnknown(operationId);
            }
            return outcomes.get(operationId)!;
          };
        }
        if (stage === 'child' && binding?.subpageBatch) {
          const original = binding.subpageBatch.bind(binding);
          binding.subpageBatch = async (operationId, body) => {
            const result = await original(operationId, body);
            batchOutcomes.set(operationId, result);
            if (!failed && body.titles.includes('Foundations')) {
              failed = true;
              throw new SaveOutcomeUnknown(operationId);
            }
            return result;
          };
          binding.subpageBatchStatus = async (operationId) => {
            if (pending) {
              pending = false;
              return { operationId, state: 'running', entries: [], nextIndex: 0 };
            }
            return batchOutcomes.get(operationId)!;
          };
        }
        return snapshot;
      };
      const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
      await expect(creation.run()).rejects.toBeInstanceOf(SaveOutcomeUnknown);
      const count = pages.size;
      await expect(creation.run()).rejects.toBeInstanceOf(SaveOutcomeUnknown);
      expect(pages.size).toBe(count);
      const root = await creation.run();
      expect(root).not.toBe(sameName);
      expect([...pages.values()].filter((value) => value.title === 'Acme')).toHaveLength(2);
      expect([...pages.values()].filter((value) => value.title === 'Foundations')).toHaveLength(1);
    },
  );

  it('resumes a partially made root with the same operation id', async () => {
    const { pages, make, transport } = space();
    make('Home');
    const outcomes = new Map<string, { childPage?: string }>();
    const sent: string[] = [];
    let first = true;
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      const binding = snapshot.binding;
      if (binding?.work) {
        const original = binding.work.bind(binding);
        binding.work = async (action, body, operationId) => {
          if (action === 'subpage.create' && body.title === 'Acme' && operationId) {
            sent.push(operationId);
            const existing = outcomes.get(operationId);
            if (existing) return existing;
            const result = await original(action, body, operationId);
            outcomes.set(operationId, result);
            if (first) {
              first = false;
              throw new SaveOutcomeUnknown(operationId);
            }
            return result;
          }
          return original(action, body, operationId);
        };
        binding.workStatus = async (operationId) => {
          throw new SaveNotApplied(operationId, outcomes.get(operationId)?.childPage);
        };
      }
      return snapshot;
    };
    const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
    await expect(creation.run()).rejects.toBeInstanceOf(SaveOutcomeUnknown);
    const root = await creation.run();
    expect(sent).toHaveLength(2);
    expect(sent[0]).toBe(sent[1]);
    expect([...pages.values()].filter((value) => value.title === 'Acme')).toHaveLength(1);
    expect(pages.has(root)).toBe(true);
  });

  it('attaches a page made before a refused create when the user retries', async () => {
    const { pages, make, transport } = space();
    const home = make('Home');
    let refused = false;
    let attaches = 0;
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      const binding = snapshot.binding;
      if (binding?.work) {
        const original = binding.work.bind(binding);
        binding.work = async (action, body, operationId) => {
          if (action === 'subpage.attach') {
            attaches++;
            pages.get(id)!.order.push(String(body.pageId));
            return {};
          }
          const result = await original(action, body, operationId);
          if (!refused && id === home && action === 'subpage.create') {
            refused = true;
            pages.get(id)!.order = pages
              .get(id)!
              .order.filter((child) => child !== result.childPage);
            throw new SaveRefused('COLAB_STALE_BASE', 'Changed', undefined, result.childPage);
          }
          return result;
        };
      }
      return snapshot;
    };
    const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
    await expect(creation.run()).rejects.toBeInstanceOf(SaveRefused);
    expect(attaches).toBe(0);
    const root = await creation.run();
    expect(attaches).toBe(1);
    expect([...pages.values()].filter((value) => value.title === 'Acme')).toHaveLength(1);
    expect(pages.has(root)).toBe(true);
  });

  it('uses a fresh operation after a settled refusal that made no page', async () => {
    const { make, transport } = space();
    make('Home');
    const sent: string[] = [];
    const page = transport.page.bind(transport);
    (transport as { page: PageTransport['page'] }).page = async (id, signal) => {
      const snapshot = await page(id, signal);
      const binding = snapshot.binding;
      if (binding?.work) {
        const original = binding.work.bind(binding);
        binding.work = async (action, body, operationId) => {
          if (action === 'subpage.create' && body.title === 'Acme' && operationId) {
            sent.push(operationId);
            if (sent.length === 1) throw new SaveRefused('COLAB_CAPACITY', 'Try again.');
          }
          return original(action, body, operationId);
        };
      }
      return snapshot;
    };
    const creation = designSystemCreation(transport, { name: 'Acme', prefix: 'acme' });
    await expect(creation.run()).rejects.toBeInstanceOf(SaveRefused);
    await creation.run();
    expect(sent).toHaveLength(2);
    expect(sent[0]).not.toBe(sent[1]);
  });

  it('on an older serve makes a top-level system under a borrowed page, publishes, pins every page and serves the bundle', async () => {
    const { pages, make, transport } = space();
    const home = make('Home');
    pages.get(home)!.projects = ['Notes'];
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    // The borrowed parent keeps no row: the system is its own tree.
    expect(pages.get(home)!.order).toEqual([]);
    expect(pages.get(home)!.projects).toEqual(['Notes']);
    const root = pages.get(rootId)!;
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system')!;
    expect(config).toMatchObject({ name: 'Acme', prefix: 'acme', id: rootId, version: '0.1.0' });
    expect(config.releases).toHaveLength(1);
    const [release] = config.releases;
    // The tree follows the draft (#5967): every page names the system without a lock.
    const pin = rootId;
    expect(root.source).toContain(`<meta name="tmt-ds" content="${pin}">`);
    const buttonId = config.components.find((entry) => entry.tag === 'button')!.page!;
    const button = pages.get(buttonId)!;
    expect(button.source).toContain(`content="${pin}">`);
    expect(button.source).toContain('<acme-button variant="outline">');
    expect(readBlock(button.source, 'component')).toMatchObject({ tag: 'button' });
    for (const id of [rootId, buttonId]) expect(pages.get(id)!.projects).toEqual([DESIGN_PROJECT]);
    // The renderer reads the release attachment and the bundle verifies against its pin.
    const bundle = await pageDesignSystems(transport).release(rootId, {
      version: '0.1.0',
      hash: release!.bundle,
    });
    expect(bundle!.components.map((component) => component.tag).sort()).toEqual([
      'acme-action',
      'acme-alert',
      'acme-badge',
      'acme-block',
      'acme-block-document',
      'acme-block-mention',
      'acme-block-menu',
      'acme-block-toast',
      'acme-brand-mark',
      'acme-browser-avatar',
      'acme-browser-checkbox',
      'acme-browser-chips',
      'acme-browser-command',
      'acme-browser-tabs',
      'acme-busy-mark',
      'acme-button',
      'acme-callout',
      'acme-card',
      'acme-card-block',
      'acme-card-meter',
      'acme-chart',
      'acme-chart-block',
      'acme-checkbox',
      'acme-chips',
      'acme-choice',
      'acme-code-block',
      'acme-command',
      'acme-count-chip',
      'acme-data-table',
      'acme-dialog',
      'acme-dialog-drawer-panel',
      'acme-disclosure',
      'acme-divider-block',
      'acme-dropdown-menu',
      'acme-ds-scope',
      'acme-editorial',
      'acme-empty',
      'acme-field',
      'acme-floating',
      'acme-foundation',
      'acme-header',
      'acme-heading-block',
      'acme-icon-action',
      'acme-image-block',
      'acme-input',
      'acme-list',
      'acme-list-item',
      'acme-menu',
      'acme-message-row',
      'acme-mockup-block',
      'acme-notice',
      'acme-notifications',
      'acme-overview',
      'acme-page-list',
      'acme-page-row',
      'acme-page-view',
      'acme-pager',
      'acme-pattern',
      'acme-popover',
      'acme-question-block',
      'acme-quote-block',
      'acme-rich-input',
      'acme-section',
      'acme-select',
      'acme-separator',
      'acme-sheet',
      'acme-shell',
      'acme-skeleton',
      'acme-status-line',
      'acme-status-tile',
      'acme-surface',
      'acme-switch',
      'acme-table',
      'acme-table-block',
      'acme-tabs',
      'acme-text-block',
      'acme-textarea',
      'acme-todo',
      'acme-toggle',
      'acme-tooltip',
      'acme-visually-hidden',
      'acme-work-band',
      'acme-work-bundle',
      'acme-work-done-chart',
      'acme-work-field-chips',
      'acme-work-next-line',
      'acme-work-overview',
      'acme-work-ratio',
      'acme-work-row',
    ]);
    expect(await bundleHash(bundle!)).toBe(release!.bundle);
    // Publish from the Design header adds a version and moves the pins.
    const second = await publishNext(transport, rootId);
    expect(second.version).toBe('0.1.1');
    expect(readBlock<DesignSystemConfig>(root.source, 'design-system')!.releases).toHaveLength(2);
    // A release locks nothing in the tree: the component page still follows the draft.
    expect(button.source).toContain(`content="${rootId}">`);
    expect(second.pin).toBe(`${rootId}@0.1.1#${second.bundle.hash}`);
  });

  it('a release records what it compiled from, so an unchanged draft offers no publish (#6450)', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = () => readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const contents = new Map(config().components.map((entry) => [entry.page!, 'r1']));
    await publishNext(transport, rootId, contents);
    const latest = config().releases.at(-1)!;
    // Right after a publish, the draft is what the release compiled from.
    expect(latest.source).toBe(await draftSource(config(), contents));
    // A component edit, or a config edit, makes it differ.
    const button = config().components.find((entry) => entry.tag === 'button')!.page!;
    const incomplete = new Map(contents);
    incomplete.delete(button);
    expect(await draftSource(config(), incomplete)).toBeUndefined();
    await publishNext(transport, rootId, incomplete);
    expect(config().releases.at(-1)?.source).toBeUndefined();
    expect(await draftSource(config(), new Map([...contents, [button, 'r2']]))).not.toBe(
      latest.source,
    );
    expect(await draftSource({ ...config(), prefix: 'other' }, contents)).not.toBe(latest.source);
  });

  it('waits for verified attachment readiness before publishing the release', async () => {
    const { pages, make, binding, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const root = pages.get(rootId)!;
    const rootBinding = binding(rootId);
    const files = rootBinding.files!;
    let release!: () => void;
    const ready = new Promise<void>((resolve) => {
      release = resolve;
    });
    const settle = vi.fn(() => ready);
    const upload = vi.fn(files.attachments.upload.bind(files.attachments));
    files.attachments.settle = settle;
    files.attachments.upload = upload;
    const publishing = publishDesignSystem(transport, rootId, rootBinding, root.source, '0.1.1', {
      pinTree: false,
    });
    try {
      await vi.waitFor(() => expect(settle).toHaveBeenCalledOnce());
      expect(upload).not.toHaveBeenCalled();
    } finally {
      release();
    }
    await publishing;
    expect(upload).toHaveBeenCalledOnce();

    const refusedBinding = binding(rootId);
    const refusedFiles = refusedBinding.files!;
    const refusedUpload = vi.fn(refusedFiles.attachments.upload.bind(refusedFiles.attachments));
    refusedFiles.attachments.settle = vi.fn().mockRejectedValue(new Error('Verification failed'));
    refusedFiles.attachments.upload = refusedUpload;
    await expect(
      publishDesignSystem(transport, rootId, refusedBinding, root.source, '0.1.2', {
        pinTree: false,
      }),
    ).rejects.toThrow('Verification failed');
    expect(refusedUpload).not.toHaveBeenCalled();
  });

  // #5966: `tmt colab design show` recomputes a release's hash in Rust. The fixture it checks is
  // the bytes this publish path uploads (one component, so it stays small); regenerate it with
  // TMT_UPDATE_FIXTURES=1 when the publish output changes on purpose.
  it('uploads the release bytes the Rust design show fixture holds', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const root = pages.get(rootId)!;
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system')!;
    root.source = writeBlock(root.source, 'design-system', {
      ...config,
      components: config.components.filter((entry) => entry.tag === 'button'),
      tokens: { ...config.tokens, css: ':root {\n--acme-ref-ink-950: #0a0a0a;\n}' },
      principles: ['Say what changed.'],
    });
    const { bundle } = await publishNext(transport, rootId);
    const uploaded = new TextDecoder().decode(pages.get(rootId)!.attachments.at(-1)!.bytes);
    expect(JSON.parse(uploaded)).toEqual(bundle);
    expect(await bundleHash(bundle)).toBe(bundle.hash);
    const fixture = new URL(
      '../../../contracts/vectors/design-release-bundle-v1.json',
      import.meta.url,
    );
    const { readFileSync, writeFileSync } = await import('node:fs');
    if (process.env.TMT_UPDATE_FIXTURES === '1') writeFileSync(fixture, uploaded);
    expect(readFileSync(fixture, 'utf8')).toBe(uploaded);
  });

  it('publishes each component with the examples its page shows', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = pages.get(config.components.find((entry) => entry.tag === 'button')!.page!)!;
    // The example root carries its anchor as its id (point-and-fix links open the page there).
    expect(button.source).toContain('<div id="button:primary" data-ds-example="button:primary">');
    const { bundle } = await publishNext(transport, rootId);
    const examples = bundle.components.map((component) => component.examples ?? []);
    expect(examples.every((list) => list.length > 0)).toBe(true);
    expect(examples.flat().length).toBeGreaterThan(30);
  });

  it('reports the tree pages a publish could not move to the draft, and retries them', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const stuck = config.components[0]!.page!;
    // A page locked to a release (made before the tree followed the draft).
    pages.get(stuck)!.source = writePin(
      pages.get(stuck)!.source,
      `${rootId}@0.1.0#${config.releases[0]!.bundle}`,
    );
    let refuse = true;
    const flaky = {
      ...transport,
      page: async (id: string) => {
        const page = await transport.page(id);
        if (id !== stuck || !refuse) return page;
        const binding = page.binding!;
        return {
          ...page,
          binding: {
            ...binding,
            edit: async () => {
              throw new Error('stale base');
            },
          },
        };
      },
    } as PageTransport;
    const result = await publishNext(flaky, rootId);
    expect(result.unpinned).toEqual([pages.get(stuck)!.title]);
    const follows = `<meta name="tmt-ds" content="${rootId}">`;
    expect(pages.get(stuck)!.source).not.toContain(follows);
    refuse = false;
    expect(await pinDesignTree(flaky, rootId)).toEqual([]);
    expect(pages.get(stuck)!.source).toContain(follows);
  });

  it('lists by opening one page at a time, each tree page once, and reports an unreadable root', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const acme = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const beta = await createDesignSystem(transport, { name: 'Beta', prefix: 'beta' });
    const opens = new Map<string, number>();
    let open = 0;
    let most = 0;
    const counted = {
      ...transport,
      page: async (id: string) => {
        opens.set(id, (opens.get(id) ?? 0) + 1);
        most = Math.max(most, ++open);
        try {
          if (id === beta) throw new Error('Page unavailable');
          return await transport.page(id);
        } finally {
          open--;
        }
      },
    } as PageTransport;
    const listed = await listDesignSystems(counted);
    expect(listed.systems.map((system) => system.id)).toEqual([acme]);
    expect(listed.unreadable).toEqual(['Beta']);
    expect(most).toBe(1);
    // Every Acme page once: as a tree page, never again as a candidate root.
    const acmeTree = [...pages.keys()].filter((id) => opens.has(id) && id !== beta);
    expect(acmeTree.length).toBeGreaterThan(20);
    for (const id of acmeTree) expect(opens.get(id), id).toBe(1);
  });

  it('lists a tree from the owner list, opening only the root and pages the list cannot place', async () => {
    const walked = space();
    walked.make('Notes');
    await createDesignSystem(walked.transport, { name: 'Acme', prefix: 'acme' });
    const listed = space({ summaries: true });
    listed.make('Notes');
    const rootId = await createDesignSystem(listed.transport, { name: 'Acme', prefix: 'acme' });
    const beta = await createDesignSystem(listed.transport, { name: 'Beta', prefix: 'beta' });
    const opened: string[] = [];
    // The owner orders its list its own way: here every sub-page comes before its root, and still
    // only the roots are opened.
    const counted = {
      ...listed.transport,
      spaceHome: async () => {
        const value = await listed.transport.spaceHome();
        return { ...value, pages: [...value.pages].reverse() };
      },
      page: (id: string) => (opened.push(id), listed.transport.page(id)),
    } as PageTransport;
    const system = (await listDesignSystems(counted)).systems.find((entry) => entry.id === rootId);
    expect(opened).toEqual([beta, rootId]);
    // The same tree as opening every page: titles, order, kinds and component tags.
    expect(system!.tree).toEqual((await listDesignSystems(walked.transport)).systems[0]!.tree);
    // A sub-page whose summary is not derived yet is opened, and only it.
    const components = system!.tree.children[1]!;
    const button = components.children.find((node) => node.tag === 'button')!;
    const home = counted.spaceHome;
    opened.length = 0;
    const partial = {
      ...counted,
      spaceHome: async () => {
        const value = await home();
        return {
          ...value,
          pages: value.pages.map((page) =>
            page.id === button.id ? { ...page, summary: undefined } : page,
          ),
        };
      },
    } as PageTransport;
    const again = (await listDesignSystems(partial)).systems.find((entry) => entry.id === rootId);
    expect(opened).toEqual([beta, rootId, components.id, button.id]);
    expect(again!.tree).toEqual(system!.tree);
  });

  it('lists systems with their tree for Design and hides them from the Colab list', async () => {
    const { make, transport } = space();
    const note = make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    // A second system starts from the first, never from an ordinary page.
    await createDesignSystem(transport, { name: 'Beta', prefix: 'beta' });
    const { systems, unreadable } = await listDesignSystems(transport);
    expect(unreadable).toEqual([]);
    expect(systems.map((system) => [system.name, system.version, system.next])).toEqual([
      ['Acme', '0.1.0', '0.1.1'],
      ['Beta', '0.1.0', '0.1.1'],
    ]);
    expect(systems[0]!.tree).toMatchObject({
      id: rootId,
      title: 'Acme',
      kind: 'design-system',
      // The tmt GUI docs by section; the components the template carries are live component pages.
      children: [
        { title: 'Foundations', kind: 'page' },
        { title: 'Components', kind: 'page' },
        { title: 'Browser components', kind: 'page' },
        { title: 'Patterns', kind: 'page' },
      ],
    });
    const [foundations, components, browser, patterns] = systems[0]!.tree.children;
    expect(foundations!.children.map((page) => page.title)).toContain('Colour');
    // Every page shows its title; a component page also names its tag.
    expect(components!.children.find((page) => page.title === 'Button')).toMatchObject({
      title: 'Button',
      tag: 'button',
    });
    expect(components!.children.length).toBeGreaterThan(20);
    expect(browser!.children.find((page) => page.tag === 'browser-avatar')).toMatchObject({
      title: 'Avatar',
      kind: 'component',
    });
    expect(patterns!.children.length).toBeGreaterThan(10);
    const listed = withoutDesignSystems(await transport.spaceHome());
    expect(listed.pages.map((page) => page.id)).toEqual([note]);
    expect(listed.projects).toEqual([]);
  });

  it('adopts an older system only when asked', async () => {
    const { pages, make, binding, transport } = space();
    const holder = make('Holder');
    const created = await binding(holder).work!('subpage.create', { title: 'Old', format: 'html' });
    const old = created.childPage!;
    pages.get(old)!.source = writeBlock('<p>docs</p>', 'design-system', {
      name: 'Old',
      prefix: 'old',
      version: '0.1.0',
      components: [],
      releases: [],
    });
    expect(await listDesignSystems(transport)).toEqual({ systems: [], unreadable: [] });
    await adoptDesignSystem(transport, old);
    expect((await listDesignSystems(transport)).systems.map((system) => system.id)).toEqual([old]);
    await expect(adoptDesignSystem(transport, holder)).rejects.toThrow('not a design system');
  });

  it('refuses to publish when a component page lost its block', async () => {
    const { pages, make, binding, transport } = space();
    make('Home');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const root = pages.get(rootId)!;
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system')!;
    pages.get(config.components[0]!.page!)!.source = '<p>edited away</p>';
    await expect(
      publishDesignSystem(transport, rootId, binding(rootId), root.source, '0.1.1'),
    ).rejects.toThrow('has no component block');
  });
});

describe('live draft (#5967)', () => {
  // An edit of a component's CSS, the way a Design author changes a component page.
  const recolor = (source: string) => {
    const block = readBlock<{ css: string }>(source, 'component')!;
    return writeBlock(source, 'component', { ...block, css: `${block.css}.acme-draft-mark{}` });
  };

  it('compiles a component CSS-only edit to the same frame script', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    const before = frameDesignSystem(await compileDraft(transport, rootId));
    pages.get(button)!.source = recolor(pages.get(button)!.source);
    const after = frameDesignSystem(await compileDraft(transport, rootId));
    expect(after.script).toBe(before.script);
    expect(after.style).not.toBe(before.style);
    expect(after.style).toContain('acme-draft-mark');
  });
  it('compiles the draft as publish does, and locked pages keep their release', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    const published = await publishNext(transport, rootId);
    expect((await compileDraft(transport, rootId, published.version)).hash).toBe(
      published.bundle.hash,
    );
    pages.get(button)!.source = recolor(pages.get(button)!.source);
    const source = pageDesignSystems(transport);
    const draft = await source.draft(rootId);
    expect(draft.components.find((entry) => entry.tag === 'acme-button')!.css).toContain(
      'acme-draft-mark',
    );
    const locked = await source.release(rootId, {
      version: published.version,
      hash: published.bundle.hash,
    });
    expect(locked!.components.find((entry) => entry.tag === 'acme-button')!.css).not.toContain(
      'acme-draft-mark',
    );
    // The Design header's release view reads that release for a live pin.
    const shown = await pageDesignSystems(transport, () => published.version).draft(rootId);
    expect(shown.hash).toBe(published.bundle.hash);
  });

  it('follows with one page open, hears component writes from the page list, settles a burst into one recompile, and closes on leave', async () => {
    const { pages, make, transport, open, write, listWatchers } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    expect(config.components.length).toBeGreaterThan(16);
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    const card = config.components.find((entry) => entry.tag === 'card')!.page!;
    const source = pageDesignSystems(transport);
    const before = open.count;
    let changes = 0;
    const stop = source.watch(rootId, () => changes++);
    const first = await source.draft(rootId);
    expect(await source.draft(rootId)).toBe(first);
    // Whatever the system's size, the follow holds only its root open (#6162), and one list watch.
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(open.count - before).toBe(1);
    expect(listWatchers.size).toBe(1);
    // Writes to two unopened component pages in a burst: one change once they settle.
    write(button, recolor(pages.get(button)!.source));
    write(card, `${pages.get(card)!.source}<!-- edit -->`);
    write(button, recolor(pages.get(button)!.source));
    expect(changes).toBe(0);
    await new Promise((resolve) => setTimeout(resolve, DRAFT_SETTLE_MS + 50));
    expect(changes).toBe(1);
    const opensBefore = open.total;
    const second = await source.draft(rootId);
    expect(second.hash).not.toBe(first.hash);
    // The subscribed root and unchanged docs are reused; only the two changed pages open.
    expect(open.total - opensBefore).toBe(2);
    // A page outside the system moving does not change the draft.
    write(pages.keys().next().value!, '<h1>Notes again</h1>');
    await new Promise((resolve) => setTimeout(resolve, DRAFT_SETTLE_MS + 50));
    expect(changes).toBe(1);
    stop();
    expect(open.count).toBe(before);
    expect(listWatchers.size).toBe(0);
  });

  it('a membership change elsewhere in the space reads no component page, while a component edit still redraws (#6179)', async () => {
    const { pages, make, transport, open, write, membership } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    const source = pageDesignSystems(transport);
    let changes = 0;
    const stop = source.watch(rootId, () => changes++);
    const first = await source.draft(rootId);
    // A new page, a share and an archive elsewhere: every page's revision moves, no page's content.
    make('Elsewhere');
    membership();
    membership();
    membership();
    await new Promise((resolve) => setTimeout(resolve, DRAFT_SETTLE_MS + 50));
    expect(changes).toBe(0);
    const opensBefore = open.total;
    expect(await source.draft(rootId)).toBe(first);
    expect(open.total - opensBefore).toBe(0);
    // A component edit still redraws, reading only the page that moved.
    write(button, recolor(pages.get(button)!.source));
    await vi.waitFor(() => expect(changes).toBe(1), { timeout: DRAFT_SETTLE_MS * 4 });
    const redrawn = await source.draft(rootId);
    expect(redrawn.hash).not.toBe(first.hash);
    expect(open.total - opensBefore).toBe(1);
    stop();
  });

  it('the next open page of a system reuses the docs the last one read, even its first draft (#6177)', async () => {
    const { make, transport, open } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    // Another tab than the one that made the system: it has read nothing yet.
    const tab = { ...transport } as PageTransport;
    // Each open page makes its own source; the first draft starts before the list has answered.
    const first = pageDesignSystems(tab);
    const stopFirst = first.watch(rootId, () => {});
    const drawn = await first.draft(rootId);
    stopFirst();
    const opensBefore = open.total;
    const next = pageDesignSystems(tab);
    const stop = next.watch(rootId, () => {});
    expect((await next.draft(rootId)).hash).toBe(drawn.hash);
    // The draft reuses its followed root and cached components.
    expect(open.total - opensBefore).toBe(1);
    stop();
  });

  it('the first draft of a new system reads no component page, but for one edited since (#8182)', async () => {
    const { pages, make, transport, write, open } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const draft = async () => {
      const before = open.total;
      const source = pageDesignSystems(transport);
      const stop = source.watch(rootId, () => {});
      const bundle = await source.draft(rootId);
      stop();
      return { bundle, opened: open.total - before };
    };
    const first = await draft();
    // Only the followed root is open, and the draft is what the pages themselves compile to.
    expect(first.opened).toBe(1);
    const tab = { ...transport } as PageTransport;
    expect(first.bundle.hash).toBe((await compileDraft(tab, rootId, first.bundle.version)).hash);
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    const doc = readBlock<{ css: string }>(pages.get(button)!.source, 'component')!;
    write(
      button,
      writeBlock(pages.get(button)!.source, 'component', { ...doc, css: `${doc.css}\n.new{}` }),
    );
    const second = await draft();
    expect(second.opened).toBe(2);
    expect(second.bundle.hash).not.toBe(first.bundle.hash);
  });

  it('two pages drafting the same system at once read each component page once (#6177)', async () => {
    const { pages, make, transport, listWatchers } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const components = new Set(config.components.map((entry) => entry.page!));
    const reads = new Map<string, number>();
    const counted = {
      ...transport,
      page: (id: string) => {
        if (components.has(id)) reads.set(id, (reads.get(id) ?? 0) + 1);
        return transport.page(id);
      },
    } as PageTransport;
    // The system page is still compiling when the next page opens and drafts too.
    const first = pageDesignSystems(counted);
    const second = pageDesignSystems(counted);
    const stops = [first.watch(rootId, () => {}), second.watch(rootId, () => {})];
    await vi.waitFor(() => expect(listWatchers.size).toBe(2));
    const [a, b] = await Promise.all([first.draft(rootId), second.draft(rootId)]);
    expect(b.hash).toBe(a.hash);
    expect(reads.size).toBe(components.size);
    for (const [id, count] of reads) expect(count, id).toBe(1);
    for (const stop of stops) stop();
  });

  it('a transient watched-root open failure is retried before component edits', async () => {
    const { pages, make, transport, write, open } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    let rootReads = 0;
    const transient = {
      ...transport,
      page: async (id: string) => {
        if (id === rootId && ++rootReads === 1) throw new Error('temporarily unavailable');
        return transport.page(id);
      },
    } as PageTransport;
    const source = pageDesignSystems(transient);
    let changes = 0;
    const stop = source.watch(rootId, () => changes++);
    const first = await source.draft(rootId);
    await vi.waitFor(() => expect(open.count).toBe(1), { timeout: 2000 });
    write(button, recolor(pages.get(button)!.source));
    await vi.waitFor(() => expect(changes).toBeGreaterThan(0), { timeout: 2000 });
    expect((await source.draft(rootId)).hash).not.toBe(first.hash);
    stop();
  });

  it('a first list arriving after an untracked draft invalidates it', async () => {
    const { pages, make, transport, write } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    let release!: () => void;
    const delayed = {
      ...transport,
      watchPages: (changed: (latest: ReadonlyMap<string, string>) => void) => {
        let latest: ReadonlyMap<string, string> | undefined;
        let ready = false;
        release = () => {
          ready = true;
          if (latest) changed(latest);
        };
        return transport.watchPages!((next) => {
          latest = next;
          if (ready) changed(next);
        });
      },
    } as PageTransport;
    const source = pageDesignSystems(delayed);
    let changes = 0;
    const stop = source.watch(rootId, () => changes++);
    const first = await source.draft(rootId);
    write(button, recolor(pages.get(button)!.source));
    release();
    await vi.waitFor(() => expect(changes).toBeGreaterThan(0), { timeout: 2000 });
    expect((await source.draft(rootId)).hash).not.toBe(first.hash);
    stop();
  });

  it('a component write while the watched root is still opening invalidates an already drawn draft', async () => {
    const { pages, make, transport, write } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    let release!: () => void;
    const gate = new Promise<void>((resolve) => (release = resolve));
    let rootReads = 0;
    const delayed = {
      ...transport,
      page: async (id: string) => {
        if (id === rootId && ++rootReads === 1) await gate;
        return transport.page(id);
      },
    } as PageTransport;
    const source = pageDesignSystems(delayed);
    let changes = 0;
    const stop = source.watch(rootId, () => changes++);
    const first = await source.draft(rootId);
    write(button, recolor(pages.get(button)!.source));
    release();
    await vi.waitFor(() => expect(changes).toBeGreaterThan(0), { timeout: 2000 });
    expect((await source.draft(rootId)).hash).not.toBe(first.hash);
    stop();
  });

  it('a component write after the list arrived before the root loaded still changes the draft', async () => {
    const { pages, make, transport, write } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    // The root opens slowly: the live list's first answer comes first.
    const slow = {
      ...transport,
      page: async (id: string) => {
        if (id === rootId) await new Promise((resolve) => setTimeout(resolve, 30));
        return transport.page(id);
      },
    } as PageTransport;
    let changes = 0;
    const stop = pageDesignSystems(slow).watch(rootId, () => changes++);
    await new Promise((resolve) => setTimeout(resolve, 60));
    write(button, recolor(pages.get(button)!.source));
    await new Promise((resolve) => setTimeout(resolve, DRAFT_SETTLE_MS + 50));
    expect(changes).toBe(1);
    stop();
  });

  it('draws the notice, never a blank page, when the draft is broken', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    const config = readBlock<DesignSystemConfig>(pages.get(rootId)!.source, 'design-system')!;
    const button = config.components.find((entry) => entry.tag === 'button')!.page!;
    pages.get(button)!.source = '<h1>Button</h1>';
    const broken = pageDesignSystems(transport).draft(rootId);
    await expect(broken).rejects.toBeInstanceOf(DesignDraftError);
    await expect(broken).rejects.toThrow('The button page has no component block.');
    // The renderer turns it into the page's notice (loadDesignSystem, browser-only DOMParser).
    const frame = noticeFrame('draft-broken', 'The button page has no component block.');
    expect(frame.script).toContain('data-tmt-ds-notice');
    expect(frame.script).toContain('does not compile. Fix it in Design. The button page');
  });

  it('deduplicates concurrent unwatched draft compiles on the same source (#8043)', async () => {
    const { make, transport } = space();
    make('Notes');
    const rootId = await createDesignSystem(transport, { name: 'Acme', prefix: 'acme' });
    let rootReads = 0;
    const counted = {
      ...transport,
      page: async (id: string) => {
        if (id === rootId) rootReads++;
        return transport.page(id);
      },
    } as PageTransport;
    const source = pageDesignSystems(counted);
    const [a, b, c] = await Promise.all([
      source.draft(rootId),
      source.draft(rootId),
      source.draft(rootId),
    ]);
    expect(a).toBe(b);
    expect(b).toBe(c);
    expect(rootReads).toBe(1);
  });
});

describe('the built-in tmt GUI in Design (#6060)', () => {
  it('draws from what the build ships, by docs path, and writes no pages', async () => {
    const { pages, make, transport, open } = space();
    make('Notes');
    const before = pages.size;
    const { entry, page } = await builtInDesign();
    expect(entry.builtIn).toBe(true);
    // The tree is the docs site's own nav, Principles included, with no tag lines.
    expect(entry.tree.children.map((node) => [node.kind, node.title])).toEqual([
      ['section', 'Getting started'],
      ['section', 'Tokens'],
      ['section', 'Components'],
      ['section', 'Browser components'],
      ['section', 'Patterns'],
    ]);
    expect(entry.tree.children[0]!.children.map((node) => [node.key, node.title])).toEqual([
      ['', 'Overview'],
      ['principles', 'Principles'],
    ]);
    expect(page('principles')!.source).toContain('Red is rare');
    const button = entry.tree.children[2]!.children.find(
      (node) => node.id === 'components/button',
    )!;
    expect(button).toEqual({
      id: 'components/button',
      key: 'components/button',
      title: 'Button',
      kind: 'page',
      children: [],
    });
    expect(entry.tree.children[3]!.children.map((node) => node.id)).toContain('browser/avatar');
    const source = page('components/button')!.source;
    expect(source).toContain('<meta name="tmt-ds" content="tmt-gui">');
    expect(source).toContain('<tmt-ui-component-docs page="components/button">');
    // The root is the overview, which Design draws itself (#7113).
    expect(page('')).toBeUndefined();
    expect(pages.size).toBe(before);
    expect(open.edits).toBe(0);
    expect((await listDesignSystems(transport)).systems).toEqual([]);
  });

  it('makes one discussion page for a docs path on its first comment, and finds it after', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const shipped = (await builtInDesign()).page('components/button')!;
    expect(await findBuiltInDiscussion(transport, 'components/button', shipped.title)).toBe(
      undefined,
    );
    const id = await ensureBuiltInDiscussion(transport, 'components/button', shipped);
    const made = pages.get(id)!;
    expect(made.title).toBe('Button · tmt GUI');
    expect(made.projects).toEqual([DESIGN_PROJECT]);
    expect(readBlock(made.source, 'annotates')).toEqual({
      system: 'tmt-gui',
      path: 'components/button',
    });
    expect(made.source).toContain(shipped.source);
    expect(await ensureBuiltInDiscussion(transport, 'components/button', shipped)).toBe(id);
    expect(await findBuiltInDiscussion(transport, 'components/button', shipped.title)).toBe(id);
    // Another path's page is its own, and none of them is a design system.
    const badge = (await builtInDesign()).page('components/badge')!;
    expect(await ensureBuiltInDiscussion(transport, 'components/badge', badge)).not.toBe(id);
    expect((await listDesignSystems(transport)).systems).toEqual([]);
  });

  /** The live discussion pages for a docs path. */
  const liveDiscussions = (pages: ReturnType<typeof space>['pages']) =>
    [...pages]
      .filter(([, page]) => !page.archived && readBlock(page.source, 'annotates'))
      .map(([id]) => id);
  /** Another tab on the same space: its own transport object over the same pages. */
  const otherTab = (transport: PageTransport) => ({ ...transport }) as PageTransport;

  it('two first comments at once (two tabs) leave one live page for the path', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const shipped = (await builtInDesign()).page('components/button')!;
    // Both tabs find no page before either makes one.
    const tab = otherTab(transport);
    let arrivals = 0;
    let release!: () => void;
    const together = new Promise<void>((resolve) => {
      release = resolve;
    });
    for (const each of [transport, tab]) {
      const home = each.spaceHome;
      each.spaceHome = async (...args) => {
        const snapshot = await home(...args);
        if (++arrivals <= 2) {
          if (arrivals === 2) release();
          await together;
        }
        return snapshot;
      };
    }
    const [first, second] = await Promise.all([
      ensureBuiltInDiscussion(transport, 'components/button', shipped),
      ensureBuiltInDiscussion(tab, 'components/button', shipped),
    ]);
    expect(second).toBe(first);
    expect(liveDiscussions(pages)).toEqual([first]);
  });

  it('a tab that finishes before the other marks its lower page still ends with one page', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const shipped = (await builtInDesign()).page('components/button')!;
    // Tab B makes its page first (the lower id) but its edit waits until tab A is done.
    const tab = otherTab(transport);
    let stalled!: () => void;
    const atEdit = new Promise<void>((resolve) => {
      stalled = resolve;
    });
    let resume!: () => void;
    const resumed = new Promise<void>((resolve) => {
      resume = resolve;
    });
    tab.page = async (id) => {
      const opened = await transport.page(id);
      const binding = opened.binding!;
      return {
        ...opened,
        binding: {
          ...binding,
          edit: async (...args: Parameters<typeof binding.edit>) => {
            stalled();
            await resumed;
            return binding.edit(...args);
          },
        } as typeof binding,
      };
    };
    const second = ensureBuiltInDiscussion(tab, 'components/button', shipped);
    await atEdit;
    // Tab A sees no finished page, makes its own and keeps it.
    const first = await ensureBuiltInDiscussion(transport, 'components/button', shipped);
    expect(liveDiscussions(pages)).toEqual([first]);
    resume();
    const kept = await second;
    expect(kept < first).toBe(true);
    // B archived A's page, not only its own; A's next look finds B's.
    expect(liveDiscussions(pages)).toEqual([kept]);
    expect(await findBuiltInDiscussion(transport, 'components/button', shipped.title)).toBe(kept);
  });

  it('a double press in one tab makes one page', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const shipped = (await builtInDesign()).page('components/button')!;
    const before = pages.size;
    const [first, second] = await Promise.all([
      ensureBuiltInDiscussion(transport, 'components/button', shipped),
      ensureBuiltInDiscussion(transport, 'components/button', shipped),
    ]);
    expect(second).toBe(first);
    expect(pages.size).toBe(before + 1);
    expect(liveDiscussions(pages)).toEqual([first]);
  });

  it('a page whose Design mark fails is archived, and the next press makes a working one', async () => {
    const { pages, make, transport } = space();
    make('Notes');
    const shipped = (await builtInDesign()).page('components/button')!;
    const management = transport.management!;
    const setProjects = management.setProjects;
    management.setProjects = async () => {
      throw new Error('Mark failed');
    };
    const before = pages.size;
    await expect(ensureBuiltInDiscussion(transport, 'components/button', shipped)).rejects.toThrow(
      'Mark failed',
    );
    expect(pages.size).toBe(before + 1);
    expect([...pages.values()].filter((page) => !page.archived).length).toBe(before);
    management.setProjects = setProjects;
    const id = await ensureBuiltInDiscussion(transport, 'components/button', shipped);
    expect(liveDiscussions(pages)).toEqual([id]);
  });
});

describe('the design-system page check on a Colab page (#6062)', () => {
  it('agrees with the CLI on shipped component examples', async () => {
    const bundle = (await import('../../../../../design/systems/tmt-gui/generated/bundle.json'))
      .default as unknown as Bundle;
    const vectors = (await import('../../../contracts/vectors/design-component-check-v1.json'))
      .default;
    for (const { tag, attrs, codes, ...rest } of vectors) {
      const { text, style } = rest as { text?: string; style?: string };
      expect(
        checkPageElements(
          [
            // The page's own `<style>`, when the case has one (#7287).
            ...(style === undefined ? [] : [{ tag: 'style', attrs: {}, text: style }]),
            {
              tag,
              attrs: attrs as Record<string, string>,
              ...(text === undefined ? {} : { text }),
            },
          ],
          { system: 'tmt-gui' },
          bundle,
        ).map((f) => f.code),
      ).toEqual(codes);
    }
  });
  it('skips every Colab page element and still reports a foreign tag', async () => {
    const bundle = (await import('../../../../../design/systems/tmt-gui/generated/bundle.json'))
      .default as unknown as Bundle;
    const pin = { system: 'tmt-gui' };
    const el = (tag: string) => ({ tag, attrs: {} });
    expect(colabElements).toEqual(
      expect.arrayContaining([
        'tmt-question',
        'tmt-questions',
        'tmt-review',
        'tmt-read',
        'tmt-thread-ref',
      ]),
    );
    const page = [...colabElements.map(el), el('tmt-ui-button')];
    expect(checkPageElements(page, pin, bundle)).toEqual([]);
    expect(checkPageElements([...page, el('acme-button')], pin, bundle)).toEqual([
      { code: 'ds-prefix-mismatch', tag: 'acme-button', system: 'tmt-gui', index: page.length },
    ]);
  });
});
