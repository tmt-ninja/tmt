import { watchMeasure } from '../../../../../design/browser-ui/src/measure.js';
import { RemoteHeaderChip, RemoteMoreMenu, useRemoteHeaderAvailable } from './remote-header.js';
import {
  useContext,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
  type Ref,
  type RefCallback,
} from 'react';
import { BrowserHeader, BrowserMenu, BrowserTopBar, useShellBar } from '@tmt/browser-ui/react';
import type { ShellPillAgent, ShellPillSummary } from '@tmt/browser-ui/shell';
import { createPortal } from 'react-dom';
import { text } from './strings.js';
import './colab-header.css';
import { QuickSwitcherControl } from './quick-switcher-control.js';
import { SharedTopBar } from './shared-top-bar.js';
import { useDocumentStrip } from './document-tabs.js';
import { PageStateChip } from './page-bar-summary.js';
import { useMedia } from './use-media.js';
import { getThemeChoice, subscribeTheme } from './theme.js';
import { setStoredTheme, THEMES } from '@tmt/browser-ui/theme';
import { Sun } from 'lucide-react';
import { PageIconButton, type PageIconChange } from './page-icon-picker.js';

const captionId = 'colab-header-caption';

export function CopyWorkNumber({ number }: { number: string }) {
  const [feedback, setFeedback] = useState<{
    number: string;
    message: string;
    x: number;
    y: number;
  }>();
  useEffect(() => {
    if (!feedback) return;
    const timeout = window.setTimeout(() => setFeedback(undefined), 1000);
    return () => window.clearTimeout(timeout);
  }, [feedback]);
  return (
    <span className="colab-work-number-copy">
      <button
        type="button"
        className="colab-work-number"
        aria-description={text.copyWorkNumber}
        title={text.copyWorkNumber}
        onClick={async (event) => {
          if (!event.isTrusted) return;
          const { left: x, bottom: y } = event.currentTarget.getBoundingClientRect();
          let message: string = text.workNumberCopied;
          try {
            await navigator.clipboard.writeText(number);
          } catch {
            message = text.workNumberCopyFailed;
          }
          setFeedback({ number, message, x, y });
        }}
      >
        {number}
      </button>
      <span role="status" className="tmt-ui-visually-hidden">
        {feedback?.number === number && feedback.message}
      </span>
      {feedback?.number === number &&
        createPortal(
          <span
            aria-hidden="true"
            className="colab-work-number-feedback"
            style={{ left: feedback.x, top: feedback.y }}
          >
            {feedback.message}
          </span>,
          document.body,
        )}
    </span>
  );
}

/** Moves focus to the route's heading after an in-app navigation: in the shared bar's title slot,
 * else in the module's own header. */
export function focusPageHeading(): void {
  const title =
    [...document.querySelectorAll<HTMLElement>('.page-mobile-title h1')].find(
      (node) => node.getClientRects().length > 0,
    ) ??
    document.querySelector<HTMLElement>('.tmt-ui-topbar-title h1') ??
    document.querySelector<HTMLElement>('.tmt-ui-header h1');
  if (!title) return;
  title.tabIndex = -1;
  title.focus({ preventScroll: true });
}

function assign<T>(ref: Ref<T> | undefined, value: T | null) {
  if (typeof ref === 'function') ref(value);
  else if (ref) ref.current = value;
}
/** One element for two refs: the header is both the title's container and, outside the shared bar,
 * the sticky chrome. */
function both<T>(
  first: Ref<T> | undefined,
  second: Ref<T> | undefined,
): RefCallback<T> | undefined {
  if (!first && !second) return undefined;
  return (node) => {
    assign(first, node);
    assign(second, node);
  };
}

/** The mark and the wordmark as one flex row; under 480px the wordmark is visually hidden (the brand's
 * accessible name still carries the product). */
function BrandParts({ children }: { children: ReactNode }) {
  return <span className="colab-brand-parts">{children}</span>;
}

/** Colab supplies routing and content to the shared presentation. Inside the TMT web shell the
 * header renders into the shell's one header slot, wherever its route draws it. */
export function ColabHeader({
  title,
  accessibleTitle,
  titleVisible = true,
  phoneTitle,
  caption,
  actions,
  headerRef,
  barRef,
  page = false,
  pageRoute = false,
  status,
  remote,
  remoteMenu = true,
  remoteChip = true,
  crumb,
  lead,
  headingSuffix,
  workNumber,
  embedded = false,
  reader = false,
  brandOnly = false,
  titleIcon,
  onTitleIcon,
  titleAway = false,
  structuredPage = false,
  pillSummary,
  pillAgent,
}: {
  title: string;
  /** Shown in the title's place in a phone's shared bar while a passing state lasts (Reconnecting…,
   * #6795): the page heading below repeats the title, and the bar has no room for both. */
  phoneTitle?: ReactNode;
  /** A short visible label may keep the full page title in the connection identity. */
  accessibleTitle?: string;
  titleVisible?: boolean;
  caption?: string;
  actions?: ReactNode;
  headerRef?: Ref<HTMLElement>;
  /** The sticky chrome the page measures from (the header; in the shared bar, the bar itself). */
  barRef?: Ref<HTMLElement>;
  /** The title names a page: in the shared bar its crumb (the scope) leads it, not the module. */
  page?: boolean;
  /** A page route (an open page, its opening frame, a shell page): its bar reserves no background
   * and no rule, at rest or scrolled (Ben, 12-02). Section and Work routes keep the standard bar. */
  pageRoute?: boolean;
  status?: ReactNode;
  remote?: { deviceName?: string };
  remoteMenu?: boolean;
  /** The Remote count chip in the status slot; the page header keeps only an attention mark. */
  remoteChip?: boolean;
  /** A crumb between the brand and the title, with its own separator. */
  crumb?: ReactNode;
  /** In place of the crumb: a segment that brings its own separator (a sub-page's parent). */
  lead?: ReactNode;
  /** A crumb or control after the title, supplied with its own separator. */
  headingSuffix?: ReactNode;
  workNumber?: string;
  /** The page is hosted inside another surface that already names it: only its actions and status
   * remain, in place, never in the host's header slot. */
  embedded?: boolean;
  reader?: boolean;
  brandOnly?: boolean;
  /** The page's icon (#6997), small before its title in the shared bar. */
  titleIcon?: string;
  onTitleIcon?: PageIconChange;
  /** The page's own heading is in view (#6997, Ben's D3): a wide bar leaves the title to it and
   * names the page only once the heading scrolls under the bar. */
  titleAway?: boolean;
  /** A mounted block page: its identity joins the pill once its own heading scrolls away. */
  structuredPage?: boolean;
  pillSummary?: ShellPillSummary;
  /** The page owner's agent state in the pill, at rest and joined (#7157). */
  pillAgent?: ShellPillAgent;
}) {
  const remoteAvailable = useRemoteHeaderAvailable();
  const deviceName = remote?.deviceName?.trim();
  // The connection identity names the brand: no visible element beside the mark and the wordmark.
  const identity =
    remote === undefined
      ? undefined
      : text.brandIdentity(deviceName ? `local · ${deviceName}` : 'local');
  const bar = useShellBar();
  const shared = useContext(SharedTopBar) && bar !== null;
  // A page route whose title sits in the bar (an HTML or shell page) joins it into the pill once the
  // window scrolls, so nothing unbacked sits over the content passing under the bare bar (12-02).
  const scrolled = useWindowScrolled(pageRoute && !structuredPage);
  // The window's document tabs (#8815) stand in the bar in front of this header.
  const tabs = useDocumentStrip() !== undefined && !embedded;
  // On a wide bar they take the title's whole place, so a page's chips go to the bar's fixed right
  // side: beside the tabs they would change the tabs' room.
  const chipsAside = !useMedia('(max-width: 900px)') && tabs;
  if (embedded)
    return (
      <header className="colab-embedded-bar" ref={headerRef} aria-label={title}>
        {actions}
        {status}
      </header>
    );
  useLayoutEffect(() => {
    if (!shared) return;
    assign(barRef, bar);
    return () => assign(barRef, null);
  }, [shared, barRef, bar]);
  const chip = remoteChip && remoteAvailable ? <RemoteHeaderChip /> : null;
  const header = (
    <BrowserHeader
      productLabel={bar ? (identity ?? text.product) : text.product}
      inShell={bar !== null}
      headingPrefix={
        <>
          {bar !== null ? (
            remote !== undefined && lead !== undefined ? (
              lead
            ) : remote !== undefined && crumb !== undefined ? (
              <CrumbGroup>{crumb}</CrumbGroup>
            ) : undefined
          ) : remote === undefined ? undefined : (
            <>
              <span className="colab-title-divider" aria-hidden="true">
                /
              </span>
              {lead ?? (crumb !== undefined && <CrumbGroup>{crumb}</CrumbGroup>)}
            </>
          )}
          {workNumber && <CopyWorkNumber number={workNumber} />}
        </>
      }
      headingSuffix={headingSuffix}
      title={title}
      titleVisible={titleVisible}
      caption={caption}
      captionId={caption === undefined ? undefined : captionId}
      brandLink={
        identity === undefined
          ? (brand) => <BrandParts>{brand}</BrandParts>
          : (brand) => (
              <span className="colab-brand" role="group" aria-label={identity} title={identity}>
                <BrandParts>{brand}</BrandParts>
              </span>
            )
      }
      actions={
        shared || brandOnly ? undefined : (
          <>
            {!reader && <QuickSwitcherControl />}
            {reader && <ReaderTheme />}
            {actions}
            {remoteMenu && !reader && (
              <span className="remote-home-more">
                <RemoteMoreMenu />
              </span>
            )}
          </>
        )
      }
      status={
        shared ? undefined : chip || status !== undefined ? (
          <>
            {chip}
            {status}
          </>
        ) : undefined
      }
      headerRef={shared ? headerRef : both(headerRef, barRef)}
    />
  );
  if (!bar) return header;
  const TitleElement = accessibleTitle ? 'div' : 'h1';
  if (shared)
    // Routes with a content heading use a short bar label; other routes keep their heading here.
    // A module's top page (`titleVisible === false`) shows no crumb at all (#7113).
    return (
      <BrowserTopBar
        // A page reserves no bar background (Ben, 12-02): no fill and no rule behind the bar, at
        // rest or scrolled, for block and HTML pages alike; only the pill keeps its own fill.
        surface="flat"
        pillAgent={pillAgent}
        pillTitle={
          // The window's tabs already name the page, so the pill keeps to its module.
          !tabs && (structuredPage ? !titleAway : pageRoute && scrolled)
            ? { title, icon: titleIcon, ticket: workNumber, summary: pillSummary }
            : undefined
        }
        title={
          titleVisible || headingSuffix !== undefined || caption !== undefined ? (
            // The connection identity names the title's group for assistive technology, as the
            // module's own header names itself; nothing of it shows.
            <div
              className="colab-topbar-identity"
              role="group"
              aria-label={`${identity ?? text.product} · ${accessibleTitle ?? title}`}
              data-title-away={titleAway ? '' : undefined}
              data-block-title={structuredPage ? '' : undefined}
              data-tabs={tabs ? '' : undefined}
            >
              {titleVisible && (
                <TitleElement
                  className={accessibleTitle ? 'colab-topbar-label' : undefined}
                  ref={(node) => assign(headerRef, node)}
                  aria-describedby={caption === undefined ? undefined : captionId}
                >
                  {page && lead !== undefined ? (
                    <span className="tmt-ui-topbar-title-prefix">{lead}</span>
                  ) : (
                    crumb !== undefined && (
                      <span className="tmt-ui-topbar-title-prefix">
                        <CrumbGroup>{crumb}</CrumbGroup>
                      </span>
                    )
                  )}
                  {onTitleIcon && (!structuredPage || !titleAway) && (
                    <PageIconButton icon={titleIcon} onChange={onTitleIcon} placement="bar" />
                  )}
                  <span className="tmt-ui-topbar-title-current" title={title}>
                    {!onTitleIcon && titleIcon && (
                      <span className="colab-topbar-icon" aria-hidden="true">
                        {titleIcon}
                      </span>
                    )}
                    {workNumber && (
                      <>
                        <CopyWorkNumber number={workNumber} />{' '}
                      </>
                    )}
                    {title}
                  </span>
                  {phoneTitle !== undefined && (
                    <span className="colab-topbar-phone-title" aria-hidden="true">
                      {phoneTitle}
                    </span>
                  )}
                </TitleElement>
              )}
              {((headingSuffix !== undefined && !chipsAside) || caption !== undefined) && (
                <div className="tmt-ui-topbar-title-chips">
                  {!chipsAside && headingSuffix}
                  {caption !== undefined && (
                    <span className="tmt-ui-caption" id={captionId} title={caption}>
                      {caption}
                    </span>
                  )}
                </div>
              )}
            </div>
          ) : undefined
        }
        status={
          <>
            {chipsAside && headingSuffix !== undefined && (
              <div className="colab-topbar-chips">{headingSuffix}</div>
            )}
            {tabs && structuredPage && !titleAway && pillSummary && (
              <PageStateChip {...pillSummary} />
            )}
            {status}
          </>
        }
        actions={actions}
      />
    );
  return createPortal(header, bar);
}

/** Whether the window has scrolled from its top, read only while `enabled`. */
function useWindowScrolled(enabled: boolean) {
  const [scrolled, setScrolled] = useState(false);
  useLayoutEffect(() => {
    if (!enabled) return;
    const { refresh, dispose } = watchMeasure(document.documentElement, () => {
      const next = window.scrollY > 0;
      return () => setScrolled(next);
    });
    window.addEventListener('scroll', refresh, { passive: true });
    return () => {
      window.removeEventListener('scroll', refresh);
      dispose();
    };
  }, [enabled]);
  return enabled && scrolled;
}

/** A crumb before the title, with its own separator after it. */
function CrumbGroup({ children }: { children: ReactNode }) {
  return (
    <span className="colab-crumb-group">
      {children}
      <span className="colab-title-divider" aria-hidden="true">
        /
      </span>
    </span>
  );
}

/** Reader links have no shell, so they expose the same stored theme menu locally. */
export function ReaderTheme() {
  const choice = useSyncExternalStore(subscribeTheme, getThemeChoice, () => 'system' as const);
  return (
    <BrowserMenu
      label={`Theme: ${choice}`}
      icon={<Sun aria-hidden />}
      items={THEMES.map((key) => ({
        key,
        label: key === 'system' ? 'System' : key === 'light' ? 'Light' : 'Dark',
        checked: choice === key,
      }))}
      onSelect={(key) => setStoredTheme(key)}
    />
  );
}
