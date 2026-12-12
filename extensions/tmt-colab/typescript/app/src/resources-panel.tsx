import {
  BrowserAction,
  BrowserDialog,
  BrowserField,
  BrowserList,
  BrowserListRow,
  BrowserMenu,
} from '@tmt/browser-ui/react';
import { FileText, GitPullRequest, Link2, PanelTop, Pin } from 'lucide-react';
import { useEffect, useId, useMemo, useState } from 'react';
import { useAttachmentOpener } from './attachment-opener.js';
import type { AttachmentBinding } from './attachment-service.js';
import {
  projectPageResources,
  type PageResource,
  type ResourceOccurrence,
} from './page-resources.js';
import type { ResourceOverride } from './resource-state.js';
import { SaveRefused } from './save.js';
import type { PageBinding, PageView } from './transport.js';
import { text } from './strings.js';
import './resources-panel.css';

const labels = text.resources;
const groups = ['pinned', 'github', 'colab', 'attachment', 'other', 'removed'] as const;
type Edit = { key: string } & (
  | { op: 'rename'; title: string }
  | { op: 'clearTitle' | 'pin' | 'unpin' | 'remove' | 'restore' }
);

function provenance(source: ResourceOccurrence) {
  return labels.provenance(source.chat ? text.chat : text.comments, source.author);
}

function FileAction({
  target,
  binding,
  title,
}: {
  target: Extract<PageResource['target'], { kind: 'attachment' }>;
  binding?: AttachmentBinding;
  title: string;
}) {
  const { descriptor, message, revision } = target;
  const reader = useAttachmentOpener(
    binding,
    { kind: 'message', writer: message.writer, messageId: message.id, revision },
    [descriptor],
  );
  return (
    <>
      <BrowserAction
        type="button"
        variant="text"
        label={title}
        disabled={!binding || !!reader.busy}
        onActivate={(event) => {
          if (event.isTrusted) void reader.download(descriptor);
        }}
      />
      {reader.failed.has(descriptor.attachmentId) && (
        <span role="alert">
          {text.attachmentReason[reader.failed.get(descriptor.attachmentId)!]}
        </span>
      )}
    </>
  );
}

export function usePageResources(
  view: PageView,
  context: Parameters<typeof projectPageResources>[1],
) {
  const [projected, setProjected] = useState<{
    context: typeof context;
    threads: PageView['threads'];
    asks: PageView['asks'];
    resources?: PageResource[];
    failed?: true;
  }>();
  const { threads, asks, discussionPending } = view;
  useEffect(() => {
    if (discussionPending) return;
    let current = true;
    void projectPageResources({ threads, asks }, context).then(
      (resources) => {
        if (current) setProjected({ context, threads, asks, resources });
      },
      () => {
        if (current) setProjected({ context, threads, asks, failed: true });
      },
    );
    return () => {
      current = false;
    };
  }, [threads, asks, context, discussionPending]);

  const result =
    !discussionPending &&
    projected?.context === context &&
    projected.threads === threads &&
    projected.asks === asks
      ? projected
      : undefined;
  const active = useMemo(
    () => result?.resources?.filter((row) => !view.resources?.entries[row.key]?.removed),
    [result, view.resources],
  );
  if (!result) return;
  return {
    resources: result.resources,
    active,
    failed: result.failed,
  };
}

export function ResourcesPanel({
  view,
  result,
  binding,
  blocked,
  openLink,
  openOriginal,
}: {
  view: PageView;
  result: ReturnType<typeof usePageResources>;
  binding?: PageBinding;
  blocked?: boolean;
  openLink: (href: string, trigger: HTMLElement) => void;
  openOriginal: (source: ResourceOccurrence) => void;
}) {
  const [search, setSearch] = useState('');
  const [showRemoved, setShowRemoved] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const [rename, setRename] = useState<{
    row: PageResource;
    title: string;
    revision: Promise<string>;
  }>();
  const id = useId();
  const owner =
    !blocked && binding?.canMetadata?.() && binding.metadata && binding.metadataRevision;
  const overrides = view.resources?.entries;
  const commit = async (edit: Edit, revision?: Promise<string>) => {
    if (!owner || pending) return;
    setError('');
    setPending(true);
    try {
      await binding!.metadata!(
        'page.resource',
        edit,
        await (revision ?? binding!.metadataRevision!(view, { resourceKey: edit.key })),
      );
      setRename(undefined);
    } catch (error) {
      if (error instanceof SaveRefused && error.code === 'COLAB_STALE_BASE') {
        setRename(undefined);
        setError(labels.stale);
      } else {
        setError(
          error instanceof SaveRefused && error.code === 'COLAB_CAPACITY'
            ? labels.capacity
            : labels.saveFailed,
        );
      }
    } finally {
      setPending(false);
    }
  };

  const query = search.trim().toLocaleLowerCase();
  const rows = ((showRemoved ? result?.resources : result?.active) ?? []).filter((resource) => {
    const override = overrides?.[resource.key];
    const terms = [
      override?.title ?? override?.agentTitle?.value ?? resource.title,
      resource.target.kind === 'attachment'
        ? resource.target.descriptor.filename
        : resource.target.href,
      resource.first.author,
      resource.latest.author,
    ];
    return terms.some((term) => term.toLocaleLowerCase().includes(query));
  });
  const rowGroup = (row: PageResource) => {
    const override = overrides?.[row.key];
    return override?.removed ? 'removed' : override?.pinned ? 'pinned' : row.group;
  };
  const renderAction = (row: PageResource, title: string, override?: ResourceOverride) => {
    if (override?.removed) return <span>{title}</span>;
    if (row.target.kind === 'attachment')
      return (
        <FileAction target={row.target} binding={binding?.discussion?.attachments} title={title} />
      );
    const href = row.target.href;
    return (
      <BrowserAction
        type="button"
        variant="text"
        label={title}
        onActivate={(event) => {
          if (event.isTrusted) openLink(href, event.currentTarget);
        }}
      />
    );
  };
  return (
    <section className="resources-panel" aria-label={labels.tab}>
      <BrowserField
        controlId={`${id}-search`}
        label={labels.search}
        renderControl={(field) => (
          <input
            {...field}
            type="search"
            placeholder={labels.search}
            value={search}
            onChange={(event) => setSearch(event.currentTarget.value)}
          />
        )}
      />
      {owner && result?.resources?.some((row) => overrides?.[row.key]?.removed) && (
        <label className="resources-removed-toggle">
          <input
            type="checkbox"
            checked={showRemoved}
            onChange={(event) => setShowRemoved(event.currentTarget.checked)}
          />
          {labels.showRemoved}
        </label>
      )}
      {error && !rename && <p role="alert">{error}</p>}
      {result?.failed ? (
        <p role="alert">{labels.readFailed}</p>
      ) : !result ? (
        <p role="status">{labels.loading}</p>
      ) : rows.length === 0 ? (
        <p>{query ? labels.noMatch : labels.empty}</p>
      ) : (
        groups.map((group) => {
          const items = rows.filter((row) => rowGroup(row) === group);
          if (!items.length) return null;
          const heading = labels.groups[group];
          return (
            <section key={group}>
              <h3>{heading}</h3>
              <BrowserList label={heading}>
                {items.map((row) => {
                  const saved = overrides?.[row.key];
                  const title = saved?.title ?? saved?.agentTitle?.value ?? row.title;
                  const titleAgent = saved?.title ? undefined : saved?.agentTitle?.agent;
                  const status = saved?.status;
                  const sameAgent =
                    titleAgent?.id === status?.agent.id && titleAgent?.name === status?.agent.name;
                  const Icon = saved?.pinned
                    ? Pin
                    : row.group === 'github'
                      ? GitPullRequest
                      : row.group === 'colab'
                        ? PanelTop
                        : row.group === 'attachment'
                          ? FileText
                          : Link2;
                  return (
                    <BrowserListRow
                      key={row.key}
                      data-resource-key={row.key}
                      leading={<Icon aria-hidden />}
                      title={renderAction(row, title, saved)}
                      description={
                        <>
                          <span
                            title={labels.first(
                              provenance(row.first),
                              new Date(row.first.at).toLocaleString(),
                            )}
                          >
                            {provenance(row.latest)} ·{' '}
                            <time dateTime={new Date(row.latest.at).toISOString()}>
                              {new Date(row.latest.at).toLocaleDateString()}
                            </time>
                            {titleAgent && (!status || !sameAgent) && (
                              <> · {labels.titleBy(titleAgent.name)}</>
                            )}
                          </span>
                          {status && (
                            <span className="resources-status">
                              <span className="tmt-ui-chip">
                                <span className="tmt-ui-chip-label">
                                  {labels.status[status.value]}
                                </span>
                              </span>
                              <span>
                                {sameAgent
                                  ? labels.titleAndStatusBy(status.agent.name)
                                  : labels.statusBy(status.agent.name)}
                              </span>
                            </span>
                          )}
                        </>
                      }
                      state={null}
                      actions={
                        <BrowserMenu
                          label={labels.actions(title)}
                          items={
                            saved?.removed
                              ? owner
                                ? [{ key: 'restore', label: labels.restore }]
                                : []
                              : [
                                  ...(owner
                                    ? [
                                        {
                                          key: saved?.pinned ? 'unpin' : 'pin',
                                          label: saved?.pinned ? labels.unpin : labels.pin,
                                        },
                                        { key: 'rename', label: labels.rename },
                                        ...(saved?.title
                                          ? [{ key: 'clearTitle', label: labels.clearTitle }]
                                          : []),
                                      ]
                                    : []),
                                  ...(row.target.kind !== 'attachment'
                                    ? [{ key: 'copy', label: labels.copy }]
                                    : []),
                                  { key: 'original', label: labels.original },
                                  ...(owner ? [{ key: 'remove', label: labels.remove }] : []),
                                ]
                          }
                          disabled={pending}
                          onSelect={(operation) => {
                            if (operation === 'original') {
                              openOriginal(row.latest);
                            } else if (operation === 'copy' && row.target.kind !== 'attachment') {
                              void navigator.clipboard
                                .writeText(row.target.href)
                                .catch(() => setError(labels.copyFailed));
                            } else if (operation === 'rename' && owner) {
                              setError('');
                              const revision = binding!.metadataRevision!(view, {
                                resourceKey: row.key,
                              });
                              // A rejected capture is displayed if the person submits the edit.
                              void revision.catch(() => undefined);
                              setRename({ row, title, revision });
                            } else if (
                              operation === 'pin' ||
                              operation === 'unpin' ||
                              operation === 'clearTitle' ||
                              operation === 'remove' ||
                              operation === 'restore'
                            ) {
                              void commit({ key: row.key, op: operation });
                            }
                          }}
                        />
                      }
                    />
                  );
                })}
              </BrowserList>
            </section>
          );
        })
      )}
      {rename && (
        <BrowserDialog
          open
          title={labels.rename}
          onDismiss={() => {
            if (!pending) setRename(undefined);
          }}
          actions={
            <>
              <BrowserAction
                type="button"
                variant="secondary"
                label={labels.cancel}
                disabled={pending}
                onActivate={() => setRename(undefined)}
              />
              <BrowserAction
                type="button"
                variant="primary"
                label={labels.save}
                disabled={pending || !rename.title.trim()}
                onActivate={(event) => {
                  if (event.isTrusted)
                    void commit(
                      { key: rename.row.key, op: 'rename', title: rename.title.trim() },
                      rename.revision,
                    );
                }}
              />
            </>
          }
        >
          <BrowserField
            controlId={`${id}-title`}
            label={labels.title}
            error={error || undefined}
            errorId={`${id}-error`}
            renderControl={(field) => (
              <input
                {...field}
                value={rename.title}
                onChange={(event) => setRename({ ...rename, title: event.currentTarget.value })}
              />
            )}
          />
        </BrowserDialog>
      )}
    </section>
  );
}
