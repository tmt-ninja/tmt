import { BrowserAction, BrowserDialog, BrowserField } from '@tmt/browser-ui/react';
import { useEffect, useId, useRef, useState, type Ref } from 'react';
import { useAgentDirectory } from './agent-directory.js';
import { Listbox } from './components/listbox.js';
import { QuestionRegistryView } from './question-registry-view.js';
import { SaveRefused, type MetadataAction } from './save.js';
import { TeamFields, useTeamFields } from './team-fields.js';
import type { PageTransport } from './transport.js';
import type { PageBinding, PageView } from './transport.js';
import { useNotificationModalPresence } from './reply-notification-context.js';
import { creatorName } from './page-attribution.js';
import { text } from './strings.js';
import './metadata-dialogs.css';
const t = text.metadata;

type Kind = 'creator' | 'questions';
type Props = { view: PageView; binding?: PageBinding; onDismiss(): void };

/** Closing replaces the editor lifetime. A late publication still follows the binding, but cannot
 * dismiss or overwrite a newly opened dialog. Metadata never reads or owns the source draft. */
export function MetadataDialogs({ kind, ...props }: Props & { kind: Kind | null }) {
  return kind === null ? null : <MetadataEditor key={kind} kind={kind} {...props} />;
}
function MetadataEditor({ kind, view, binding, onDismiss }: Props & { kind: Kind }) {
  const fieldId = useId();
  const owner = binding?.canMetadata?.() === true && !view.archived;
  const { directory, retry } = useAgentDirectory(
    kind === 'creator' && owner ? binding?.ask : undefined,
  );
  const [selection, setSelection] = useState(
    view.creator?.agent.id ?? view.creationRecipient?.agentId ?? '',
  );
  const [query, setQuery] = useState('');
  const [listOpen, setListOpen] = useState(true);
  const [revision, setRevision] = useState<string>();
  const [error, setError] = useState<string>();
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState<string>();
  const shown = useRef(view);
  shown.current = view;
  const busy = useRef(false);
  const alive = useRef(true);
  const report = useNotificationModalPresence();
  useEffect(() => {
    alive.current = true;
    report(true);
    return () => {
      alive.current = false;
      report(false);
    };
  }, [report]);
  useEffect(() => {
    if (!owner || !binding?.metadataRevision) return;
    let active = true;
    setRevision(undefined);
    void binding.metadataRevision(shown.current).then(
      (value) => {
        if (active) setRevision(value);
      },
      (failure: unknown) => {
        if (active) setError(failure instanceof Error ? failure.message : t.unavailable);
      },
    );
    return () => {
      active = false;
    };
  }, [owner, binding, attempt]);
  async function submit(action: MetadataAction, body: Record<string, unknown>, key: string) {
    if (busy.current || !owner || !revision || !binding?.metadata) return;
    busy.current = true;
    setPending(key);
    setError(undefined);
    try {
      await binding.metadata(action, body, revision);
      if (!alive.current) return;
      if (kind === 'creator') onDismiss();
      else setAttempt((value) => value + 1);
    } catch (failure) {
      if (alive.current) setError(failure instanceof Error ? failure.message : t.unavailable);
    } finally {
      busy.current = false;
      if (alive.current) setPending(undefined);
    }
  }
  const agents =
    directory.state === 'ready'
      ? [...new Map(directory.agents.map((agent) => [agent.agent, agent])).values()]
      : [];
  const selected = agents.find((agent) => agent.agent === selection);
  const current = view.creator?.agent.id ?? view.creationRecipient?.agentId;
  return (
    <BrowserDialog
      open
      title={kind === 'creator' ? t.creatorTitle : t.questions}
      onDismiss={() => {
        if (!busy.current) onDismiss();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={kind === 'creator' ? t.cancel : t.close}
            disabled={!!pending}
            onActivate={onDismiss}
          />
          {kind === 'creator' && owner && (
            <BrowserAction
              type="button"
              variant="primary"
              label={t.setCreator}
              disabled={!selected || selection === current || !revision}
              busy={pending === 'creator'}
              onActivate={() => {
                if (selected)
                  void submit(
                    'creator.set',
                    { agent: { id: selected.agent, name: selected.agentName } },
                    'creator',
                  );
              }}
            />
          )}
        </>
      }
    >
      <div className="metadata-editor">
        {!owner && <p>{t.ownerOnly}</p>}
        {error && (
          <div role="alert">
            <p>{error}</p>
            <BrowserAction
              type="button"
              variant="secondary"
              label={t.retry}
              disabled={!!pending}
              onActivate={() => {
                setError(undefined);
                setAttempt((value) => value + 1);
                retry();
              }}
            />
          </div>
        )}
        {kind === 'creator' ? (
          <>
            <p>{t.creatorHint}</p>
            <p>{t.currentCreator(creatorName(view) ?? t.noCreator)}</p>
            {owner &&
              (directory.state === 'ready' ? (
                <BrowserField
                  controlId={fieldId}
                  label={t.findAgent}
                  renderControl={(field) => (
                    <Listbox
                      label={t.creator}
                      presentation="results"
                      options={agents
                        .filter((agent) =>
                          agent.agentName.toLowerCase().includes(query.toLowerCase()),
                        )
                        .map((agent) => ({ value: agent.agent, label: agent.agentName }))}
                      value={selection}
                      disabled={!!pending}
                      onChange={setSelection}
                      inputTrigger={{
                        open: listOpen,
                        onOpenChange: setListOpen,
                        render: (props) => (
                          <input
                            {...field}
                            {...props}
                            className={`${field.className} metadata-creator-search`}
                            ref={props.ref as Ref<HTMLInputElement>}
                            placeholder={t.findAgent}
                            value={query}
                            disabled={!!pending}
                            onChange={(event) => {
                              setQuery(event.target.value);
                              setListOpen(true);
                            }}
                          />
                        ),
                      }}
                    />
                  )}
                />
              ) : directory.state === 'loading' && binding?.ask ? (
                <p role="status">{t.loading}</p>
              ) : (
                <div role="status">
                  <p>
                    {t.directoryUnavailable(
                      directory.state === 'failed' ? directory.code : undefined,
                    )}
                  </p>
                  <BrowserAction
                    type="button"
                    variant="secondary"
                    label={t.retry}
                    onActivate={retry}
                  />
                </div>
              ))}
          </>
        ) : (
          <QuestionRegistryView
            view={view}
            renderAction={
              owner
                ? (question) => (
                    <BrowserAction
                      type="button"
                      variant="secondary"
                      label={question.state === 'handled' ? t.reopen : t.handle}
                      disabled={!revision || (!!pending && pending !== question.id)}
                      busy={pending === question.id}
                      onActivate={() =>
                        void submit(
                          question.state === 'handled' ? 'question.reopen' : 'question.handle',
                          { id: question.id },
                          question.id,
                        )
                      }
                    />
                  )
                : undefined
            }
          />
        )}
      </div>
    </BrowserDialog>
  );
}

export function TeamWorkDialog({
  view,
  binding,
  onDismiss,
  onConfirm,
  transport,
  pageId,
  onOpen,
  onMove,
}: Props & {
  transport: PageTransport;
  pageId: string;
  onOpen(id: string): void;
  onMove(target: string, title: string, expected: string | undefined): Promise<string | undefined>;
  onConfirm(): void;
}) {
  const labels = text.teamWorkPage;

  const shown = useRef(view).current;
  const lock = useRef(false);
  const alive = useRef(false);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const form = useTeamFields(transport, transport.management, { id: pageId, view: shown });
  const ownerChanged = form.ownerId !== (shown.owner?.id ?? '');
  const parentChanged = form.parent !== (form.original ?? '');
  const changed = form.team !== (shown.team ?? '') || ownerChanged || parentChanged;
  const [pending, setPending] = useState<'save' | 'clear'>();
  const [error, setError] = useState<string>();
  const owner = binding?.canMetadata?.() === true && !view.archived;

  async function submit(team: string | null) {
    if (lock.current || !owner || !binding?.metadataRevision || !binding.metadata) return;
    lock.current = true;
    setPending(team === null ? 'clear' : 'save');
    setError(undefined);
    try {
      const revision = await binding.metadataRevision(shown, 'team');
      const fields = {
        ...(team !== (shown.team ?? null) ? { team } : {}),
        ...(team !== null && ownerChanged ? { owner: form.ownerId || null } : {}),
      };
      if (Object.keys(fields).length) await binding.metadata('page.set', fields, revision);
      if (team !== null && parentChanged && alive.current) {
        const failure = await onMove(
          form.parent,
          form.parents.find((p) => p.id === form.parent)?.label ?? '',
          form.original,
        );
        if (failure) {
          if (alive.current) setError(Object.keys(fields).length ? labels.moveFailed : failure);
          return;
        }
      }
      if (alive.current) onConfirm();
    } catch (failure) {
      if (alive.current)
        setError(
          failure instanceof SaveRefused
            ? failure.code === 'COLAB_TEAM_TAKEN'
              ? labels.taken
              : failure.message
            : labels.failed,
        );
    } finally {
      lock.current = false;
      if (alive.current) setPending(undefined);
    }
  }
  return (
    <BrowserDialog
      open
      title={labels.title}
      onDismiss={() => {
        if (!lock.current) onDismiss();
      }}
      actions={
        <>
          {shown.team && (
            <BrowserAction
              type="button"
              variant="secondary"
              label={labels.clear}
              disabled={!owner || !!pending}
              busy={pending === 'clear'}
              onActivate={() => void submit(null)}
            />
          )}
          <BrowserAction
            type="button"
            variant="secondary"
            label={t.cancel}
            disabled={!!pending}
            onActivate={onDismiss}
          />
          <BrowserAction
            type="button"
            variant="primary"
            label={labels.save}
            disabled={
              !owner ||
              !form.ready ||
              !form.valid ||
              !!pending ||
              !changed ||
              (!form.team && !!shown.team)
            }
            busy={pending === 'save'}
            onActivate={() => void submit(form.team)}
          />
        </>
      }
    >
      <div className="metadata-editor">
        <p className="new-page-note">{labels.page(shown.title ?? '')}</p>
        <TeamFields form={form} existing disabled={!owner || !!pending} onOpen={onOpen} />
        {shown.pageType !== 'blocks' && <p className="new-page-note">{labels.htmlNote}</p>}
        {error && !form.holder && <p role="alert">{error}</p>}
      </div>
    </BrowserDialog>
  );
}
