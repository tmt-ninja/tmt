import { Alert, AlertTitle, AlertDescription, UiTheme } from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { getTheme, subscribeTheme } from './theme.js';
import { Check, Diamond, X } from 'lucide-react';
import { BrowserAction, BusyMark } from '@tmt/browser-ui/react';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { PageAttribution } from './page-attribution.js';
import { QuestionRegistryView } from './question-registry-view.js';
import type { MetadataInput, MetadataOutcome, ReaderMetadata } from './link-metadata.js';
import type { PageView } from './transport.js';
import { text } from './strings.js';
import './metadata-dialogs.css';
const t = text.metadata;
const noStatus = () => undefined;
const noSubscription = () => () => {};
interface Status {
  key: string;
  busy: boolean;
  outcome?: MetadataOutcome;
  error?: string;
}

/** Link controls only prepare requests. Owner admission and identity resolution stay remote. */
export function ReaderMetadataInfo({
  view,
  metadata,
}: {
  view: PageView;
  metadata?: ReaderMetadata;
}) {
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const observed = useSyncExternalStore(
    metadata?.subscribe ?? noSubscription,
    metadata?.snapshot ?? noStatus,
    noStatus,
  );
  const [error, setError] = useState<{ key: string; message: string }>();
  const status: Status | undefined = error
    ? { key: error.key, busy: false, error: error.message }
    : observed
      ? {
          key: 'id' in observed.request.body ? observed.request.body.id : '',
          busy: observed.busy,
          outcome: observed.outcome,
        }
      : undefined;
  const alive = useRef(true);
  const inFlight = useRef(false);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const enabled = metadata !== undefined && !view.archived && view.pageType !== 'shell';
  const blocked = status?.busy || status?.outcome?.state === 'unconfirmed';
  async function send(input: MetadataInput, key: string): Promise<MetadataOutcome | undefined> {
    if (!metadata || !enabled || blocked || inFlight.current) return;
    inFlight.current = true;
    setError(undefined);
    try {
      return await metadata.send(input);
    } catch {
      if (alive.current) setError({ key, message: t.requestInvalid });
    } finally {
      inFlight.current = false;
    }
  }
  async function check() {
    if (!metadata || !status?.outcome || status.busy) return;
    await metadata.check(status.outcome.operationId);
  }
  const label = status?.busy
    ? t.changing
    : status?.outcome?.state === 'applied'
      ? t.applied
      : status?.outcome?.state === 'unconfirmed'
        ? t.unconfirmed
        : t.notApplied;
  const detail =
    status?.error ??
    (status?.outcome?.state === 'refused'
      ? status.outcome.message
      : status?.outcome?.state === 'ended'
        ? text.readerEnded
        : status?.outcome?.state === 'not-sent'
          ? t.notSent
          : status?.outcome?.state === 'unconfirmed'
            ? t.requestUnconfirmed
            : undefined);
  const notice = status && (
    <UiTheme theme={theme}>
      <Alert
        data-testid="reader-metadata-status"
        role={status.error || status.outcome?.state === 'refused' ? 'alert' : 'status'}
        variant={
          status.error ||
          status.outcome?.state === 'refused' ||
          status.outcome?.state === 'not-sent'
            ? 'destructive'
            : 'default'
        }
      >
        <AlertTitle
          className="metadata-request-title"
          data-waiting={status.busy || status.outcome?.state === 'unconfirmed' ? '' : undefined}
        >
          <span aria-hidden="true">
            {status.busy ? (
              <BusyMark />
            ) : status.outcome?.state === 'applied' ? (
              <Check />
            ) : status.outcome?.state === 'unconfirmed' ? (
              <Diamond fill="currentColor" />
            ) : (
              <X />
            )}
          </span>
          {label}
        </AlertTitle>
        {(detail || status.outcome?.state === 'unconfirmed') && (
          <AlertDescription>
            {detail}
            {status.outcome?.state === 'unconfirmed' && (
              <BrowserAction
                type="button"
                variant="text"
                label={t.checkResult}
                disabled={status.busy}
                onActivate={() => {
                  void check();
                }}
              />
            )}
          </AlertDescription>
        )}
      </Alert>
    </UiTheme>
  );
  return (
    <>
      <section>
        <h3>{text.aboutAuthor}</h3>
        <PageAttribution
          owner={view.owner}
          originalAuthor={view.originalAuthor}
          publisherAgent={view.publisherAgent}
        />
        {notice}
      </section>
      {view.questions !== undefined && (
        <section>
          <h3>{t.questions}</h3>
          {!enabled && <p>{view.archived ? t.archived : t.ownerOnly}</p>}
          <QuestionRegistryView
            view={view}
            renderAction={
              enabled
                ? (question) => (
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={question.state === 'handled' ? t.reopen : t.handle}
                      busy={status?.busy && status.key === question.id}
                      disabled={!!blocked}
                      onActivate={() => {
                        const target = view.questions?.find((entry) => entry.id === question.id);
                        if (target)
                          void send(
                            {
                              action:
                                question.state === 'handled'
                                  ? 'question.reopen'
                                  : 'question.handle',
                              body: { id: question.id },
                              target: { ...target },
                            },
                            question.id,
                          );
                      }}
                    />
                  )
                : undefined
            }
          />
        </section>
      )}
    </>
  );
}
