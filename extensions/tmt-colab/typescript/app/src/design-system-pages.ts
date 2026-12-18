import { builtIn, BUILT_IN_SYSTEM } from './design-system.js';
export { BUILT_IN_SYSTEM } from './design-system.js';
import type { attachment } from '@tmt/colab-client';
import { sha256Hex as digestBytes } from './sha256.js';
import {
  buildBundle,
  BUILTIN_LIBRARIES,
  USER_LIBRARY_BYTES,
  USER_LIBRARY_TOTAL_BYTES,
  USER_LIBRARY_COUNT,
  validLibraryPackage,
  validUserLibraryAlias,
  userLibrarySourceUrl,
  type UserLibraryArtifact,
  type UserLibraryReference,
  type Bundle,
  type ComponentDoc,
  type DesignSystemConfig,
  type LibraryProposal,
} from '../../../../../design/systems/compiler.mjs';
import {
  DesignDraftError,
  DesignLibraryUnavailable,
  type DesignSystemBundle,
  type DesignSystemLock,
  type DesignSystemSource,
} from './design-system.js';
import type {
  PageBinding,
  PageSnapshot,
  PageSummary,
  PageTransport,
  SpaceHome,
  WorkOutcome,
} from './transport.js';
import {
  SaveNotApplied,
  SaveOutcomeUnknown,
  SaveRefused,
  SUBPAGE_BATCH_BYTES,
  SUBPAGE_BATCH_SOURCES,
  type SubpageBatchEntry,
  type WorkAction,
} from './save.js';
import { DESIGN_SYSTEM_PROJECT } from './projects.js';
import { subpages } from './work.js';
import { PROJECT_REQUEST_PAGES } from './projects.js';

/*
 * Design systems as ordinary pages (#5821, epic #5866): the root page holds the
 * DesignSystemConfig and each component page its definition, in a JSON data block whose
 * `data-tmt-ds` names the page's kind; the page body is the docs. A release is an ordinary
 * attachment of the root page. Nothing here needs a new record kind or serve route.
 *
 * Each system is its own top-level page tree that the Design tab shows: its root is made under
 * another page and detached at once. Every page of it holds the reserved, never-shown owner-store
 * project `tmt:design-system` (colab-v1: Projects), which is how the Colab list, the Design tab and
 * `tmt colab design` all find design-system pages without reading sources.
 */

/** `annotates` marks the page that holds a built-in tmt GUI page's discussion (design-built-in.ts). */
export type BlockKind = 'design-system' | 'component' | 'annotates';
/** The reserved owner-store project every design-system page holds (contract: Projects). */
export const DESIGN_PROJECT = DESIGN_SYSTEM_PROJECT;
export const isDesignSystemPage = (page: Pick<PageSummary, 'projects'>) =>
  !!page.projects?.includes(DESIGN_PROJECT);
/** The space as Colab lists it: design-system pages and their project belong to the Design tab. */
export function withoutDesignSystems(home: SpaceHome): SpaceHome {
  if (!home.pages.some(isDesignSystemPage) && !home.projects?.includes(DESIGN_PROJECT)) return home;
  const hidden = new Set(home.pages.filter(isDesignSystemPage).map((page) => page.id));
  return {
    ...home,
    pages: home.pages.filter((page) => !hidden.has(page.id)),
    ...(home.pageIds && { pageIds: home.pageIds.filter((row) => !hidden.has(row.pageId)) }),
    ...(home.projects && { projects: home.projects.filter((name) => name !== DESIGN_PROJECT) }),
    ...(home.projectPins && {
      projectPins: {
        ...home.projectPins,
        names: home.projectPins.names.filter((name) => name !== DESIGN_PROJECT),
      },
    }),
  };
}
const blockPattern = (kind: BlockKind) =>
  new RegExp(`<script type="application/json" data-tmt-ds="${kind}">([\\s\\S]*?)</script>`, 'i');
/** The page's data block of one kind, parsed, or undefined. */
export function readBlock<T>(source: string, kind: BlockKind): T | undefined {
  const match = blockPattern(kind).exec(source);
  if (!match) return undefined;
  try {
    return JSON.parse(match[1]!) as T;
  } catch {
    return undefined;
  }
}
/** JSON that cannot end its script element or open a comment. */
const blockJson = (value: unknown) =>
  JSON.stringify(value, null, 1).replace(/</g, '\\u003c').replace(/>/g, '\\u003e');
export const blockHtml = (kind: BlockKind, value: unknown) =>
  `<script type="application/json" data-tmt-ds="${kind}">${blockJson(value)}</script>`;
/** The source with its block of this kind replaced (or prepended when it has none). */
export function writeBlock(source: string, kind: BlockKind, value: unknown): string {
  const html = blockHtml(kind, value);
  return blockPattern(kind).test(source)
    ? source.replace(blockPattern(kind), () => html)
    : `${html}\n${source}`;
}
/** The pin `<meta name="tmt-ds">` a page carries, replaced or added. */
export function writePin(source: string, pin: string): string {
  const meta = `<meta name="tmt-ds" content="${pin}">`;
  const pattern = /<meta name="tmt-ds" content="[^"]*">/i;
  return pattern.test(source) ? source.replace(pattern, meta) : `${meta}\n${source}`;
}

const sha256Hex = async (text: string) =>
  [...new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text)))]
    .map((byte) => byte.toString(16).padStart(2, '0'))
    .join('');

export type Snapshot = PageSnapshot & { attachments?: readonly attachment.AttachmentDescriptor[] };
/** A newly created or temporarily unavailable page gets a bounded chance to become readable. */
async function openPage(
  transport: PageTransport,
  id: string,
  stopped: () => boolean = () => false,
): Promise<Snapshot> {
  let page: Snapshot | undefined;
  for (let attempt = 0; !page; attempt++) {
    if (stopped()) throw new Error('Page follow ended');
    try {
      page = (await transport.page(id)) as Snapshot;
    } catch (error) {
      if (attempt >= 10 || stopped()) throw error;
      await new Promise((resolve) => setTimeout(resolve, 300));
    }
  }
  return page;
}
/** Open another page, use it, and always close its binding. */
export async function withPage<T>(
  transport: PageTransport,
  id: string,
  use: (page: Snapshot) => Promise<T>,
): Promise<T> {
  const page = await openPage(transport, id);
  try {
    return await use(page);
  } finally {
    page.binding?.close();
  }
}
/** The page's binding once it can read attachments: the discussion must verify first. */
async function readyFiles(page: Snapshot) {
  const files = page.binding?.files;
  if (!files) throw new Error('This page cannot read its files here.');
  await files.attachments.settle?.();
  return files;
}

/** What the Design chrome does with a downloaded package, without evaluating it. */
export interface LibraryLowering {
  lower(source: string, alias: string): string;
  /** The allowlisted peers it imports, each with its caret range (#8033). */
  peers(source: string): readonly { readonly package: string; readonly range: string }[];
}

/** The alias a peer is stored under (#8033): `emotion-react` for `@emotion/react`. */
export const peerAlias = (name: string) => name.replace(/^@/, '').replace('/', '-');

/**
 * Save one owner-confirmed, parse-only intake: the package and the allowlisted peers it imports
 * (#8033), each downloaded through the same intake, lowered, hashed and attached; their metadata
 * and files share one save. A peer already stored is reused only at the exact version the native
 * side resolves for the new range; any other version refuses the whole intake.
 */
export async function addDesignLibrary(
  transport: PageTransport,
  rootId: string,
  choice: { alias: string; package: string; version: string },
  intake: LibraryLowering,
): Promise<void> {
  const download = transport.intakeDesignLibrary;
  if (
    !download ||
    !validUserLibraryAlias(choice.alias) ||
    !validLibraryPackage(choice.package, choice.version)
  )
    throw new Error('Choose a library name and exact package version.');
  await withPage(transport, rootId, async (root) => {
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system');
    const binding = root.binding;
    if (!config || !['4', '5'].includes(config.runtime) || !binding?.canMetadata?.())
      throw new Error('Only the owner of a supported design system can add libraries.');
    const libraries = config.userLibraries ?? [];
    if (libraries.some((item) => item.name === choice.alias))
      throw new Error('This library name is already in use. Choose a different name.');
    if (
      libraries.some((item) => item.package === choice.package && item.version === choice.version)
    )
      throw new Error('This package version is already stored.');
    const files = await readyFiles(root);
    const added: { item: UserLibraryReference; bytes: Uint8Array }[] = [];
    // The release cap counts every stored library too, by its attached file's size.
    let total = libraries.reduce(
      (sum, item) =>
        sum +
        Number(
          root.attachments?.find((entry) => entry.attachmentId === item.attachment)
            ?.plaintextBytes ?? 0,
        ),
      0,
    );
    // Download, check and lower one package; its peers first, so each is stored before its user.
    const take = async (
      name: string,
      version: string | { readonly range: string },
      alias: string,
    ): Promise<UserLibraryReference> => {
      const source = await download(name, version);
      if (
        source.package !== name ||
        (typeof version === 'string' && source.version !== version) ||
        !validLibraryPackage(source.package, source.version) ||
        source.sourceUrl !== userLibrarySourceUrl(source.package, source.version)
      )
        throw new Error('The server returned a different library.');
      const peers: Record<string, string> = {};
      for (const peer of intake.peers(source.source)) {
        const stored = [...libraries, ...added.map(({ item }) => item)].find(
          (item) => item.package === peer.package,
        );
        const resolved = stored
          ? (await download(peer.package, { range: peer.range })).version
          : undefined;
        if (stored && stored.version !== resolved)
          throw new Error(`${peer.package} is stored at another version than this package needs.`);
        peers[peer.package] = (
          stored ?? (await take(peer.package, { range: peer.range }, peerAlias(peer.package)))
        ).name;
      }
      if ([...libraries, ...added.map(({ item }) => item)].some((item) => item.name === alias))
        throw new Error(`The library name ${alias} is already in use.`);
      const script = intake.lower(source.source, alias);
      const bytes = new TextEncoder().encode(script);
      total += bytes.byteLength;
      if (bytes.byteLength > USER_LIBRARY_BYTES || total > USER_LIBRARY_TOTAL_BYTES)
        throw new Error('The library is too large.');
      const item: UserLibraryReference = {
        name: alias,
        package: source.package,
        version: source.version,
        sourceUrl: source.sourceUrl,
        sha256: digestBytes(bytes),
        attachment: '',
        ...(Object.keys(peers).length ? { peers } : {}),
      };
      added.push({ item, bytes });
      return item;
    };
    await take(choice.package, choice.version, choice.alias);
    if (libraries.length + added.length > USER_LIBRARY_COUNT)
      throw new Error('This design system has reached its library limit.');
    const stored: Awaited<ReturnType<typeof files.attachments.upload>>[] = [];
    try {
      for (const entry of added) {
        const upload = await files.attachments.upload(
          {
            filename: `library-${entry.item.sha256}.txt`,
            mediaType: 'text/plain',
            bytes: entry.bytes,
          },
          { kind: 'document', source: root.source },
          () => {},
        );
        stored.push(upload);
        entry.item = { ...entry.item, attachment: upload.original.descriptor.attachmentId };
      }
      const next = {
        ...config,
        runtime: '5',
        userLibraries: [...libraries, ...added.map(({ item }) => item)],
        // A pending proposal of this package version is added in the same save (#8034).
        ...(config.libraryProposals && {
          libraryProposals: decideProposals(
            config.libraryProposals,
            (item) => item.package === choice.package && item.version === choice.version,
            'added',
          ),
        }),
      };
      await files.add(stored, {
        base: root.source,
        source: writeBlock(root.source, 'design-system', next),
      });
    } catch (error) {
      if (!(error instanceof SaveOutcomeUnknown))
        await Promise.all(
          stored.map((upload) => files.attachments.discard(upload.original).catch(() => {})),
        );
      throw error;
    }
  });
}

/** Decided proposals a root keeps; older decided entries drop first (#8034). */
export const DECIDED_PROPOSALS = 32;

/** The proposals with the pending ones `pick` selects set to `state`, keeping 32 decided. */
export function decideProposals(
  proposals: readonly LibraryProposal[],
  pick: (proposal: LibraryProposal) => boolean,
  state: 'added' | 'declined',
): LibraryProposal[] {
  const next = proposals.map((item) =>
    item.state === 'pending' && pick(item) ? { ...item, state } : item,
  );
  let drop = next.filter((item) => item.state !== 'pending').length - DECIDED_PROPOSALS;
  return next.filter((item) => item.state === 'pending' || drop-- <= 0);
}

/** The owner declines a pending proposal: its state changes and nothing is fetched (#8034). */
export async function declineLibraryProposal(
  transport: PageTransport,
  rootId: string,
  id: string,
): Promise<void> {
  await withPage(transport, rootId, async (root) => {
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system');
    const binding = root.binding;
    if (!config || !binding?.canMetadata?.())
      throw new Error('Only the owner of this design system can decline a proposal.');
    const proposals = config.libraryProposals ?? [];
    if (!proposals.some((item) => item.id === id && item.state === 'pending'))
      throw new Error('This proposal is no longer pending.');
    const next = {
      ...config,
      libraryProposals: decideProposals(proposals, (item) => item.id === id, 'declined'),
    };
    await binding.edit(writeBlock(root.source, 'design-system', next), root.source);
  });
}

async function readUserLibraries(
  transport: PageTransport,
  rootId: string,
  references: readonly UserLibraryReference[],
  components: readonly ComponentDoc[],
): Promise<readonly UserLibraryArtifact[]> {
  if (!Array.isArray(references) || references.length > USER_LIBRARY_COUNT)
    throw new DesignDraftError('This design system has an invalid library list.');
  const names = new Set(components.flatMap((component) => component.libraries ?? []));
  // And the peers they need (#8033): a peer is stored before the libraries that name it.
  for (const item of [...references].reverse())
    if (item && names.has(item.name))
      for (const alias of Object.values<string>(item.peers ?? {})) names.add(alias);
  const selected = references.filter((item) => item && names.has(item.name));
  if (!selected.length) return [];
  return withPage(transport, rootId, async (root) => {
    const files = await readyFiles(root);
    const artifacts: UserLibraryArtifact[] = [];
    let size = 0;
    for (const {
      attachment: id,
      name,
      package: pkg,
      version,
      sourceUrl,
      sha256,
      peers,
    } of selected) {
      const descriptor = root.attachments?.find((entry) => entry.attachmentId === id);
      if (
        !descriptor ||
        Number(descriptor.plaintextBytes) > USER_LIBRARY_TOTAL_BYTES - size ||
        !validUserLibraryAlias(name) ||
        !validLibraryPackage(pkg, version) ||
        sourceUrl !== userLibrarySourceUrl(pkg, version) ||
        !/^[0-9a-f]{64}$/.test(sha256)
      )
        throw new DesignLibraryUnavailable(`Add or repair the ${name} library in Design.`);
      const bytes = await files.attachments.open({ kind: 'document' }, descriptor).catch(() => {
        throw new DesignLibraryUnavailable(`The ${name} library could not be read.`);
      });
      size += bytes.byteLength;
      if (size > USER_LIBRARY_TOTAL_BYTES || digestBytes(bytes) !== sha256)
        throw new DesignLibraryUnavailable(
          `The ${name} library does not match its stored digest or size limit.`,
        );
      const script = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
      artifacts.push({
        name,
        package: pkg,
        version,
        sourceUrl,
        sha256,
        script,
        ...(peers ? { peers } : {}),
      });
    }
    return artifacts;
  });
}

/** Component pages a draft compile reads at once: with a follow's root and the shown page, a tab
 * stays well inside the door's 16 page tunnels (colab-v1 Live page list). */
export const DRAFT_READS = 6;
/** Section pages a new system writes at once (`designSystemCreation`): with a follow's root and the
 * open page, a tab holds at most 6 of the door's 16 page tunnels. */
export const CREATE_WRITES = 4;
/** Bound each owner batch so a large template does not require one long work reply. */
export const CREATE_BATCH = SUBPAGE_BATCH_SOURCES;
/** How long a burst of edits to a system's pages settles before its followers redraw. */
export const DRAFT_SETTLE_MS = 500;
/** How long a follow's first draft waits for the live list's first revisions, so the docs it reads
 * are kept for the next draft; past it the draft compiles without keeping them. */
export const DRAFT_LIST_WAIT_MS = 1000;

/** One followed system: its root's subscription, the component pages its root names and their
 * last content revisions from the live page list, and the draft compiled since the last change. */
interface Follow {
  readonly listeners: Set<() => void>;
  readonly stops: (() => void)[];
  /** The root's last source; a change to it is a change to the draft. */
  root?: string;
  /** The component page IDs the root names now. */
  components: ReadonlySet<string>;
  /** Each component page's content revision when the list last named it. */
  readonly revisions: Map<string, string>;
  /** The list at draft start; null means compilation started without a list. */
  draftBaseline?: ReadonlyMap<string, string> | null;
  /** The live list's latest content revisions, so components the root names later start from them. */
  latest?: ReadonlyMap<string, string>;
  /** Settles when the live list first names revisions. */
  readonly listed: Promise<void>;
  heard(): void;
  timer?: ReturnType<typeof setTimeout>;
  draft?: Promise<DesignSystemBundle>;
  /** Its last follower left: a page still opening closes again. */
  stopped?: boolean;
}

/** Component docs read at a content revision the live list named, by transport and page. Each
 * open page makes its own source; the next page of the same system, or a follow that starts again,
 * then reads only the pages whose content moved. A membership change elsewhere in the space (a new
 * page, a share or an archive) moves no content revision, so it reads none (#6179). */
const readDocs = new WeakMap<
  PageTransport,
  Map<string, { revision: string; doc: Promise<ComponentDoc | undefined> }>
>();
const docsRead = (transport: PageTransport) => {
  let docs = readDocs.get(transport);
  if (!docs) readDocs.set(transport, (docs = new Map()));
  return docs;
};
/**
 * Where the renderer reads a page's bundle (design-system.ts verifies a locked one): a locked
 * release is the root page's release attachment of that version; a live pin is the draft, compiled
 * from the root and component pages as publish compiles them. While a page follows a system, only
 * its root stays subscribed: component edits are heard from the live page list's revisions
 * (`watchPages`), so a follow holds one page connection whatever the system's size (#6162). The
 * compiled draft is kept until the root or a component changes, and followers hear of a change
 * once the edits settle. `shown` lets the Design header show a release in place of the draft.
 */
export function pageDesignSystems(
  transport: PageTransport,
  shown?: (system: string) => string | undefined,
): DesignSystemSource {
  const follows = new Map<string, Follow>();
  const pendingDrafts = new Map<string, Promise<DesignSystemBundle>>();
  const docCache = docsRead(transport);
  const release = (system: string, lock: DesignSystemLock) =>
    system === BUILT_IN_SYSTEM
      ? builtIn()
      : withPage(transport, system, async (root) => {
          const config = readBlock<DesignSystemConfig>(root.source, 'design-system');
          const entry = config?.releases.find(
            (item) => item.version === lock.version && item.bundle === lock.hash,
          );
          const descriptor = root.attachments?.find(
            (item) => item.attachmentId === entry?.attachment,
          );
          if (!descriptor) return undefined;
          const files = await readyFiles(root);
          const bytes = await files.attachments.open({ kind: 'document' }, descriptor);
          return JSON.parse(new TextDecoder().decode(bytes)) as DesignSystemBundle;
        });
  const shownRelease = async (system: string, version: string) => {
    const hash = await withPage(transport, system, async (root) =>
      readBlock<DesignSystemConfig>(root.source, 'design-system')?.releases.find(
        (item) => item.version === version,
      ),
    );
    const bundle = hash && (await release(system, { version, hash: hash.bundle }));
    if (!bundle) throw new DesignDraftError(`Release ${version} cannot be read.`);
    return bundle;
  };
  const notify = (follow: Follow) => {
    follow.draft = undefined;
    follow.draftBaseline = undefined;
    clearTimeout(follow.timer);
    follow.timer = setTimeout(() => {
      for (const listener of follow.listeners) listener();
    }, DRAFT_SETTLE_MS);
  };
  const componentsOf = (source: string) =>
    new Set(
      (readBlock<DesignSystemConfig>(source, 'design-system')?.components ?? []).flatMap((entry) =>
        entry.page ? [entry.page] : [],
      ),
    );
  // The root stays subscribed: its view names the component pages and is part of the draft.
  const follow = async (state: Follow, rootId: string): Promise<void> => {
    const page = await openPage(transport, rootId, () => !!state.stopped).catch(() => undefined);
    if (!page?.binding) {
      return;
    }

    if (state.stopped) {
      page.binding.close();
      return;
    }
    const binding = page.binding;
    const seen = (source: string) => {
      if (state.root !== undefined && state.root !== source) notify(state);
      state.root = source;
      state.components = componentsOf(source);
      if (
        state.draft &&
        state.draftBaseline &&
        state.latest &&
        [...state.components].some((id) => state.draftBaseline!.get(id) !== state.latest!.get(id))
      )
        notify(state);
      if (state.latest) baseline(state, state.latest);
    };
    seen(page.source);
    const unsubscribe = binding.subscribe(
      (view) => seen(view.source),
      () => {},
    );
    state.stops.push(() => {
      unsubscribe();
      binding.close();
    });
  };
  // A component the list names for the first time starts from its current revision.
  const baseline = (state: Follow, latest: ReadonlyMap<string, string>) => {
    for (const id of state.components) {
      const revision = latest.get(id);
      if (revision !== undefined && !state.revisions.has(id)) state.revisions.set(id, revision);
    }
  };
  // A component page whose content revision moved since the list last named it changes the draft.
  const revisions = (state: Follow, latest: ReadonlyMap<string, string>) => {
    if (!state.latest && state.draftBaseline === null && state.draft) notify(state);
    state.latest = latest;
    state.heard();
    let moved = false;
    for (const id of state.components) {
      const revision = latest.get(id);
      if (revision === undefined) continue;
      const before = state.revisions.get(id);
      if (before !== undefined && before !== revision) moved = true;
      state.revisions.set(id, revision);
    }
    if (moved) notify(state);
  };
  return {
    release,
    draft(system) {
      const version = shown?.(system);
      if (system === BUILT_IN_SYSTEM) return builtIn();
      if (version) return shownRelease(system, version);
      const follow = follows.get(system);
      if (!follow) {
        let pending = pendingDrafts.get(system);
        if (!pending) {
          pending = compileDraft(transport, system).finally(() => {
            if (pendingDrafts.get(system) === pending) pendingDrafts.delete(system);
          });
          pendingDrafts.set(system, pending);
        }
        return pending;
      }
      // A doc is reused only at the revision it was read at, taken before the read so it is never
      // filed under a later one; a read still running counts, so pages drafting the same system at
      // once read each component once. One read before the list named the page is not kept.
      const docs: ComponentDocs = {
        read: (page, load) => {
          const revision = follow.latest?.get(page);
          const cached = docCache.get(page);
          if (revision !== undefined && cached?.revision === revision) return cached.doc;
          const doc = load();
          if (revision !== undefined) {
            const entry = { revision, doc };
            docCache.set(page, entry);
            const forget = () => {
              if (docCache.get(page) === entry) docCache.delete(page);
            };
            doc.then((value) => value || forget(), forget);
          }
          return doc;
        },
      };
      if (follow.draft) return follow.draft;
      // Without revisions yet, no doc could be kept or reused: wait briefly for the first list.
      const listed =
        follow.latest || !transport.watchPages
          ? Promise.resolve()
          : Promise.race([
              follow.listed,
              new Promise<void>((resolve) => setTimeout(resolve, DRAFT_LIST_WAIT_MS)),
            ]);
      const draft: Promise<DesignSystemBundle> = listed
        .then(() => {
          follow.draftBaseline = follow.latest ? new Map(follow.latest) : null;
          // The live root is already admitted and subscribed by this follow. Reuse its latest
          // source instead of opening the same page a second time for every draft compile.
          const config = follow.root && readBlock<DesignSystemConfig>(follow.root, 'design-system');
          return config
            ? draftOf(transport, system, config, nextVersion(config), docs)
            : compileDraft(transport, system, undefined, docs);
        })
        .catch((error: unknown) => {
          if (follow.draft === draft) follow.draft = undefined;
          throw error;
        });
      follow.draft = draft;
      return draft;
    },
    watch(system, changed) {
      if (system === BUILT_IN_SYSTEM) return () => {};
      let state = follows.get(system);
      if (!state) {
        let heard = () => {};
        const listed = new Promise<void>((resolve) => (heard = resolve));
        const created: Follow = {
          listeners: new Set(),
          stops: [],
          components: new Set(),
          revisions: new Map(),
          listed,
          heard,
        };
        state = created;
        follows.set(system, created);
        void follow(created, system);
        const stopList = transport.watchPages?.((latest) => revisions(created, latest));
        if (stopList) created.stops.push(stopList);
      }
      const active = state;
      active.listeners.add(changed);
      return () => {
        active.listeners.delete(changed);
        if (active.listeners.size) return;
        clearTimeout(active.timer);
        active.stopped = true;
        for (const stop of active.stops) stop();
        follows.delete(system);
      };
    },
  };
}

/** The draft as publish compiles it: the root's config and each component page's block, at the
 * version the next publish makes. Throws `DesignDraftError` naming what is broken. */
/** Component docs a follow already read, by page: reused while the live list names the same
 * revision for that page, so a recompile reads only the pages that moved. */
export interface ComponentDocs {
  /** A component page's doc: one already read (or still being read) is reused, otherwise `load`
   * reads it. */
  read(
    page: string,
    load: () => Promise<ComponentDoc | undefined>,
  ): Promise<ComponentDoc | undefined>;
}
export async function compileDraft(
  transport: PageTransport,
  rootId: string,
  version?: string,
  docs?: ComponentDocs,
): Promise<DesignSystemBundle> {
  const config = await withPage(transport, rootId, async (root) =>
    readBlock<DesignSystemConfig>(root.source, 'design-system'),
  );
  if (!config) throw new DesignDraftError('The design system page has no design-system block.');
  return draftOf(transport, rootId, config, version ?? nextVersion(config), docs);
}
async function draftOf(
  transport: PageTransport,
  rootId: string,
  config: DesignSystemConfig,
  version: string,
  docs?: ComponentDocs,
): Promise<Bundle> {
  for (const entry of config.components)
    if (!entry.page) throw new DesignDraftError(`${entry.tag} has no page.`);
  // A few component pages open at once, in order: one after another is slow for a system with
  // many component pages, and all at once would take more than the door's tunnels.
  const components = Array.from<ComponentDoc | undefined>({ length: config.components.length });
  let next = 0;
  const reader = async () => {
    while (next < config.components.length) {
      const index = next++;
      const entry = config.components[index]!;
      const load = () => withPage(transport, entry.page!, async (page) => pageDoc(page.source));
      const doc = await (docs ? docs.read(entry.page!, load) : load());
      if (!doc) {
        // The first broken page ends the compile: the other readers stop at their next page.
        next = config.components.length;
        throw new DesignDraftError(`The ${entry.tag} page has no component block.`);
      }
      components[index] = doc;
    }
  };
  await Promise.all(Array.from({ length: DRAFT_READS }, reader));
  const read = components as ComponentDoc[];
  try {
    const libraries = await readUserLibraries(transport, rootId, config.userLibraries ?? [], read);
    return await buildBundle(rootId, { ...config, version }, read, sha256Hex, libraries);
  } catch (error) {
    throw error instanceof DesignDraftError
      ? error
      : new DesignDraftError(error instanceof Error ? error.message : String(error));
  }
}

/** The next patch version after the latest release, or the config's own version for the first. */
export function nextVersion(config: DesignSystemConfig): string {
  const latest = config.releases.at(-1)?.version;
  if (!latest) return config.version;
  const [major, minor, patch] = latest.split('.').map(Number);
  return `${major}.${minor}.${patch! + 1}`;
}

/** A component page's examples as its HTML holds them (their one place): each title and the markup
 * its snippet shows. */
export function pageExamples(source: string): { title: string; markup: string }[] {
  const example =
    /<h3>([\s\S]*?)<\/h3>\s*<div [^>]*data-ds-example="[^"]*"[^>]*>[\s\S]*?<div class="docs-snippet"><pre><code>([\s\S]*?)<\/code><\/pre>/g;
  const text = (html: string) =>
    html
      .replace(/&lt;/g, '<')
      .replace(/&gt;/g, '>')
      .replace(/&quot;/g, '"')
      .replace(/&amp;/g, '&')
      .trim();
  return [...source.matchAll(example)].map((match) => ({
    title: text(match[1]!),
    markup: text(match[2]!),
  }));
}

/** A component page's doc as a draft compiles it, or undefined without a component block. */
function pageDoc(source: string): ComponentDoc | undefined {
  const block = readBlock<ComponentDoc>(source, 'component');
  return block && { ...block, examples: pageExamples(source) };
}

/** What a draft compiles from, as one digest: the root's config without releases and version,
 * plus each component page's content revision. Missing revisions make the comparison unknown. */
export async function draftSource(
  config: DesignSystemConfig,
  contents: ReadonlyMap<string, string>,
): Promise<string | undefined> {
  if (config.components.some((entry) => !entry.page || !contents.has(entry.page))) return undefined;
  const { releases: _releases, version: _version, ...draft } = config;
  const pages = config.components.map((entry) => [
    entry.page ?? null,
    entry.page ? (contents.get(entry.page) ?? null) : null,
  ]);
  const libraries =
    config.runtime === '5'
      ? Object.entries(BUILTIN_LIBRARIES).map(([name, { version }]) => ({ name, version }))
      : undefined;
  return `sha256-${await sha256Hex(JSON.stringify({ draft, pages, libraries }))}`;
}

export interface PublishResult {
  pin: string;
  bundle: Bundle;
  /** Pages of the tree that do not follow the draft yet; `pinDesignTree` retries them. */
  unpinned: string[];
}
/** Make every page of a system's tree (but its root, which publish pins itself) follow its draft;
 * a page already following it is not edited. A page that cannot be opened or edited is reported,
 * not fatal: the release is already recorded. */
export async function pinDesignTree(transport: PageTransport, rootId: string): Promise<string[]> {
  const unpinned: string[] = [];
  const visit = async (id: string, depth: number): Promise<void> => {
    let children: string[] = [];
    try {
      children = await withPage(transport, id, async (page) => {
        try {
          const followed = writePin(page.source, rootId);
          if (id !== rootId && page.binding && followed !== page.source)
            await page.binding.edit(followed, page.source);
        } catch {
          unpinned.push(page.title);
        }
        return depth >= TREE_DEPTH ? [] : subpages(page.work);
      });
    } catch {
      unpinned.push(id);
    }
    for (const child of children) await visit(child, depth + 1);
  };
  await visit(rootId, 0);
  return unpinned;
}
/**
 * Publish a version from the open root page: compile its component pages as the draft compiles,
 * attach the bundle to the root page and record the release in its config. Pages lock to it with
 * the returned pin; the system's own tree keeps following the draft.
 */
export async function publishDesignSystem(
  transport: PageTransport,
  rootId: string,
  binding: PageBinding,
  source: string,
  version: string,
  {
    pinTree = true,
    docs,
    contents,
  }: {
    pinTree?: boolean;
    docs?: ComponentDocs;
    /** The live list's content revisions when the compile started, for the release's `source`. */
    contents?: ReadonlyMap<string, string>;
  } = {},
): Promise<PublishResult> {
  const config = readBlock<DesignSystemConfig>(source, 'design-system');
  if (!config) throw new Error('This page has no design-system block.');
  const compiledFrom = contents && (await draftSource(config, contents));
  const bundle = await draftOf(transport, rootId, config, version, docs);
  const files = binding.files;
  if (!files) throw new Error('Files are not available on this page.');
  await files.attachments.settle?.();
  const stored = await files.attachments.upload(
    {
      filename: `${config.prefix}-${version}.json`,
      mediaType: 'application/json',
      bytes: new TextEncoder().encode(JSON.stringify(bundle)),
    },
    files.target(),
    () => {},
  );
  await files.add([stored]);
  const pin = `${rootId}@${version}#${bundle.hash}`;
  const next = {
    ...config,
    version,
    releases: [
      ...config.releases,
      {
        version,
        bundle: bundle.hash,
        attachment: stored.original.descriptor.attachmentId,
        runtime: bundle.runtime,
        at: new Date().toISOString(),
        ...(compiledFrom && { source: compiledFrom }),
      },
    ],
  };
  // The attachment edit kept the source; the config records the release. The tree follows the
  // draft, so a release changes no page's look: it is what a page can lock to.
  await binding.edit(writePin(writeBlock(source, 'design-system', next), rootId), source);
  // A tree made before its pages followed the draft (or a page whose pin was edited) moves to it:
  // the components, the doc pages (they take its CSS) and the section pages. A new system wrote
  // every page following it already (`pinTree: false`).
  return { pin, bundle, unpinned: pinTree ? await pinDesignTree(transport, rootId) : [] };
}

const escape = (text: string) =>
  text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

/** Each example's id within its component: its title as lowercase words joined by hyphens, numbered
 * when two titles meet. A Design point-and-fix anchor names `<component>:<id>` (#5866). */
export function exampleIds<T extends { title: string }>(examples: readonly T[]) {
  const seen = new Map<string, number>();
  return examples.map((example) => {
    const base =
      example.title
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-|-$/g, '') || 'example';
    const count = (seen.get(base) ?? 0) + 1;
    seen.set(base, count);
    return { id: count === 1 ? base : `${base}-${count}`, example };
  });
}

/** A design-system page pins its system, so the frame loads the page runtime, whose Tailwind reset
 * sits above the editorial layer: the docs set their own text with the runtime's utilities. */
const docs = {
  h1: 'text-3xl font-semibold mt-6 mb-3',
  h2: 'text-xl font-semibold mt-10 mb-3',
  block: 'my-3',
  code: 'font-mono text-sm',
  link: 'text-link underline',
  label: 'font-mono text-xs text-secondary mb-2',
};

/** A component page: its block (what publish compiles), then its docs in the tmt GUI docs' own
 * component layout (the Design tab draws their scoped styles for every system): notes, the live
 * examples and the props table. */
export function componentPageSource(
  doc: ComponentDoc & { notes?: string },
  prefix: string,
  presentation?: {
    title: string;
    description?: string;
    usage?: string;
    dos?: readonly (readonly [string, string])[];
  },
) {
  const tag = `${prefix}-${doc.tag}`;
  const rows = Object.entries(doc.props)
    .map(
      ([name, spec]) =>
        `<tr><td><code>${escape(name)}</code></td><td>${escape(spec.enum ? spec.enum.join(' · ') : (spec.type ?? ''))}</td><td>${escape(spec.default ?? '')}</td></tr>`,
    )
    .join('');
  const examples = exampleIds(doc.examples ?? []).map(({ id, example }) => {
    const markup = example.markup.replaceAll('tmt-ui-', `${prefix}-`);
    // The example root holds its label, the live elements and their markup: a comment anywhere in
    // it quotes all three, and the label keeps the quote unique when two examples share markup. Its
    // id is the anchor a point-and-fix link opens the page at.
    const anchor = escape(`${doc.tag}:${id}`);
    return { title: example.title, anchor, markup };
  });
  const drawExample = ({ title, anchor, markup }: (typeof examples)[number], hero = false) =>
    `<section class="docs-variant${hero ? ' docs-hero' : ''}"><h3>${escape(title)}</h3><div id="${anchor}" data-ds-example="${anchor}"><p class="${docs.label} ds-example-label">${anchor}</p><div class="docs-canvas${hero ? ' docs-canvas-hero' : ''}"><div class="docs-scene">${markup}</div></div><div class="docs-snippet"><pre><code>${escape(markup)}</code></pre></div></div></section>`;
  const [hero, ...variants] = examples;
  // The block keeps what publish compiles; the notes and examples live only in the HTML below, so an
  // agent's patch of an example has one place to change.
  const { notes: _notes, examples: _examples, ...compiled } = doc;
  return `${blockHtml('component', compiled)}
<div class="tmt-design-docs"><article class="docs-article">
<h1>${presentation ? escape(presentation.title) : `&lt;${tag}&gt;`}</h1>
${presentation?.description ? `<p class="docs-lead">${escape(presentation.description)}</p>` : ''}
${hero ? drawExample(hero, true) : ''}
${presentation?.usage && hero ? `<h2>Usage</h2><div class="docs-snippet"><pre><code>${escape(hero.markup)}</code></pre></div>` : ''}
<h2>Variants and states</h2>
${variants.map((example) => drawExample(example)).join('\n')}
<h2>Props</h2>
<table class="docs-props"><thead><tr><th scope="col">Prop</th><th scope="col">Values</th><th scope="col">Default</th></tr></thead><tbody>${rows}</tbody></table>
<p>Slots: ${doc.slots.map((slot) => `<code>${escape(slot)}</code>`).join(', ')}</p>
${presentation?.dos?.length ? `<h2>Do and don't</h2><div class="docs-dos">${presentation.dos.map(([kind, text]) => `<div class="docs-do" data-kind="${escape(kind)}"><b>${kind === 'do' ? 'Do' : 'Don’t'}</b><p>${escape(text)}</p></div>`).join('')}</div>` : ''}
<div>${doc.notes ?? ''}</div>
</article></div>`;
}

/** The root page: its config block, then the system's home. */
export function rootPageSource(config: DesignSystemConfig) {
  const component = (entry: DesignSystemConfig['components'][number]) => {
    const name = `<code class="${docs.code}">&lt;${escape(config.prefix)}-${escape(entry.tag)}&gt;</code>`;
    return `<li>${entry.page ? `<a class="${docs.link}" href="/p/${escape(entry.page)}">${name}</a>` : name} · ${escape(entry.status ?? '')}</li>`;
  };
  return `${blockHtml('design-system', config)}
<h1 class="${docs.h1}">${escape(config.name)}</h1>
<p class="${docs.block}">${escape(config.principles?.summary ?? '')}</p>
<p class="${docs.block}">Tag prefix <code class="${docs.code}">${escape(config.prefix)}-</code> · runtime ${escape(config.runtime)}</p>
<h2 class="${docs.h2}">Components</h2>
<ul class="list-disc pl-6 space-y-1">${config.components.map(component).join('')}</ul>
<p class="${docs.block}">Pages that name this system follow its draft. Publish a version to give pages a release they can lock to.</p>`;
}

/** One section of the tmt GUI docs a new system copies: its title and its static doc pages. */
interface DocSection {
  title: string;
  pages: {
    slug: string;
    title: string;
    html: string;
    description?: string;
    usage?: string;
    dos?: [string, string][];
  }[];
}

/** A section page: its title and a link to each of its pages. */
export const sectionSource = (title: string, pages: readonly { id: string; title: string }[]) =>
  `<h1>${escape(title)}</h1>\n<ul>${pages.map((page) => `<li><a href="/p/${escape(page.id)}">${escape(page.title)}</a></li>`).join('')}</ul>`;

/** A template page's source in a new system with `prefix`. */
function templatePageSource(
  section: string,
  doc: DocSection['pages'][number],
  prefix: string,
  live: ReadonlyMap<string, ComponentDoc & { notes?: string }>,
) {
  const component = ['Components', 'Browser components'].includes(section)
    ? live.get(doc.slug)
    : undefined;
  let body = component ? componentPageSource(component, prefix, doc) : doc.html;
  if (section === 'Foundations') {
    body = body.replaceAll('tmt-ui-foundation', `${prefix}-foundation`);
    if (doc.slug === 'colour') {
      const foundation = live.get('foundation');
      if (!foundation) throw new Error('The template has no foundation component.');
      const { notes: _notes, examples: _examples, ...compiled } = foundation;
      // The colour page owns the shared component in a copied system. Its hidden example
      // lets publishing retain a usable sample while the visible page stays the live doc.
      const markup = `<${prefix}-foundation page="colour"></${prefix}-foundation>`;
      body = `${blockHtml('component', compiled)}\n${body}\n<section hidden><h3>Colour</h3><div data-ds-example="foundation:colour"><div class="docs-snippet"><pre><code>${escape(markup)}</code></pre></div></div></section>`;
    }
  }
  if (section === 'Patterns') {
    body = body.replaceAll('tmt-ui-pattern', `${prefix}-pattern`);
    if (doc.slug === 'tabs-row') {
      const pattern = live.get('pattern');
      if (!pattern) throw new Error('The template has no pattern component.');
      const { notes: _notes, examples: _examples, ...compiled } = pattern;
      const markup = `<${prefix}-pattern page="tabs-row"></${prefix}-pattern>`;
      body = `${blockHtml('component', compiled)}\n${body}\n<section hidden><h3>Tabs row</h3><div data-ds-example="pattern:tabs-row"><div class="docs-snippet"><pre><code>${escape(markup)}</code></pre></div></div></section>`;
    }
  }
  return { body, component };
}

/** A page a new system makes; without `source` it starts with its title. */
interface NewPage {
  key: string;
  title: string;
  source?: string;
}

/** The pages in order, split so that each part fits one batch. */
function pageBatches(pages: readonly NewPage[]): NewPage[][] {
  const size = (value: unknown) => new TextEncoder().encode(JSON.stringify(value)).length;
  const frame = size({ titles: [], format: 'html', sources: [] });
  const batches: NewPage[][] = [];
  let bytes = 0;
  for (const page of pages) {
    // Each value and the comma before it.
    const added = size(page.title) + 1 + size(page.source ?? '') + 1;
    const last = batches.at(-1);
    if (last && last.length < CREATE_BATCH && bytes + added <= SUBPAGE_BATCH_BYTES) {
      last.push(page);
      bytes += added;
    } else {
      batches.push([page]);
      bytes = frame + added;
    }
  }
  return batches;
}

/** How far a new system is: `done` of `total` pages written, then publishing. */
export type CreationProgress =
  | { phase: 'creating'; done: number; total: number }
  | { phase: 'pages'; done: number; total: number }
  | { phase: 'publishing' };

/** A new system from the TMT template. `run` makes it; after a failure, `run` again continues
 * from the step that failed and never makes a page twice. */
export interface DesignSystemCreation {
  run(progress?: (state: CreationProgress) => void): Promise<string>;
}

async function designRootParent(transport: PageTransport): Promise<string> {
  const home = await transport.spaceHome();
  const live = home.pages.filter((page) => !page.archived);
  const parent = live.find(isDesignSystemPage) ?? live[0];
  if (!parent) throw new Error('Make a page first: the space has none to start from.');
  return parent.id;
}

/**
 * Make a system from the TMT template (#5866): a new top-level root; the tmt GUI docs as section
 * pages (Foundations, Components, Patterns) with a page each, every component the template carries
 * as a live component page in Components; the root's config with its own name and prefix; then the
 * first version, published so every page draws. Pages are made in ordered batches per parent, each
 * with its content (#8182). Only a section page is written afterwards, `CREATE_WRITES` at a time,
 * because it links to the pages made under it. If a write
 * fails no new one starts, the ones in flight finish, and the error names the page. The steps done
 * are kept, so a retry only does the rest. The template is loaded only here.
 */
export function designSystemCreation(
  transport: PageTransport,
  { name, prefix }: { name: string; prefix: string },
): DesignSystemCreation {
  const made = new Map<string, string>();
  const written = new Set<string>();
  let rootId: string | undefined;
  let rootParentId: string | undefined;
  const operations = new Map<
    string,
    { id: string; uncertain: boolean; childPage?: string; result?: WorkOutcome }
  >();
  const batches = new Map<string, { id: string; uncertain: boolean }>();
  /** The content revision of each page made with its source. */
  const revisions = new Map<string, string>();
  let configured = false;
  let published = false;
  let running: Promise<string> | undefined;
  let reportCreated = () => {};
  const work = async (
    page: Snapshot,
    key: string,
    action: WorkAction,
    body: Record<string, unknown>,
  ): Promise<WorkOutcome> => {
    const binding = page.binding;
    if (!binding?.work) throw new Error('Pages cannot be made here.');
    let operation = operations.get(key);
    if (!operation) {
      operation = { id: crypto.randomUUID(), uncertain: false };
      operations.set(key, operation);
    }
    if (operation.result) return operation.result;
    if (operation.childPage && action === 'subpage.create') {
      await work(page, `${key}:attach`, 'subpage.attach', { pageId: operation.childPage });
      operation.result = { childPage: operation.childPage };
      return operation.result;
    }
    if (operation.uncertain) {
      if (!binding.workStatus) throw new SaveOutcomeUnknown(operation.id);
      try {
        operation.result = await binding.workStatus(operation.id);
        return operation.result;
      } catch (error) {
        if (error instanceof SaveRefused) {
          if (error.childPage) operation.childPage = error.childPage;
          else operations.delete(key);
          throw error;
        }
        if (!(error instanceof SaveNotApplied)) throw error;
        operation.uncertain = false;
      }
    }
    try {
      operation.result = await binding.work(action, body, operation.id);
      return operation.result;
    } catch (error) {
      if (error instanceof SaveOutcomeUnknown) operation.uncertain = true;
      if (error instanceof SaveRefused) {
        if (error.childPage) operation.childPage = error.childPage;
        else operations.delete(key);
      }
      throw error;
    }
  };
  const createChunk = async (
    parent: Snapshot,
    batchKey: string,
    pages: readonly NewPage[],
  ): Promise<string[]> => {
    if (pages.every(({ key }) => made.has(key))) return pages.map(({ key }) => made.get(key)!);
    const binding = parent.binding;
    if (!binding?.subpageBatch || !binding.subpageBatchStatus)
      throw new Error('Pages cannot be made in a batch here.');
    let batch = batches.get(batchKey);
    if (!batch) {
      batch = { id: crypto.randomUUID(), uncertain: false };
      batches.set(batchKey, batch);
    }
    const collect = (entries: readonly SubpageBatchEntry[]) => {
      for (const [index, entry] of entries.entries()) {
        const page = pages[index];
        if (!page) throw new Error('The page batch returned too many entries.');
        const previous = made.get(page.key);
        if (previous && previous !== entry.childPage)
          throw new Error('The page batch returned a different page.');
        if (!previous) {
          made.set(page.key, entry.childPage);
          reportCreated();
        }
        if (page.source !== undefined && entry.contentRevision !== undefined)
          revisions.set(entry.childPage, entry.contentRevision);
      }
    };
    try {
      let result = batch.uncertain ? await binding.subpageBatchStatus(batch.id) : undefined;
      if (result) {
        collect(result.entries);
        if (result.state === 'running') throw new SaveOutcomeUnknown(batch.id);
        batch.uncertain = false;
      }
      if (!result || result.state === 'absent') {
        const sources = pages.map(({ source }) => source);
        result = await binding.subpageBatch(batch.id, {
          titles: pages.map(({ title }) => title),
          format: 'html',
          ...(sources.every((source) => source !== undefined) && { sources }),
        });
        collect(result.entries);
      }
      if (result.state === 'running') throw new SaveOutcomeUnknown(batch.id);
      if (result.state === 'rejected')
        throw new SaveRefused(
          result.code ?? 'COLAB_UNAVAILABLE',
          result.message ?? '',
          result.conflicts,
          result.childPage,
          result.findings,
          result.reason,
        );
      if (result.state !== 'committed' || result.entries.length !== pages.length)
        throw new SaveOutcomeUnknown(batch.id);
      return pages.map(({ key }) => made.get(key)!);
    } catch (error) {
      if (error instanceof SaveOutcomeUnknown) batch.uncertain = true;
      throw error;
    }
  };
  const createMany = async (
    parent: Snapshot,
    batchKey: string,
    pages: readonly NewPage[],
  ): Promise<string[]> => {
    const created: string[] = [];
    for (const [index, chunk] of pageBatches(pages).entries())
      created.push(...(await createChunk(parent, `${batchKey}:${index}`, chunk)));
    return created;
  };
  const write = (id: string, source: string) =>
    withPage(transport, id, async (page) => {
      if (page.source !== source) await page.binding!.edit(source, page.source);
    });
  const attempt = async (progress: (state: CreationProgress) => void) => {
    const [{ default: template }, { default: sections }] = await Promise.all([
      import('../../../../../design/systems/tmt-gui/generated/template.json'),
      import('../../../../../design/systems/tmt-gui/generated/pages.json'),
    ]);
    const { system, components } = template as unknown as {
      system: DesignSystemConfig;
      components: (ComponentDoc & { notes?: string })[];
    };
    const live = new Map(components.map((doc) => [doc.tag, doc]));
    const totalCreated = (sections as DocSection[]).reduce(
      (total, section) => total + 1 + section.pages.length,
      0,
    );
    reportCreated = () => progress({ phase: 'creating', done: made.size, total: totalCreated });
    reportCreated();
    if (!rootId) {
      rootParentId ??= await designRootParent(transport);
      rootId = await withPage(transport, rootParentId, async (page) => {
        const created = await work(page, 'root:create', 'subpage.create', {
          title: name,
          format: 'html',
        });
        if (!created.childPage) throw new Error('The design system page was not made.');
        await work(page, 'root:detach', 'subpage.detach', { pageId: created.childPage });
        return created.childPage;
      });
    }
    const root = rootId;
    const entries: DesignSystemConfig['components'] = [];
    const contents = new Map<string, string>();
    const sources: { id: string; title: string; source: string }[] = [];
    let foundationPage: string | undefined;
    let patternPage: string | undefined;
    await withPage(transport, root, async (rootPage) => {
      if (!rootPage.binding?.work) throw new Error('The design system page cannot hold sub-pages.');
      const sectionList = sections as DocSection[];
      const sectionIds = await createMany(
        rootPage,
        'sections',
        sectionList.map((section) => ({ key: section.title, title: section.title })),
      );
      for (const [sectionIndex, section] of sectionList.entries()) {
        const sectionId = sectionIds[sectionIndex]!;
        const listed: { id: string; title: string }[] = [];
        await withPage(transport, sectionId, async (sectionPage) => {
          const docs = section.pages.map((doc) => {
            const { body, component } = templatePageSource(section.title, doc, prefix, live);
            return {
              key: `${section.title}/${doc.slug}`,
              title: doc.title,
              slug: doc.slug,
              source: writePin(body, root),
              component,
            };
          });
          const pageIds = await createMany(sectionPage, `section:${section.title}`, docs);
          for (const [docIndex, doc] of docs.entries()) {
            const { component, source } = doc;
            const id = pageIds[docIndex]!;
            if (section.title === 'Foundations' && doc.slug === 'colour') foundationPage = id;
            if (section.title === 'Patterns' && doc.slug === 'tabs-row') patternPage = id;
            if (component) entries.push({ page: id, tag: component.tag, status: 'stable' });
            listed.push({ id, title: doc.title });
            contents.set(id, source);
          }
        });
        sources.push({
          id: sectionId,
          title: section.title,
          source: writePin(sectionSource(section.title, listed), root),
        });
      }
    });
    if (!foundationPage) throw new Error('The template has no colour foundation page.');
    entries.push({ page: foundationPage, tag: 'foundation', status: 'stable' });
    if (!patternPage) throw new Error('The template has no tabs pattern page.');
    entries.push({ page: patternPage, tag: 'pattern', status: 'stable' });
    // Each write holds its own page connection: with a follow's root and the open page, a tab
    // stays well inside the door's 16 page tunnels.
    const total = sources.length;
    const report = () => progress({ phase: 'pages', done: written.size, total });
    report();
    let next = 0;
    let failed: Error | undefined;
    const writer = async () => {
      while (!failed && next < sources.length) {
        const page = sources[next++]!;
        if (written.has(page.id)) continue;
        try {
          await write(page.id, page.source);
          written.add(page.id);
          report();
        } catch (error) {
          failed ??= new Error(
            `The ${page.title} page was not written: ${error instanceof Error ? error.message : String(error)}`,
          );
        }
      }
    };
    await Promise.all(Array.from({ length: CREATE_WRITES }, writer));
    if (failed) throw failed;
    // The component pages hold what they were made with: the first version compiles from it. So does
    // the first draft, which reads a doc again only when the page list names another revision.
    const madeDocs = new Map<string, ComponentDoc>();
    const read = docsRead(transport);
    for (const { page } of entries) {
      const doc = page && pageDoc(contents.get(page)!);
      if (!page || !doc) continue;
      madeDocs.set(page, doc);
      const revision = revisions.get(page);
      if (revision !== undefined && !read.has(page))
        read.set(page, { revision, doc: Promise.resolve(doc) });
    }
    const writtenDocs: ComponentDocs = {
      read: async (page, load) => madeDocs.get(page) ?? load(),
    };
    progress({ phase: 'publishing' });
    await withPage(transport, root, async (rootPage) => {
      if (!configured) {
        const config: DesignSystemConfig = {
          ...system,
          id: root,
          name,
          prefix,
          components: entries,
          releases: [],
        };
        const source = rootPageSource(config);
        if (rootPage.source !== source) await rootPage.binding!.edit(source, rootPage.source);
        configured = true;
      }
    });
    if (!published) {
      await withPage(transport, root, async (rootPage) => {
        const config = readBlock<DesignSystemConfig>(rootPage.source, 'design-system')!;
        await publishDesignSystem(
          transport,
          root,
          rootPage.binding!,
          rootPage.source,
          nextVersion(config),
          { pinTree: false, docs: writtenDocs },
        );
      });
      published = true;
    }
    await markDesignPages(transport, [root, ...made.values()]);
    return root;
  };
  return {
    run(progress = () => {}) {
      running ??= attempt(progress).finally(() => {
        running = undefined;
      });
      return running;
    },
  };
}

/** The root page of a new system, top level: made under an existing system (or the first page) and
 * detached from it at once. */
export async function newRoot(transport: PageTransport, name: string): Promise<string> {
  const parent = await designRootParent(transport);
  return withPage(transport, parent, async (page) => {
    if (!page.binding?.work) throw new Error('Pages cannot be made here.');
    const created = await page.binding.work('subpage.create', { title: name, format: 'html' });
    if (!created.childPage) throw new Error('The design system page was not made.');
    await page.binding.work('subpage.detach', { pageId: created.childPage });
    return created.childPage;
  });
}

/** One page of a system's tree, as the Design tab's left nav lists it. */
export interface DesignTreeNode {
  id: string;
  title: string;
  /** The page's data-block kind; `page` for a docs page with no block; `section` for a built-in
   * heading that groups pages and is not a page itself. */
  kind: BlockKind | 'page' | 'section';
  /** A component page's tag without the system prefix, shown beside its title. */
  tag?: string;
  /** A built-in tree page's docs path (`components/button`; the root is ''). */
  key?: string;
  children: DesignTreeNode[];
}
/** A design system as the Design tab's switcher and header show it. */
export interface DesignSystemEntry {
  id: string;
  name: string;
  prefix: string;
  /** The latest published version; absent before the first publish. */
  version?: string;
  /** The version the next Publish makes. */
  next: string;
  config: DesignSystemConfig;
  /** The root page and the pages under it, in the root's sub-page order. */
  tree: DesignTreeNode;
  /** The built-in tmt GUI, drawn from what this build ships (design-built-in.ts). */
  builtIn?: true;
}
const TREE_DEPTH = 4;
/** What the owner list already says about a tree: titles, archived pages, and each page's listed
 * sub-pages in order where its summary is fresh and names all of them. */
interface TreeFacts {
  titles: ReadonlyMap<string, string>;
  archived: ReadonlySet<string>;
  /** A page's sub-pages from the list; absent where the list cannot say (no fresh summary, or a
   * sub-page whose own summary does not name its parent yet), so that page is opened instead. */
  children: ReadonlyMap<string, readonly string[]>;
  /** The component tag of each page the system's config lists, by page. */
  tags: ReadonlyMap<string, string>;
}
function treeFacts(home: SpaceHome, tags: ReadonlyMap<string, string> = new Map()): TreeFacts {
  const archived = new Set(home.pages.filter((page) => page.archived).map((page) => page.id));
  const listed = new Map<string, { id: string; index: number }[]>();
  for (const page of home.pages) {
    const parent = page.summary?.parent;
    if (!parent || page.archived) continue;
    const rows = listed.get(parent.page) ?? [];
    rows.push({ id: page.id, index: parent.index });
    listed.set(parent.page, rows);
  }
  const children = new Map<string, string[]>();
  for (const page of home.pages) {
    if (!page.summary) continue;
    const rows = (listed.get(page.id) ?? []).sort((a, b) => a.index - b.index);
    // `work.total` counts the page's sub-pages that are not archived: the list names them all.
    if (rows.length === (page.summary.work?.total ?? 0))
      children.set(
        page.id,
        rows.map((row) => row.id),
      );
  }
  return {
    // A title the list has no cached plaintext for comes from the page itself.
    titles: new Map(
      home.pages.flatMap((page) => (page.titleMissing ? [] : [[page.id, page.title] as const])),
    ),
    archived,
    children,
    tags,
  };
}
const configTags = (config: DesignSystemConfig) =>
  new Map(config.components.flatMap((entry) => (entry.page ? [[entry.page, entry.tag]] : [])));
/** A page's place in its system's tree. Where the owner list names a page's sub-pages, the page is
 * not opened: its kind and tag come from the system's config. Otherwise it is opened, one page at
 * a time like publish: a new system's ~50 pages opened at once trip the sync server's capacity
 * limits (503/429). */
async function treeOf(
  transport: PageTransport,
  page: Snapshot,
  facts: TreeFacts,
  depth: number,
): Promise<DesignTreeNode> {
  const component = readBlock<ComponentDoc>(page.source, 'component');
  const kind: DesignTreeNode['kind'] = readBlock(page.source, 'design-system')
    ? 'design-system'
    : component
      ? 'component'
      : 'page';
  return {
    id: page.id,
    title: facts.titles.get(page.id) ?? page.title,
    kind,
    ...(component?.tag && { tag: component.tag }),
    children:
      depth < TREE_DEPTH ? await childrenOf(transport, subpages(page.work), facts, depth) : [],
  };
}
async function childrenOf(
  transport: PageTransport,
  ids: readonly string[],
  facts: TreeFacts,
  depth: number,
): Promise<DesignTreeNode[]> {
  const children: DesignTreeNode[] = [];
  for (const child of ids) {
    if (facts.archived.has(child)) continue;
    const listed = facts.children.get(child);
    const title = facts.titles.get(child);
    const tag = facts.tags.get(child);
    children.push(
      listed && title !== undefined
        ? {
            id: child,
            title,
            kind: tag ? 'component' : 'page',
            ...(tag && { tag }),
            children:
              depth + 1 < TREE_DEPTH ? await childrenOf(transport, listed, facts, depth + 1) : [],
          }
        : await withPage(transport, child, (sub) => treeOf(transport, sub, facts, depth + 1)),
    );
  }
  return children;
}
function entryOf(id: string, config: DesignSystemConfig, tree: DesignTreeNode): DesignSystemEntry {
  return {
    id,
    name: config.name,
    prefix: config.prefix,
    ...(config.releases.at(-1) && { version: config.releases.at(-1)!.version }),
    next: nextVersion(config),
    config,
    tree,
  };
}

export interface DesignSystemList {
  systems: DesignSystemEntry[];
  /** Titles of design-system pages that could not be read, so a system is never silently missing. */
  unreadable: string[];
}
/** The space's design systems: the design-system pages whose block is a config. Every page of a
 * tree holds the project, so pages are opened one at a time and a page already read as part of a
 * found tree is never opened again as a candidate root (a burst of opens is what a serve throttles). */
export async function listDesignSystems(
  transport: PageTransport,
  signal?: AbortSignal,
): Promise<DesignSystemList> {
  const home = await transport.spaceHome(signal);
  // An archived page (a built-in page whose docs entry is gone, say) keeps its threads but leaves
  // the tree.
  const listed = treeFacts(home);
  const seen = new Set<string>();
  const systems: DesignSystemEntry[] = [];
  const failed: { id: string; title: string }[] = [];
  // A root is made top level: pages the list names as top level are tried first, then pages it
  // cannot place, and pages under a parent last. By then the trees found have named most pages,
  // so those are not opened again as candidates.
  const candidates = home.pages.filter((page) => isDesignSystemPage(page) && !page.archived);
  const placed = (page: PageSummary) => (!page.summary ? 1 : page.summary.parent ? 2 : 0);
  for (const page of candidates.sort((a, b) => placed(a) - placed(b))) {
    signal?.throwIfAborted();
    if (seen.has(page.id)) continue;
    try {
      const entry = await withPage(transport, page.id, async (root) => {
        const config = readBlock<DesignSystemConfig>(root.source, 'design-system');
        return (
          config &&
          entryOf(
            root.id,
            config,
            await treeOf(transport, root, { ...listed, tags: configTags(config) }, 0),
          )
        );
      });
      seen.add(page.id);
      if (entry) {
        for (const id of treeIds(entry.tree)) seen.add(id);
        systems.push(entry);
      }
    } catch (error) {
      if (signal?.aborted) throw error;
      failed.push(page);
    }
  }
  // A page that failed as a candidate but was then read inside a found tree is not missing.
  return {
    systems,
    unreadable: failed.filter((page) => !seen.has(page.id)).map((page) => page.title),
  };
}

/** Mark a system's pages as design-system pages with the reserved project, keeping each page's
 * other projects. */
export async function markDesignPages(transport: PageTransport, ids: readonly string[]) {
  const management = transport.management;
  if (!management) throw new Error('Only the owner can make a design system.');
  const home = await transport.spaceHome();
  const projects = new Map(home.pages.map((page) => [page.id, page.projects ?? []]));
  // A request lists at most PROJECT_REQUEST_PAGES pages, in ID order.
  const sorted = [...ids].sort();
  for (let start = 0; start < sorted.length; start += PROJECT_REQUEST_PAGES)
    await management.setProjects(
      sorted.slice(start, start + PROJECT_REQUEST_PAGES).map((pageId) => ({
        pageId,
        projects: [...new Set([...(projects.get(pageId) ?? []), DESIGN_PROJECT])],
      })),
    );
}
const treeIds = (node: DesignTreeNode): string[] => [node.id, ...node.children.flatMap(treeIds)];

/** Make a design system from the TMT template as its own top-level tree, every page marked. */
export function createDesignSystem(
  transport: PageTransport,
  system: { name: string; prefix: string },
): Promise<string> {
  return designSystemCreation(transport, system).run();
}

/** Bring an existing system root (one made before the Design tab) into the Design tab. Its pages
 * keep their place; only the project is added. */
export async function adoptDesignSystem(transport: PageTransport, rootId: string): Promise<void> {
  const home = await transport.spaceHome();
  const tree = await withPage(transport, rootId, async (root) => {
    if (!readBlock(root.source, 'design-system'))
      throw new Error('This page is not a design system.');
    // Every page is opened: a page made before the Design tab may not be in the config yet.
    return treeOf(transport, root, { ...treeFacts(home), children: new Map() }, 0);
  });
  await markDesignPages(transport, treeIds(tree));
}

/** Publish the system's next version from the Design header. */
export async function publishNext(
  transport: PageTransport,
  rootId: string,
  contents?: ReadonlyMap<string, string>,
): Promise<PublishResult & { version: string }> {
  return withPage(transport, rootId, async (root) => {
    const config = readBlock<DesignSystemConfig>(root.source, 'design-system');
    if (!config) throw new Error('This page is not a design system.');
    if (!root.binding) throw new Error('This design system cannot be published here.');
    const version = nextVersion(config);
    return {
      ...(await publishDesignSystem(transport, rootId, root.binding, root.source, version, {
        contents,
      })),
      version,
    };
  });
}
