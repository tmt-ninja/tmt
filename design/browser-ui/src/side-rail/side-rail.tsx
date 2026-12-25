import {
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type KeyboardEventHandler,
  type MouseEvent,
  type ReactNode,
  type Ref,
  type SyntheticEvent,
} from 'react';
import { X } from 'lucide-react';
import { BrowserIconAction } from '../icon-action.js';
import { admitsOverlayEscape, restoreOverlayFocus } from '../overlay.js';
import {
  dropSidePanel,
  placeSidePanel,
  sidePanelStands,
  turnSidePanel,
  type BrowserSidePanelPush,
} from './side-motion.js';
import { BrowserTabs, type BrowserTab, type BrowserTabSelectReason } from '../tabs.js';
import './side-rail.css';

export interface BrowserSideRailItem {
  id: string;
  /** The control's name and its tooltip's first line. */
  label: string;
  /** The phone bar's visible name under the icon when `label` says more, such as a count the badge
   * already shows; `label` by default. */
  shortLabel?: string;
  /** A second tooltip line, such as what a command sends. */
  help?: string;
  icon: ReactNode;
  /** A small number over the icon, such as open comment threads; zero draws none. */
  count?: number;
  /** A dot over the icon for something unseen; the host puts the words in `label`. */
  attention?: boolean;
  /** A toggle, such as Selection. */
  pressed?: boolean;
  /** A panel opener: the panel's id and whether it shows this item's tab. */
  controls?: string;
  expanded?: boolean;
  disabled?: boolean;
  /** Drawn as it will be, before it can be used: for a page on its way. */
  inert?: boolean;
  busy?: boolean;
  ariaKeyShortcuts?: string;
  buttonRef?: Ref<HTMLButtonElement>;
  onKeyDown?: KeyboardEventHandler<HTMLButtonElement>;
  onActivate(event: MouseEvent<HTMLButtonElement>): void;
}

export interface BrowserSideRailProps {
  /** The group's name, such as "Page tools". */
  label: string;
  items: readonly BrowserSideRailItem[];
  /** A host note beside one item, such as Selection's hint while it is pressed. The host names the
   * item while the note can apply and gives `content` only while it does: the item's status region
   * is mounted empty first, so the note is announced when it arrives. */
  callout?: { item: string; content?: ReactNode };
  /** A host control after the items, such as the page's More menu: after a separator on a wide
   * window, the phone bar's last item. A trigger built on the icon action takes the rail's look. */
  end?: ReactNode;
  /** The box that makes room for the rail, for a page hosted inside another surface (a page in a
   * drawer); absent, the shell around the rail. It may return null until that box is mounted. */
  scope?(): HTMLElement | null;
}

// Tooltips open toward the page, beside the column (m1); over the phone's bar, above its buttons.
const START = { side: 'start' } as const;
const ABOVE = { side: 'above' } as const;

const marks = new WeakMap<Element, Map<string, number>>();
/** Holds `name` on `target` until the returned release; the attribute goes with the last holder, so
 * two rails or panels in one scope never clear each other's mark. */
function hold(target: Element, name: string): () => void {
  let held = marks.get(target);
  if (!held) marks.set(target, (held = new Map()));
  held.set(name, (held.get(name) ?? 0) + 1);
  target.setAttribute(name, '');
  return () => {
    const left = (held.get(name) ?? 1) - 1;
    if (left > 0) return void held.set(name, left);
    held.delete(name);
    target.removeAttribute(name);
  };
}

/** The box whose marks keep its content clear of the rail (and a shell its bar and page clear of a
 * pushing panel): the host's box when it names one, else the shell around the rail; a rail with
 * neither marks nothing, and never a shell it is only nested in. */
const scopeOf = (node: HTMLElement, scope: (() => HTMLElement | null) | undefined) =>
  scope ? scope() : node.closest<HTMLElement>('.tmt-ui-shell');

/** The page's own tools along the window's end edge (#7026): a floating group in a 56px lane on a wide window, a bar
 * of labelled buttons along the bottom on a phone. Order, state and activation belong to the host. */
export function BrowserSideRail({ label, items, callout, end, scope }: BrowserSideRailProps) {
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  useLayoutEffect(() => {
    const target = node && scopeOf(node, scope);
    return target ? hold(target, 'data-side-rail') : undefined;
  }, [node, scope]);
  // The column's tips open toward the page; the phone bar's open above its buttons.
  // Its shape follows a media or a stage's container query, so it is read from the rail itself.
  const [bar, setBar] = useState(false);
  useLayoutEffect(() => {
    if (!node) return;
    // The observer's first answer comes with the page's own layout: asking for the style here would
    // make the browser work the whole page out once more (#9038).
    const observer = new ResizeObserver(() =>
      setBar(getComputedStyle(node).flexDirection === 'row'),
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [node]);
  return (
    <div ref={setNode} className="tmt-side-rail" role="group" aria-label={label}>
      {items.map((item) => (
        <div key={item.id} className="tmt-side-rail-item" data-id={item.id} inert={item.inert}>
          <BrowserIconAction
            type="button"
            variant="text"
            label={item.label}
            tooltipLabel={item.help ? `${item.label}\n${item.help}` : undefined}
            tooltipPlacement={bar ? ABOVE : START}
            ariaKeyShortcuts={item.ariaKeyShortcuts}
            {...(item.controls
              ? { expanded: item.expanded === true, controls: item.controls }
              : { pressed: item.pressed })}
            disabled={item.disabled}
            busy={item.busy}
            buttonRef={item.buttonRef}
            onKeyDown={item.onKeyDown}
            icon={
              <>
                {item.icon}
                {/* The phone bar shows each name under its icon; the button's name already says it. */}
                <span className="tmt-side-rail-label" aria-hidden="true">
                  {item.shortLabel ?? item.label}
                </span>
                {item.count !== undefined && item.count > 0 && (
                  <span className="tmt-side-rail-count" aria-hidden="true">
                    {item.count > 99 ? '99+' : item.count}
                  </span>
                )}
                {item.attention && (
                  <span
                    className="tmt-ui-attention-dot tmt-side-rail-dot"
                    data-placement="overlay"
                    aria-hidden="true"
                  />
                )}
              </>
            }
            onActivate={item.onActivate}
          />
          {callout?.item === item.id && (
            <div role="status">
              {callout.content !== undefined && callout.content !== null && (
                <div className="tmt-side-rail-callout">{callout.content}</div>
              )}
            </div>
          )}
        </div>
      ))}
      {end !== undefined && end !== null && (
        <div className="tmt-side-rail-item tmt-side-rail-end">{end}</div>
      )}
    </div>
  );
}

export type BrowserSidePanelDismissReason = 'escape' | 'close';

export interface BrowserSidePanelRegion {
  /** A line under the tabs, such as who reads this conversation. */
  caption?: ReactNode;
  body: ReactNode;
  /** Pinned under the body, such as a composer. */
  footer?: ReactNode;
}

interface BrowserSidePanelChrome {
  /** The id the rail's openers name in `controls`. */
  id: string;
  open: boolean;
  label: string;
  closeLabel: string;
  /** In the phone layout, leave the rail available to switch panels. */
  aboveRail?: boolean;
  onDismiss(reason: BrowserSidePanelDismissReason, event: SyntheticEvent): void;
  /** Where focus goes on close when the control that opened the panel is gone. */
  focusFallback?(): HTMLElement | null;
  /** The rail's scope: a hosted page's panel lies over it. */
  scope?(): HTMLElement | null;
  /** What moves with the panel when it pushes the page; without it the page takes its new width at
   * once and only the panel slides. */
  onPush?: BrowserSidePanelPush;
}

export type BrowserSidePanelProps = BrowserSidePanelChrome &
  (
    | {
        tabs: readonly BrowserTab[];
        current: string;
        onTab(
          id: string,
          reason: BrowserTabSelectReason,
          event: KeyboardEvent<HTMLButtonElement> | MouseEvent<HTMLButtonElement>,
        ): void;
        /** Every tab stays mounted so drafts and scroll position survive switching. */
        children(tab: BrowserTab): BrowserSidePanelRegion;
        region?: never;
      }
    | { region: BrowserSidePanelRegion; tabs?: never }
  );

function SidePanelRegion({ caption, body, footer }: BrowserSidePanelRegion) {
  return (
    <div className="tmt-side-panel-region">
      {caption && <div className="tmt-side-panel-caption">{caption}</div>}
      <div className="tmt-side-panel-body">{body}</div>
      {footer && <div className="tmt-side-panel-footer">{footer}</div>}
    </div>
  );
}

/** Puts a panel in its scope's movement. It stays for the panel's life, so it stands outside the
 * component: a closure in there would keep the page of the render that made it in memory. */
function joinSide(
  node: HTMLElement,
  target: HTMLElement | null,
  latest: { readonly current: { open: boolean; onPush?: BrowserSidePanelPush } },
  setPresent: (present: boolean) => void,
) {
  // Without a scope the panel still slides; it only pushes nothing.
  const key = target ?? node;
  const mark = () => (target ? hold(target, 'data-side-panel') : () => {});
  const panel = {
    node,
    push: (apply: () => void) => latest.current.onPush?.(apply) ?? (apply(), []),
    left: () => {
      // At once: a panel that waits for React to draw would show in its place for a frame.
      node.removeAttribute('data-leaving');
      setPresent(false);
    },
  };
  if (latest.current.open) placeSidePanel(key, panel, mark);
  // It was closed while its page was not drawn: nothing is left to move.
  else panel.left();
  return {
    turn(open: boolean) {
      if (sidePanelStands(key, node) !== open) turnSidePanel(key, panel, open, mark);
    },
    leave: () => dropSidePanel(key, node),
  };
}

/** The rail's panel (#7026): Chat and comments as tabs in one 384px region. From 1280px it pushes
 * the page and its bar; narrower it lies over the page; on a phone it is a sheet over the bottom
 * bar unless the host keeps that bar available. Non-modal: no trap, no inert page; Escape and Close end it and focus returns to its opener.
 * It slides from its edge (#8816). A leaving panel is `hidden` and inert from the first moment and
 * keeps what it showed until it is out of sight. */
export function BrowserSidePanel(props: BrowserSidePanelProps) {
  const { id, open, label, closeLabel, aboveRail, onDismiss, focusFallback, scope, onPush } = props;
  const [node, setNode] = useState<HTMLElement | null>(null);
  const latest = useRef({ open, focusFallback, onPush });
  latest.current = { open, focusFallback, onPush };
  const [present, setPresent] = useState(open);
  if (open && !present) setPresent(true);
  const shown = useRef(props);
  if (open || !present) shown.current = props;
  const wasOpen = useRef(open);
  const motion = useRef<((open: boolean) => void) | null>(null);
  useLayoutEffect(() => {
    if (!node) return;
    const { turn, leave } = joinSide(node, scopeOf(node, scope), latest, setPresent);
    motion.current = turn;
    return () => {
      motion.current = null;
      leave();
    };
  }, [node, scope]);
  useLayoutEffect(() => motion.current?.(open), [open, node, scope]);
  useLayoutEffect(() => {
    // React runs this again when a page that was put away is drawn again; that opens nothing.
    const opens = open && !wasOpen.current;
    wasOpen.current = open;
    if (!open || !node) return;
    const document = node.ownerDocument;
    const origin = document.activeElement;
    // Focus starts on the selected tab, the panel's first control, unless the host already moved it
    // into the panel, as a new thread's field does. A panel that was open before this one mounted,
    // as from page to page, takes no focus from the control that is in use.
    const stood = !opens && origin && origin !== document.body;
    if (!stood && !node.contains(document.activeElement))
      node
        .querySelector<HTMLElement>('[role="tab"][aria-selected="true"], .tmt-side-panel-title')
        ?.focus({
          preventScroll: true,
        });
    return () => {
      const active = document.activeElement;
      // A non-modal region never reclaims focus the person already moved into the page.
      if (!active || active === document.body || node.contains(active))
        restoreOverlayFocus(origin, latest.current.focusFallback);
    };
  }, [open, node]);
  const close = (
    <BrowserIconAction
      type="button"
      variant="text"
      label={closeLabel}
      icon={<X />}
      onActivate={(event) => onDismiss('close', event)}
    />
  );
  return (
    <aside
      ref={setNode}
      id={id}
      className="tmt-side-panel"
      data-above-rail={aboveRail || undefined}
      data-leaving={(present && !open) || undefined}
      hidden={!open}
      inert={present && !open}
      aria-label={label}
      onKeyDown={(event) => {
        if (
          !open ||
          event.key !== 'Escape' ||
          event.defaultPrevented ||
          !admitsOverlayEscape(event)
        )
          return;
        event.preventDefault();
        event.stopPropagation();
        onDismiss('escape', event);
      }}
    >
      <span className="tmt-side-panel-grip" aria-hidden="true" />
      {props.tabs ? (
        <BrowserTabs
          label={label}
          tabs={props.tabs}
          selected={shown.current.tabs ? shown.current.current : props.current}
          onSelect={props.onTab}
          variant="flat"
          status={close}
        >
          {(tab) => <SidePanelRegion {...props.children(tab)} />}
        </BrowserTabs>
      ) : (
        <>
          <header className="tmt-side-panel-header">
            <h2 className="tmt-side-panel-title" tabIndex={-1}>
              {label}
            </h2>
            {close}
          </header>
          <SidePanelRegion {...(shown.current.region ?? props.region)} />
        </>
      )}
    </aside>
  );
}
