import type { ActivityObservation } from './agent-activity.js';
import type { ObservedMessageState } from './message-state.js';
import type { AnswerBatchContext, CommentContext, commentForAsk } from './thread-store.js';
import { requireValue } from '@tmt/colab-client';
import {
  AskController,
  UnadoptedAskError,
  type AskDestinations,
  type DirectoryReadFailure,
} from './ask-attempt.js';
import type { AskDestination, AdmittedSelection } from './ask-intent.js';
import { AskRecordStore } from './ask-record-store.js';
import { todoBlockId, todoText } from './ask-todo.js';
import { readAskViews, type AskRoot, type VerifiedAsks } from './ask-records.js';
import type { RemoteClient, RemoteAgent, SessionEvictedError } from './ask-remote.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { SendIdentityNotice } from './send-identity-notice.js';
import type { PreviewAttempt } from './ask-preview.js';
import type { Admission } from './admission.js';
import type { Connection } from './connection.js';
import { text } from './strings.js';
import type { JsonValue, OwnState } from './fold-protocol.js';
import type {
  StatusNotificationContext,
  statusNotificationForAsk,
} from './thread-status-notification.js';
import type { NotificationAdoption } from './thread-status-coordinator.js';

export type AgentDestination = AskDestination & {
  presence?: RemoteAgent['presence'];
  runningDriver?: RemoteAgent['runningDriver'];
  activity?: RemoteAgent['activity'];
  observedAtMs?: number;
};
export type AgentDirectoryObservation =
  | { kind: 'ready'; checkedAt: number; destinations: AgentDestination[] }
  | DirectoryReadFailure;
function agentDestinations(snapshot: AskDestinations): AgentDestination[] {
  return snapshot.machines.flatMap((machine) =>
    machine.agents.map((agent) => ({
      machine: machine.id,
      machineName: machine.name,
      online: machine.online,
      agent: agent.id,
      agentName: agent.name,
      presence: agent.presence,
      ...(agent.runningDriver ? { runningDriver: agent.runningDriver } : {}),
      ...(agent.activity ? { activity: agent.activity } : {}),
      ...(agent.observedAtMs !== undefined ? { observedAtMs: agent.observedAtMs } : {}),
      grantExpiresAt: snapshot.context.expiresAtMs,
      deviceName: snapshot.context.deviceName,
      grantRevision: snapshot.context.grantRevision,
      mode: snapshot.context.mode,
    })),
  );
}
type DiagramNotice = {
  operationId: string;
  claim(): Promise<boolean>;
};

export interface LiveAskOptions {
  space: string;
  page: string;
  shortId?: string;
  sharing: string;
  deviceId: string;
  key: CryptoKey;
  publicKey: Uint8Array;
  own(): OwnState;
  commentContext?(
    context: CommentContext,
  ): ReturnType<typeof commentForAsk> | Promise<ReturnType<typeof commentForAsk>>;
  /** The verified origin of a batch of answer comments: the canonical thread, all their IDs sorted,
   * and the composed answers. */
  answerContext?(
    batch: AnswerBatchContext,
  ): ReturnType<typeof commentForAsk> | Promise<ReturnType<typeof commentForAsk>>;
  statusContext?(
    context: StatusNotificationContext,
  ):
    | ReturnType<typeof statusNotificationForAsk>
    | Promise<ReturnType<typeof statusNotificationForAsk>>;
  publish(root: AskRoot, key: string, value: JsonValue): Promise<void>;
  connection(): Promise<Connection>;
  remote: RemoteClient;
  observe?(): void;
  observationUnavailable?(unavailable: boolean): void;
  activityObserved?(observation: ActivityObservation): void;
  messageStateObserved?(operationId: string, observed: ObservedMessageState | undefined): void;
  sessionEnded?(error?: SessionEvictedError): void;
  /** A block page: a comment Ask names the to-do it becomes once sent (#6474). */
  todos?(): boolean;
}

/** Page composition only. The controller owns operation policy and the Writer
 * owns encrypted publication. Constructing or reconnecting this facade sends
 * nothing. A send starts with a trusted user action or a claimed owner draw failure. */
export class LiveAsk implements AskBinding {
  #controller: AskController;
  #store: AskRecordStore;
  #selection: AdmittedSelection | null = null;
  #closed = false;
  readonly identity = new SendIdentityNotice();
  constructor(private options: LiveAskOptions) {
    const store = (this.#store = new AskRecordStore({
      space: options.space,
      page: options.page,
      deviceId: options.deviceId,
      publicKey: options.publicKey,
      readOwn: options.own,
      publish: options.publish,
    }));
    this.#controller = new AskController({
      store,
      remote: options.remote,
      key: options.key,
      observationUnavailable: (unavailable) => {
        if (!this.#closed) options.observationUnavailable?.(unavailable);
      },
      sessionEnded: (error) => {
        if (!this.#closed) options.sessionEnded?.(error);
      },
      identityNotice: (identity) => {
        if (!this.#closed) this.identity.show(identity);
      },
      activityRead: () => this.#observeDirectory(),
      activityObserved: (observation) => {
        if (!this.#closed) options.activityObserved?.(observation);
      },
      messageStateObserved: (operationId, observed) => {
        if (!this.#closed) options.messageStateObserved?.(operationId, observed);
      },
      selection: () => {
        requireValue(this.#selection !== null);
        return this.#selection;
      },
    });
  }
  async destinations(): Promise<AgentDestination[]> {
    requireValue(!this.#closed);
    const controller = this.#controller;
    const snapshot = await controller.destinations();
    requireValue(!this.#closed);
    return agentDestinations(snapshot);
  }
  /** Read-only status: no Ask preparation, cache admission or session recovery. */
  async #observeDirectory() {
    requireValue(!this.#closed);
    const connection = await this.options.connection();
    const validate = () => {
      requireValue(!this.#closed && connection.active);
      requireValue(connection.admission.head !== null && connection.admission.root !== null);
      connection.admission.validatePage(this.options.sharing);
    };
    await connection.run(async () => validate());
    const observation = await this.#controller.observeDestinations();
    requireValue((await this.options.connection()) === connection);
    await connection.run(async () => validate());
    return observation;
  }
  async observeDestinations(): Promise<AgentDirectoryObservation> {
    const observation = await this.#observeDirectory();
    return observation.kind === 'ready'
      ? {
          kind: 'ready',
          checkedAt: observation.checkedAt,
          destinations: agentDestinations(observation.snapshot),
        }
      : observation;
  }
  async #admit(): Promise<Connection> {
    const c = await this.options.connection();
    await c.run(async () => {
      requireValue(!this.#closed && c.active);
      const a = c.admission;
      requireValue(a.head !== null && a.root !== null);
      a.validatePage(this.options.sharing);
      a.author(this.options.deviceId, a.head.revision.toString());
    });
    return c;
  }
  async prepare(input: Parameters<AskBinding['prepare']>[0]): Promise<PreviewAttempt> {
    return this.#prepare(input);
  }
  async #prepare(
    input: Parameters<AskBinding['prepare']>[0],
    notification?: { status: StatusNotificationContext } | { diagram: DiagramNotice },
  ): Promise<PreviewAttempt> {
    const captured = structuredClone(input);
    const statusContext =
      notification && 'status' in notification ? structuredClone(notification.status) : undefined;
    const diagram = notification && 'diagram' in notification ? notification.diagram : undefined;
    requireValue(!this.#closed);
    const controller = this.#controller;
    const c = await this.#admit();
    // The comments this Ask is about, as the verified projection reports them (a retry's key).
    let askedIds: readonly string[] = [];
    const preview = await c.run(async () => {
      requireValue(!this.#closed && c.active);
      requireValue(!statusContext || !captured.context);
      // A batch is the answers of its own first comment's thread and nothing else.
      requireValue(
        !captured.batch ||
          (captured.context !== undefined &&
            captured.batch.answers[0]?.context.message.id === captured.context.message.id),
      );
      const notificationOrigin = statusContext
        ? await this.options.statusContext?.(statusContext)
        : undefined;
      const origin =
        notificationOrigin ??
        (captured.batch
          ? await this.options.answerContext?.(captured.batch)
          : captured.context
            ? await this.options.commentContext?.(captured.context)
            : undefined);
      requireValue(
        !this.#closed && c.active && (!(captured.context || statusContext) || origin !== undefined),
      );
      askedIds = origin?.messageIds ?? [];
      if (captured.retryOf !== undefined) {
        requireValue(captured.context?.message.writer === this.options.deviceId);
        requireValue(origin !== undefined && origin.messageIds.length > 0);
        await this.#store.checkRetry(
          origin.thread,
          origin.messageIds,
          captured.destination.machine,
          captured.destination.agent,
          captured.retryOf,
        );
        requireValue(!this.#closed && c.active);
      }
      const thread = origin?.thread ?? diagram?.operationId ?? crypto.randomUUID();
      // Only a person's comment in a thread becomes a to-do: never the page Chat, an answer batch or
      // a status notification. Its text is the comment as written, as the page reads it back.
      const todo =
        this.options.todos?.() &&
        captured.context &&
        // The page Chat's thread is named by its writer (`isChatThread`); it makes no to-do.
        captured.context.thread.id !== captured.context.thread.writer &&
        !captured.batch &&
        !notificationOrigin
          ? {
              block: await todoBlockId(this.options.page, thread),
              text: todoText(captured.comment, captured.destination.agentName),
            }
          : undefined;
      this.#selection = {
        space: this.options.space,
        page: this.options.page,
        thread,
        messageIds: origin?.messageIds ?? [],
        senderDevice: this.options.deviceId,
        quote: origin?.quote ?? captured.quote,
        comment: origin?.comment ?? captured.comment,
        title: captured.title,
        url: captured.url,
        shortId: this.options.shortId,
        ...(todo?.text ? { todo } : {}),
      };
      const operationId = notificationOrigin?.operationId ?? diagram?.operationId;
      return controller.prepare(captured.destination, operationId ? { operationId } : {});
    });
    let state: Awaited<ReturnType<PreviewAttempt['send']>> = { state: 'preview' };
    let pending: ReturnType<PreviewAttempt['send']> | undefined;
    return {
      preview,
      available: true,
      get state() {
        return { ...state };
      },
      send: () => {
        if (pending) return pending;
        state = { state: 'preparing' };
        pending = (async () => {
          try {
            try {
              await this.#admit();
              if (statusContext) await this.options.statusContext?.(statusContext);
              if (diagram) requireValue(await diagram.claim());
              if (captured.retryOf !== undefined) {
                requireValue(captured.context?.message.writer === this.options.deviceId);
                if (captured.batch) await this.options.answerContext?.(captured.batch);
                else await this.options.commentContext?.(captured.context);
              }
            } catch (error) {
              throw new UnadoptedAskError(error);
            }
            state = {
              state: (await controller.send(preview, captured.retryOf)).state,
              adopted: true,
            };
            this.options.observe?.();
          } catch (error) {
            if (error instanceof UnadoptedAskError) {
              if (captured.retryOf !== undefined && captured.context) {
                await this.#store.releaseRetry({
                  ...preview.view,
                  thread: captured.context.thread.id,
                  messageIds: askedIds,
                });
              }
              state = { state: 'failed', adopted: false };
            } else {
              const view = (await this.#store.views()).find(
                (value) => value.intent.operationId === preview.view.operationId,
              );
              state = view
                ? { state: view.state === 'dispatching' ? 'uncertain' : view.state, adopted: true }
                : { state: 'uncertain' };
            }
          }
          return { ...state };
        })();
        return pending;
      },
    };
  }
  /** Only the trusted Resolve coordinator calls this, after its status action
   * was admitted. It reuses the normal frozen/signing/ledger Send implementation. */
  async notifyStatus(
    context: StatusNotificationContext,
    title: string,
    url: string,
    destinations: readonly AgentDestination[],
  ): Promise<NotificationAdoption> {
    const captured = structuredClone(context);
    const matches = destinations.filter(
      (value) =>
        value.machine === captured.recipient.machine && value.agent === captured.recipient.agent,
    );
    if (matches.length !== 1 || matches[0].online !== 'online' || matches[0].presence === 'offline')
      return { adopted: false, reason: 'RECIPIENT_UNAVAILABLE' };
    let attempt: PreviewAttempt;
    try {
      attempt = await this.#prepare(
        { title, url, quote: '', comment: '', destination: matches[0] },
        { status: captured },
      );
    } catch {
      return { adopted: false, reason: 'PREPARATION_FAILED' };
    }
    await attempt.send();
    // An admitted intent retains held/refused/uncertain outcomes in the normal
    // ledger. An unavailable read is not evidence that Send never happened.
    const adopted = (await this.#store.views()).some(
      (value) => value.intent.operationId === captured.recipient.operationId,
    );
    return adopted ? { adopted: true } : { adopted: false, reason: 'PREPARATION_FAILED' };
  }
  /** A native owner claim authorizes exactly one draw notice through the usual Ask ledger. */
  async notifyDiagram(
    agent: string,
    title: string,
    url: string,
    comment: string,
    diagram: DiagramNotice,
  ): Promise<void> {
    const matches = (await this.destinations()).filter((entry) => entry.agent === agent);
    const destination = matches[0];
    if (
      matches.length !== 1 ||
      destination.online !== 'online' ||
      destination.presence === 'offline'
    )
      return;
    const attempt = await this.#prepare(
      { title, url, quote: '', comment, destination },
      { diagram },
    );
    await attempt.send();
  }

  async recheck(operationId: string): Promise<void> {
    requireValue(!this.#closed);
    const controller = this.#controller;
    await this.#admit();
    await controller.recover(operationId);
    this.options.observe?.();
  }
  async sendNow(operationId: string): Promise<void> {
    requireValue(!this.#closed);
    const controller = this.#controller;
    await this.#admit();
    await controller.sendNow(operationId);
    this.options.observe?.();
  }
  async abandon(operationId: string): Promise<void> {
    requireValue(!this.#closed);
    const controller = this.#controller;
    await this.#admit();
    await controller.abandon(operationId);
  }
  async observe(signal: AbortSignal, refreshOlder = false): Promise<void> {
    requireValue(!this.#closed);
    const controller = this.#controller;
    signal.throwIfAborted();
    await controller.observe(signal, refreshOlder);
  }
  close(): void {
    this.#closed = true;
  }
}

/** Each key comes from admitted stream authority, never record author fields.
 * Crypto is complete before these detached presentation rows reach React. */
export async function pageAsks(
  own: OwnState,
  admission: Admission,
  signingKey: (writer: string) => Uint8Array | undefined,
  verified?: VerifiedAsks,
): Promise<PageAsk[]> {
  const views = await readAskViews(own, admission, signingKey, verified);
  let canPublish = false;
  try {
    requireValue(admission.head !== null);
    admission.author(admission.registration.deviceId, admission.head.revision.toString());
    canPublish = true;
  } catch {
    // Historical read admission never supplies current write authority.
  }
  return views.map((view) => ({
    operationId: view.intent.operationId,
    thread: view.intent.thread,
    messageIds: view.intent.messageIds,
    writer: view.writer,
    message: view.intent.message,
    deliveredMessage: `[remote: ${view.deviceName}]\n${view.intent.message}`,
    agent: view.intent.agent,
    agentName: view.agentName || text.askAgentLabel,
    deviceName:
      view.writer === admission.registration.deviceId
        ? text.askYou
        : view.deviceName || text.askDeviceLabel,
    issuedAt: view.intent.issuedAt,
    machine: view.intent.machine,
    state: view.state,
    reason: view.reason,
    requestId: view.requestId,
    canTrack: canPublish && view.writer === admission.registration.deviceId,
    ...(view.reply ? { reply: view.reply.body } : {}),
    resultUnavailable: ['RESULT_UNAVAILABLE', 'REPLY_TOO_LARGE'].includes(view.reason ?? ''),
  }));
}
