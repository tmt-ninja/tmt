import { machineCover } from './machine-cover.js';
import { watchMachine } from './machine-watch.js';
import { AccessEnd, pairingEnded, shareAccessEnd } from './access-end.js';
import { readReadingDetails, readWorkActivity, readWorkFacts } from './reading-details.js';
import { RemotePresence } from './remote-presence.js';
import { createRemoteClient, sessionAgentList, type RemoteClient } from './ask-remote.js';
import {
  ManagementClient,
  ManagementError,
  projectPolicies,
  type ManagementPort,
  type ManagementView,
  type Pending,
} from './management.js';
import type { DesignLibraryLookupResult, PageTransport, SpaceHome } from './transport.js';
import type { ListedPage } from './short-links.js';
import {
  type Bootstrap,
  discover,
  heldPageList,
  mountUrl,
  namedPages,
  namedTopics,
  pageList,
} from './bootstrap.js';
import { PageListFeed, type PageListCoordination } from './page-list-feed.js';
import { AdmissionRefusedError, register, remoteSdk } from './registration.js';
import { classify } from './connection-state.js';
import { KeptPages } from './kept-pages.js';
import { Live, type LiveSession, type LiveSessionOwner } from './live.js';
import { exactKeys, requireValue } from '@tmt/colab-client';
import { jsonResponse, verifyRegistration } from './registration.js';
import { clearRecovery, recoverSession } from './session-recovery.js';
import { text } from './strings.js';
import { LocalDraftStore } from './draft-store.js';
import { blockDraftStore } from './block-drafts.js';
import { loadDialogs } from './late-dialogs.js';
import type { SharePort } from './share-port.js';
import type { TopicAnswer, TopicArchive } from './topic-archive.js';
import { buildWatch } from './app-build.js';
import { TitleCache } from './title-cache.js';
import { Admission } from './admission.js';
import { Connection } from './connection.js';
import {
  USER_LIBRARY_BYTES,
  validLibraryPackage,
} from '../../../../../design/systems/compiler.mjs';

/** A session lent by the host: `open` returns the tab's current one, `forget` drops an ended one. */
export interface SharedSession {
  open(signal?: AbortSignal): Promise<unknown>;
  forget(previous: unknown): void;
}

type Mounted = Awaited<ReturnType<typeof mountedTransport>>;
let sharedMount:
  | { controller: AbortController; users: number; ready: Promise<Mounted> }
  | undefined;

/** Share one mounted transport while a shell route or search holds it. */
export async function sharedMountedTransport(
  signal: AbortSignal,
  options: { mount?: URL; session: SharedSession },
): Promise<Mounted> {
  signal.throwIfAborted();
  if (!sharedMount) {
    const controller = new AbortController();
    const held = { controller, users: 0, ready: mountedTransport(controller.signal, options) };
    sharedMount = held;
    void held.ready.catch(() => {
      if (sharedMount === held) sharedMount = undefined;
    });
  }
  const held = sharedMount;
  held.users++;
  let released = false;
  const release = () => {
    if (released) return;
    released = true;
    signal.removeEventListener('abort', release);
    if (--held.users !== 0) return;
    if (sharedMount === held) sharedMount = undefined;
    held.controller.abort();
    void held.ready.then(
      (mounted) => mounted.close(),
      () => {},
    );
  };
  signal.addEventListener('abort', release, { once: true });
  try {
    const mounted = await held.ready;
    signal.throwIfAborted();
    return { ...mounted, close: release };
  } catch (error) {
    release();
    throw error;
  }
}

/**
 * The paired mount's transport. Colab's own routes read the mount from the document's location;
 * a host whose document belongs to another module (the global search) names the mount, and
 * discovery then never reads or rewrites the location.
 */
export async function mountedTransport(
  signal?: AbortSignal,
  options: {
    mount?: URL;
    /** The shell's one session for this tab (#5954): opened and forgotten there, never here. */
    session?: SharedSession;
  } = {},
): Promise<{
  space: string;
  pages: readonly ListedPage[];
  transport: PageTransport;
  close(): void;
}> {
  const locate = options.mount === undefined;
  const lifetime = new AbortController();
  const abort = () => lifetime.abort(signal?.reason);
  signal?.addEventListener('abort', abort, { once: true });
  if (signal?.aborted) abort();
  async function owned<T>(action: () => Promise<T>): Promise<T> {
    lifetime.signal.throwIfAborted();
    const result = await action();
    lifetime.signal.throwIfAborted();
    return result;
  }
  const mount = options.mount ?? mountUrl(),
    pairedSdk = await remoteSdk();
  lifetime.signal.throwIfAborted();
  // Remote serves plain HTTP only on this machine. For a network origin it refuses every Core
  // operation and the device list, and a refused Core call ends the SDK's session.
  const local = mount.protocol === 'http:';
  const shared = options.session;
  const reopen = (previous?: unknown, options?: { retry?: 'bounded'; signal?: AbortSignal }) => {
    if (!shared) return pairedSdk.reopenSession(previous, options);
    if (previous === undefined) return shared.open(lifetime.signal);
    // An ended session is forgotten in the shell (only while still current), and Colab readmits
    // through the SDK's bounded reopen, keeping its typed recovery reasons.
    shared.forget(previous);
    return pairedSdk.reopenSession(previous, options);
  };
  const sdk = {
      reopenSession: (previous?: unknown, options?: { retry?: 'bounded'; signal?: AbortSignal }) =>
        // A signal selects one typed attempt, just like the shell's initial admission.
        owned(() => reopen(previous, options ?? { signal: lifetime.signal })),
      certifyKey: (purpose: 'sign' | 'enc', key: Uint8Array) =>
        owned(() => pairedSdk.certifyKey(purpose, key)),
      transportUrl: (session: unknown, url: string | URL) => pairedSdk.transportUrl(session, url),
    },
    registration = await owned(() => register(mount, sdk)),
    bootstrap = await discover(
      mount,
      (space, owner) => verifyRegistration(registration, space, owner),
      undefined,
      { locate },
    );
  let current: LiveSession;
  /** The owner list the latest page open verified, and the session it was verified under. */
  let lastList: { boot: Bootstrap; bound: LiveSession } | undefined;
  let replacement: Promise<LiveSession> | undefined;
  let detailReads: Promise<unknown> = Promise.resolve();
  let titleGeneration = new AbortController();
  let titleReads: Promise<void> = Promise.resolve();
  let titleCleanupConfirmed = true;
  async function attach(registration: LiveSession['registration']): Promise<LiveSession> {
    // Consume this exact verified Session before opening any sync Connection.
    let remote: RemoteClient | null = null;
    if (!local) return { registration, remote };
    try {
      const port = await createRemoteClient(mount, undefined, registration.remoteSession);
      const listAgents = sessionAgentList(
        () => port.listAgents(),
        () => current.remote === remote && !replacement,
      );
      remote = {
        context: () => owned(() => port.context()),
        listAgents: (use) => owned(() => listAgents(use)),
        send: (input) => owned(() => port.send(input)),
        operation: (id) => owned(() => port.operation(id)),
        result: (id) => owned(() => port.result(id)),
        sendNow: (id) => owned(() => port.sendNow(id)),
        terminalSendsOffered: () => owned(() => port.terminalSendsOffered!()),
        terminalSends: () => owned(() => port.terminalSends!()),
        answerTerminalSend: (id, allow) => owned(() => port.answerTerminalSend!(id, allow)),
      };
    } catch {
      // Old SDKs keep source usable while Ask remains unavailable.
    }
    return { registration, remote };
  }
  current = await attach(registration);
  // One live page list per tab, however many draft followers listen (contract: Live page list).
  const pageListFeed = new PageListFeed(
    {
      list: (readSignal) => pageList(mount, AbortSignal.any([readSignal, lifetime.signal])),
      held: (after, readSignal) =>
        heldPageList(mount, after, AbortSignal.any([readSignal, lifetime.signal])),
    },
    pageListCoordination(`colab-page-list:${mount.href}`),
  );
  // The feed's read, lock and channel end with this transport, even while followers still listen.
  lifetime.signal.addEventListener('abort', () => pageListFeed.close(), { once: true });
  const kept = new KeptPages();
  lifetime.signal.addEventListener('abort', () => kept.close(), { once: true });
  const access = new AccessEnd();
  shareAccessEnd(access, registration.deviceId, lifetime.signal);
  // The pages of the other tabs go with the access, and so does the tab's session.
  access.subscribe(() => {
    kept.close();
    shared?.forget(current.registration.remoteSession);
  });
  const remotePresence = new RemotePresence(() => {
    const session = current.registration.remoteSession;
    const readManagement = pairedSdk.management;
    if (!local || lifetime.signal.aborted || !session || !readManagement) return undefined;
    return {
      generation: current.registration,
      devices: (input) => readManagement(session, { timeoutMs: 20000 }).devices(input),
    };
  }, new URL('/settings', mount).href);
  const titles = new TitleCache(bootstrap.space, registration.deviceId);
  const drafts = new LocalDraftStore(bootstrap.space, registration.deviceId);
  let managementClient = new ManagementClient(mount, current.registration, locate);
  const views = new WeakMap<ManagementView, ManagementClient>();
  const requests = new WeakMap<Pending, ManagementClient>();
  const scopedSignal = (signal?: AbortSignal) =>
    signal ? AbortSignal.any([signal, lifetime.signal]) : lifetime.signal;
  /** The door refused a read because this device's Remote session ended and can be reopened. */
  function endedSession(error: unknown): boolean {
    return (
      error instanceof AdmissionRefusedError &&
      (error.status === 403 || error.status === 503) &&
      classify(error).recovery === 'reopen'
    );
  }
  function managed<T>(client: ManagementClient, action: () => Promise<T>): Promise<T> {
    return owned(async () => {
      if (client !== managementClient) throw new ManagementError('DENIED');
      const result = await action();
      lifetime.signal.throwIfAborted();
      if (client !== managementClient) throw new ManagementError('DENIED');
      return result;
    });
  }
  /** The Home read in flight, if any: readers that arrive while it runs share it. */
  let homeLoad: HomeLoad | undefined;
  interface HomeLoad {
    readonly promise: Promise<SpaceHome>;
    readonly cancel: AbortController;
    readers: number;
    settled: boolean;
  }
  function startHomeLoad(): HomeLoad {
    const cancel = new AbortController();
    const load: HomeLoad = {
      cancel,
      readers: 0,
      settled: false,
      promise: loadHome(scopedSignal(cancel.signal)).finally(() => {
        load.settled = true;
        if (homeLoad === load) homeLoad = undefined;
      }),
    };
    // A load every reader has left has nobody to report to.
    load.promise.catch(() => {});
    return load;
  }
  async function loadHome(readSignal: AbortSignal): Promise<SpaceHome> {
    const read = (client: ManagementClient) =>
      managed(client, async () => {
        const { boot, log } = await client.snapshot(readSignal);
        kept.only(boot.pages);
        // One pass over the owner chain for every page, not one per page.
        const policies = projectPolicies(boot.pages, log);
        return {
          title: text.product,
          projects: boot.projects,
          projectPins: boot.projectPins,
          projectPrefixes: boot.projectPrefixes,
          projectOrders: boot.projectOrders,
          projectOrdersOmitted: boot.projectOrdersOmitted,
          pages: await Promise.all(
            boot.pages.map(async (page) => {
              const policy = policies.get(page.pageId)!;
              // The owner's own title is current; the browser's hint only covers a page the owner
              // has none for (not folded yet, or the reply had no room for it).
              const known = page.title ?? (await titles.read(page.pageId));
              return {
                id: page.pageId,
                title: known || text.unknownPageTitle,
                titleMissing: known === undefined,
                sharing: policy.sharing,
                archived: policy.archived,
                retentionDays: policy.retentionDays,
                lastUpdateAtMs: policy.lastUpdateAtMs,
                projects: page.projects,
                workNumber: page.workNumber,
                shortLength: page.shortLength,
                ...(page.pinned ? { pinned: true } : {}),
                ...(page.pageType ? { pageType: page.pageType } : {}),
                summary: page.summary,
                state: page.state,
                stateError: page.stateError,
              };
            }),
          ),
        };
      });
    const client = managementClient;
    try {
      return await read(client);
    } catch (error) {
      if (!endedSession(error)) throw error;
      // The list read refreshes the same device once, like a page read, so Back from a page
      // after the session ended lands on the list.
      await owner.reconnect(client.registration, readSignal);
      return read(managementClient);
    }
  }
  const sharing = <T>(action: (shares: SharePort) => Promise<T>) =>
    managed(managementClient, async () =>
      action(managementClient.sharing((await loadDialogs()).shareClient)),
    );
  const shares: SharePort = {
    read: (id) => sharing((port) => port.read(id)),
    start: (id, name) => sharing((port) => port.start(id, name)),
    add: (id, address) => sharing((port) => port.add(id, address)),
    copy: (id, address, hosted) => sharing((port) => port.copy(id, address, hosted)),
    end: (id, address) => sharing((port) => port.end(id, address)),
    stop: (id) => sharing((port) => port.stop(id)),
  };
  /** Archived topics (#9479); what asks for them is in the late chunk too. */
  const topics = async (
    ask: (port: TopicArchive) => Promise<TopicAnswer>,
  ): Promise<TopicAnswer> => {
    try {
      return await ask((await loadDialogs()).topicArchive(mount));
    } catch {
      return { refused: '' };
    }
  };
  const management: ManagementPort = {
    /** Only where this Colab was built to share (#8980). */
    get shares() {
      return buildWatch.sharing() ? shares : undefined;
    },
    storage: {
      read(id, signal) {
        const client = managementClient;
        return managed(client, () => client.storage.read(id, scopedSignal(signal)));
      },
      reclaim(id, signal) {
        const client = managementClient;
        return managed(client, () => client.storage.reclaim(id, scopedSignal(signal)));
      },
    },
    read(id, signal) {
      const client = managementClient;
      return managed(client, async () => {
        const view = await client.read(id, scopedSignal(signal));
        views.set(view, client);
        return view;
      });
    },
    prepare(view, selection) {
      const client = managementClient;
      return managed(client, async () => {
        if (views.get(view) !== client) throw new ManagementError('DENIED');
        const pending = await client.prepare(view, selection);
        requests.set(pending, client);
        return pending;
      });
    },
    send(pending) {
      const client = managementClient;
      return managed(client, () => {
        if (requests.get(pending) !== client) throw new ManagementError('DENIED');
        return client.send(pending);
      });
    },
    verify(pending, ack, signal) {
      const client = managementClient;
      return managed(client, async () => {
        const view = await client.verify(pending, ack, scopedSignal(signal));
        views.set(view, client);
        return view;
      });
    },
    setProjects(changes) {
      const client = managementClient;
      return managed(client, () => client.setProjects(changes));
    },
    workOrder(name, move) {
      const client = managementClient;
      return managed(client, () => client.workOrder(name, move));
    },
    manageProject(change) {
      const client = managementClient;
      return managed(client, () => client.manageProject(change));
    },
    setPinned(pageId, pinned) {
      const client = managementClient;
      return managed(client, () => client.setPinned(pageId, pinned));
    },
    newPage(request) {
      const client = managementClient;
      return managed(client, () => client.newPage(request));
    },
    setDefaultTemplate(template) {
      const client = managementClient;
      return managed(client, () => client.setDefaultTemplate(template));
    },
    readTemplates(signal) {
      const client = managementClient;
      return managed(client, () => client.readTemplates(scopedSignal(signal)));
    },
    archivedTopics: (signal) =>
      managed(managementClient, async () =>
        (await loadDialogs()).readArchivedTopics(mount, scopedSignal(signal)),
      ),
    topicArchive: {
      check: (...of) => topics((port) => port.check(...of)),
      archive: (...of) => topics((port) => port.archive(...of)),
      unarchive: (...of) => topics((port) => port.unarchive(...of)),
    },
    async agents() {
      const remote = current.remote;
      if (!remote) throw new Error('Remote is unavailable');
      return (await remote.listAgents()).map(({ id, name }) => ({ id, name }));
    },
  };
  clearRecovery(mount);
  /** Who wants to know that a machine elsewhere gave no answer. */
  const losses = new Set<() => void>();
  const owner = {
    elsewhere: !local,
    onLost: local
      ? undefined
      : (lost) => {
          losses.add(lost);
          return () => void losses.delete(lost);
        },
    async rememberTitle(page, title, registration) {
      if (registration !== current.registration || lifetime.signal.aborted) return;
      try {
        await owned(() => titles.remember(page, title, lifetime.signal));
      } catch {
        // A closed tab can discard a display hint without failing Live.
      }
    },
    recover: () =>
      owned(() =>
        recoverSession({
          explicit: true,
          mount,
          storage: sessionStorage,
          reopen: () => reopen(),
          reload: () => {
            lifetime.signal.throwIfAborted();
            location.reload();
          },
        }),
      ),
    reconnect(previous, readmitSignal = lifetime.signal) {
      if (readmitSignal.aborted) return Promise.reject(readmitSignal.reason);
      if (lifetime.signal.aborted) return Promise.reject(lifetime.signal.reason);
      if (previous !== current.registration) return Promise.resolve(current);
      if (replacement) return replacement;
      // The session ended: until this device is let in again, nothing of a page stays.
      kept.clear();
      replacement = owned(async () => {
        const next = await register(mount, sdk, {
          previous: previous.remoteSession,
          signal: scopedSignal(readmitSignal),
        });
        readmitSignal.throwIfAborted();
        await verifyRegistration(next, bootstrap.space, bootstrap.owner);
        readmitSignal.throwIfAborted();
        requireValue(next.deviceId === previous.deviceId);
        const admitted = await attach(next);
        readmitSignal.throwIfAborted();
        titleGeneration.abort();
        titleGeneration = new AbortController();
        current = admitted;
        remotePresence.invalidate();
        managementClient = new ManagementClient(mount, next, locate);
        return current;
      })
        .catch((error: unknown) => {
          if (!lifetime.signal.aborted && !readmitSignal.aborted && pairingEnded(error))
            access.end(error);
          throw error;
        })
        .finally(() => {
          replacement = undefined;
        });
      return replacement;
    },
  } satisfies LiveSessionOwner;
  if (!local) {
    const stop = watchMachine(
      async (signal) => {
        const response = await fetch(new URL('../-/shell', mount), {
          credentials: 'same-origin',
          cache: 'no-store',
          redirect: 'error',
          signal,
        });
        // Without a session the entry answers nothing. Opening one again tells whether this device
        // was removed, also on a list that reads nothing by itself.
        if (response.status === 404 && !access.error())
          await owner.reconnect(current.registration).catch((error: unknown) => {
            if (!pairingEnded(error)) throw error;
          });
      },
      () => losses.forEach((lost) => lost()),
      globalThis.document && machineCover(),
    );
    lifetime.signal.addEventListener('abort', stop, { once: true });
  }
  return {
    space: bootstrap.space,
    pages: bootstrap.pages,
    close: () => {
      signal?.removeEventListener('abort', abort);
      lifetime.abort();
      void remotePresence.close();
    },
    transport: {
      get backendName() {
        return current.registration.deviceName;
      },
      drafts,
      blockDrafts: blockDraftStore(bootstrap.space, registration.deviceId),
      get orderAgents() {
        return current.remote ?? undefined;
      },
      elsewhere: !local,
      access,
      management: local ? management : undefined,
      lookupDesignLibrary(request) {
        return owned(async () => {
          const response = await fetch(new URL('api/design-libraries/lookup', mount), {
            method: 'POST',
            credentials: 'same-origin',
            cache: 'no-store',
            redirect: 'error',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify(request),
            signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(7000)]),
          });
          if (!response.ok) {
            const error: unknown = await jsonResponse(response, 1024).catch(
              (failure: unknown) => failure,
            );
            throw new Error(
              error instanceof AdmissionRefusedError && error.code === 'intake-deadline'
                ? 'The npm registry did not answer in time.'
                : 'The npm registry lookup failed.',
            );
          }
          // Ten suggestions or 200 versions, each checked here as the dialog's own rules say.
          const raw: unknown = await jsonResponse(response, 64 * 1024);
          requireValue(!!raw && typeof raw === 'object' && !Array.isArray(raw));
          const data = raw as Record<string, unknown>;
          const known = ['packages', 'tags', 'versions'];
          requireValue(Object.keys(data).every((key) => known.includes(key)));
          const packages = data.packages ?? [];
          const tags = (data.tags ?? {}) as Record<string, unknown>;
          const versions = data.versions ?? [];
          requireValue(
            Array.isArray(packages) &&
              packages.length <= 10 &&
              packages.every(
                (item: unknown) =>
                  !!item &&
                  typeof item === 'object' &&
                  validLibraryPackage(
                    (item as { name?: unknown }).name,
                    (item as { version?: unknown }).version,
                  ) &&
                  ['undefined', 'string'].includes(
                    typeof (item as { description?: unknown }).description,
                  ) &&
                  String((item as { description?: string }).description ?? '').length <= 200,
              ) &&
              !!tags &&
              typeof tags === 'object' &&
              !Array.isArray(tags) &&
              Object.keys(tags).length <= 16 &&
              Object.values(tags).every((version) => validLibraryPackage('x', version)) &&
              Array.isArray(versions) &&
              versions.length <= 200 &&
              versions.every((version: unknown) => validLibraryPackage('x', version)),
          );
          return { packages, tags, versions } as DesignLibraryLookupResult;
        });
      },
      intakeDesignLibrary(name, version) {
        return owned(async () => {
          const response = await fetch(new URL('api/design-libraries/intake', mount), {
            method: 'POST',
            credentials: 'same-origin',
            cache: 'no-store',
            redirect: 'error',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify(
              typeof version === 'string'
                ? { package: name, version }
                : { package: name, range: version.range },
            ),
            signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(7000)]),
          });
          if (!response.ok) {
            const error: unknown = await jsonResponse(response, 1024).catch(
              (failure: unknown) => failure,
            );
            switch (error instanceof AdmissionRefusedError ? error.code : undefined) {
              case 'invalid-package':
                throw new Error('Enter an npm package with an exact version.');
              case 'package-too-large':
                throw new Error('The library exceeds the intake byte limit.');
              case 'unsupported-package-entry':
                throw new Error('esm.sh did not return one supported package bundle.');
              case 'intake-deadline':
                throw new Error('esm.sh did not finish the download in time.');
              case 'intake-redirect':
                throw new Error('esm.sh returned an unexpected redirect.');
              case 'owner-required':
                throw new Error('Only the owner can add a library.');
              default:
                throw new Error('Could not download this version from esm.sh.');
            }
          }
          // JSON escaping can expand the bounded UTF-8 payload to six bytes per input byte.
          const data = await jsonResponse(response, 6 * USER_LIBRARY_BYTES + 1024);
          exactKeys(data, ['package', 'version', 'sourceUrl', 'source']);
          requireValue(
            data.package === name &&
              typeof data.version === 'string' &&
              (typeof version === 'string' ? data.version === version : data.version !== '') &&
              typeof data.sourceUrl === 'string' &&
              typeof data.source === 'string',
          );
          return {
            package: name,
            version: data.version as string,
            sourceUrl: data.sourceUrl,
            source: data.source,
          };
        });
      },
      remotePresence,
      watchPages: (changed) => pageListFeed.watch(changed),
      spaceHome(signal) {
        if (signal?.aborted) return Promise.reject(signal.reason);
        const load = (homeLoad ??= startHomeLoad());
        load.readers++;
        // Each reader keeps its own signal. Leaving ends only its own wait; the load is cancelled
        // when the last reader has left before it finished. Each also gets its own copy of the
        // result, so one reader changing it cannot reach another.
        return new Promise<SpaceHome>((resolve, reject) => {
          const leave = () => {
            signal?.removeEventListener('abort', leaveAborted);
            if (--load.readers > 0 || load.settled) return;
            if (homeLoad === load) homeLoad = undefined;
            load.cancel.abort(signal?.reason);
          };
          const leaveAborted = () => {
            leave();
            reject(signal!.reason);
          };
          signal?.addEventListener('abort', leaveAborted, { once: true });
          load.promise.then(
            (home) => {
              load.readers--;
              signal?.removeEventListener('abort', leaveAborted);
              resolve(structuredClone(home));
            },
            (error: unknown) => {
              load.readers--;
              signal?.removeEventListener('abort', leaveAborted);
              reject(error);
            },
          );
        });
      },
      // Both name agents or look up pull requests: only this machine's browser is answered.
      workActivity: local
        ? (owners, signal) =>
            owned(() => readWorkActivity(mount, owners, AbortSignal.any([signal, lifetime.signal])))
        : undefined,
      namedPages(selector, signal) {
        return owned(() =>
          namedPages(
            mount,
            selector,
            signal ? AbortSignal.any([signal, lifetime.signal]) : lifetime.signal,
          ),
        );
      },
      namedTopics(selector, signal) {
        return owned(() =>
          namedTopics(
            mount,
            selector,
            signal ? AbortSignal.any([signal, lifetime.signal]) : lifetime.signal,
          ),
        );
      },
      workFacts: local
        ? (pageId, signal, options) =>
            owned(() =>
              readWorkFacts(mount, pageId, AbortSignal.any([signal, lifetime.signal]), options),
            )
        : undefined,
      readingDetails(id, signal) {
        // A new shell opening joins the previous aborted request before starting its read.
        const request = detailReads.then(() =>
          owned(async () => {
            const readSignal = AbortSignal.any([signal, lifetime.signal]);
            readSignal.throwIfAborted();
            const bound = replacement ? await replacement : current;
            readSignal.throwIfAborted();
            const details = await readReadingDetails(mount, id, readSignal);
            readSignal.throwIfAborted();
            requireValue(bound === current);
            return details;
          }),
        );
        detailReads = request.catch(() => undefined);
        return request;
      },
      readTitle(id, budget, signal) {
        // A new Home generation can start while the old read is joining. One owner serializes
        // both generations, so cancellation never overlaps page folds or their key cleanup.
        const request = titleReads.then(() =>
          owned(async () => {
            const bound = replacement ? await replacement : current;
            const readSignal = AbortSignal.any([signal, lifetime.signal, titleGeneration.signal]);
            readSignal.throwIfAborted();
            const cached = await titles.read(id);
            if (cached !== undefined) return cached;
            requireValue(titleCleanupConfirmed && budget.remainingBytes > 0);
            const boot = await discover(
              mount,
              (space, owner) => verifyRegistration(bound.registration, space, owner),
              readSignal,
              { locate },
            );
            readSignal.throwIfAborted();
            requireValue(bound === current);
            const page = boot.pages.find((page) => page.pageId === id);
            if (!page) throw new Error('Page unavailable');
            const admission = new Admission(
              boot.space,
              page.pageId,
              page.epoch,
              boot.owner,
              bound.registration,
            );
            let connection: Connection | undefined;
            try {
              await admission.restore();
              readSignal.throwIfAborted();
              requireValue(bound === current);
              connection = new Connection(
                admission,
                mount,
                page.sharing,
                () => {},
                () => {},
                ['colab-sync-v2'],
                true,
                budget,
              );
              const active = connection;
              const abort = () => active.close();
              readSignal.addEventListener('abort', abort, { once: true });
              if (readSignal.aborted) abort();
              const result = await active.ready.then(
                (value) => ({ ok: true as const, title: value.title }),
                (error: unknown) => ({ ok: false as const, error }),
              );
              readSignal.removeEventListener('abort', abort);
              try {
                await active.closeAndJoin();
              } catch (error) {
                // No successor may start while this socket could still be closing.
                titleCleanupConfirmed = false;
                budget.remainingBytes = 0;
                throw error;
              }
              if (!result.ok) throw result.error;
              readSignal.throwIfAborted();
              requireValue(bound === current);
              return await titles.fillMissing(id, result.title, readSignal);
            } finally {
              if (!connection) admission.closeKeys();
            }
          }),
        );
        titleReads = request.then(
          () => {},
          () => {},
        );
        return request;
      },
      keeps: (id) => kept.has(id),
      async page(id, signal, before) {
        const pageSignal = scopedSignal(signal);
        let bound = current;
        const read = (session = bound) =>
          owned(async () => {
            const list = (page?: string) =>
              discover(
                mount,
                (space, owner) => verifyRegistration(session.registration, space, owner),
                pageSignal,
                { locate, page },
              );
            let boot = await list();
            // An archived topic is a page that the list names only to who opens it (#9479).
            if (!boot.pages.some((page) => page.pageId === id)) boot = await list(id);
            lastList = { boot, bound: session };
            kept.only(boot.pages);
            return boot;
          });
        // The list a recent open verified still describes this page while the live list names
        // the same revision for it: the token covers its epoch, cuts and page head.
        const reused = lastList?.bound === bound ? lastList.boot : undefined;
        const listed = reused?.pages.find((page) => page.pageId === id)?.revision;
        const open = (boot: Bootstrap) => {
          const page = boot.pages.find((page) => page.pageId === id);
          if (!page) throw new Error('Page unavailable');
          return new Live(
            mount,
            boot,
            bound.registration,
            { ...page },
            pageSignal,
            bound.remote,
            {
              ...owner,
              async refreshSharing(registration) {
                const session = current;
                requireValue(registration === session.registration);
                const fresh = await read(session);
                pageSignal.throwIfAborted();
                requireValue(current === session);
                const descriptor = fresh.pages.find((candidate) => candidate.pageId === id);
                if (!descriptor) throw new Error('Page unavailable');
                if (descriptor.epoch !== page.epoch) throw new Error('STALE_EPOCH');
                return descriptor.sharing;
              },
            },
            before instanceof Live ? before : undefined,
            kept,
          );
        };
        const confirm = () => {
          pageSignal.throwIfAborted();
          if (bound !== current) throw new Error('Remote session replaced');
        };
        let boot;
        // A page this window kept connects while its list is read again. It is handed over only when
        // the new list gives it the same key and the same sharing; else it opens anew (#9038).
        let live: Live | undefined;
        if (reused && listed !== undefined && listed === pageListFeed.revision(id)) boot = reused;
        else {
          const list = read();
          list.catch(() => {});
          if (reused?.pages.some((page) => page.pageId === id) && kept.has(id)) {
            await kept.left(id, pageSignal);
            confirm();
            live = open(reused);
          }
          try {
            boot = await list;
          } catch (error) {
            live?.close();
            live = undefined;
            if (!endedSession(error)) throw error;
            // One same-device refresh per page attempt; PageReopener owns all retry timing.
            await owner.reconnect(bound.registration, pageSignal);
            pageSignal.throwIfAborted();
            bound = current;
            boot = await read();
          }
          const page = boot.pages.find((page) => page.pageId === id);
          if (live && page?.epoch === live.page.epoch && page.sharing === live.page.sharing) {
            for (const key of Object.keys(live.page))
              if (!(key in page)) Reflect.deleteProperty(live.page, key);
            Object.assign(live.page, page);
          } else {
            live?.close();
            live = undefined;
          }
        }
        try {
          // What was typed here just before the page was left is stored first.
          if (!live) await kept.left(id, pageSignal);
          confirm();
          if (!live) {
            kept.only(boot.pages);
            live = open(boot);
          }
          return await live.snapshot();
        } catch (error) {
          live?.close();
          throw error;
        }
      },
    },
  };
}

/** This document's tab coordination for the live page list, where the browser has both APIs. */
function pageListCoordination(name: string): PageListCoordination | undefined {
  if (
    typeof navigator === 'undefined' ||
    !navigator.locks ||
    typeof BroadcastChannel !== 'function'
  )
    return undefined;
  return {
    name,
    locks: navigator.locks,
    channel: () => new BroadcastChannel(name),
    visible: () => document.visibilityState === 'visible',
    onVisible: (listener) => {
      const changed = () => document.visibilityState === 'visible' && listener();
      document.addEventListener('visibilitychange', changed);
      return () => document.removeEventListener('visibilitychange', changed);
    },
  };
}
