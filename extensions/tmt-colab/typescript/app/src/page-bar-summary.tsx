import {
  useLayoutEffect,
  useSyncExternalStore,
  type CSSProperties,
  type MouseEvent,
  type ReactNode,
  useState,
} from 'react';
import { createPortal } from 'react-dom';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import type { ShellPillSummary } from '@tmt/browser-ui/shell';
import { BrowserProgressBar, useShellBar } from '@tmt/browser-ui/react';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  Sheet,
  SheetContent,
  SheetTitle,
  SheetTrigger,
  UiTheme,
} from '@tmt/browser-ui/ui';
import { useMedia } from './use-media.js';
import { getTheme, subscribeTheme } from './theme.js';
import type { WorkFactView } from './reading-details.js';
import { text } from './strings.js';
import { computedLabel, computedTone } from './work-band-live.js';
import type { ManualStatus } from './page-status-details.js';
import { PageMetaPicker, type LabelPicker } from './page-meta-picker.js';
import { projectTone } from './projects.js';
import './page-projects.css';
import './page-bar-summary.css';

/** The same computed state words and tone for the page meta and the shell pill. */
export function pageStatusIdentity(facts?: WorkFactView) {
  const state = facts?.state ?? 'unknown';
  return { label: computedLabel(state, facts), tone: computedTone(state) };
}

/** The labels the bar names before a count; the page header's picker names them all. */
const LABELS = 3;

/** A click that closed the details by opening a field (the title row's rename, #6709) keeps the
 * focus there: the details return it to their chip only when nothing else took it. */
function keepEditing(event: Event) {
  const active = document.activeElement;
  if (active instanceof HTMLElement && active.matches('input, textarea, [contenteditable="true"]'))
    event.preventDefault();
}

/** A state's dot and word, with the page's to-dos as a bar and a count. */
function StateMark({
  label,
  tone,
  progress,
}: {
  label: string;
  tone: string;
  progress?: { done: number; total: number };
}) {
  return (
    <>
      <span className={ui.stateMark} data-shape="dot" data-tone={tone} aria-hidden="true" />
      <span className="page-bar-status-label">{label}</span>
      {progress && (
        <span className="page-bar-status-progress" aria-hidden="true">
          <BrowserProgressBar size="s" share={progress.done / progress.total} />
          <span className="page-bar-status-count">
            {progress.done}/{progress.total}
          </span>
        </span>
      )}
    </>
  );
}

/** The state of a page whose own heading has scrolled away (#8814): the tab names the page, and this
 * stands at the bar's other end, where its place is always kept. */
export function PageStateChip({ status, progress }: ShellPillSummary) {
  const todos = progress && progress.total > 0 ? progress : undefined;
  if (!status) return null;
  return (
    <span className={`page-bar-status page-state-chip ${ui.countChip}`} title={status.label}>
      <StateMark label={status.label} tone={status.tone} progress={todos} />
      {todos && (
        <span className="tmt-ui-visually-hidden">
          {text.pageBar.todos(todos.done, todos.total)}
        </span>
      )}
    </span>
  );
}

/**
 * The opened page's summary in the top bar, after its number and title (#6611): its computed status,
 * in the list's and Work home's words, and its projects as labels. It stays in view while the page
 * scrolls. Since #6652 it is also where they are opened: the status chip shows the page's details and
 * the labels open the project picker. A narrow bar drops the labels first, then keeps only the dot.
 */
export function PageBarSummary({
  facts,
  manual,
  placement = 'bar',
  attribution,
  labelPicker,
  status,
  labels,
  details,
  onLabels,
  subpages,
  todos,
  away = false,
}: {
  facts?: WorkFactView;
  /** The window has scrolled: a phone's second bar row and the bar's edge meter step away, so
   * nothing reserved lies over the content (lead, 12-02); the pill's status and meter stand for
   * them until the page is back at the top. */
  away?: boolean;
  /** The page's checked and all to-dos (#6997, Ben's D3): the status chip carries them as a bar
   * and a count, and the bar's bottom edge as a 2px meter. Absent or empty, neither shows. */
  todos?: { done: number; total: number };
  /** A link reader's status (#6679), used without `facts`: "Blocked" when the page has a blocked
   * reason, otherwise its manual state, named as the page state. */
  manual?: ManualStatus;
  /** The mounted structured page puts its state and count in its title metadata. */
  placement?: 'bar' | 'meta';
  /** Title metadata after status and progress, before project labels. */
  attribution?: ReactNode;
  labelPicker?: LabelPicker;
  /** What the status chip opens (#6652): a popover, or on a phone a sheet that also lists the
   * page's projects (`sheet` true). `close` shuts it, for a control inside that opens a window. */
  details?(sheet: boolean, close: () => void): ReactNode;
  /** A viewer's sub-pages where the owner has the status chip (#6652): the band's own toggle. */
  subpages?: ReactNode;
  /** Opens the quick project picker from the bar (#6652). */
  onLabels?(from: DOMRect): void;
  /** Whether the page shows its computed status (`showsComputedStatus`): no chip otherwise. */
  status: boolean;
  labels: readonly string[];
}) {
  const manualState = !facts && manual ? (manual.blocked ? 'blocked' : manual.state) : undefined;
  const state = manualState === undefined ? (facts?.state ?? 'unknown') : manualState;
  const computed = pageStatusIdentity(facts);
  // The same word as the page's own status chip just under the bar; a reader's manual state in the
  // task words.
  const label =
    manualState === undefined
      ? computed.label
      : manualState === 'blocked'
        ? computedLabel('blocked')
        : text.workBand.taskState[manualState];
  const progress = todos && todos.total > 0 ? todos : undefined;
  const named =
    manualState === undefined || manualState === 'blocked'
      ? text.workBand.statusDetails(label)
      : text.pageBar.pageStateDetails(label);
  // The to-dos describe the chip; its name stays the status it opens.
  const described = progress ? text.pageBar.todos(progress.done, progress.total) : undefined;
  // The shell's bar row (#6997): the edge meter and a phone's second row are drawn in it, so they
  // span the bar and stay part of it.
  const bar = useShellBar();
  const [topbar, setTopbar] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    setTopbar(bar?.querySelector<HTMLElement>('.tmt-ui-topbar') ?? bar);
  }, [bar]);
  // Leave space for the always-present Add label control in the title row.
  const shown = labels.slice(0, labelPicker ? 2 : LABELS);
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  // The bar keeps only its status dot up to 900px (its labels leave first): the details open as a
  // sheet there, with the projects the bar no longer shows.
  const sheet = useMedia('(max-width: 900px)');
  const phone = useMedia('(max-width: 640px)');
  const [open, setOpen] = useState(false);
  const close = () => setOpen(false);
  // Escape in a menu inside the details (a sub-page's row or state menu) closes only that menu.
  // The details hear the key first and their layer would claim it, so they close the menu's
  // dialog themselves, which the menu treats as its own close.
  const keepForMenu = (event: KeyboardEvent) => {
    const menu = event.target instanceof Element ? event.target.closest('[role="menu"]') : null;
    if (!menu) return;
    event.preventDefault();
    menu.closest('dialog')?.close();
  };
  const inMeta = placement === 'meta';
  // On the title's meta line each part carries the dot before it, so a wrapped line breaks before a
  // dot, never after one, and the labels move to the next line as one unit (#7305).
  const metaItem = (node: ReactNode) =>
    inMeta ? (
      <span className="page-meta-item">
        <span className="page-meta-separator" aria-hidden="true">
          ·
        </span>
        {node}
      </span>
    ) : (
      node
    );
  const viewerSubpages = !inMeta && !status && !sheet ? subpages : undefined;
  if (!status && !viewerSubpages && shown.length === 0 && !labelPicker) return attribution ?? null;
  const shownState = inMeta ? (
    label
  ) : (
    <StateMark
      label={label}
      tone={
        manualState === undefined
          ? computed.tone
          : computedTone(manualState === 'in-progress' ? 'working' : state)
      }
      progress={progress}
    />
  );
  // Not read yet is not "unknown": its place is kept, and nothing is said (#9038).
  const unread = !facts && manualState === undefined;
  const stateClass = inMeta ? 'page-meta-state' : `page-bar-status ${ui.countChip}`;
  const trigger = (
    <button
      type="button"
      className={stateClass}
      title={label}
      data-state={state}
      data-unread={unread || undefined}
      aria-hidden={unread || undefined}
      aria-label={named}
      aria-description={described}
    >
      {shownState}
    </button>
  );
  const chips = inMeta && (
    <>
      {shown.map((name) => (
        <span className={`page-meta-label ${ui.chip}`} key={name}>
          <span className={ui.chipLabel}>#{name}</span>
        </span>
      ))}
      {labels.length > shown.length && (
        <span
          className={`page-meta-label ${ui.chip}`}
          aria-label={text.pageBar.moreLabels(labels.length - shown.length)}
        >
          <span className={ui.chipLabel}>+{labels.length - shown.length}</span>
        </span>
      )}
    </>
  );
  const Labels = onLabels ? 'button' : 'span';
  // A phone's bar has no room beside the title (#6997, Ben's D3): the status and the labels take a
  // second row under it, which scrolls with the bar.
  const summary = (
    <>
      {/* The done share along the bar's bottom edge (#6997), drawn in the bar itself. Scrolled, the
          pill's meter carries it, so no line lies over the content under the bare bar. */}
      {!inMeta &&
        !away &&
        progress &&
        status &&
        topbar &&
        createPortal(
          <span
            className="page-bar-edge"
            aria-hidden="true"
            style={
              {
                '--page-bar-edge': `${Math.round((progress.done / progress.total) * 1000) / 10}%`,
              } as CSSProperties
            }
          />,
          topbar,
        )}
      {viewerSubpages && <span className="page-bar-subpages">{viewerSubpages}</span>}
      {status &&
        metaItem(
          details ? (
            <UiTheme theme={theme}>
              {sheet ? (
                <Sheet open={open} onOpenChange={setOpen}>
                  <SheetTrigger asChild>{trigger}</SheetTrigger>
                  <SheetContent
                    side="bottom"
                    className="page-bar-sheet"
                    onEscapeKeyDown={keepForMenu}
                    onCloseAutoFocus={keepEditing}
                  >
                    <SheetTitle className="tmt-ui-visually-hidden">
                      {text.pageBar.details}
                    </SheetTitle>
                    {details(true, close)}
                  </SheetContent>
                </Sheet>
              ) : (
                <Popover open={open} onOpenChange={setOpen}>
                  <PopoverTrigger asChild>{trigger}</PopoverTrigger>
                  <PopoverContent
                    align="start"
                    className="page-bar-details"
                    onEscapeKeyDown={keepForMenu}
                    onCloseAutoFocus={keepEditing}
                  >
                    {details(false, close)}
                  </PopoverContent>
                </Popover>
              )}
            </UiTheme>
          ) : (
            <span className={stateClass} title={label} data-state={state}>
              {shownState}
            </span>
          ),
        )}
      {inMeta &&
        status &&
        progress &&
        metaItem(
          <span className="page-meta-count">
            {progress.done}/{progress.total}
          </span>,
        )}
      {inMeta && attribution}
      {inMeta && (shown.length > 0 || labelPicker) && (
        <span className="page-meta-tags">
          {labelPicker ? (
            <PageMetaPicker {...labelPicker}>{chips}</PageMetaPicker>
          ) : (
            <span className="page-meta-labels" title={labels.join(', ')}>
              {chips}
            </span>
          )}
        </span>
      )}
      {!inMeta && shown.length > 0 && (
        <Labels
          className="page-bar-labels"
          title={labels.join(', ')}
          {...(onLabels
            ? {
                type: 'button' as const,
                'aria-label': text.pageBar.editLabels(labels.join(', ')),
                onClick: (event: MouseEvent<HTMLElement>) =>
                  onLabels(event.currentTarget.getBoundingClientRect()),
              }
            : {})}
        >
          {/* The same chips as the page's own projects, in the same tones. */}
          {shown.map((name) => (
            <span key={name} className="page-bar-label" data-project-tone={projectTone(name)}>
              <span>{name}</span>
            </span>
          ))}
          {labels.length > shown.length && (
            <span
              className="page-bar-label"
              data-overflow=""
              aria-label={text.pageBar.moreLabels(labels.length - shown.length)}
            >
              +{labels.length - shown.length}
            </span>
          )}
        </Labels>
      )}
    </>
  );
  if (inMeta) return summary;
  const barSummary = <span className="page-bar-summary">{summary}</span>;
  if (phone && topbar && (status || shown.length > 0))
    return createPortal(
      <div className="page-bar-subrow" data-away={away ? '' : undefined}>
        {barSummary}
      </div>,
      topbar,
    );
  return barSummary;
}
