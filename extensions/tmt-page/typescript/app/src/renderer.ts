import { editLockTarget, type EditLockTarget } from './edit-locks.js';
import { rendererBase } from './entry.js';
import { pageMarkup, type PageMarkup } from './page-markup.js';
import { loadRuntime, wantsReact, wantsUtilities, type PageRuntime } from './page-runtime.js';
import {
  loadDesignSystem,
  namesDesignSystem,
  noticeFrame,
  writesDesignSystemTags,
  type DesignSystemSource,
  type FrameDesignSystem,
} from './design-system.js';
import { pageLinkRequest, type PageLinkRequest } from './page-link-request.js';
import { admitImageDownload, type ImageDownload } from './image-download.js';
import { validShellAnchor } from './shell.js';
import { validateSelector, type QuoteSelector } from './thread-records.js';
import type { PageLayout } from './page-layout.js';
import type { PageViewRecord } from './page-view-source.js';
import {
  mountParentPageView,
  shareParentPageViews,
  type ParentPageViewSpec,
} from './parent-page-view.js';
import type { WorkBundleSource } from '@tmt/browser-ui/blocks';
import { text } from './strings.js';
import { getTheme, subscribeTheme, type Theme } from './theme.js';
import { switcherModifiers, type SwitcherKeyRequest } from './quick-switcher-key.js';
import {
  DocumentImages,
  IMAGE_REFERENCE,
  IMAGE_REFERENCES,
  type DocumentImageInput,
} from './document-images.js';

/** A first comment without a record: selector and paint state only, never a thread identity. */
export interface UnsentHighlight {
  selector: QuoteSelector;
  state: 'sending' | 'failed';
}

/** Exact HTML source byte limit, owned by colab-v1 Resource bounds. */
export const MAX_RENDER_SOURCE_BYTES = 2 * 1024 * 1024;
export const MAX_SELECTION_BYTES = 16 * 1024;
/** Cosmetic layout claims never allocate an unbounded frame or resize it faster than 10 Hz. */
export const MAX_RENDER_HEIGHT = 1_000_000;
/** The widest fit width a mockup's frame may claim: past the widest stage. */
const MAX_FIT_WIDTH = 4096;
const HEIGHT_UPDATE_MS = 100;
/** How long a reveal waits for the frame's answer before reporting that nothing was found. */
const REVEAL_MS = 3000;
/** How long the frame has to say where a new width puts its text (#8816), and how long it keeps its
 * old width for that answer. */
const HOLD_PLACE_MS = 1000;
const HOLD_WIDTH_MS = 100;
/** A reveal whose target lies below the height the frame has so far finishes its scroll only when
 * the frame grows within this time, and never after the reader has scrolled. */
const PENDING_SCROLL_MS = 2000;
/** A revealed thread's line sits `--colab-anchor-gap` below the sticky chrome, as a block page's
 * anchor does, so its marker, taller than the line, is never under it. */
const anchorGap = () =>
  Number.parseFloat(
    getComputedStyle(document.documentElement).getPropertyValue('--colab-anchor-gap'),
  ) || 0;
const GROWTH_REPORT_LIMIT = 5;
/** Then the frame stands still for at most this long (#9255). A page that goes on growing moves by
 * itself. One that rests, and grows in the step in which the frame takes its height, follows the
 * frame (#9432); the frame's report says so. */
const STAND_MS = 250;
/** A page that grows for longer than this without a pause or a person's press gets its own scrolling
 * all the same. */
const MOVEMENT_MS = 10_000;
/** A design-system page's parts paint over several frames (#5981): until the frame reports them
 * settled, and for at most this long after bind, its growth does not count toward the limit. */
const SETTLE_GRACE_MS = 3000;
/** Shared inline geometry budget; reading bands use only slots left by existing controls. */
export const INLINE_SLOT_LIMIT = 250;
/** Maximum measured height of one in-flow block, within the frame geometry budget. */
export const INLINE_SLOT_HEIGHT = MAX_RENDER_HEIGHT;

export interface EditLockPosition {
  id: string;
  rect: SelectionRect;
}
export interface RenderEditLock {
  id: string;
  target: EditLockTarget;
}
export interface SelectionRect {
  x: number;
  y: number;
  width: number;
  height: number;
}
/** Cosmetic geometry only, shared by selection and saved-anchor reports. */
export function isRenderRectangle(value: unknown): value is SelectionRect {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const rect = value as Record<string, unknown>;
  return (
    Object.keys(rect).length === 4 &&
    ['x', 'y', 'width', 'height'].every(
      (key) =>
        typeof rect[key] === 'number' &&
        Number.isFinite(rect[key]) &&
        Math.abs(rect[key]) <= MAX_RENDER_HEIGHT,
    ) &&
    (rect.width as number) >= 0 &&
    (rect.height as number) >= 0
  );
}
/** The frame's inline placeholder of a chip, in page coordinates: a closed object of four numbers. */
function validChipRect(rect: unknown): rect is ChipRect {
  if (!rect || typeof rect !== 'object' || Array.isArray(rect)) return false;
  const value = rect as Record<string, unknown>;
  return (
    Object.keys(value).length === 4 &&
    ['top', 'left', 'width', 'height'].every(
      (key) =>
        typeof value[key] === 'number' &&
        Number.isFinite(value[key]) &&
        (value[key] as number) >= 0 &&
        (value[key] as number) <= MAX_RENDER_HEIGHT,
    ) &&
    (value.width as number) > 0 &&
    (value.height as number) > 0
  );
}
/** Whether the page has looked for its comments' quotes: `false` while it has not, `'limited'`
 * when it stopped at one of its limits, so a quote it did not find may still be there. */
export type AnchorCheck = boolean | 'limited';
export interface AnchorPosition {
  id: string;
  top: number;
  /** A requested slot inside a closed disclosure; no geometry is admitted. */
  hidden?: true;
  beforeTop?: number;
  descriptionHeight?: number;
  left?: number;
  width?: number;
  /** A chip-form group: where the frame left its inline placeholder (the chip is drawn there). */
  chip?: ChipRect;
}
/** What a report says about its cards apart from where they are. */
const slotShape = (slots: readonly AnchorPosition[]) =>
  JSON.stringify(slots.map(({ id, hidden, chip, beforeTop }) => [id, hidden, !!chip, !!beforeTop]));
/** How long a place may stay wider than the window, as in a panel's movement, before its card goes. */
const SLOT_REFUSED_MS = 400;
export interface ChipRect {
  top: number;
  left: number;
  width: number;
  height: number;
}
export interface InlineSlot {
  id: string;
  height: number;
  before?: number;
  /** A chip-form group: the chip's measured size, for the frame's inline placeholder. */
  chip?: { width: number; height: number };
}
export interface QuestionRenderGroup {
  id: string;
  title: string | null;
  questions: string[];
  active: string;
  /** The admitted compact form; the frame collapses the block to an inline placeholder. */
  form?: 'chip';
}
export interface QuestionAnchor {
  id: string;
  selector: QuoteSelector;
  threads: string[];
}
/** What the parent admits of one review section; `closed` only fades it in the frame. */
export interface ReviewRenderBlock {
  id: string;
  title: string;
  closed: boolean;
}
/** A section's heading quote and the requested threads anchored on exactly that heading. */
export type ReviewAnchor = QuestionAnchor;
export type ReadingRenderBlock = ReviewRenderBlock;
export type RenderState = 'ready' | 'navigation' | 'failed';
export interface RenderSnapshot {
  readonly renderId: string;
  readonly sourceDigest: string;
  readonly source: string;
}

/** SHA-256 of the exact source UTF-8 bytes, which bind and every in-place update carry. */
async function digestSource(source: string): Promise<string> {
  // Encoding a large page can take a full frame. Start it in a separate task from React's
  // update/commit so its cost cannot turn the preceding page update into a long task. Small
  // sources (such as mockup blocks) hash in under a millisecond and skip the timer hop.
  if (source.length > 65_536) await new Promise<void>((resolve) => setTimeout(resolve, 0));
  const bytes = new TextEncoder().encode(source);
  if (bytes.byteLength > MAX_RENDER_SOURCE_BYTES) throw new Error('Page exceeds preview limit');
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  return [...new Uint8Array(digest)].map((v) => v.toString(16).padStart(2, '0')).join('');
}

export async function captureRender(source: string): Promise<RenderSnapshot> {
  const sourceDigest = await digestSource(source);
  return Object.freeze({
    renderId: `${crypto.randomUUID()}:${sourceDigest}`,
    sourceDigest,
    source,
  });
}

/** How long the parent waits for the frame to apply a source in place before it remounts. */
export const SOURCE_UPDATE_MS = 2000;
/** The part of the frame key the source decides (#5022). A page whose text could hold a script, an
 * inline handler or the runtime marker is keyed by its whole source, so every edit of it gets a
 * fresh frame; any other page only by whether it uses the design system, which bind fixes. The text
 * test over-approximates the frame's parsed check: a false match only costs a remount. */
export function sourceFrameKey(source: string): string {
  if (/<script|\bon[a-z]+\s*=|tmt-colab-runtime|tmt-ds/i.test(source)) return `scripted:${source}`;
  const kind = /tmt-ui-|<tmt-icon|tmt-starter/i.test(source) ? 'design' : 'plain';
  // A frame binds the Tailwind compiler or not (#6077); an edit that changes that needs a new frame.
  return wantsUtilities(source) ? `${kind}+utilities` : kind;
}
/** Whether a frame built for design system `a` is still right for `b`: the same findings and
 * component scripts, runtime chunks and data tags, and (unless `style` is false) the same style. */
function sameFrameDesign(
  a: FrameDesignSystem | undefined,
  b: FrameDesignSystem | undefined,
  { style = true } = {},
): boolean {
  if (!a || !b) return a === b;
  return (
    a.script === b.script &&
    (!style || a.style === b.style) &&
    JSON.stringify(a.runtimeChunks) === JSON.stringify(b.runtimeChunks) &&
    JSON.stringify(a.pageViewTags) === JSON.stringify(b.pageViewTags) &&
    JSON.stringify(a.pageDataTags) === JSON.stringify(b.pageDataTags)
  );
}
/** What an in-place update came to: the frame applied it, the page needs a fresh frame, or a newer
 * update or the end of the render replaced it. */
export type SourceUpdate = 'applied' | 'remount' | 'superseded';

/** The renderer resolves against the mounted app, at the build's versioned path when the app runs
 * from one (`assets/<version>/`, #7449): the serve lets the browser keep that shell, so a page of
 * many frames reads it once. `moduleUrl` is where this code was loaded from. */
export function rendererUrl(
  baseUri: string,
  moduleUrl: string = import.meta.url,
  file: 'renderer.html' | 'mockup-renderer.html' = 'renderer.html',
): string {
  const version = /\/assets\/([0-9a-f]{64})\/[^/]+$/.exec(new URL(moduleUrl).pathname)?.[1];
  return new URL(version ? `./assets/${version}/${file}` : `./${file}`, baseUri).href;
}

/** Slim opaque mockup shell URL (#8064); mirrors `rendererUrl` at the same versioned path. */
export function mockupRendererUrl(baseUri: string, moduleUrl: string = import.meta.url): string {
  return rendererUrl(baseUri, moduleUrl, 'mockup-renderer.html');
}

/**
 * Whether an inline mockup preview needs the full `renderer.html` shell (139 KB `pageUi` CSS and
 * `tmt-icon` element) rather than the slim `mockup-renderer.html` shell (#8064). Fails toward the
 * full shell whenever the source may use Colab page-UI classes/scope, `<tmt-icon>`, scripts,
 * inline handlers, or Colab UI without a pinned design system.
 */
export function usesColabPageUi(source: string, hasPinnedDesign: boolean): boolean {
  if (
    /<script|\bon[a-z]+\s*=|<tmt-icon\b|class(?:Name)?\s*=\s*(?:"[^"]*\btmt-(?:ui|brand)-|'[^']*\btmt-(?:ui|brand)-|tmt-(?:ui|brand)-)|\bdata-tmt-ds-scope\b|\btmt-starter\b/i.test(
      source,
    )
  )
    return true;
  return !hasPinnedDesign && /tmt-ui-|<tmt-icon|tmt-starter/i.test(source);
}

/** Only plaintext HTML and render metadata enter the opaque frame. Page scripts
 * can impersonate its bootstrap: this handshake grants no application authority. */
export type PageScheme = 'light' | 'dark';

/** A bounded, cosmetic heading report from the current untrusted frame. */
export type OutlineEntry = { level: 2 | 3; text: string; top: number };
export type OutlineSnapshot = { snapshot: number; entries: OutlineEntry[] };

export function admitOutline(
  value: unknown,
  renderId: string,
  previous: number,
): OutlineSnapshot | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const report = value as Record<string, unknown>;
  if (
    Object.keys(report).length !== 4 ||
    report.type !== 'colab.render.outline' ||
    report.renderId !== renderId ||
    !Number.isSafeInteger(report.snapshot) ||
    (report.snapshot as number) <= previous ||
    !Array.isArray(report.entries) ||
    report.entries.length > 200
  )
    return null;
  const encoder = new TextEncoder();
  const entries: OutlineEntry[] = [];
  for (const item of report.entries) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) return null;
    const entry = item as Record<string, unknown>;
    if (
      Object.keys(entry).length !== 3 ||
      (entry.level !== 2 && entry.level !== 3) ||
      typeof entry.text !== 'string' ||
      !entry.text.trim() ||
      [...entry.text].length > 256 ||
      encoder.encode(entry.text).length > 1024 ||
      typeof entry.top !== 'number' ||
      !Number.isFinite(entry.top) ||
      Math.abs(entry.top) > 1_000_000
    )
      return null;
    entries.push({ level: entry.level, text: entry.text, top: entry.top });
  }
  return { snapshot: report.snapshot as number, entries };
}

/** The page's elements that the parent serves with data, by its design system's component tags. Not
 * part of the mount's own scope, so an open frame does not keep the parsed page. */
async function pageDataElements(
  page: PageMarkup,
  designSystem: Promise<FrameDesignSystem | undefined>,
): Promise<{ lists: Element[]; data: Element[] }> {
  const design = await designSystem;
  const written = (tags: readonly string[] = []) =>
    tags.length
      ? [...page.document.querySelectorAll('*')].filter((node) => tags.includes(node.localName))
      : [];
  return { lists: written(design?.pageViewTags), data: written(design?.pageDataTags) };
}

/** A frame's page as an image that carries its own styles. It is untrusted: it is only ever drawn. */
export interface FramePicture {
  readonly svg: string;
  readonly width: number;
  readonly height: number;
}
/** How to ask an open frame for its picture. */
export const framePictures = new WeakMap<
  HTMLIFrameElement,
  () => Promise<FramePicture | undefined>
>();

export async function mountRenderer(
  host: HTMLElement,
  /** The page's source, or its markup when the caller has read it already. */
  content: string | PageMarkup,
  options: {
    signal: AbortSignal;
    onState(state: RenderState): void;
    /** Untrusted link request; activation proves recent interaction, never which link. */
    onLink?(request: PageLinkRequest, active: boolean): void;
    /** Untrusted frame claim; the parent must confirm a current-page attachment before opening it. */
    onAttachmentDownload?(reference: string): void;
    /** An admitted `data:` image download request; the parent still confirms before saving. */
    onImageDownload?(image: ImageDownload): void;
    taskCheckboxes?: boolean;
    onTaskCheckbox?(
      source: string,
      ordinal: number,
      anchor: () => SelectionRect,
      precedingOutline: readonly OutlineEntry[],
    ): void;
    onSelection?(text: string, selector?: QuoteSelector | null, rect?: SelectionRect | null): void;
    onAnnotate?(): void;
    /** A plain press in the page's content, on no annotation (#7266): a cosmetic hint that lets the
     * page close an open saved annotation, as a press around the frame does. */
    onContentClick?(): void;
    onToggleSelectionMode?(): void;
    /** Closed-set cosmetic key request; only trusted chrome decides its admitted action. */
    onKey?(key: 'Escape' | '@' | SwitcherKeyRequest): void;
    onOpenThread?(id: string): void;
    /** A `+n` marker for threads too close for one marker each: trusted chrome opens the thread list. */
    onOpenList?(id: string): void;
    /** Checked is false while a resolution response is pending. */
    onAnchors?(resolved: string[], checked?: AnchorCheck): void;
    /** The frame is part of a page (a mockup block, #6005): it takes its content's height, with
     * no viewport-high floor. Absent, a page's frame is at least the viewport. */
    fitContent?: boolean;
    /** The height the page's frame had when it was last shown; it starts there until it measures. */
    startHeight?: number;
    /** A desktop block preview uses the full iframe width, without a page annotation lane. */
    inlinePreview?: boolean;
    /** The page is a sheet of its own (#9003): no comment lane in the frame, and no markers, which
     * the parent draws beside the sheet from `onAnchorPlaces`. */
    sheet?: boolean;
    /** Where each comment's passage ends, in the frame; empty while the frame scrolls itself. */
    onAnchorPlaces?(places: ReadonlyMap<string, SelectionRect>): void;
    /** A mockup's frame (#7828): Tailwind's whole default theme (palette, shadows, radii) under the
     * same paint roles, where a page keeps the restricted runtime theme. */
    mockupTheme?: boolean;
    /** A mockup's Auto stage (#7244): the frame lays the page out at its natural width, centred,
     * and a root that would collapse at that width takes the whole width. The handle's `setFit`
     * changes it in place. */
    mockupFit?: boolean;
    /** While fitting: the narrowest width the page fits in, each time it changes. */
    onFitWidth?(width: number): void;
    /** The theme the frame paints instead of the app's (a mockup stage's Light or Dark); the
     * handle's `setTheme` changes it, and absent follows the app. */
    theme?: Theme;
    /** Trusted chrome's fixed header inset; absent for standalone renderer probes. */
    viewportInset?(): number;
    /** The height of trusted content between the header and the frame at scroll 0 (the reader's
     * note). It takes room from a frame that fills the viewport, but not from where a revealed
     * element lands: that content has scrolled away by then. Absent is none. */
    frameLead?(): number;
    /** Space the host keeps under the frame: a frame no taller than the window leaves room for it. */
    frameTail?(): number;
    /** Height of the trusted phone outline that stays above a revealed heading. */
    outlineInset?(): number;
    /** The trusted chrome a revealed anchor lands under (the bar, a phone's outline band): while a
     * reveal settles, it re-aligns whenever one of them resizes. Absent is none. */
    revealChrome?(): Element[];
    /** Window space at the bottom that trusted chrome covers (the Chat FAB group), so a page's
     * modal keeps its buttons above it (#6090). Absent is none. */
    viewportBottom?(): number;
    /** The scheme the author's page paints (white when it paints nothing), for cards drawn over it. */
    onScheme?(scheme: PageScheme): void;
    /** `moved`: the same cards as the last time, only at other places. */
    onSlots?(slots: AnchorPosition[], moved?: boolean): void;
    onEditLocks?(positions: EditLockPosition[], checked?: boolean): void;
    onQuestions?(questions: QuestionAnchor[], reviews: ReviewAnchor[], checked?: AnchorCheck): void;
    onReadings?(readings: QuestionAnchor[], checked?: AnchorCheck): void;
    onOutline?(outline: OutlineSnapshot): void;
    images?: DocumentImageInput;
    /** How Colab frames the page; absent is `freeform`, which leaves the author's layout alone. */
    layout?: PageLayout;
    /** Reads the bundle a page pins with `<meta name="tmt-ds">` (#5821); absent draws the notice. */
    designSystem?: DesignSystemSource;
    /** Read-only bounded page-list projection, subscribed only for a page-view tag. */
    pageView?: (publish: (rows: PageViewRecord[]) => void, failed: () => void) => () => void;
    workBundle?: WorkBundleSource;
  },
): Promise<{
  readonly snapshot: RenderSnapshot;
  /** The frame is about to take another width because a panel opens or closes beside it (#8816):
   * the line at the top of the window stays there. The frame keeps its width until it has said where
   * that line goes; call the result once its box has the new width, with how far the box is moved. */
  holdPlace(): (by: number) => void;
  /** Recompute viewport room after trusted content above the frame changes height. */
  resize(): void;
  /** Paint `theme` instead of the app's (`options.theme`); absent follows the app again. */
  setTheme(theme?: Theme): void;
  /** A block preview's Auto stage (`options.mockupFit`) turned on or off, in the open frame. */
  setFit(fit: boolean): void;
  /** Update the checkbox interaction as admission changes, preserving the mounted frame. */
  setTaskCheckboxes(enabled: boolean): void;
  editLocks(locks: RenderEditLock[]): void;
  highlight(
    anchors: { id: string; selector: QuoteSelector; ordinal: number }[],
    draft?: QuoteSelector,
    threadCount?: number,
    /** The resolved thread open in the Discussion view; its passage is drawn quietly. */
    quiet?: { id: string; selector: QuoteSelector },
    unsent?: UnsentHighlight[],
  ): void;
  slots(slots: InlineSlot[]): void;
  threadReferences(entries: { id: string; number: number; excerpt: string }[]): void;
  questions(
    blocks: { id: string; title: string }[],
    threads: { id: string; selector: QuoteSelector }[],
    groups: QuestionRenderGroup[],
    reviews?: ReviewRenderBlock[],
    readings?: ReadingRenderBlock[],
  ): void;
  scrollAnchor(id: string): void;
  scrollOutline(snapshot: number, index: number): void;
  /** Restore focus to a currently admitted marker, without granting page authority. */
  focusThread(id: string): void;
  /** Mark the passage of the thread whose window is open (null: none), which the page draws in its
   * selected look. An id the current highlight request does not hold (a resolved thread) selects
   * nothing and clears the selection left behind; the selection outlives a new request, which
   * resends it. */
  select(id: string | null): void;
  scrollReading(id: string): void;
  /** Scroll to the one element with this exact `id` once the frame is ready: true when found,
   * false when none or several match, undefined when the render ended or never answered. */
  reveal(id: string): Promise<boolean | undefined>;
  selectionMode(enabled: boolean): void;
  /** Clear the page's text selection, once an annotation of it is sent (#6725). Cosmetic. */
  clearSelection(): void;
  /** Show each template rule above its block (#6333): for someone who may edit a template page.
   * Cosmetic; the frame reads the rules from the source it holds. */
  templateRules(show: boolean): void;
  images(input: DocumentImageInput): void;
  /** Cosmetic position already admitted from this render; never discussion authority. */
  anchorRectangle(id: string): SelectionRect | undefined;
  /** Apply a new source to the open frame (#5022). On `remount` the caller mounts a fresh frame,
   * exactly as for a source change before in-place updates. */
  update(source: string): Promise<SourceUpdate>;
  /** Refresh a followed design-system stylesheet, or request a remount for changed code. */
  refreshDesign(source: string): Promise<SourceUpdate>;
  /** Stop the old channel while its frame preserves layout until replacement. */
  release(): void;
  destroy(): void;
}> {
  // Keep the old layout while the replacement loads, so the browser does not
  // clamp the window offset to a temporary viewport-high document.
  const previousHeight = host.querySelector('iframe')?.getBoundingClientRect().height;
  // Start design-system and runtime resolution before awaiting the source digest so they overlap.
  const base = rendererBase();
  const page = typeof content === 'string' ? pageMarkup(content) : content;
  const { source } = page;
  const designSystem = loadDesignSystem(page, options.designSystem).catch(() =>
    noticeFrame('unknown-release'),
  );
  const dataElements = pageDataElements(page, designSystem);
  const react = wantsReact(page);
  const utilities = wantsUtilities(source);
  const named = namesDesignSystem(page);
  const needsDesign = named || writesDesignSystemTags(source);
  // The base starts loading at once; the chunks follow from the verified design system (#6085).
  // A script-free mockup/page that writes zero design-system component tags skips React (and skips
  // the entire runtime when it also uses no Tailwind utilities, #8043).
  const runtime: Promise<PageRuntime | undefined> | undefined =
    react || needsDesign
      ? designSystem.then((ds) => {
          const dsChunks = ds?.runtimeChunks ?? [];
          const needsChunks = react || dsChunks.length > 0;
          const needsTailwind =
            !options.mockupTheme || react || utilities || ds?.componentsUseUtilities === true;
          if (!needsChunks && !needsTailwind && (!ds || ds.script === '')) return undefined;
          return loadRuntime(
            base,
            [...(react ? ['react'] : []), ...dsChunks],
            options.mockupTheme
              ? ds?.tailwindTheme
                ? { system: ds.tailwindTheme }
                : {}
              : undefined,
            { utilities: needsTailwind },
          );
        })
      : utilities
        ? loadRuntime(base, undefined, options.mockupTheme ? {} : undefined)
        : undefined;
  const needsRuntime = react || needsDesign;
  // Awaited when the frame loads; a failure meanwhile is not an unhandled rejection.
  runtime?.catch(() => {});
  // Create and start loading the opaque iframe shell immediately in parallel with captureRender,
  // loadDesignSystem, and loadRuntime (#8064). The frame still binds only verified bytes.
  const snapshotPromise = captureRender(source);
  snapshotPromise.catch(() => {});
  let snapshot!: RenderSnapshot;
  let appliedSource = source;
  options.signal.throwIfAborted();
  const frame = document.createElement('iframe');
  frame.title = text.boundary;
  frame.setAttribute('sandbox', 'allow-scripts');
  frame.referrerPolicy = 'no-referrer';
  let stopped = false,
    loads = 0,
    ready = false;
  const parentPageViews: {
    spec: ParentPageViewSpec;
    element: HTMLDivElement;
    height: number;
    stop(): void;
  }[] = [];
  const sharedPageView = options.pageView && shareParentPageViews(options.pageView);
  const sendPageViewSlots = () => {
    if (stopped || !ready) return;
    channel.port1.postMessage({
      type: 'colab.render.parent-page-views',
      renderId: snapshot.renderId,
      slots: parentPageViews.map(({ spec, height }) => ({
        tag: spec.tag,
        index: spec.index,
        height,
      })),
    });
  };
  const stopWorkBundles: (() => void)[] = [];
  let admittedElements: Awaited<ReturnType<typeof pageDataElements>> = { lists: [], data: [] };
  let frameDesign: FrameDesignSystem | undefined;
  const channel = new MessageChannel();
  let imageInput = options.images ?? { descriptors: [] };
  let imageRequestId = '';
  let pendingReveal: { requestId: string; settle(found: boolean | undefined): void } | undefined;
  let pendingLink: { request: PageLinkRequest; active: boolean } | undefined;
  const readyWaiters: (() => void)[] = [];
  let pendingUpdate: { requestId: string; settle(result: SourceUpdate): void } | undefined;
  let pendingDesign: { requestId: string; settle(result: SourceUpdate): void } | undefined;
  let updates = 0;
  let outline: OutlineSnapshot = { snapshot: -1, entries: [] };
  let designUpdates = 0;
  let updateHeightPending = false;
  let pendingScroll: { top: number; until: number; scrollY: number } | undefined;
  /** The anchor reveal still holding its place while the page settles; a new reveal ends it. */
  let anchorReveal: { align(): void; end(): void } | undefined;
  let imageResolver: DocumentImages | undefined;
  const images = (input: DocumentImageInput) => {
    // Readiness alone (#7402): the frame's request stands, and what it asked for while the page
    // could not read its attachments is answered once it can.
    if (!stopped && ready && imageResolver?.follow(input)) {
      imageInput = input;
      return;
    }
    imageInput = input;
    imageResolver?.close();
    if (stopped || !ready) return;
    imageRequestId = crypto.randomUUID();
    const current = imageRequestId;
    imageResolver = new DocumentImages(input, () => !stopped && current === imageRequestId);
    channel.port1.postMessage({
      type: 'colab.render.images',
      renderId: snapshot.renderId,
      requestId: current,
    });
  };
  let taskCheckboxes = options.taskCheckboxes === true;
  const sendTaskCheckboxes = () => {
    if (stopped || !ready || !options.onTaskCheckbox) return;
    channel.port1.postMessage({
      type: 'colab.render.task-checkboxes',
      renderId: snapshot.renderId,
      enabled: taskCheckboxes,
    });
  };
  let chosenTheme = options.theme;
  const frameTheme = () => chosenTheme ?? getTheme();
  // A mockup stage's Auto, which its toolbar changes without a new frame (#7354 follow-up).
  let fitting = options.mockupFit === true;
  const sendFit = () => {
    if (stopped || !ready || !options.inlinePreview) return;
    channel.port1.postMessage({
      type: 'colab.render.fit',
      renderId: snapshot.renderId,
      fit: fitting,
    });
  };
  const sendTheme = () => {
    if (stopped || !ready) return;
    channel.port1.postMessage({
      type: 'colab.render.theme',
      renderId: snapshot.renderId,
      theme: frameTheme(),
    });
  };
  const stopTheme = subscribeTheme(sendTheme);
  let lockRequestId = '';
  let lockTargets: RenderEditLock[] = [];
  let referenceRequestId = '';
  let references: { id: string; number: number; excerpt: string }[] = [];
  let requestId = '';
  let anchors: { id: string; selector: QuoteSelector; ordinal?: number }[] = [];
  // The resolved thread open in the Discussion panel: drawn quietly, never selected.
  let quiet: { id: string; selector: QuoteSelector } | null = null;
  let selected: string | null = null;
  const positions = new Map<string, { top: number; rect: SelectionRect }>();
  let questionRequestId = '';
  let questionBlocks: { id: string; title: string }[] = [];
  let reviewBlocks: ReviewRenderBlock[] = [];
  let readingBlocks: ReadingRenderBlock[] = [];
  let questionThreads: { id: string; selector: QuoteSelector }[] = [];
  let questionGroups: QuestionRenderGroup[] = [];
  let slotRequestId = '';
  let slotHeights: InlineSlot[] = [];
  /** Whether the frame has answered the current request: its first answer always counts as new. */
  let slotsAnswered = false;
  /** The frame's newest report, and the places admitted from it. */
  let slotClaims: AnchorPosition[] = [];
  let lastSlots: AnchorPosition[] = [];
  let refusedTimer: ReturnType<typeof setTimeout> | undefined;
  /** Admits the newest report (#9245). A card whose place is wider than the window follows its space
   * at its last width while the page or the window moves, and detaches once that has lasted. */
  const placeSlots = (cause?: 'report' | 'refused') => {
    if (stopped || innerScroll) return;
    const offset = frame.getBoundingClientRect().left;
    let refused = false;
    const next = slotClaims.flatMap((slot) => {
      const { left, width } = slot;
      if (
        left === undefined ||
        width === undefined ||
        (left + width <= frame.clientWidth &&
          offset + left >= 0 &&
          offset + left + width <= innerWidth)
      )
        return [slot];
      const last = lastSlots.find((last) => last.id === slot.id);
      if (cause === 'refused' || last?.left === undefined) return [];
      refused = true;
      return [{ ...slot, left: last.left, width: last.width }];
    });
    if (!refused) {
      clearTimeout(refusedTimer);
      refusedTimer = undefined;
    } else
      refusedTimer ??= setTimeout(() => {
        refusedTimer = undefined;
        placeSlots('refused');
      }, SLOT_REFUSED_MS);
    const same = JSON.stringify(next) === JSON.stringify(lastSlots);
    if (same && (slotsAnswered || cause !== 'report')) return;
    const moved = slotsAnswered && slotShape(next) === slotShape(lastSlots);
    if (cause === 'report') slotsAnswered = true;
    lastSlots = next;
    options.onSlots?.(next, moved);
  };
  // A measurement that named a chip group the frame has not been told yet; the questions request
  // that registers the group sends it, since the page does not measure the same sizes again.
  let waitingSlots: InlineSlot[] | undefined;
  const inset = () => Math.max(0, Math.min(window.innerHeight, options.viewportInset?.() ?? 0));
  const lead = () => Math.max(0, options.frameLead?.() ?? 0);
  /** A phone's outline band, sticky under the bar: a scroll target lands below it too. */
  const outlineInset = () =>
    Math.max(0, Math.min(window.innerHeight, options.outlineInset?.() ?? 0));
  const tail = () => Math.max(0, options.frameTail?.() ?? 0);
  const viewportHeight = () => Math.max(1, window.innerHeight - inset() - lead() - tail());
  /** The least height the frame takes while it follows its page (window scrolling). */
  const floorHeight = () => (options.fitContent ? 1 : viewportHeight());
  // A resize can arrive before the first height report. Keep the saved scroll range until then.
  let reportedHeight = Math.min(MAX_RENDER_HEIGHT, options.startHeight ?? 0),
    pendingHeight: number | undefined,
    /** What the frame says its page grew by: the frame's own new height, or a person's press. */
    pendingCause: unknown,
    heightTimer: ReturnType<typeof setTimeout> | undefined,
    updatedAt = -Infinity,
    growingAt = 0,
    growthReports = 0,
    /** The height the page named when the frame began to stand still. */
    standing: number | undefined,
    /** The page rested while the frame stood still. */
    rested = false,
    /** How often in a row it then grew with the frame. */
    followed = 0,
    movingSince: number | undefined,
    // Whether growth counts toward the fallback: false while design-system parts still paint.
    settled = true,
    settleTimer: ReturnType<typeof setTimeout> | undefined,
    lastHeight = Math.min(
      MAX_RENDER_HEIGHT,
      Math.max(floorHeight(), options.startHeight ?? previousHeight ?? 0),
    ),
    innerScroll = false,
    scrolledAt = -Infinity;
  // The window's place while the frame takes a new width (#8816).
  let heldPlace: { until: number; scrollY: number } | undefined;
  // Its old width, until it has measured the new one.
  let heldWidth: { next: number; timer: ReturnType<typeof setTimeout> } | undefined;
  const releaseWidth = () => {
    if (!heldWidth) return;
    clearTimeout(heldWidth.timer);
    heldWidth = undefined;
    frame.style.removeProperty('width');
    frame.style.removeProperty('translate');
  };
  // The part of a window-scrolled frame the reader sees (#6090): from under the header to above
  // the bottom chrome, clamped to the frame, in its own whole pixels. Cosmetic: the frame centres
  // its page-level modals there. Sent at most once per animation frame, only when it changed.
  let viewportSent = '',
    viewportFrame = 0;
  const sendViewport = () => {
    viewportFrame = 0;
    if (stopped || !ready || innerScroll) return;
    const box = frame.getBoundingClientRect();
    const clip = (y: number) => Math.round(Math.max(0, Math.min(frame.clientHeight, y - box.top)));
    const top = clip(inset());
    const bottom = clip(window.innerHeight - Math.max(0, options.viewportBottom?.() ?? 0));
    const band = { top, height: Math.max(0, bottom - top), width: frame.clientWidth };
    // Only while the reader sees part of the frame: an off-screen frame keeps its last band.
    if (!band.height || !band.width) return;
    const key = `${band.top}:${band.height}:${band.width}`;
    if (key === viewportSent) return;
    viewportSent = key;
    channel.port1.postMessage({
      type: 'colab.render.viewport',
      renderId: snapshot.renderId,
      ...band,
    });
  };
  const queueViewport = () => {
    if (!viewportFrame && !stopped) viewportFrame = requestAnimationFrame(sendViewport);
  };
  frame.scrolling = 'no';
  frame.dataset.scrollMode = 'window';
  frame.style.height = `${lastHeight}px`;
  const fallback = () => {
    innerScroll = true;
    options.onSlots?.([]);
    pendingHeight = undefined;
    clearTimeout(heightTimer);
    heightTimer = undefined;
    frame.scrolling = 'auto';
    frame.dataset.scrollMode = 'frame';
    frame.style.height = `${viewportHeight()}px`;
    channel.port1.postMessage({
      type: 'colab.render.layout',
      renderId: snapshot.renderId,
      mode: 'frame',
    });
  };
  const forgetGrowth = () => {
    growthReports = 0;
    standing = undefined;
    rested = false;
    followed = 0;
    movingSince = undefined;
  };
  const resize = () => {
    if (stopped) return;
    placeSlots();
    lastHeight = innerScroll ? viewportHeight() : Math.max(floorHeight(), reportedHeight);
    forgetGrowth();
    frame.style.height = `${lastHeight}px`;
    queueViewport();
  };
  // The parts have painted, or the grace ran out: growth counts from here, afresh.
  const settle = () => {
    settled = true;
    clearTimeout(settleTimer);
    settleTimer = undefined;
    forgetGrowth();
  };
  // A mockup's Auto fit width rides on its height reports and keeps their pace (#7244).
  let pendingFitWidth: number | undefined;
  const applyFitWidth = () => {
    if (pendingFitWidth === undefined || stopped) return;
    const width = pendingFitWidth;
    pendingFitWidth = undefined;
    options.onFitWidth?.(width);
  };
  const applyHeight = () => {
    heightTimer = undefined;
    applyFitWidth();
    if (stopped || innerScroll || pendingHeight === undefined) return;
    const now = performance.now(),
      claimed = pendingHeight,
      next = Math.max(floorHeight(), claimed);
    const cause = pendingCause;
    pendingHeight = undefined;
    pendingCause = undefined;
    const stood = standing;
    standing = undefined;
    if (next <= lastHeight + 1 || !settled) forgetGrowth();
    else {
      if (now - updatedAt > 1000 || cause === 'press') movingSince = undefined;
      if (movingSince !== undefined && now - movingSince > MOVEMENT_MS) {
        fallback();
        return;
      }
      if (stood !== undefined) {
        if (claimed > stood + 1) {
          // It grew while the frame stood still: it moves by itself, and the frame goes along.
          growthReports = 0;
          followed = 0;
          movingSince ??= now;
        } else rested = true;
      } else {
        // Growth after sizing the frame may be a viewport-coupled page. A bounded cosmetic
        // fallback is preferable to an indefinitely growing browser document.
        const follows = rested && cause === 'frame';
        rested = false;
        if (follows && ++followed >= 2) {
          fallback();
          return;
        }
        if (!follows) {
          followed = 0;
          if (now - growingAt > 2000) growthReports = 0;
          if (!growthReports) growingAt = now;
          growthReports++;
        }
        if (follows || growthReports >= GROWTH_REPORT_LIMIT) {
          // One that follows late cannot be told from a movement, and has the time of one.
          movingSince ??= now;
          standing = claimed;
          pendingHeight = claimed;
          heightTimer = setTimeout(applyHeight, STAND_MS);
          return;
        }
      }
    }
    reportedHeight = claimed;
    lastHeight = next;
    updatedAt = now;
    frame.style.height = `${next}px`;
    queueViewport();
    if (pendingScroll) {
      const { top, until, scrollY } = pendingScroll;
      pendingScroll = undefined;
      // Any scroll by the reader (wheel, touch, keys, bar) moves the page off the reveal's own
      // position, and a late growth (images, slots) no longer pulls them back.
      if (now <= until && Math.abs(window.scrollY - scrollY) < 1)
        window.scrollTo({
          top: Math.max(
            0,
            Math.min(document.documentElement.scrollHeight - window.innerHeight, top),
          ),
          behavior: 'instant',
        });
    }
  };
  const release = () => {
    if (stopped) return;
    pendingLink = undefined;
    pendingReveal?.settle(undefined);
    pendingUpdate?.settle('superseded');
    pendingDesign?.settle('superseded');
    pendingScroll = undefined;
    anchorReveal?.end();
    readyWaiters.splice(0).forEach((resume) => resume());
    imageResolver?.close();
    if (ready) {
      channel.port1.postMessage({
        type: 'colab.render.edit-locks',
        renderId: snapshot.renderId,
        requestId: crypto.randomUUID(),
        locks: [],
      });
      channel.port1.postMessage({
        type: 'colab.render.images',
        renderId: snapshot.renderId,
        requestId: crypto.randomUUID(),
      });
    }
    stopped = true;
    parentPageViews.forEach(({ stop, element }) => {
      stop();
      element.remove();
    });
    stopWorkBundles.forEach((stop) => stop());
    stopTheme();
    options.onSlots?.([]);
    options.onEditLocks?.([]);
    clearTimeout(refusedTimer);
    clearTimeout(heightTimer);
    clearTimeout(settleTimer);
    cancelAnimationFrame(viewportFrame);
    window.removeEventListener('scroll', queueViewport, { capture: true });
    window.removeEventListener('resize', resize);
    window.removeEventListener('message', bound);
    options.signal.removeEventListener('abort', destroy);
    frame.onload = null;
    channel.port1.close();
    channel.port2.close();
  };
  const destroy = () => {
    const mounted = frame.parentNode === host;
    release();
    frame.remove();
    if (mounted) {
      options.onSelection?.('', null);
      options.onAnchors?.([]);
    }
  };
  let pendingPicture: ((svg: FramePicture | undefined) => void) | undefined;
  const picture = () =>
    new Promise<FramePicture | undefined>((resolve) => {
      if (stopped || !ready) return resolve(undefined);
      pendingPicture?.(undefined);
      const timer = setTimeout(() => settle(undefined), 4_000);
      const settle = (value: FramePicture | undefined) => {
        clearTimeout(timer);
        if (pendingPicture === settle) pendingPicture = undefined;
        resolve(value);
      };
      pendingPicture = settle;
      channel.port1.postMessage({ type: 'colab.render.picture', renderId: snapshot.renderId });
    });
  framePictures.set(frame, picture);
  const stop = (state: RenderState) => {
    destroy();
    options.onState(state);
  };
  const bound = (event: MessageEvent<unknown>) => {
    if (stopped || !snapshot || event.source !== frame.contentWindow) return;
    const data = event.data;
    if (!data || typeof data !== 'object' || Array.isArray(data)) return;
    const value = data as Record<string, unknown>;
    if (
      ready &&
      taskCheckboxes &&
      options.onTaskCheckbox &&
      !pendingUpdate &&
      Object.keys(value).length === 5 &&
      value.type === 'colab.render.task-checkbox' &&
      value.renderId === snapshot.renderId &&
      value.sourceDigest === frame.dataset.sourceDigest &&
      typeof value.input === 'number' &&
      Number.isSafeInteger(value.input) &&
      value.input >= 0 &&
      isRenderRectangle(value.rect) &&
      value.rect.width > 0 &&
      value.rect.height > 0 &&
      value.rect.x >= 0 &&
      value.rect.y >= 0 &&
      value.rect.x + value.rect.width <= frame.clientWidth &&
      value.rect.y + value.rect.height <= frame.clientHeight
    ) {
      // A frame can forge a nomination. Only trusted shell chrome can confirm it.
      const rect = value.rect;
      const inParent = () => {
        const frameRect = frame.getBoundingClientRect();
        return { ...rect, x: frameRect.left + rect.x, y: frameRect.top + rect.y };
      };
      let last = inParent();
      // A refusal can arrive as a concurrent source edit remounts the frame.
      options.onTaskCheckbox(
        appliedSource,
        value.input,
        () => {
          if (frame.isConnected) last = inParent();
          return last;
        },
        // The admitted outline and nomination both use frame coordinates. This is cosmetic.
        outline.entries.filter((entry) => entry.top < rect.y),
      );
      return;
    }
    if (
      ready &&
      Object.keys(value).length === 3 &&
      value.type === 'colab.render.attachment-download' &&
      value.renderId === snapshot.renderId &&
      typeof value.reference === 'string' &&
      IMAGE_REFERENCE.test(value.reference)
    ) {
      const token = value.reference.slice('colab-attachment:'.length);
      const matches = imageInput.descriptors.filter((item) =>
        token.length === 8 ? item.attachmentId.startsWith(token) : item.attachmentId === token,
      );
      if (matches.length === 1) options.onAttachmentDownload?.(matches[0]!.attachmentId);
      return;
    }
    // A `data:` image the frame cannot save itself (#5981): admitted only as a bounded raster image
    // whose bytes match its type, and saved only on the reader's trusted confirmation.
    if (
      ready &&
      Object.keys(value).length === 4 &&
      value.type === 'colab.render.image-download' &&
      value.renderId === snapshot.renderId
    ) {
      const image = admitImageDownload(value.src, value.filename);
      if (image) options.onImageDownload?.(image);
      return;
    }
    if (pageLinkRequest(value, snapshot.renderId)) {
      const active = navigator.userActivation?.isActive === true;
      if (ready) options.onLink?.(value, active);
      else pendingLink = { request: value, active };
      return;
    }
    // A mockup's Auto page adds the width it fits in to its height reports (#7244).
    const tall = value.type === 'colab.render.height';
    const fields =
      3 +
      Number(
        value.type === 'colab.render.reflow' || (tall && fitting && Object.hasOwn(value, 'width')),
      ) +
      // Growth may name its cause (#9432).
      Number(tall && (value.cause === 'frame' || value.cause === 'press'));
    if (ready && value.renderId === snapshot.renderId && Object.keys(value).length === fields) {
      if (
        value.type === 'colab.render.height' &&
        typeof value.height === 'number' &&
        Number.isFinite(value.height) &&
        value.height > 0
      ) {
        // A mockup's Auto page also says the narrowest width it fits in (#7244).
        if (
          fitting &&
          typeof value.width === 'number' &&
          Number.isFinite(value.width) &&
          value.width >= 0
        )
          pendingFitWidth = Math.min(MAX_FIT_WIDTH, Math.ceil(value.width));
        if (innerScroll) {
          applyFitWidth();
          return;
        }
        pendingHeight = Math.min(MAX_RENDER_HEIGHT, Math.ceil(value.height));
        pendingCause = value.cause;
        const remaining = HEIGHT_UPDATE_MS - (performance.now() - updatedAt);
        // Admit the first report after a source update promptly, then resume the normal throttle.
        const updateHeight = updateHeightPending;
        updateHeightPending = false;
        if (updateHeight) standing = undefined;
        if (
          updateHeight ||
          (standing === undefined ? remaining <= 0 : pendingHeight > standing + 1)
        ) {
          clearTimeout(heightTimer);
          applyHeight();
        } else if (heightTimer === undefined) heightTimer = setTimeout(applyHeight, remaining);
        return;
      }
      if (
        value.type === 'colab.render.reflow' &&
        typeof value.by === 'number' &&
        Number.isSafeInteger(value.by) &&
        Math.abs(value.by) <= MAX_RENDER_HEIGHT &&
        typeof value.width === 'number'
      ) {
        // An answer for a width that has since changed again says nothing.
        if (value.width !== (heldWidth ? heldWidth.next : frame.clientWidth)) return;
        const held = heldPlace;
        // Once before the new width and once after it, and never after the reader scrolled.
        const measured = !!heldWidth;
        releaseWidth();
        heldPlace = undefined;
        if (
          !held ||
          innerScroll ||
          performance.now() > held.until ||
          Math.abs(window.scrollY - held.scrollY) >= 1
        )
          return;
        const top = Math.max(0, window.scrollY + value.by);
        window.scrollTo({ top, behavior: 'instant' });
        if (measured) heldPlace = { until: held.until, scrollY: window.scrollY };
        // The frame may not have its full height yet: finish the scroll once it grows.
        if (window.scrollY < top - 1)
          pendingScroll = { top, until: held.until, scrollY: window.scrollY };
        return;
      }
      if (
        value.type === 'colab.render.scheme' &&
        (value.scheme === 'light' || value.scheme === 'dark')
      ) {
        options.onScheme?.(value.scheme);
        return;
      }
      if (
        value.type === 'colab.render.anchor' &&
        typeof value.top === 'number' &&
        Number.isFinite(value.top) &&
        value.top >= 0 &&
        value.top <= MAX_RENDER_HEIGHT
      ) {
        const now = performance.now();
        if (now - scrolledAt < HEIGHT_UPDATE_MS) return;
        scrolledAt = now;
        // A host that scrolls its own box (Design's workspace) takes the scroll; else the window.
        const box = scrollingAncestor(frame);
        if (box) {
          const scrollPadding =
            Number.parseFloat(getComputedStyle(box).scrollPaddingBlockStart) || 0;
          const within =
            frame.getBoundingClientRect().top -
            box.getBoundingClientRect().top +
            box.scrollTop +
            (innerScroll ? 0 : value.top) -
            scrollPadding;
          box.scrollTo({ top: Math.max(0, within), behavior: 'instant' });
          return;
        }
        const top =
          frame.getBoundingClientRect().top +
          window.scrollY +
          (innerScroll ? 0 : value.top) -
          inset() -
          outlineInset();
        const limit = document.documentElement.scrollHeight - window.innerHeight;
        window.scrollTo({ top: Math.max(0, Math.min(limit, top)), behavior: 'instant' });
        // The frame may not have its full height yet: finish the scroll once it grows.
        pendingScroll =
          top > limit
            ? { top, until: now + PENDING_SCROLL_MS, scrollY: window.scrollY }
            : undefined;
        return;
      }
    }
    if (
      ready &&
      Object.keys(value).length === 3 &&
      value.type === 'colab.render.key' &&
      value.renderId === snapshot.renderId &&
      (value.key === 'Escape' || value.key === '@')
    ) {
      options.onKey?.(value.key);
      return;
    }
    if (
      ready &&
      Object.keys(value).length === 7 &&
      value.type === 'colab.render.key' &&
      value.renderId === snapshot.renderId &&
      value.key === 'K' &&
      typeof value.ctrlKey === 'boolean' &&
      typeof value.metaKey === 'boolean' &&
      value.altKey === false &&
      value.shiftKey === false &&
      switcherModifiers({
        ctrlKey: value.ctrlKey,
        metaKey: value.metaKey,
        altKey: false,
        shiftKey: false,
      })
    ) {
      options.onKey?.({
        key: 'K',
        ctrlKey: value.ctrlKey,
        metaKey: value.metaKey,
        altKey: false,
        shiftKey: false,
      });
      return;
    }
    if (
      ready &&
      Object.keys(value).length === 2 &&
      value.renderId === snapshot.renderId &&
      (value.type === 'colab.render.annotate' ||
        value.type === 'colab.render.toggle-selection' ||
        value.type === 'colab.render.input' ||
        value.type === 'colab.render.content-click')
    ) {
      // The reader's own input inside the frame ends a reveal, as it does on the page.
      if (value.type === 'colab.render.input') anchorReveal?.end();
      else if (value.type === 'colab.render.content-click') options.onContentClick?.();
      else if (value.type === 'colab.render.toggle-selection') options.onToggleSelectionMode?.();
      else options.onAnnotate?.();
      return;
    }
    if (
      ready &&
      Object.keys(value).length >= 3 &&
      Object.keys(value).length <= 5 &&
      Object.keys(value).every((key) =>
        ['type', 'renderId', 'text', 'selector', 'rect'].includes(key),
      ) &&
      value.type === 'colab.render.selection' &&
      value.renderId === snapshot.renderId &&
      typeof value.text === 'string' &&
      value.text.length <= MAX_SELECTION_BYTES &&
      new TextEncoder().encode(value.text).length <= MAX_SELECTION_BYTES
    ) {
      // Frame claims are untrusted, including claims from the bootstrap.
      let selector: QuoteSelector | null = null;
      if (Object.hasOwn(value, 'selector') && value.selector !== null) {
        try {
          validateSelector(value.selector);
          if (value.selector.exact !== value.text) return;
          selector = structuredClone(value.selector);
        } catch {
          return;
        }
      }
      let rect: SelectionRect | null = null;
      if (value.rect !== undefined && value.rect !== null) {
        if (!isRenderRectangle(value.rect)) return;
        if (selector) rect = structuredClone(value.rect);
      }
      options.onSelection?.(value.text, selector, rect);
      return;
    }
    if (
      ready &&
      !settled &&
      Object.keys(value).length === 2 &&
      value.type === 'colab.render.settled' &&
      value.renderId === snapshot.renderId
    ) {
      settle();
      return;
    }
    if (
      ready ||
      Object.keys(value).length !== 2 ||
      value.type !== 'colab.render.bound' ||
      value.renderId !== snapshot.renderId
    )
      return;
    ready = true;
    if (outline.snapshot >= 0) options.onOutline?.(outline);
    readyWaiters.splice(0).forEach((resume) => resume());
    if (!settled) settleTimer = setTimeout(settle, SETTLE_GRACE_MS);
    // A choice can change between source init and the bound acknowledgement.
    sendTheme();
    sendFit();
    sendTaskCheckboxes();
    queueViewport();
    images(imageInput);
    const indices = new Map<string, number>();
    for (const node of admittedElements.lists) {
      const tag = node.localName;
      const index = indices.get(tag) ?? 0;
      indices.set(tag, index + 1);
      if (node.hasAttribute('rows') || parentPageViews.length >= 20) continue;
      let filters: ParentPageViewSpec['filters'] = [];
      try {
        const value: unknown = JSON.parse(node.getAttribute('filters') ?? '[]');
        if (Array.isArray(value))
          filters = value
            .filter(
              (item) =>
                item &&
                ['project', 'state', 'owner'].includes(item.field) &&
                typeof item.value === 'string',
            )
            .slice(0, 20)
            .map((filter) => ({ ...filter, value: filter.value.slice(0, 128) }));
      } catch {
        // Invalid authored filters show the unfiltered view.
      }
      const columnIds = ['title', 'state', 'progress', 'owner', 'updated'];
      let columns = columnIds;
      try {
        const requested: unknown = JSON.parse(node.getAttribute('columns') ?? 'null');
        if (Array.isArray(requested))
          columns = columnIds.filter((id) => id === 'title' || requested.includes(id));
      } catch {
        /* Invalid columns use the default. */
      }
      const requestedGroup = node.getAttribute('group-by');
      const requestedState = node.getAttribute('state');
      const spec: ParentPageViewSpec = {
        tag,
        index,
        title: (node.getAttribute('label') || 'Pages').slice(0, 128),
        filters,
        limit: Math.max(1, Math.min(200, Number(node.getAttribute('limit')) || 20)),
        sort: node.getAttribute('sort') === 'title' ? 'title' : 'updated',
        groupBy:
          requestedGroup === 'project' || requestedGroup === 'owner' || requestedGroup === 'none'
            ? requestedGroup
            : 'state',
        columns,
        density: node.getAttribute('density') === 'comfortable' ? 'comfortable' : 'compact',
        selectable: node.hasAttribute('selectable'),
        selected: node.getAttribute('selected')?.slice(0, 128),
        state:
          requestedState === 'loading' || requestedState === 'empty' || requestedState === 'error'
            ? requestedState
            : 'auto',
      };
      const element = document.createElement('div');
      element.dataset.parentPageView = '';
      Object.assign(element.style, { position: 'absolute', visibility: 'hidden', zIndex: '1' });
      host.style.position = 'relative';
      host.append(element);
      const item = { spec, element, height: 1, stop: () => {} };
      parentPageViews.push(item);
      item.stop = mountParentPageView(element, spec, sharedPageView, (height) => {
        const next = Math.max(1, Math.min(1000000, height));
        if (item.height !== next) {
          item.height = next;
          sendPageViewSlots();
        }
      });
    }
    if (parentPageViews.length) sendPageViewSlots();
    const workPages = new Set(
      admittedElements.data
        .filter((element) => element.hasAttribute('page'))
        .map((node) => node.getAttribute('page') ?? '')
        .filter((page) => /^[A-Za-z0-9_-]{1,128}$/.test(page))
        .slice(0, 20),
    );
    for (const page of workPages) {
      const send = (data: unknown) => {
        const message = {
          type: 'colab.render.work-bundle',
          renderId: snapshot.renderId,
          page,
          data,
        };
        if (stopped) return;
        channel.port1.postMessage(
          new TextEncoder().encode(JSON.stringify(message)).byteLength <= 16 * 1024
            ? message
            : { ...message, data: null },
        );
      };
      if (!options.workBundle) {
        send(null);
        continue;
      }
      try {
        stopWorkBundles.push(
          options.workBundle.subscribe(
            page,
            options.signal,
            (data) => send(data ?? null),
            () => send(null),
          ),
        );
      } catch {
        send(null);
      }
    }
    options.onState('ready');
    const link = pendingLink;
    pendingLink = undefined;
    if (!stopped && link)
      options.onLink?.(link.request, link.active && navigator.userActivation?.isActive === true);
  };
  // A message the port cannot deliver may have been the answer to an update: mount afresh.
  channel.port1.onmessageerror = () => {
    pendingUpdate?.settle('remount');
    pendingDesign?.settle('remount');
  };
  channel.port1.onmessage = (event: MessageEvent<unknown>) => {
    if (stopped || !snapshot) return;
    const value = event.data as Record<string, unknown> | null;
    if (value?.type === 'colab.render.picture' && value.renderId === snapshot.renderId) {
      const { svg, width, height } = value;
      const sane = (side: unknown): side is number =>
        typeof side === 'number' && side > 0 && side <= 8_000;
      pendingPicture?.(
        typeof svg === 'string' && svg.length <= 16 * 1024 * 1024 && sane(width) && sane(height)
          ? { svg, width, height }
          : undefined,
      );
      return;
    }
    if (value?.type === 'colab.render.outline') {
      const admitted = admitOutline(value, snapshot.renderId, outline.snapshot);
      if (admitted) {
        outline = admitted;
        if (ready) options.onOutline?.(admitted);
      }
      return;
    }
    if (!ready) return;
    if (value?.type === 'colab.render.parent-page-views' && value.renderId === snapshot.renderId) {
      if (!Array.isArray(value.positions) || value.positions.length !== parentPageViews.length)
        return;
      for (const [index, position] of value.positions.entries()) {
        const item = parentPageViews[index];
        if (!item) return;
        if (position === null) {
          item.element.style.visibility = 'hidden';
          continue;
        }
        if (!position || typeof position !== 'object' || Array.isArray(position)) return;
        const { top, left, width } = position;
        if (
          ![top, left, width].every(
            (number) => typeof number === 'number' && Number.isFinite(number),
          ) ||
          top < 0 ||
          top > frame.clientHeight ||
          left < 0 ||
          width <= 0 ||
          left + width > frame.clientWidth
        )
          return;
        // The slot is in the frame's own coordinates; the list sits in the host beside the frame,
        // so the frame's offset and its border are added. Whole pixels, rounded down the page: a
        // fractional slot top would paint the list's first row over the last pixel row of the
        // block above it.
        Object.assign(item.element.style, {
          top: `${Math.ceil(frame.offsetTop + frame.clientTop + top)}px`,
          left: `${frame.offsetLeft + frame.clientLeft + left}px`,
          width: `${width}px`,
          visibility: 'visible',
        });
      }
      return;
    }
    if (value?.type === 'colab.render.source-applied') {
      // Untrusted like every frame claim: a forged success leaves at most stale content, which the
      // next update or remount replaces.
      const pending = [pendingUpdate, pendingDesign].find(
        (entry) => entry?.requestId === value.requestId,
      );
      if (
        pending &&
        value.requestId === pending.requestId &&
        ((Object.keys(value).length === 3 && value.ok === true) ||
          (Object.keys(value).length === 4 && value.ok === false && value.reason === 'remount'))
      )
        pending.settle(value.ok === true ? 'applied' : 'remount');
      return;
    }
    if (value?.type === 'colab.render.edit-locks') {
      if (
        Array.isArray(value) ||
        Object.keys(value).length !== 4 ||
        value.renderId !== snapshot.renderId ||
        value.requestId !== lockRequestId ||
        !Array.isArray(value.positions) ||
        value.positions.length > lockTargets.length
      )
        return;
      const rows = value.positions as Record<string, unknown>[];
      if (
        new Set(rows.map((row) => row?.id)).size !== rows.length ||
        rows.some(
          (row) =>
            !row ||
            Object.keys(row).length !== 2 ||
            typeof row.id !== 'string' ||
            !lockTargets.some((lock) => lock.id === row.id && !('whole' in lock.target)) ||
            !isRenderRectangle(row.rect),
        )
      )
        return;
      options.onEditLocks?.(structuredClone(rows) as unknown as EditLockPosition[], true);
      return;
    }
    if (value?.type === 'colab.render.images') {
      if (
        Object.keys(value).length !== 4 ||
        value.renderId !== snapshot.renderId ||
        value.requestId !== imageRequestId ||
        !Array.isArray(value.references) ||
        value.references.length > IMAGE_REFERENCES ||
        value.references.some(
          (reference: unknown) => typeof reference !== 'string' || !IMAGE_REFERENCE.test(reference),
        )
      )
        return;
      const current = imageRequestId;
      void imageResolver?.resolve(value.references, (image) => {
        if (!stopped && current === imageRequestId)
          channel.port1.postMessage({
            type: 'colab.render.image',
            renderId: snapshot.renderId,
            requestId: current,
            ...image,
          });
      });
      return;
    }
    if (value?.type === 'colab.render.revealed') {
      const pending = pendingReveal;
      if (
        pending &&
        Object.keys(value).length === 4 &&
        value.renderId === snapshot.renderId &&
        value.requestId === pending.requestId &&
        typeof value.found === 'boolean'
      )
        pending.settle(value.found);
      return;
    }
    if (value?.type === 'colab.render.questions') {
      if (
        Object.keys(value).length !== (value.limited === true ? 7 : 6) ||
        value.renderId !== snapshot.renderId ||
        value.requestId !== questionRequestId ||
        !Array.isArray(value.questions) ||
        value.questions.length > questionBlocks.length ||
        !Array.isArray(value.reviews) ||
        value.reviews.length > reviewBlocks.length ||
        !Array.isArray(value.readings) ||
        value.readings.length > readingBlocks.length
      )
        return;
      const seen = new Set<string>();
      const admittedThreads = new Set(questionThreads.map((thread) => thread.id));
      const result: QuestionAnchor[] = [];
      const reviewResult: ReviewAnchor[] = [];
      const readingResult: QuestionAnchor[] = [];
      // Questions and sections answer in one closed shape: a requested ID, its quote, and only
      // requested thread IDs. A section's quote must equal the title the parent admitted.
      const anchors = (
        items: unknown[],
        blocks: readonly { id: string; title: string }[],
        into: QuestionAnchor[],
      ) => {
        for (const item of items as QuestionAnchor[]) {
          const block = blocks.find((block) => block.id === item?.id);
          if (
            !block ||
            Object.keys(item).length !== 3 ||
            seen.has(item.id) ||
            !Array.isArray(item.threads) ||
            item.threads.length > questionThreads.length ||
            item.threads.some(
              (id: unknown) => typeof id !== 'string' || !admittedThreads.has(id),
            ) ||
            new Set(item.threads).size !== item.threads.length
          )
            return false;
          validateSelector(item.selector);
          if (item.selector.exact !== block.title) return false;
          seen.add(item.id);
          into.push({
            id: item.id,
            selector: structuredClone(item.selector),
            threads: [...item.threads],
          });
        }
        return true;
      };
      try {
        if (
          !anchors(value.questions, questionBlocks, result) ||
          !anchors(value.reviews, reviewBlocks, reviewResult) ||
          !anchors(value.readings, readingBlocks, readingResult)
        )
          return;
      } catch {
        return;
      }
      const checked = value.limited ? 'limited' : true;
      options.onQuestions?.(result, reviewResult, checked);
      options.onReadings?.(readingResult, checked);
      return;
    }
    if (
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      value.type === 'colab.render.slots'
    ) {
      if (
        innerScroll ||
        Object.keys(value).length !== 4 ||
        value.renderId !== snapshot.renderId ||
        value.requestId !== slotRequestId ||
        !Array.isArray(value.slots) ||
        value.slots.length > slotHeights.length
      )
        return;
      const admitted = new Set(slotHeights.map(({ id }) => id));
      const seen = new Set<string>();
      const next: AnchorPosition[] = [];
      for (const slot of value.slots) {
        const requested = slotHeights.find((item) => item.id === slot?.id);
        const answer = requested?.before !== undefined;
        const chip = requested?.chip !== undefined;
        const hidden = slot?.hidden === true;
        const keys = hidden
          ? ['id', 'hidden']
          : chip
            ? ['id', 'top', 'chip', 'left', 'width']
            : answer
              ? ['id', 'top', 'beforeTop', 'descriptionHeight', 'left', 'width']
              : ['id', 'top'];
        if (
          !slot ||
          typeof slot !== 'object' ||
          Array.isArray(slot) ||
          Object.keys(slot).length !== keys.length ||
          !keys.every((key) => Object.hasOwn(slot, key)) ||
          typeof slot.id !== 'string' ||
          !admitted.has(slot.id) ||
          seen.has(slot.id) ||
          (!hidden &&
            (typeof slot.top !== 'number' ||
              !Number.isFinite(slot.top) ||
              slot.top < 0 ||
              slot.top > MAX_RENDER_HEIGHT ||
              (chip &&
                (!questionGroups.some((group) => group.id === slot.id && group.form === 'chip') ||
                  !validChipRect(slot.chip))) ||
              ((answer || chip) &&
                (!questionGroups.some((group) => group.id === slot.id) ||
                  (answer &&
                    (typeof slot.beforeTop !== 'number' ||
                      !Number.isFinite(slot.beforeTop) ||
                      slot.beforeTop < 0 ||
                      slot.beforeTop > slot.top ||
                      typeof slot.descriptionHeight !== 'number' ||
                      !Number.isFinite(slot.descriptionHeight) ||
                      slot.descriptionHeight < 0 ||
                      slot.descriptionHeight > 2000)) ||
                  typeof slot.left !== 'number' ||
                  !Number.isFinite(slot.left) ||
                  slot.left < 0 ||
                  slot.left > MAX_RENDER_HEIGHT ||
                  typeof slot.width !== 'number' ||
                  !Number.isFinite(slot.width) ||
                  slot.width <= 0 ||
                  slot.width > MAX_RENDER_HEIGHT))))
        )
          return;
        seen.add(slot.id);
        if (hidden) {
          next.push({ id: slot.id, top: 0, hidden: true });
          continue;
        }
        next.push({
          id: slot.id,
          top: slot.top,
          ...(answer
            ? {
                beforeTop: slot.beforeTop,
                descriptionHeight: slot.descriptionHeight,
                left: slot.left,
                width: slot.width,
              }
            : {}),
          ...(chip
            ? {
                chip: {
                  top: slot.chip.top,
                  left: slot.chip.left,
                  width: slot.chip.width,
                  height: slot.chip.height,
                },
                left: slot.left,
                width: slot.width,
              }
            : {}),
        });
      }
      slotClaims = next;
      placeSlots('report');
      return;
    }
    if (
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      Object.keys(value).length === 4 &&
      value.type === 'colab.render.open-reference' &&
      value.renderId === snapshot.renderId &&
      value.requestId === referenceRequestId &&
      navigator.userActivation?.isActive === true &&
      typeof value.id === 'string' &&
      references.some((entry) => entry.id === value.id)
    ) {
      options.onOpenThread?.(value.id);
      return;
    }
    if (
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      Object.keys(value).length === 4 &&
      value.type === 'colab.render.open-thread' &&
      value.renderId === snapshot.renderId &&
      value.requestId === requestId &&
      typeof value.id === 'string' &&
      value.id !== '' &&
      anchors.some((anchor) => anchor.id === value.id)
    ) {
      options.onOpenThread?.(value.id);
      return;
    }
    if (
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      Object.keys(value).length === 4 &&
      value.type === 'colab.render.open-list' &&
      value.renderId === snapshot.renderId &&
      value.requestId === requestId &&
      typeof value.id === 'string' &&
      value.id !== '' &&
      anchors.some((anchor) => anchor.id === value.id)
    ) {
      options.onOpenList?.(value.id);
      return;
    }
    if (
      !value ||
      typeof value !== 'object' ||
      Array.isArray(value) ||
      ![4, 5, 6].includes(Object.keys(value).length) ||
      Object.keys(value).some(
        (key) =>
          !['type', 'renderId', 'requestId', 'resolved', 'positions', 'limited'].includes(key),
      ) ||
      (value.limited !== undefined && value.limited !== true) ||
      value.type !== 'colab.render.anchors' ||
      value.renderId !== snapshot.renderId ||
      value.requestId !== requestId ||
      !Array.isArray(value.resolved) ||
      value.resolved.length > anchors.length + (quiet ? 1 : 0)
    )
      return;
    const ids = new Set([...anchors.map((v) => v.id), ...(quiet ? [quiet.id] : [])]);
    if (
      value.resolved.some((id) => typeof id !== 'string' || !ids.has(id)) ||
      new Set(value.resolved).size !== value.resolved.length
    )
      return;
    positions.clear();
    if (value.positions !== undefined) {
      if (!Array.isArray(value.positions) || value.positions.length > value.resolved.length) return;
      for (const position of value.positions) {
        if (
          !position ||
          typeof position !== 'object' ||
          Array.isArray(position) ||
          Object.keys(position).length !== 3 ||
          !isRenderRectangle(position.rect) ||
          typeof position.id !== 'string' ||
          !value.resolved.includes(position.id) ||
          positions.has(position.id) ||
          typeof position.top !== 'number' ||
          !Number.isFinite(position.top) ||
          position.top < 0 ||
          position.top > MAX_RENDER_HEIGHT
        ) {
          positions.clear();
          return;
        }
        positions.set(position.id, { top: position.top, rect: structuredClone(position.rect) });
      }
      anchorReveal?.align();
    }
    options.onAnchorPlaces?.(
      new Map(innerScroll ? [] : [...positions].map(([id, { rect }]) => [id, rect])),
    );
    options.onAnchors?.([...value.resolved] as string[], value.limited ? 'limited' : true);
  };
  // The selection belongs to the current highlight request: the frame accepts it only with that
  // request's id, so every new request sends it again.
  const postSelected = () => {
    if (stopped || !requestId || selected === null || !anchors.some(({ id }) => id === selected))
      return;
    channel.port1.postMessage({
      type: 'colab.render.select',
      renderId: snapshot.renderId,
      requestId,
      id: selected,
    });
  };
  const select = (id: string | null) => {
    if (stopped || id === selected) return;
    // A thread that is no passage on the page (a resolved one, whose Discussion view may be open, or
    // one the frame has not resolved yet) selects nothing, so the thread left behind is not kept.
    if (id === null || id === '' || !anchors.some((anchor) => anchor.id === id)) {
      if (selected === null) return;
      selected = null;
      if (requestId)
        channel.port1.postMessage({
          type: 'colab.render.select',
          renderId: snapshot.renderId,
          requestId,
          id: null,
        });
      return;
    }
    selected = id;
    postSelected();
  };
  const editLocks = (input: RenderEditLock[]) => {
    if (stopped) return;
    let next = input.map(({ id, target }) => ({ id, target: structuredClone(target) }));
    if (
      next.length > 1000 ||
      new Set(next.map((lock) => lock.id)).size !== next.length ||
      next.some(({ id }) => !/^[0-9a-f-]{36}$/.test(id))
    )
      return;
    for (const { target } of next) editLockTarget(target);
    lockRequestId = crypto.randomUUID();
    if (new TextEncoder().encode(JSON.stringify(next)).length > 256 * 1024 - 256) next = [];
    lockTargets = next;
    options.onEditLocks?.([]);
    channel.port1.postMessage({
      type: 'colab.render.edit-locks',
      renderId: snapshot.renderId,
      requestId: lockRequestId,
      locks: next,
    });
  };
  const highlight = (
    input: { id: string; selector: QuoteSelector; ordinal: number }[],
    draft?: QuoteSelector,
    threadCount = input.length,
    quietThread?: { id: string; selector: QuoteSelector },
    unsent: UnsentHighlight[] = [],
  ) => {
    if (stopped) return;
    if (
      !Array.isArray(unsent) ||
      unsent.length > 64 ||
      unsent.some((item) => !item || !['sending', 'failed'].includes(item.state))
    )
      return;
    const pending = unsent.map(({ selector, state }) => {
      validateSelector(selector);
      return { selector: structuredClone(selector), state };
    });
    // Author code can inspect everything delivered into its frame. Rebuild this
    // narrow view instead of forwarding caller objects or discussion labels.
    const next = input.map(({ id, selector, ordinal }) => ({
      id,
      selector: structuredClone(selector),
      ordinal,
    }));
    if (
      !Number.isSafeInteger(threadCount) ||
      threadCount < 0 ||
      next.some(
        ({ ordinal }) => !Number.isSafeInteger(ordinal) || ordinal < 1 || ordinal > threadCount,
      ) ||
      new Set(next.map(({ ordinal }) => ordinal)).size !== next.length ||
      new Set(next.map(({ id }) => id)).size !== next.length
    )
      return;
    // The unsaved quote resolves separately, without a thread ordinal or action.
    if (draft) validateSelector(draft);
    if (quietThread) validateSelector(quietThread.selector);
    if (
      next.length > 1000 ||
      next.some((v) => typeof v.id !== 'string' || v.id.length === 0 || v.id.length > 73) ||
      (quietThread &&
        (quietThread.id.length === 0 ||
          quietThread.id.length > 73 ||
          next.some(({ id }) => id === quietThread.id)))
    )
      return;
    for (const item of next) validateSelector(item.selector);
    positions.clear();
    requestId = crypto.randomUUID();
    const message = {
      type: 'colab.render.highlight',
      renderId: snapshot.renderId,
      requestId,
      anchors: next,
      unsent: pending,
      threadCount,
      draft: draft ? structuredClone(draft) : null,
      quiet: quietThread
        ? { id: quietThread.id, selector: structuredClone(quietThread.selector) }
        : null,
    };
    if (new TextEncoder().encode(JSON.stringify(message)).length > 256 * 1024) {
      anchors = [];
      quiet = null;
      options.onAnchors?.([]);
      channel.port1.postMessage({ ...message, anchors: [], quiet: null, unsent: [] });
      return;
    }
    anchors = [...next, ...(draft ? [{ id: '', selector: structuredClone(draft) }] : [])];
    quiet = message.quiet;
    options.onAnchors?.([]);
    channel.port1.postMessage(message);
    postSelected();
  };
  const questions = (
    blocks: { id: string; title: string }[],
    threads: { id: string; selector: QuoteSelector }[],
    groups: QuestionRenderGroup[],
    reviews: ReviewRenderBlock[] = [],
    readings: ReadingRenderBlock[] = [],
  ) => {
    if (
      stopped ||
      blocks.length > 50 ||
      groups.length > 50 ||
      readings.length > 50 ||
      new Set(readings.map((reading) => reading.id)).size !== readings.length ||
      readings.some(
        (reading) =>
          !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(reading.id) ||
          typeof reading.title !== 'string' ||
          !reading.title ||
          [...reading.title].length > 200 ||
          typeof reading.closed !== 'boolean' ||
          [...blocks, ...groups, ...reviews].some((other) => other.id === reading.id),
      ) ||
      reviews.length > 50 ||
      new Set(reviews.map((review) => review.id)).size !== reviews.length ||
      reviews.some(
        (review) =>
          !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(review.id) ||
          typeof review.title !== 'string' ||
          !review.title ||
          [...review.title].length > 200 ||
          typeof review.closed !== 'boolean' ||
          blocks.some((block) => block.id === review.id) ||
          groups.some((group) => group.id === review.id),
      ) ||
      new Set(groups.map((group) => group.id)).size !== groups.length ||
      groups.some(
        (group) =>
          !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(group.id) ||
          (group.title !== null &&
            (typeof group.title !== 'string' || !group.title || [...group.title].length > 200)) ||
          (group.form !== undefined && group.form !== 'chip') ||
          !group.questions.length ||
          group.questions.length > 12 ||
          !group.questions.includes(group.active) ||
          new Set(group.questions).size !== group.questions.length ||
          (group.title === null &&
            (group.questions.length !== 1 || group.id !== group.questions[0])) ||
          group.questions.some((id) => !blocks.some((block) => block.id === id)),
      ) ||
      groups.flatMap((group) => group.questions).length !== blocks.length ||
      new Set(groups.flatMap((group) => group.questions)).size !== blocks.length ||
      threads.length > 1000 ||
      new Set(blocks.map((block) => block.id)).size !== blocks.length ||
      blocks.some(
        (block) =>
          !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(block.id) ||
          [...block.title].length > 200,
      ) ||
      threads.some((thread) => typeof thread.id !== 'string' || thread.id.length > 73)
    )
      return;
    for (const thread of threads) validateSelector(thread.selector);
    // Closing a section only changes its fade, so the anchors stay valid; a new title does not.
    const changed =
      JSON.stringify(questionBlocks) !== JSON.stringify(blocks) ||
      JSON.stringify(readingBlocks.map(({ id, title }) => ({ id, title }))) !==
        JSON.stringify(readings.map(({ id, title }) => ({ id, title }))) ||
      JSON.stringify(reviewBlocks.map(({ id, title }) => ({ id, title }))) !==
        JSON.stringify(reviews.map(({ id, title }) => ({ id, title }))) ||
      JSON.stringify(questionGroups.map(({ active: _active, ...group }) => group)) !==
        JSON.stringify(groups.map(({ active: _active, ...group }) => group));
    const moved = new Set(
      groups
        .filter(
          (group) =>
            questionGroups.find((previous) => previous.id === group.id)?.active !== group.active,
        )
        .map((group) => group.id),
    );
    if (moved.size) slotsAnswered = false;
    questionGroups = groups.map(({ id, title, questions, active, form }) => ({
      id,
      title,
      questions: [...questions],
      active,
      ...(form ? { form } : {}),
    }));
    questionBlocks = blocks.map(({ id, title }) => ({ id, title }));
    reviewBlocks = reviews.map(({ id, title, closed }) => ({ id, title, closed }));
    readingBlocks = readings.map(({ id, title, closed }) => ({ id, title, closed }));
    questionThreads = threads.map(({ id, selector }) => ({
      id,
      selector: structuredClone(selector),
    }));
    questionRequestId = crypto.randomUUID();
    const message = {
      type: 'colab.render.questions',
      renderId: snapshot.renderId,
      requestId: questionRequestId,
      blocks: questionBlocks,
      groups: questionGroups,
      threads: questionThreads,
      reviews: reviewBlocks,
      readings: readingBlocks,
    };
    if (changed) {
      options.onQuestions?.([], [], false);
      options.onReadings?.([], false);
    }
    if (new TextEncoder().encode(JSON.stringify(message)).length > 256 * 1024) return;
    channel.port1.postMessage(message);
    const waiting = waitingSlots;
    if (moved.size && slotHeights.length) {
      // A tab change needs geometry for that description. Retire its old answer geometry while
      // the existing slot owner requests fresh placement on the same ordered port.
      lastSlots = lastSlots.map((slot) => {
        if (!moved.has(slot.id)) return slot;
        // The strip keeps its admitted position/focus while answer bands detach.
        const { descriptionHeight: _descriptionHeight, ...placement } = slot;
        return placement;
      });
      slots(slotHeights);
    }
    if (waiting) slots(waiting);
  };
  const slots = (input: InlineSlot[]) => {
    waitingSlots = input.some(
      (v) =>
        v.chip !== undefined &&
        v.before === undefined &&
        !questionGroups.some((group) => group.id === v.id && group.form === 'chip'),
    )
      ? input
      : undefined;
    if (
      stopped ||
      input.length > INLINE_SLOT_LIMIT ||
      new Set(input.map((v) => v.id)).size !== input.length ||
      input.some(
        (v) =>
          !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(v.id) ||
          !Number.isFinite(v.height) ||
          (v.before !== undefined && !Number.isFinite(v.before)) ||
          (v.chip !== undefined &&
            (v.before !== undefined ||
              !questionGroups.some((group) => group.id === v.id && group.form === 'chip') ||
              !Number.isFinite(v.chip.width) ||
              !Number.isFinite(v.chip.height))),
      )
    )
      return;
    const heights = input.map(({ id, height, before, chip }) => ({
      id,
      height: Math.min(INLINE_SLOT_HEIGHT, Math.max(0, Math.ceil(height))),
      ...(before !== undefined
        ? { before: Math.min(INLINE_SLOT_HEIGHT, Math.max(0, Math.ceil(before))) }
        : {}),
      ...(chip
        ? {
            chip: {
              width: Math.min(1000, Math.max(1, Math.ceil(chip.width))),
              height: Math.min(200, Math.max(1, Math.ceil(chip.height))),
            },
          }
        : {}),
    }));
    // Trusted card updates change the page's content height independently of its
    // viewport. Restart the growth baseline only for changed parent dimensions;
    // repeated requests and frame reports still share the bounded growth budget.
    if (JSON.stringify(heights) !== JSON.stringify(slotHeights)) forgetGrowth();
    slotHeights = heights;
    slotRequestId = crypto.randomUUID();
    slotsAnswered = false;
    // Height changes retain admitted placement and focused controls until the
    // renderer confirms a slot vanished. A request alone is not detachment.
    const kept = (slot: AnchorPosition) =>
      !innerScroll && slotHeights.some(({ id }) => id === slot.id);
    slotClaims = slotClaims.filter(kept);
    lastSlots = lastSlots.filter(kept);
    options.onSlots?.(lastSlots);
    channel.port1.postMessage({
      type: 'colab.render.slots',
      renderId: snapshot.renderId,
      requestId: slotRequestId,
      slots: innerScroll ? [] : slotHeights,
    });
  };
  window.addEventListener('message', bound);
  window.addEventListener('resize', resize);
  // Any scroller that moves the frame (the window or a workspace) moves the visible band.
  window.addEventListener('scroll', queueViewport, { capture: true, passive: true });
  options.signal.addEventListener('abort', destroy, { once: true });
  // A page that may use Tailwind utilities gets the runtime's base, which compiles them (#6077); one
  // that asks for React, or runs design-system components, also gets React and the chunks they
  // need. Any other page binds as before, with no compiler to load or run.
  /** Whether the bound frame carries the runtime's compiler. */
  let compiled = false;
  frame.onload = async () => {
    if (stopped) return;
    if (++loads > 2) {
      stop('navigation');
      return;
    }
    // Source init runs in a later postMessage task, outside iframe load-in-progress,
    // so document.open does not mute the completion load. HTML's "the end" fires
    // Window load then completes the document through the iframe load event steps:
    // https://html.spec.whatwg.org/multipage/parsing.html#the-end
    // https://html.spec.whatwg.org/multipage/iframe-embed-object.html#iframe-load-event-steps
    // The bootstrap load receives source once; document.write completes the second load.
    if (loads !== 1) return;
    let readySnapshot: RenderSnapshot;
    try {
      readySnapshot = await snapshotPromise;
    } catch {
      if (!stopped) stop('failed');
      return;
    }
    if (stopped) return;
    snapshot = readySnapshot;
    let bundle: PageRuntime | undefined;
    const ds = await designSystem;
    if (stopped) return;
    admittedElements = await dataElements;
    if (stopped) return;
    frameDesign = ds;
    if (runtime)
      try {
        bundle = await runtime;
      } catch {
        // A page that needs the runtime cannot run without it. Any other page binds as it did before
        // Tailwind was the default: its classes stay unstyled (#6077).
        if (needsRuntime) {
          if (!stopped) stop('failed');
          return;
        }
      }
    if (stopped) return;
    compiled = bundle !== undefined && bundle.style !== '';
    // Parts still to paint: their arrival is not viewport-coupled growth until they settle.
    // A grace timer from an earlier render must not settle this one early.
    if (bundle && ds && ds.script !== '') {
      clearTimeout(settleTimer);
      settleTimer = undefined;
      settled = false;
    }
    frame.contentWindow?.postMessage(
      {
        type: 'colab.render.bind',
        ...snapshot,
        theme: frameTheme(),
        ...(taskCheckboxes ? { taskCheckboxes: true } : {}),
        ...(options.layout ? { layout: options.layout } : {}),
        ...(options.inlinePreview ? { inlinePreview: true } : {}),
        ...(options.sheet ? { sheet: true } : {}),
        ...(fitting ? { mockupFit: true } : {}),
        ...(bundle ? { runtime: bundle } : {}),
        ...(ds && (bundle || ds.script === '')
          ? { ds: { script: ds.script, style: ds.style } }
          : {}),
      },
      '*',
      [channel.port2],
    );
  };
  const useSlimMockup =
    options.inlinePreview === true &&
    !usesColabPageUi(source, Boolean(options.designSystem && named));
  frame.src = useSlimMockup ? mockupRendererUrl(base) : rendererUrl(base);
  // Preserve the current offset through replacement, without replaying an older
  // offset when a later height report arrives after the person has scrolled.
  const scroll =
    previousHeight === undefined ? undefined : { left: window.scrollX, top: window.scrollY };
  host.replaceChildren(frame);
  if (scroll) window.scrollTo({ ...scroll, behavior: 'instant' });
  try {
    snapshot = await snapshotPromise;
  } catch (error) {
    destroy();
    throw error;
  }
  if (options.signal.aborted) {
    destroy();
    options.signal.throwIfAborted();
  }
  frame.dataset.renderId = snapshot.renderId;
  frame.dataset.sourceDigest = snapshot.sourceDigest;
  const scrollAnchor = (id: string) => {
    const top = positions.get(id)?.top;
    if (stopped || top === undefined) return;
    if (innerScroll)
      channel.port1.postMessage({
        type: 'colab.render.scroll-thread',
        renderId: snapshot.renderId,
        requestId,
        id,
      });
    // Where the anchor's line sits `--colab-anchor-gap` below the sticky chrome, read live: the bar,
    // a phone's second row and its outline band, and the anchor itself, can still change as the
    // page lays out after a resize (a band that appears, a font that loads).
    const target = () => {
      const now = positions.get(id)?.top ?? top;
      return Math.max(
        0,
        frame.getBoundingClientRect().top +
          window.scrollY +
          (innerScroll ? 0 : now) -
          inset() -
          outlineInset() -
          anchorGap(),
      );
    };
    anchorReveal?.end();
    // The reveal holds its place while the chrome or the frame resizes, or the anchor moves. It ends
    // on the reader's own input (wheel, touch, key or pointer, on the page or in the frame, which
    // forwards it as `colab.render.input`), on another reveal, or on the first
    // frame with no resize once the fonts are ready. A scroll offset that moved is not the reader's:
    // a reveal that starts before the frame has grown is clamped by the short page, and the
    // browser's scroll anchoring then adds the growth, so the next resize places the line again.
    let moved = false;
    const align = () => {
      if (stopped || anchorReveal !== reveal) return;
      moved = true;
      const next = target();
      if (Math.abs(next - window.scrollY) >= 1) window.scrollTo({ top: next, behavior: 'instant' });
    };
    const observer = new ResizeObserver(align);
    const input = ['wheel', 'touchstart', 'keydown', 'pointerdown'] as const;
    const end = () => {
      observer.disconnect();
      for (const type of input) window.removeEventListener(type, end, true);
      if (anchorReveal === reveal) anchorReveal = undefined;
    };
    const reveal = { align, end };
    anchorReveal = reveal;
    align();
    for (const element of [frame, ...(options.revealChrome?.() ?? [])]) observer.observe(element);
    for (const type of input) window.addEventListener(type, end, { capture: true, passive: true });
    const quiet = () => {
      if (anchorReveal !== reveal) return;
      if (!moved) return end();
      moved = false;
      requestAnimationFrame(quiet);
    };
    void document.fonts.ready.then(() => {
      moved = false;
      requestAnimationFrame(quiet);
    });
  };
  const focusThread = (id: string) => {
    if (stopped || !ready || !requestId || !anchors.some((anchor) => anchor.id === id)) return;
    channel.port1.postMessage({
      type: 'colab.render.focus-thread',
      renderId: snapshot.renderId,
      requestId,
      id,
    });
  };
  const anchorRectangle = (id: string): SelectionRect | undefined => {
    const position = positions.get(id);
    if (stopped || !position) return;
    return { ...position.rect, ...(innerScroll ? { y: inset() + lead() } : {}) };
  };
  const selectionMode = (enabled: boolean) => {
    if (stopped || !ready) return;
    channel.port1.postMessage({
      type: 'colab.render.selection-mode',
      renderId: snapshot.renderId,
      enabled,
    });
  };
  const clearSelection = () => {
    if (stopped || !ready) return;
    channel.port1.postMessage({
      type: 'colab.render.clear-selection',
      renderId: snapshot.renderId,
    });
  };
  const templateRules = (show: boolean) => {
    if (stopped || !ready) return;
    channel.port1.postMessage({
      type: 'colab.render.template-rules',
      renderId: snapshot.renderId,
      show,
    });
  };
  const update = async (source: string): Promise<SourceUpdate> => {
    if (stopped) return 'superseded';
    if (!ready) return 'remount';
    // A frame bound without the Tailwind compiler cannot style a page's first utility class in
    // place (#6077); the frame key flips with it too, so the app mounts a fresh frame anyway.
    if (!compiled && wantsUtilities(source)) return 'remount';
    const turn = ++updates;
    pendingUpdate?.settle('superseded');
    let sourceDigest: string;
    try {
      sourceDigest = await digestSource(source);
    } catch {
      return 'remount';
    }
    if (stopped || turn !== updates) return 'superseded';
    // A page that writes design-system tags without a pin keeps its frame across edits: its
    // findings and runtime chunks follow the new source, so a change to them needs a fresh frame
    // (#5966). Such a page has no pin, so this never reads a release or a draft; a pinned page never gets here, because its frame key changes with every
    // source. A check that fails keeps the frame as drawn.
    if (sourceFrameKey(source).startsWith('design')) {
      const next = await loadDesignSystem(pageMarkup(source), options.designSystem).catch(
        () => frameDesign,
      );
      if (stopped || turn !== updates) return 'superseded';
      if (!sameFrameDesign(next, frameDesign)) return 'remount';
    }
    const requestId = crypto.randomUUID();
    return new Promise<SourceUpdate>((resolve) => {
      const timer = setTimeout(() => settle('remount'), SOURCE_UPDATE_MS);
      const settle = (result: SourceUpdate) => {
        clearTimeout(timer);
        if (pendingUpdate?.requestId === requestId) pendingUpdate = undefined;
        if (result === 'applied') {
          appliedSource = source;
          frame.dataset.sourceDigest = sourceDigest;
        }
        resolve(result);
      };
      pendingUpdate = { requestId, settle };
      updateHeightPending = true;
      try {
        channel.port1.postMessage({
          type: 'colab.render.source',
          requestId,
          sourceDigest,
          source,
        });
      } catch {
        settle('remount');
      }
    });
  };
  const refreshDesign = async (source: string): Promise<SourceUpdate> => {
    if (stopped) return 'superseded';
    if (!ready || !frameDesign) return 'remount';
    const turn = ++designUpdates;
    pendingDesign?.settle('superseded');
    const next = await loadDesignSystem(pageMarkup(source), options.designSystem).catch(
      () => undefined,
    );
    if (stopped || turn !== designUpdates) return 'superseded';
    // Only the style changes in place; anything the frame's scripts were built from remounts.
    if (!next || !sameFrameDesign(next, frameDesign, { style: false })) return 'remount';
    const requestId = crypto.randomUUID();
    return new Promise<SourceUpdate>((resolve) => {
      const timer = setTimeout(() => settle('remount'), SOURCE_UPDATE_MS);
      const settle = (result: SourceUpdate) => {
        clearTimeout(timer);
        if (pendingDesign?.requestId === requestId) pendingDesign = undefined;
        if (result === 'applied') frameDesign = next;
        resolve(result);
      };
      pendingDesign = { requestId, settle };
      try {
        channel.port1.postMessage({
          type: 'colab.render.design-style',
          requestId,
          style: next.style,
        });
      } catch {
        settle('remount');
      }
    });
  };
  const threadReferences = (entries: { id: string; number: number; excerpt: string }[]) => {
    if (stopped || !ready || entries.length > 1000) return;
    references = structuredClone(entries);
    referenceRequestId = crypto.randomUUID();
    channel.port1.postMessage({
      type: 'colab.render.thread-references',
      renderId: snapshot.renderId,
      requestId: referenceRequestId,
      entries: references,
    });
  };
  return {
    resize,
    holdPlace: () => {
      if (stopped || !ready || innerScroll || window.scrollY <= 0) {
        releaseWidth();
        heldPlace = undefined;
        return () => {};
      }
      heldPlace = { until: performance.now() + HOLD_PLACE_MS, scrollY: window.scrollY };
      // A second click before the answer: the frame still has the width it had at the first.
      const width = frame.clientWidth;
      return (by) => {
        releaseWidth();
        const next = frame.clientWidth;
        if (stopped || next === width) return;
        frame.style.width = `${width}px`;
        // Its box is moved from its old place; the frame has not left it.
        frame.style.translate = `${-by}px`;
        heldWidth = { next, timer: setTimeout(releaseWidth, HOLD_WIDTH_MS) };
        channel.port1.postMessage({
          type: 'colab.render.measure',
          renderId: snapshot.renderId,
          width: next,
        });
      };
    },
    setTheme: (theme?: Theme) => {
      chosenTheme = theme;
      sendTheme();
    },
    setFit: (fit: boolean) => {
      if (fit === fitting) return;
      fitting = fit;
      if (!fit) pendingFitWidth = undefined;
      sendFit();
    },
    setTaskCheckboxes: (enabled: boolean) => {
      if (taskCheckboxes === enabled) return;
      taskCheckboxes = enabled;
      sendTaskCheckboxes();
    },
    snapshot,
    update,
    refreshDesign,
    editLocks,
    highlight,
    slots,
    questions,
    threadReferences,
    scrollAnchor,
    scrollOutline: (version: number, index: number) => {
      if (
        stopped ||
        !ready ||
        version !== outline.snapshot ||
        !Number.isSafeInteger(index) ||
        index < 0 ||
        index >= outline.entries.length
      )
        return;
      channel.port1.postMessage({
        type: 'colab.render.outline-jump',
        renderId: snapshot.renderId,
        snapshot: version,
        index,
      });
    },
    focusThread,
    select,
    scrollReading: (id: string) => {
      if (stopped || !ready || !readingBlocks.some((reading) => reading.id === id)) return;
      channel.port1.postMessage({
        type: 'colab.render.scroll-reading',
        renderId: snapshot.renderId,
        requestId: questionRequestId,
        id,
      });
    },
    reveal: (id: string) =>
      new Promise<boolean | undefined>((resolve) => {
        if (stopped) return resolve(undefined);
        if (!validShellAnchor(id)) return resolve(false);
        const send = () => {
          if (stopped || !ready) return resolve(undefined);
          pendingReveal?.settle(undefined);
          const requestId = crypto.randomUUID();
          const timer = setTimeout(() => settle(undefined), REVEAL_MS);
          const settle = (found: boolean | undefined) => {
            clearTimeout(timer);
            if (pendingReveal?.requestId === requestId) pendingReveal = undefined;
            resolve(found);
          };
          pendingReveal = { requestId, settle };
          channel.port1.postMessage({
            type: 'colab.render.reveal',
            renderId: snapshot.renderId,
            requestId,
            id,
          });
        };
        if (ready) send();
        else readyWaiters.push(send);
      }),
    selectionMode,
    clearSelection,
    templateRules,
    images,
    anchorRectangle,
    release,
    destroy,
  };
}

/** The frame's nearest ancestor that scrolls its content, if the host has one. */
function scrollingAncestor(frame: HTMLElement): HTMLElement | null {
  for (let node = frame.parentElement; node && node !== document.body; node = node.parentElement) {
    const { overflowY } = getComputedStyle(node);
    if ((overflowY === 'auto' || overflowY === 'scroll') && node.scrollHeight > node.clientHeight)
      return node;
  }
  return null;
}
