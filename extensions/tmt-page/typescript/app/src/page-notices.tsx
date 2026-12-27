import { BrowserAction, BrowserCommand } from '@tmt/browser-ui/react';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import { Link } from '@tanstack/react-router';
import { useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import { SessionEvictedError } from './ask-remote.js';
import { blockDraftClipboardText, restorable, type BlockDraftStore } from './block-drafts.js';
import type { ConnectionState, EndedAction } from './connection-model.js';
import { NoticeCard } from './notice-card.js';
import { OwnPublicationTimeout } from './own-publication.js';
import { SessionLimitError } from './session-limit-error.js';
import { SessionLimitBody } from './session-limit.js';
import { FAILED_MARK, text } from './strings.js';
import { terminalFailure } from './terminal-failure.js';
import type { PageView } from './transport.js';

export const managementChanged = 'Management changed. Reopen the page to load its latest state.';

/** A terminal refusal as a sentence; its raw code stays as a small reference. */
export function TerminalFailure({
  error,
  accessEnded = false,
  reference: showReference = true,
}: {
  error: Error;
  accessEnded?: boolean;
  reference?: boolean;
}) {
  if (error.message === managementChanged) return <p>{managementChanged}</p>;
  const { sentence, reference, referenceLabel } = terminalFailure(error);
  return (
    <>
      <p>{accessEnded ? text.failureAccessRefused : sentence}</p>
      {showReference && reference && (
        <p>
          <small className="failure-reference">
            {text.failureCodeLabel}{' '}
            <code
              className="tmt-ui-code"
              data-failure-reference
              title={reference}
              data-own-publication={
                error instanceof OwnPublicationTimeout && error.diagnostic
                  ? JSON.stringify(error.diagnostic)
                  : undefined
              }
            >
              {referenceLabel}
            </code>
          </small>
        </p>
      )}
    </>
  );
}

/** Open this pairing's kept text only for a trusted Copy action. */
function EndedDraftCopy({ store, page, blocks, mode }: EndedDraftSource) {
  const [feedback, setFeedback] = useState('');
  const scope = useRef<AbortController>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    scope.current = controller;
    setFeedback('');
    return () => controller.abort();
  }, [store, page, mode]);

  return (
    <>
      {mode === 'legacy' && <p>{text.blockDraftsBeforePairing}</p>}
      <BrowserAction
        type="button"
        variant="secondary"
        presentation="compact"
        label={mode === 'device' ? text.copyDeviceBlockDrafts : text.copyBlockDrafts}
        onActivate={async (event) => {
          if (!event.nativeEvent.isTrusted || !scope.current) return;
          const { signal } = scope.current;
          const read = async () => {
            const drafts = restorable(page, await store.load(page));
            signal.throwIfAborted();
            if (!drafts.length) throw new Error('No kept block drafts');
            return blockDraftClipboardText(drafts, blocks ?? {});
          };
          try {
            if (typeof ClipboardItem === 'function' && navigator.clipboard.write) {
              // Start the clipboard write in the click. Some browsers require user activation
              // even though reading and opening the sealed record is asynchronous.
              const plain = read().then((value) => new Blob([value], { type: 'text/plain' }));
              void plain.catch(() => {}); // The clipboard may refuse before consuming the data.
              await navigator.clipboard.write([new ClipboardItem({ 'text/plain': plain })]);
            } else {
              await navigator.clipboard.writeText(await read());
            }
            if (!signal.aborted) setFeedback(text.blockDraftsCopied);
          } catch {
            if (!signal.aborted) setFeedback(text.blockDraftsCopyFailed);
          }
        }}
      />
      <span role="status">{feedback}</span>
    </>
  );
}

export interface EndedDraftSource {
  store: BlockDraftStore;
  page: string;
  blocks: PageView['blocks'];
  mode: 'device' | 'legacy';
}

/** The ended message shared by the page card and the drawer row. The row leaves out the code. */
export function EndedBody({
  error,
  action,
  compact,
  kept,
  ownerKept,
  draftCopy,
}: {
  error: Error;
  action: EndedAction;
  compact?: boolean;
  /** A page of blocks: what was typed while it reconnected stays on this device (#6795). */
  kept?: boolean;
  ownerKept?: boolean;
  draftCopy?: EndedDraftSource;
}) {
  if (error instanceof SessionEvictedError)
    return <SessionLimitBody limit={error.limit} settingsUrl={error.settingsUrl} />;
  if (error instanceof SessionLimitError)
    return <SessionLimitBody refused limit={error.limit} settingsUrl={error.settingsUrl} />;
  return (
    <>
      <TerminalFailure error={error} reference={!compact} />
      {ownerKept && <p>{text.blockDraftsKeptForOwner}</p>}
      {kept && !ownerKept && <p>{text.blockDraftsKept}</p>}
      {action === 'pair' && (
        <>
          {draftCopy && <EndedDraftCopy {...draftCopy} />}
          <p>{text.pairAgain}</p>
          <BrowserCommand text={text.pairCommand} />
        </>
      )}
    </>
  );
}

/** All that is left once this browser may not open the space any more: why, and what helps. */
export function AccessEndedNotice({
  error,
  ownerKept,
  draftCopy,
}: {
  error: Error;
  ownerKept?: boolean;
  draftCopy?: EndedDraftSource;
}) {
  return (
    <NoticeCard
      view
      state="blocked"
      eyebrow={text.product}
      title={text.accessEnded}
      actions={
        <BrowserAction
          type="button"
          variant="text"
          label={text.reload}
          onActivate={() => location.reload()}
        />
      }
    >
      <EndedBody error={error} action="pair" compact ownerKept={ownerKept} draftCopy={draftCopy} />
    </NoticeCard>
  );
}

export function EndedLink({ action, primary = false }: { action: EndedAction; primary?: boolean }) {
  return (
    <>
      {action === 'reload' && (
        <BrowserAction
          type="button"
          variant={primary ? 'primary' : 'text'}
          label={text.reload}
          onActivate={() => location.reload()}
        />
      )}
      <Link className={ui.action} data-variant="text" to="/">
        {text.retry}
      </Link>
    </>
  );
}

/** The ended notice takes its height from the scroller under it. A thread scrolled to a place stays
 * at that place on the screen; one at its top moves down, so its header is never scrolled away. */
export function keepReadingPlace(notice: HTMLElement | null) {
  const region = notice?.nextElementSibling;
  if (notice && region && region.scrollTop > 0) region.scrollTop += notice.offsetHeight;
}

/** The page owner projects C1 once; composers do not classify transport errors. */
export type ComposerConnectionPresentation = {
  phase: 'reconnecting' | 'ended';
  body: ReactNode;
};
export function composerConnection(
  state: ConnectionState,
): ComposerConnectionPresentation | undefined {
  if (state.phase === 'connected') return undefined;
  return {
    phase: state.phase,
    body:
      state.phase === 'reconnecting' ? (
        text.reconnecting
      ) : (
        <>
          <EndedBody error={state.error} action={state.action} compact />
          <EndedLink action={state.action} />
        </>
      ),
  };
}

type EndedPresentation = ReturnType<typeof terminalFailure>;

/** An ended connection under the header of an open drawer or panel: the same sentence and action as
 * the page's own card. */
export function EndedPanelNotice({
  presentation,
  action,
  ...body
}: Omit<ComponentProps<typeof EndedBody>, 'compact'> & { presentation?: EndedPresentation }) {
  return (
    <div className="drawer-recovery" role="status" data-tone={presentation?.state}>
      <span className="drawer-recovery-state">
        <span aria-hidden="true">
          {presentation?.state === 'inactive' ? '○ ' : `${FAILED_MARK} `}
        </span>
        {text.blocked}
      </span>
      <EndedBody action={action} compact {...body} />
      <EndedLink action={action} />
    </div>
  );
}

/** The card in the place of a page that cannot be shown: its connection ended, or its frame left the
 * page or failed. */
export function BlockedPageNotice({
  presentation,
  action,
  error,
  navigation,
  tooLarge,
  ...body
}: Omit<ComponentProps<typeof EndedBody>, 'compact' | 'error'> & {
  presentation?: EndedPresentation;
  error: Error | null;
  /** The frame went to another address; otherwise it failed. */
  navigation: boolean;
  /** Whether the source is over the limit of the renderer; asked only when the frame failed. */
  tooLarge(): boolean;
}) {
  return (
    <NoticeCard
      state={presentation?.state ?? 'blocked'}
      stateLabel={presentation?.state === 'inactive' ? text.notConnected : undefined}
      eyebrow={text.product}
      title={text.blocked}
      actions={<EndedLink action={action} primary={presentation?.state === 'inactive'} />}
    >
      {error ? (
        <EndedBody error={error} action={action} {...body} />
      ) : (
        <>
          <p>{navigation ? text.navigation : text.failed}</p>
          {!navigation && tooLarge() && <p>{text.limit}</p>}
        </>
      )}
    </NoticeCard>
  );
}
