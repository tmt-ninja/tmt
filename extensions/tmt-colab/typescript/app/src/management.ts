import {
  binary,
  decimal,
  encodeBinary,
  equal,
  exactKeys,
  generatedId,
  idList,
  managementInput,
  payload,
  requireValue,
  SPACE_SCOPE_PAGE,
  sign,
  strictJson,
  text,
} from '@tmt/colab-client';
import type { statement } from '@tmt/colab-client';
import { Admission, applyLifecycle, type Lifecycle } from './admission.js';
import { validPins } from './project-pins.js';
import { Frames } from './frames.js';
import {
  discover,
  validateProjectOrder,
  type ProjectOrder,
  type Bootstrap,
  type PageInfo,
} from './bootstrap.js';
import {
  projectNameError,
  PROJECT_REQUEST_PAGES,
  type ProjectChange,
  type ProjectManage,
} from './projects.js';
import {
  jsonResponse,
  responseBytes,
  verifyRegistration,
  type Registration,
} from './registration.js';
import { GuestRefused, guestView, type GuestPort } from './guest-port.js';
import { ShareRefused, shareView, type SharePort } from './share-port.js';
import { storagePort, type StoragePort } from './storage-usage.js';
import { readTemplates, type TemplateListing } from './templates.js';

export interface Recipient {
  id: string;
  role: payload.Role;
  pages: string[];
}
/** Policy is what the signed log decides; display-only projects are not part of it. */
export interface Policy extends Omit<PageInfo, 'projects'> {
  retentionDays: number | null;
  deleted: boolean;
}
export interface ManagementView {
  page: Policy;
  /** The owner's root public key, encoded; it is the root of every reader link. */
  root: string;
  revision: string;
  ownerMember: string;
  members: Recipient[];
  links: Recipient[];
}
export type Selection =
  | { operation: 'page.share'; value: { pageId: string; mode: PageInfo['sharing'] } }
  | { operation: 'page.history'; value: payload.Values['page.history'] }
  | { operation: 'epoch.advance'; value: { pageId: string } }
  | { operation: 'retention.set'; value: payload.Values['retention.set'] }
  | { operation: 'page.archive' | 'page.unarchive' | 'page.delete'; value: { pageId: string } }
  | { operation: 'link.add'; value: LinkSelection }
  | {
      operation: 'link.remove';
      value: { linkId: string; pages: string[]; replacement: LinkSelection | null };
    };
export interface LinkSelection {
  linkId: string;
  role: payload.Role;
  pages: string[];
  seed: string;
}
export interface Pending {
  readonly body: string;
  readonly id: string;
  readonly page: string;
  readonly context: Readonly<Policy>;
  readonly operation: Selection['operation'];
  readonly expiresAt: number;
  readonly expectedRevision: string;
  readonly artifact?: {
    readonly linkId: string;
    readonly seed: string;
    readonly space: string;
    readonly root: string;
    readonly role: payload.Role;
  };
}
export interface Acknowledgment {
  operationId: string;
  membershipHead: { revision: string; statementHash: string };
  storage?: 'freed' | 'pending' | 'unsupported' | 'unknown';
  storageHint?: string;
}
export type OrderMove = {
  revision: number;
  item: string;
  position: 'last' | 'unrank' | { before: string };
};
export interface OrderResult {
  projectOrder: ProjectOrder;
  conflict: boolean;
}

export interface ManagementPort {
  readonly storage?: StoragePort;
  /** One person on one page (#8764); absent on a space that takes no guests. */
  readonly guests?: GuestPort;
  /** Absent where this Colab cannot share a page by address. */
  readonly shares?: SharePort;
  read(page: string, signal?: AbortSignal): Promise<ManagementView>;
  prepare(view: ManagementView, selection: Selection): Promise<Pending>;
  send(pending: Pending): Promise<Acknowledgment>;
  verify(pending: Pending, ack: Acknowledgment, signal?: AbortSignal): Promise<ManagementView>;
  /** One display-only `page.projects` request: no view, revision or verification (contract: Projects). */
  setProjects(changes: readonly ProjectChange[]): Promise<void>;
  /** One display-only `project.manage` request: create, rename or delete a project, no page named. */
  manageProject(change: ProjectManage): Promise<void>;
  workOrder?(name: string, move?: OrderMove): Promise<OrderResult>;
  /** One display-only `page.pin` request: pin or unpin a page, no view or revision (contract: Pins). */
  setPinned(pageId: string, pinned: boolean): Promise<void>;
  /** One `page.new` (#5076): the owner creates a page with its optional work fields and answers its ID. A
   * resend of the same `request` finds the page it made. */
  newPage(request: NewPageRequest): Promise<string>;
  /** One `template.default` (#5077): the serving machine's default template; `null` is `starter`.
   * Answers the name of the default now. */
  setDefaultTemplate(template: string | null): Promise<string>;
  /** The owner's templates and the serving machine's default (`GET /api/templates`). */
  readTemplates(signal?: AbortSignal): Promise<TemplateListing>;
  /** The agents this machine's Remote lists, for a new page's creator; absent without Remote. */
  agents?(): Promise<{ id: string; name: string }[]>;
}
/** A browser's new page: the template and nothing it brings. `operationId` names the page. */
export class ParentNotAttached extends Error {
  constructor(readonly pageId: string) {
    super('PARENT_NOT_ATTACHED');
  }
}

export interface NewPageRequest {
  kind?: 'blocks' | 'html';
  team?: string;
  parentPageId?: string;
  owner?: { id: string; name: string };
  operationId: string;
  title: string;
  /** Absent: a page of blocks (#6707). */
  template?: string;
  /** The project the page starts in (#6707). */
  project?: string;
  creator?: { agent: { id: string; name: string } };
}
/** The page a `page.new` operation names (contract: `page.new`): SHA-256 over the domain, the space
 * and the operation ID, its first 16 bytes as a version 4 UUID; the owner refuses any other. */
export async function newPageId(space: string, operationId: string): Promise<string> {
  const bytes = new TextEncoder().encode(`tmt-colab/page-new/v1\0${space}\0${operationId}`);
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)).slice(0, 16);
  digest[6] = (digest[6] & 15) | 64;
  digest[8] = (digest[8] & 63) | 128;
  const hex = [...digest].map((b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
/** A refused management request: the owner socket answers with the bare code as text (contract:
 * the management socket's unsuccessful response body); a JSON `{code}` reads the same. */
function refusal(bytes: Uint8Array): { code: string } {
  const body = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  if (/^[A-Z_]{1,32}$/.test(body)) return { code: body };
  const parsed = JSON.parse(body) as unknown;
  exactKeys(parsed, ['code']);
  return parsed as { code: string };
}

export class ManagementError extends Error {
  constructor(
    readonly code: string,
    cause?: Error,
  ) {
    super(code, cause ? { cause } : undefined);
  }
}

/** Keep unexpected failures diagnosable without retaining request or response data. */
export function managementFailure(error: unknown, prepared: boolean): ManagementError {
  if (error instanceof ManagementError) return error;
  const safe = (value: string) =>
    value
      .replace(/(?:https?:\/\/|\/)[^\s]+/g, '[redacted]')
      .replace(/[A-Za-z0-9_+/=-]{24,}/g, '[redacted]')
      .slice(0, 256);
  const cause = new Error(error instanceof Error ? safe(error.message) : 'Unexpected exception');
  cause.name = error instanceof Error ? safe(error.name) : 'UnknownError';
  return new ManagementError(prepared ? 'UNKNOWN' : 'INVALID', cause);
}

/** What the signed statements of one page set, by last write; absent where none speaks. */
type PageFacts = Partial<Pick<Policy, 'sharing' | 'epoch' | 'history' | 'retentionDays'>>;

/** One pass over an admitted owner chain: the space's members and links, and the policy facts and
 * lifecycle of each page asked for. */
function foldLog(log: readonly statement.Verified[], pages: ReadonlySet<string>) {
  requireValue(log.length > 0);
  const members = new Map<string, Recipient>(),
    links = new Map<string, Recipient>(),
    facts = new Map<string, PageFacts>(),
    lifecycles = new Map<string, Lifecycle>();
  for (const id of pages) {
    facts.set(id, {});
    lifecycles.set(id, { archived: false, deleted: false });
  }
  for (const { payload: p } of log) {
    switch (p.operation) {
      case 'member.add':
        members.set(p.value.memberId, {
          id: p.value.memberId,
          role: p.value.role,
          pages: [...p.value.pages],
        });
        break;
      case 'member.remove':
        members.delete(p.value.memberId);
        break;
      case 'member.role': {
        const m = members.get(p.value.memberId);
        requireValue(m !== undefined);
        m.role = p.value.role;
        break;
      }
      case 'link.add':
        links.set(p.value.linkId, {
          id: p.value.linkId,
          role: p.value.role,
          pages: [...p.value.pages],
        });
        break;
      case 'link.remove':
        links.delete(p.value.linkId);
        break;
      case 'page.share': {
        const page = facts.get(p.value.pageId);
        if (page) {
          page.sharing = p.value.mode;
          page.epoch = p.value.epoch;
        }
        break;
      }
      case 'page.history': {
        const page = facts.get(p.value.pageId);
        if (page) page.history = p.value.mode;
        break;
      }
      case 'epoch.advance': {
        const page = facts.get(p.value.pageId);
        if (page) page.epoch = p.value.epoch;
        break;
      }
      case 'retention.set': {
        const page = facts.get(p.value.pageId);
        if (page) page.retentionDays = p.value.days;
        break;
      }
      case 'page.archive':
      case 'page.unarchive':
      case 'page.delete': {
        const lifecycle = lifecycles.get(p.value.pageId);
        if (lifecycle) applyLifecycle(lifecycle, p.operation);
        break;
      }
    }
  }
  return { members, links, facts, lifecycles, head: log[log.length - 1].head };
}

function policyOf(page: Omit<PageInfo, 'projects'>, fold: ReturnType<typeof foldLog>): Policy {
  return {
    ...page,
    sharing: 'private',
    history: 'shared',
    retentionDays: 30,
    ...(fold.lifecycles.get(page.pageId) ?? { archived: false, deleted: false }),
    ...fold.facts.get(page.pageId),
  };
}

/** Only an admitted contiguous owner chain supplies policy and assignments. */
export function project(
  page: Omit<PageInfo, 'projects'>,
  log: readonly statement.Verified[],
  root: Uint8Array,
): ManagementView {
  const fold = foldLog(log, new Set([page.pageId]));
  return {
    page: policyOf(page, fold),
    root: encodeBinary(root),
    revision: String(fold.head.revision),
    ownerMember: fold.head.ownerMember.id,
    members: [...fold.members.values()].filter(
      (m) => m.id === fold.head.ownerMember.id || m.pages.includes(page.pageId),
    ),
    links: [...fold.links.values()].filter((m) => m.pages.includes(page.pageId)),
  };
}

/** The policy of each page in `pages`, from one pass over the chain rather than one per page.
 * Each is what [`project`] reports for that page. With no page the chain is not read: an empty
 * space, or Home while the last page's deletion is unconfirmed, may have none to give. */
export function projectPolicies(
  pages: readonly Omit<PageInfo, 'projects'>[],
  log: readonly statement.Verified[],
): Map<string, Policy> {
  if (!pages.length) return new Map();
  const fold = foldLog(log, new Set(pages.map((page) => page.pageId)));
  return new Map(pages.map((page) => [page.pageId, policyOf(page, fold)]));
}

/** Stop after membership admission. Content, wraps and baselines never enter a decoder. */
export async function managementLog(
  mount: URL,
  boot: Bootstrap,
  page: PageInfo,
  registration: Registration,
  signal?: AbortSignal,
): Promise<readonly statement.Verified[]> {
  const a = new Admission(boot.space, page.pageId, page.epoch, boot.owner, registration);
  await a.restore();
  return new Promise((resolve, reject) => {
    const url = new URL('sync', mount);
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(registration.syncUrl ?? url, 'colab-sync-v2');
    socket.binaryType = 'arraybuffer';
    let stopped = false,
      started = false,
      queued = 0;
    let tasks = Promise.resolve();
    const finish = (error?: Error) => {
      if (stopped) return;
      stopped = true;
      clearTimeout(timer);
      frames.close();
      signal?.removeEventListener('abort', abort);
      socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null;
      socket.close();
      if (error) reject(error);
      else resolve(a.statements());
    };
    const frames = new Frames(a);
    const abort = () => finish(new ManagementError('UNAVAILABLE'));
    const timer = setTimeout(() => finish(new ManagementError('UNAVAILABLE')), 10_000);
    const send = (type: string, fields: Record<string, unknown>) =>
      socket.send(
        JSON.stringify({
          version: 1,
          type,
          space: boot.space,
          page: page.pageId,
          epoch: page.epoch,
          ...fields,
        }),
      );
    socket.onopen = () => {
      if (socket.protocol !== 'colab-sync-v2') return finish(new ManagementError('INVALID'));
      send('hello', {
        device: registration.deviceId,
        membershipRevision: a.head?.revision.toString() ?? '0',
        cursors: [],
      });
    };
    socket.onmessage = (event) => {
      if (stopped) return;
      // Chunk bytes arrive as binary messages (#5876).
      const raw: string | Uint8Array =
        event.data instanceof ArrayBuffer ? new Uint8Array(event.data) : event.data;
      const size = typeof raw === 'string' ? text(raw).length : raw.length;
      if (
        (typeof raw !== 'string' && !(raw instanceof Uint8Array)) ||
        size > 64 * 1024 ||
        ++queued > 8
      )
        return finish(new ManagementError('CAPACITY'));
      tasks = tasks
        .then(async () => {
          if (stopped) return;
          const frame = frames.receive(raw);
          if (!frame) {
            send('ack', { cursors: [] });
            return;
          }
          const v = frame;
          requireValue(
            frame.version === 1 &&
              frame.space === boot.space &&
              frame.page === page.pageId &&
              frame.epoch === page.epoch,
          );
          if (frame.type === 'error') {
            exactKeys(frame, ['version', 'type', 'space', 'page', 'epoch', 'code']);
            throw new ManagementError(String(frame.code));
          }
          const keys = [
            'version',
            'type',
            'space',
            'page',
            'epoch',
            'streams',
            'more',
            started ? 'membership' : 'membershipHead',
          ];
          if (!started) {
            keys.push('baseline');
            if (Object.hasOwn(frame, 'baselineObject')) keys.push('baselineObject');
          }
          exactKeys(v, keys);
          requireValue(
            v.type === 'catchup' &&
              Array.isArray(v.streams) &&
              v.streams.length === 0 &&
              v.more === true,
          );
          const membership = started ? v.membership : v.membershipHead;
          await a.membership(membership, !started);
          started = true;
          if (stopped) return;
          requireValue(
            membership !== null && typeof membership === 'object' && 'more' in membership,
          );
          if (!membership.more) {
            requireValue(a.head !== null && a.head.revision >= decimal(boot.revision));
            finish();
          } else send('ack', { cursors: [] });
        })
        .catch((error) => finish(error instanceof Error ? error : new ManagementError('INVALID')))
        .finally(() => queued--);
    };
    socket.onclose = socket.onerror = () => finish(new ManagementError('UNAVAILABLE'));
    signal?.addEventListener('abort', abort, { once: true });
    if (signal?.aborted) abort();
  });
}

export function newLink(role: payload.Role, pages: string[]): LinkSelection {
  const seed = crypto.getRandomValues(new Uint8Array(32));
  try {
    return { linkId: crypto.randomUUID(), role, pages: [...pages], seed: encodeBinary(seed) };
  } finally {
    seed.fill(0);
  }
}
/** Validate selections before the async signing boundary; no owner-computed fields. */
export function selectionBytes(view: ManagementView, selection: Selection): Uint8Array {
  const value = selection.value,
    page = view.page.pageId;
  const keys = {
    'page.share': ['pageId', 'mode'],
    'page.history': ['pageId', 'mode'],
    'epoch.advance': ['pageId'],
    'retention.set': ['pageId', 'days'],
    'page.archive': ['pageId'],
    'page.unarchive': ['pageId'],
    'page.delete': ['pageId'],
    'link.add': ['linkId', 'role', 'pages', 'seed'],
    'link.remove': ['linkId', 'pages', 'replacement'],
  };
  requireValue(!view.page.deleted);
  requireValue(Object.hasOwn(keys, selection.operation));
  exactKeys(value, keys[selection.operation]);
  if ('pageId' in value) requireValue(value.pageId === page);
  if ('pages' in value) {
    idList(value.pages);
    requireValue(value.pages.length > 0 && value.pages.includes(page));
    value.pages.forEach(generatedId);
  }
  switch (selection.operation) {
    case 'retention.set':
      requireValue(
        selection.value.days === null ||
          (Number.isSafeInteger(selection.value.days) && selection.value.days > 0),
      );
      break;
    case 'page.archive':
      requireValue(!view.page.archived);
      break;
    case 'page.unarchive':
      requireValue(view.page.archived);
      break;
    case 'link.add':
      validateLink(selection.value);
      break;
    case 'link.remove': {
      const v = selection.value,
        link = view.links.find((m) => m.id === v.linkId);
      requireValue(link !== undefined && JSON.stringify(link.pages) === JSON.stringify(v.pages));
      if (v.replacement) {
        validateLink(v.replacement);
        requireValue(
          v.replacement.linkId !== v.linkId &&
            JSON.stringify(v.replacement.pages) === JSON.stringify(v.pages),
        );
      }
      break;
    }
    case 'page.share':
      requireValue(['private', 'link', 'public'].includes(selection.value.mode));
      break;
    case 'page.history':
      requireValue(['shared', 'current'].includes(selection.value.mode));
      break;
  }
  const bytes = text(JSON.stringify(value));
  requireValue(bytes.length <= 16 * 1024);
  return bytes;
}
function validateLink(value: LinkSelection) {
  exactKeys(value, ['linkId', 'role', 'pages', 'seed']);
  generatedId(value.linkId);
  idList(value.pages);
  value.pages.forEach(generatedId);
  requireValue(['viewer', 'commenter', 'editor'].includes(value.role));
  binary(value.seed, 32, 32);
}

/** The request payload: pages ascending, the first initiates, every set valid and bounded. */
function projectPages(changes: readonly ProjectChange[]) {
  requireValue(changes.length >= 1 && changes.length <= PROJECT_REQUEST_PAGES);
  const pages = changes.map((change) => {
    generatedId(change.pageId);
    requireValue(
      new Set(change.projects).size === change.projects.length &&
        change.projects.every((name) => projectNameError(name) === undefined),
    );
    return { pageId: change.pageId, projects: [...change.projects] };
  });
  requireValue(pages.every((page, index) => !index || pages[index - 1].pageId < page.pageId));
  return pages;
}
type ShareOperation = `share.${'read' | 'start' | 'address' | 'copy' | 'end' | 'stop'}`;
export class ManagementClient implements ManagementPort {
  readonly storage: StoragePort;
  readonly guests: GuestPort = {
    read: async (page) => guestView((await this.guest(page, 'guest.read', {})).guest),
    invite: async (page, name) => {
      const answer = await this.guest(page, 'guest.invite', { name });
      requireValue(typeof answer.url === 'string' && answer.url.startsWith('https://'));
      return { view: guestView(answer.guest), url: answer.url };
    },
    remove: async (page, memberId) =>
      guestView((await this.guest(page, 'guest.remove', { memberId })).guest),
  };
  readonly shares: SharePort = {
    read: async (page) => shareView((await this.share(page, 'share.read', {})).share),
    start: async (page, workspace) =>
      shareView((await this.share(page, 'share.start', { workspace })).share),
    add: async (page, address) =>
      shareView((await this.share(page, 'share.address', address)).share),
    copy: async (page, address) => {
      const { url } = await this.share(page, 'share.copy', { address }, ['url']);
      requireValue(typeof url === 'string' && /^http:\/\/(127\.0\.0\.1|localhost):/.test(url));
      return url;
    },
    end: async (page, address) =>
      shareView((await this.share(page, 'share.end', { address })).share),
    stop: async (page) => {
      const { share, saved, comments, unconfirmed } = await this.share(page, 'share.stop', {});
      if (saved !== undefined) generatedId(saved);
      if (comments !== undefined) {
        requireValue(Array.isArray(comments) && comments.length > 0);
        comments.forEach((id: string) => generatedId(id));
      }
      return { view: shareView(share), saved, comments, unconfirmed };
    },
  };
  constructor(
    readonly mount: URL,
    readonly registration: Registration,
    /** False when the document's location is another module's: discovery then leaves it alone. */
    readonly locate = true,
  ) {
    this.storage = storagePort(mount);
  }
  async snapshot(signal?: AbortSignal, context?: { page: string; exclude?: boolean }) {
    const catalog = () =>
      discover(
        this.mount,
        (space, owner) => verifyRegistration(this.registration, space, owner),
        signal,
        { locate: this.locate },
      );
    const boot = await catalog();
    const page = context?.exclude
      ? boot.pages.find((p) => p.pageId !== context.page)
      : (boot.pages.find((p) => p.pageId === context?.page) ?? boot.pages[0]);
    if (!page) return { boot, log: [] };
    try {
      return { boot, log: await managementLog(this.mount, boot, page, this.registration, signal) };
    } catch (error) {
      if (
        context ||
        signal?.aborted ||
        !(error instanceof ManagementError) ||
        error.code !== 'UNAVAILABLE'
      )
        throw error;
      // A list read may have picked a page that was deleted before its socket could open.
      // Only a fresh list without that page permits one new list snapshot.
      const latest = await catalog();
      if (latest.pages.some((item) => item.pageId === page.pageId)) throw error;
      const next = latest.pages[0];
      return {
        boot: latest,
        log: next ? await managementLog(this.mount, latest, next, this.registration, signal) : [],
      };
    }
  }
  async read(id: string, signal?: AbortSignal): Promise<ManagementView> {
    const { boot, log } = await this.snapshot(signal, { page: id });
    const page = boot.pages.find((p) => p.pageId === id);
    if (!page || !log.length) throw new ManagementError('DENIED');
    const view = project(page, log, boot.owner);
    requireValue(!view.page.deleted && view.page.epoch === page.epoch);
    return view;
  }
  async prepare(view: ManagementView, selection: Selection): Promise<Pending> {
    const selected = structuredClone(selection),
      context = Object.freeze({ ...view.page }),
      expectedRevision = view.revision;
    const bytes = selectionBytes(view, selected),
      id = crypto.randomUUID(),
      issuedAt = Date.now(),
      cert = this.registration.chain.certificate(),
      expiresAt = Math.min(issuedAt + 600000, cert.expiresAt);
    requireValue(cert.issuedAt <= issuedAt && cert.expiresAt > issuedAt);
    const request = await managementInput({
      space: cert.space,
      page: context.pageId,
      expectedRevision,
      operationId: id,
      operation: selected.operation,
      payload: bytes,
      senderDevice: this.registration.deviceId,
      issuedAt,
      expiresAt,
    });
    const signature = await sign(this.registration.keys.sign, request);
    const link =
      selected.operation === 'link.add'
        ? selected.value
        : selected.operation === 'link.remove'
          ? selected.value.replacement
          : null;
    return Object.freeze({
      id,
      page: context.pageId,
      context,
      operation: selected.operation,
      expiresAt,
      expectedRevision,
      body: JSON.stringify({
        request: encodeBinary(request),
        payload: encodeBinary(bytes),
        signature: encodeBinary(signature),
      }),
      ...(link
        ? {
            artifact: Object.freeze({
              linkId: link.linkId,
              seed: link.seed,
              space: cert.space,
              root: view.root,
              role: link.role,
            }),
          }
        : {}),
    });
  }
  /** A signed `page.projects` request: the owner applies the named pages in one store transaction. */
  async setProjects(changes: readonly ProjectChange[]): Promise<void> {
    const pages = projectPages(changes);
    await this.displayOnly(pages[0].pageId, 'page.projects', { pages });
  }
  /** A signed `project.manage` request: the frame names the space scope page, not a page. */
  async manageProject(change: ProjectManage): Promise<void> {
    if (change.action === 'pins') requireValue(validPins(change.names));
    else requireValue(projectNameError(change.name) === undefined);
    if (change.action === 'rename')
      requireValue(projectNameError(change.to) === undefined && change.to !== change.name);
    await this.displayOnly(SPACE_SCOPE_PAGE, 'project.manage', change);
  }
  async workOrder(name: string, move?: OrderMove): Promise<OrderResult> {
    requireValue(projectNameError(name) === undefined);
    const id = crypto.randomUUID();
    const payload = move ? { action: 'order-move', name, ...move } : { action: 'order-show', name };
    const reply = await this.signed(SPACE_SCOPE_PAGE, 'project.manage', payload, id);
    exactKeys(
      reply,
      move ? ['operationId', 'projectOrder', 'conflict'] : ['operationId', 'projectOrder'],
    );
    requireValue(reply.operationId === id && (!move || typeof reply.conflict === 'boolean'));
    validateProjectOrder(reply.projectOrder);
    return { projectOrder: reply.projectOrder, conflict: reply.conflict === true };
  }

  /** A signed `page.pin` request: the owner pins or unpins the page it names. */
  async setPinned(pageId: string, pinned: boolean): Promise<void> {
    generatedId(pageId);
    await this.displayOnly(pageId, 'page.pin', { pageId, pinned });
  }
  async newPage(request: NewPageRequest): Promise<string> {
    generatedId(request.operationId);
    const title = request.title.trim();
    requireValue(
      title.length > 0 &&
        ![...title].some((c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127) &&
        (request.template === undefined ||
          (request.template.length > 0 && request.template.length <= 64)),
    );
    const cert = this.registration.chain.certificate();
    const pageId = await newPageId(cert.space, request.operationId);
    const v = await this.signed(
      SPACE_SCOPE_PAGE,
      'page.new',
      {
        pageId,
        title,
        ...(request.kind ? { kind: request.kind } : {}),
        ...(request.team ? { team: request.team } : {}),
        ...(request.parentPageId ? { parentPageId: request.parentPageId } : {}),
        ...(request.owner ? { owner: request.owner } : {}),
        ...(request.template === undefined ? {} : { template: request.template }),
        ...(request.project === undefined ? {} : { project: request.project }),
        ...(request.creator ? { creator: request.creator } : {}),
      },
      request.operationId,
    );
    try {
      exactKeys(v, [
        'operationId',
        'pageId',
        'membershipHead',
        ...(request.parentPageId ? ['parentAttached'] : []),
      ]);
      requireValue(v.operationId === request.operationId && v.pageId === pageId);
      if (request.parentPageId) requireValue(typeof v.parentAttached === 'boolean');
    } catch {
      throw new ManagementError('UNKNOWN');
    }
    if (request.parentPageId && !v.parentAttached) throw new ParentNotAttached(pageId);
    return pageId;
  }
  readTemplates(signal?: AbortSignal): Promise<TemplateListing> {
    return readTemplates(this.mount, signal);
  }
  async setDefaultTemplate(template: string | null): Promise<string> {
    requireValue(template === null || (template.length > 0 && template.length <= 64));
    const id = crypto.randomUUID();
    const v = await this.signed(SPACE_SCOPE_PAGE, 'template.default', { template }, id);
    try {
      exactKeys(v, ['operationId', 'default']);
      requireValue(v.operationId === id && typeof v.default === 'string');
    } catch {
      throw new ManagementError('UNKNOWN');
    }
    return v.default as string;
  }
  /** Display-only requests sign an empty revision and are checked only for the shape of the reply. */
  private async displayOnly(
    page: string,
    operation: 'page.projects' | 'project.manage' | 'page.pin',
    payload: object,
  ): Promise<void> {
    const v = await this.signed(page, operation, payload, crypto.randomUUID());
    try {
      exactKeys(v, ['operationId', 'membershipHead']);
      exactKeys(v.membershipHead, ['revision', 'statementHash']);
      requireValue(typeof v.membershipHead.revision === 'string');
    } catch {
      throw new ManagementError('UNKNOWN');
    }
  }
  /** The serve answers with the guest as it is after the request. What it refused changed nothing. */
  private async guest(
    page: string,
    operation: 'guest.read' | 'guest.invite' | 'guest.remove',
    payload: object,
  ): Promise<Record<string, any>> {
    try {
      const answer = await this.signed(page, operation, payload, crypto.randomUUID(), 30_000);
      exactKeys(answer, ['operationId', 'guest', ...(operation === 'guest.invite' ? ['url'] : [])]);
      return answer;
    } catch (error) {
      if (error instanceof ManagementError && !['UNKNOWN', 'UNAVAILABLE'].includes(error.code))
        throw new GuestRefused(error.code);
      throw error;
    }
  }
  /** The serve answers with the page's sharing as it is after the request. */
  private async share(
    page: string,
    operation: ShareOperation,
    payload: object,
    keys: string[] = ['share'],
  ): Promise<Record<string, any>> {
    try {
      // The serve works on it for up to 60 s, and says when that was not enough.
      const answer = await this.signed(page, operation, payload, crypto.randomUUID(), 70_000);
      exactKeys(answer, [
        'operationId',
        ...keys,
        ...['saved', 'comments', 'address', 'earlier', 'unconfirmed'].filter(
          (key) => key in answer,
        ),
      ]);
      return answer;
    } catch (error) {
      if (
        error instanceof ManagementError &&
        !['UNKNOWN', 'UNAVAILABLE', 'COLAB_SHARE_UNREACHABLE'].includes(error.code)
      )
        throw new ShareRefused(error.code);
      throw error;
    }
  }
  /** One signed request that names no revision; the caller checks the shape of the reply. */
  private async signed(
    page: string,
    operation:
      | 'page.projects'
      | 'project.manage'
      | 'page.pin'
      | 'page.new'
      | 'template.default'
      | 'guest.read'
      | 'guest.invite'
      | 'guest.remove'
      | ShareOperation,
    payload: object,
    id: string,
    /** Longer where the serve asks Remote first. */
    patience?: number,
  ): Promise<Record<string, any>> {
    const bytes = text(JSON.stringify(payload));
    const issuedAt = Date.now(),
      cert = this.registration.chain.certificate(),
      expiresAt = Math.min(issuedAt + 600000, cert.expiresAt);
    requireValue(cert.issuedAt <= issuedAt && cert.expiresAt > issuedAt);
    const request = await managementInput({
      space: cert.space,
      page,
      expectedRevision: '',
      operationId: id,
      operation,
      payload: bytes,
      senderDevice: this.registration.deviceId,
      issuedAt,
      expiresAt,
    });
    const signature = await sign(this.registration.keys.sign, request);
    const v = await this.post(
      JSON.stringify({
        request: encodeBinary(request),
        payload: encodeBinary(bytes),
        signature: encodeBinary(signature),
      }),
      expiresAt,
      patience,
    );
    if (v === null || typeof v !== 'object' || (v as { operationId?: unknown }).operationId !== id)
      throw new ManagementError('UNKNOWN');
    return v as Record<string, any>;
  }
  async send(pending: Pending): Promise<Acknowledgment> {
    const v = await this.post(pending.body, pending.expiresAt);
    try {
      const keys = ['operationId', 'membershipHead'];
      if (
        pending.operation === 'page.delete' &&
        v !== null &&
        typeof v === 'object' &&
        'storage' in v
      ) {
        keys.push('storage');
        if ('storageHint' in v) keys.push('storageHint');
      }
      exactKeys(v, keys);
      if ('storage' in v)
        requireValue(['freed', 'pending', 'unsupported', 'unknown'].includes(v.storage as string));
      if ('storageHint' in v)
        requireValue(
          v.storage === 'unsupported' &&
            typeof v.storageHint === 'string' &&
            v.storageHint.length > 0 &&
            v.storageHint.length <= 1024,
        );
      exactKeys(v.membershipHead, ['revision', 'statementHash']);
      requireValue(v.operationId === pending.id && typeof v.membershipHead.revision === 'string');
      decimal(v.membershipHead.revision);
      binary(v.membershipHead.statementHash, 32, 32);
    } catch {
      throw new ManagementError('UNKNOWN');
    }
    return v as unknown as Acknowledgment;
  }
  private async post(body: string, expiresAt: number, patience = 10_000) {
    if (Date.now() >= expiresAt) throw new ManagementError('EXPIRED');
    let response: Response;
    try {
      response = await fetch(new URL('api/management', this.mount), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
        signal: AbortSignal.timeout(patience),
      });
    } catch {
      throw new ManagementError('UNKNOWN');
    }
    // Parse bounded error bodies as well; never expose server text or request secrets.
    let v;
    try {
      v = response.ok
        ? await jsonResponse(new Response(response.body, { status: 200 }), 8192)
        : refusal(await responseBytes(response, 8192));
    } catch {
      throw new ManagementError('UNKNOWN');
    }
    if (!response.ok) {
      let code: string;
      try {
        exactKeys(v, ['code']);
        const status = {
          INVALID: 400,
          DENIED: 403,
          EXPIRED: 403,
          CONFLICT: 409,
          STALE_HEAD: 409,
          COLAB_SPACE_FULL: 409,
          COLAB_TEAM_TAKEN: 409,
          GUEST_TAKEN: 409,
          TEMPLATE_CHANGED: 409,
          PROJECT_PREFIX_ISSUED: 409,
          CAPACITY: 503,
          UNAVAILABLE: 503,
          COLAB_SHARE_EXISTS: 409,
          COLAB_SHARE_NONE: 409,
          COLAB_SHARE_REFUSED: 409,
          COLAB_SHARE_FILE_MISSING: 409,
          COLAB_SHARE_BLOCKS_ONLY: 409,
          COLAB_SHARE_TOO_LARGE: 409,
          COLAB_SHARE_NO_ROOM: 409,
          COLAB_SHARE_LOST: 409,
          COLAB_SHARE_DISK: 409,
          COLAB_SHARE_UNFINISHED: 503,
          COLAB_SHARE_ADDRESS_UNKNOWN: 404,
          COLAB_SHARE_WORKSPACE_UNKNOWN: 404,
          COLAB_SHARE_UNREACHABLE: 503,
          COLAB_SHARED: 409,
        };
        requireValue(
          typeof v.code === 'string' &&
            Object.hasOwn(status, v.code) &&
            status[v.code as keyof typeof status] === response.status,
        );
        code = v.code;
      } catch {
        throw new ManagementError('UNKNOWN');
      }
      throw new ManagementError(code);
    }
    return v;
  }
  async verify(
    pending: Pending,
    ack: Acknowledgment,
    signal?: AbortSignal,
  ): Promise<ManagementView> {
    requireValue(ack.operationId === pending.id);
    const deleting = pending.operation === 'page.delete';
    const { boot, log } = await this.snapshot(signal, { page: pending.page, exclude: deleting });
    if (deleting && !log.length) throw new ManagementError('AWAITING_VERIFICATION');
    requireValue(log.length > 0);
    const committed = log.find((v) => v.header.revision === ack.membershipHead.revision);
    requireValue(
      committed !== undefined &&
        equal(committed.head.hash, binary(ack.membershipHead.statementHash, 32, 32)),
    );
    const request = strictJson(
      binary((JSON.parse(pending.body) as { payload: string }).payload, 16384),
      16384,
      true,
    );
    requireValue(request !== null && typeof request === 'object');
    const selected = request as Record<string, unknown>;
    const changes = log.filter(
      (v) =>
        v.head.revision > decimal(pending.expectedRevision) &&
        v.head.revision <= decimal(ack.membershipHead.revision),
    );
    requireValue(
      changes.some(
        (v) =>
          v.payload.operation === pending.operation &&
          Object.entries(selected).every(
            ([k, value]) =>
              ['seed', 'replacement'].includes(k) ||
              (k === 'pages' && !('pages' in v.payload.value)) ||
              JSON.stringify((v.payload.value as unknown as Record<string, unknown>)[k]) ===
                JSON.stringify(value),
          ),
      ),
    );
    if (pending.artifact)
      requireValue(
        changes.some(
          (v) =>
            v.payload.operation === 'link.add' &&
            v.payload.value.linkId === pending.artifact!.linkId,
        ),
      );
    const page = boot.pages.find((p) => p.pageId === pending.page);
    if (deleting) {
      requireValue(page === undefined);
      const view = project(pending.context, log, boot.owner);
      requireValue(view.page.deleted);
      return view;
    }
    requireValue(page !== undefined);
    const view = project(page, log, boot.owner);
    requireValue(boot.pages.some((p) => p.pageId === pending.page && p.epoch === view.page.epoch));
    return view;
  }
}
