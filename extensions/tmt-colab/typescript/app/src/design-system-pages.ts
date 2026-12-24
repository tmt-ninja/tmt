import { builtIn, BUILT_IN_SYSTEM } from './design-system.js';
import type { attachment } from '@tmt/colab-client';
import { sha256Hex as digestBytes } from './sha256.js';
import {
  buildBundle,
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
} from '../../../../../design/systems/compiler.mjs';
import {
  DesignDraftError,
  DesignLibraryUnavailable,
  type DesignSystemBundle,
  type DesignSystemLock,
  type DesignSystemSource,
} from './design-system.js';
import type { PageSnapshot, PageSummary, PageTransport, SpaceHome } from './transport.js';
import { DESIGN_SYSTEM_PROJECT } from './projects.js';
export { BUILT_IN_SYSTEM } from './design-system.js';

/*
 * Design systems as ordinary pages (#5821, epic #5866): the root page holds the
 * DesignSystemConfig and each component page its definition, in a JSON data block whose
 * `data-tmt-ds` names the page's kind; the page body is the docs. A release is an ordinary
 * attachment of the root page. Nothing here needs a new record kind or serve route.
 *
 * Each system is its own top-level page tree that the Design tab shows: the owner makes its root
 * with `page.new`, so an empty space can hold one. Every page of it holds the reserved, never-shown
 * owner-store project `tmt:design-system` (colab-v1: Projects), which is how the Colab list, the
 * Design tab and `tmt colab design` all find design-system pages without reading sources.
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

export const sha256Hex = async (text: string) =>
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
export async function readyFiles(page: Snapshot) {
  const files = page.binding?.files;
  if (!files) throw new Error('This page cannot read its files here.');
  await files.attachments.settle?.();
  return files;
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
export const docsRead = (transport: PageTransport) => {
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
export async function draftOf(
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
export function pageDoc(source: string): ComponentDoc | undefined {
  const block = readBlock<ComponentDoc>(source, 'component');
  return block && { ...block, examples: pageExamples(source) };
}
