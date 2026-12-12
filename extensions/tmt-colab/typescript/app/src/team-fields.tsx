import { useEffect, useId, useMemo, useState, useSyncExternalStore } from 'react';
import { BrowserAction, BrowserField } from '@tmt/browser-ui/react';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  UiTheme,
} from '@tmt/browser-ui/ui';
import type { PageSummary, PageTransport, PageView } from './transport.js';
import type { ManagementPort } from './management.js';
import { teamTree, type TeamNode } from './team-work-model.js';
import { validTeam } from './team.js';
import { parentRefusal } from './work-tree.js';
import { getTheme, subscribeTheme } from './theme.js';
import { text } from './strings.js';

const t = text.teamWorkPage;
const NONE = 'none:';
type Agent = { id: string; name: string };

export function useTeamFields(
  transport?: PageTransport,
  management?: ManagementPort,
  current?: { id: string; view: PageView },
) {
  const [pages, setPages] = useState<readonly PageSummary[]>();
  const [failed, setFailed] = useState(false);
  const [agents, setAgents] = useState<Agent[]>();
  const [agentError, setAgentError] = useState(false);
  const [team, setTeam] = useState(current?.view.team ?? '');
  const [ownerId, setOwnerId] = useState(current?.view.owner?.id ?? '');
  // Freeze the source parent when a user chooses a destination. A later catalog
  // refresh must not silently authorize detaching from a different parent.
  const [selection, choose] = useState<{ target: string; from?: string }>();
  useEffect(() => {
    if (!transport) return;
    let abort: AbortController | undefined;
    const refresh = () => {
      abort?.abort();
      const controller = new AbortController();
      abort = controller;
      void transport.spaceHome(controller.signal).then(
        (home) => {
          if (controller.signal.aborted) return;
          setPages(home.pages);
          setFailed(false);
        },
        () => {
          if (!controller.signal.aborted) setFailed(true);
        },
      );
    };
    refresh();
    const stop = transport.watchPages?.(refresh);
    return () => {
      stop?.();
      abort?.abort();
    };
  }, [transport]);
  useEffect(() => {
    let live = true;
    const list = management?.agents?.();
    if (!list) {
      setAgentError(true);
      return;
    }
    void list.then(
      (items) => {
        if (live) setAgents(items);
      },
      () => {
        if (live) setAgentError(true);
      },
    );
    return () => {
      live = false;
    };
  }, [management]);
  const tree = useMemo(() => teamTree(pages ?? []), [pages]);
  const holder = [...tree.byPage.values()].find(
    (node) => node.team === team && node.page.id !== current?.id,
  )?.page;
  const original = pages?.find((page) => page.id === current?.id)?.summary?.parent?.page;
  const parent = selection?.target ?? original ?? '';
  const pageId = current?.id;
  const parents = useMemo(() => {
    const parents: { id: string; label: string }[] = [];
    function visit(nodes: TeamNode[], depth: number) {
      for (const node of nodes) {
        const id = node.page.id;
        if (!pageId || original === id || !parentRefusal(pageId, id, pages ?? [])) {
          parents.push({ id, label: '\u2003'.repeat(depth) + node.team + ' · ' + node.page.title });
        }
        visit(node.children, depth + 1);
      }
    }
    visit(tree.roots, 0);
    if (original && !tree.byPage.has(original))
      parents.push({
        id: original,
        label: pages?.find((p) => p.id === original)?.title ?? original,
      });
    return parents;
  }, [pageId, original, tree, pages]);
  const owner =
    agents?.find((a) => a.id === ownerId) ??
    (current?.view.owner?.id === ownerId ? current.view.owner : undefined);
  const valid =
    (!team || (validTeam(team) && !!pages && !failed && !holder)) &&
    (!parent || (!failed && parents.some((p) => p.id === parent))) &&
    (!ownerId || !!owner);
  return {
    team,
    setTeam,
    ownerId,
    setOwnerId,
    owner,
    parent,
    original: selection ? selection.from : original,
    setSelection: (target: string) => choose({ target, from: original }),
    parents,
    holder,
    agents,
    agentError,
    failed,
    ready: !!pages,
    valid,
  };
}

/** One labelled choice with a None row, as the Team and Owner agent dialogs draw them. */
function PickField({
  label,
  items,
  value,
  set,
  none,
  disabled,
}: {
  label: string;
  items: { id: string; label: string }[];
  value: string;
  set: (value: string) => void;
  none: string;
  disabled: boolean;
}) {
  const id = useId();
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  return (
    <BrowserField
      controlId={id}
      label={label}
      renderControl={(props) => (
        <UiTheme theme={theme}>
          <Select
            disabled={disabled}
            value={value || NONE}
            onValueChange={(v) => set(v === NONE ? '' : v)}
          >
            <SelectTrigger {...props} className="tmt:w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>{none}</SelectItem>
              {items.map((item) => (
                <SelectItem key={item.id} value={item.id}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </UiTheme>
      )}
    />
  );
}

/** The Owner agent choice: the space's agents, and the current owner if it left the list. */
export function OwnerField({
  form,
  disabled,
}: {
  form: Pick<ReturnType<typeof useTeamFields>, 'agents' | 'owner' | 'ownerId' | 'setOwnerId'>;
  disabled: boolean;
}) {
  const { agents, owner } = form;
  const choices = agents?.slice() ?? [];
  if (owner && !choices.some((a) => a.id === owner.id)) choices.push(owner);
  return (
    <PickField
      label={t.owner}
      items={choices.map((a) => ({ id: a.id, label: a.name }))}
      value={form.ownerId}
      set={form.setOwnerId}
      none={t.noOwner}
      disabled={disabled || (!agents && !owner)}
    />
  );
}

export function TeamFields({
  form,
  disabled,
  existing,
  onOpen,
}: {
  form: ReturnType<typeof useTeamFields>;
  disabled: boolean;
  existing?: boolean;
  onOpen: (id: string) => void;
}) {
  const id = useId();
  const { team, holder } = form;
  return (
    <>
      <BrowserField
        controlId={id}
        label={existing ? t.name : t.optional}
        descriptionId={id + '-note'}
        description={
          form.failed
            ? t.unavailable
            : !form.ready
              ? t.checking
              : (team && validTeam(team) && !holder ? t.free + ' ' : '') + t.invalid
        }
        invalid={!!holder || (!!team && !validTeam(team))}
        renderControl={(props) => (
          <input
            {...props}
            className="tmt-ui-field-control"
            value={team}
            autoComplete="off"
            maxLength={64}
            disabled={disabled}
            onChange={(e) => form.setTeam(e.currentTarget.value)}
          />
        )}
      />
      {holder && (
        <div>
          <p role="alert">{t.taken}</p>
          <BrowserAction
            type="button"
            variant="secondary"
            disabled={disabled}
            label={t.open(holder.title)}
            onActivate={() => onOpen(holder.id)}
          />
        </div>
      )}
      <PickField
        label={t.parent}
        items={form.parents}
        value={form.parent}
        set={form.setSelection}
        none={t.none}
        disabled={disabled || !form.ready || form.failed}
      />
      <OwnerField form={form} disabled={disabled} />
    </>
  );
}
