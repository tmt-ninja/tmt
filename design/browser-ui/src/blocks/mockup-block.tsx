import { useCallback, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Dialog, DialogClose, DialogContent, DialogTitle, DsScope, UiTheme } from '../ui/index.js';
import { BrowserNotice } from '../notice.js';
import { browserUiClasses as c } from '../static.js';

/** `auto` draws the content at its natural size in the column; a width draws a stage of that width
 * (390 or 1440, or a stored custom width), scaled down to fit. */
export type MockupSize = 'auto' | number;
/** Light or Dark paints every stage in that theme, Both draws one of each; absent follows the
 * viewer. */
export type MockupTheme = 'light' | 'dark' | 'both';
/** One stage a block draws: its theme (absent follows the viewer) and whether it is the full-screen
 * view's. */
export interface MockupStageInfo {
  theme?: 'light' | 'dark';
  full: boolean;
  /** For content that lays itself out where the stage cannot measure it (a frame): the narrowest
   * width it fits in, so an Auto stage too narrow for it scales it down rather than clip it. */
  fitWidth(width: number): void;
}

export interface MockupBlockProps {
  system?: string;
  version?: string;
  /** How the block opens; the toolbar changes it for this viewer only. Default `auto`. */
  size?: MockupSize;
  /** How the block opens; the toolbar changes it for this viewer only. */
  theme?: MockupTheme;
  /** False when the content paints its own colours and reads no theme token: it looks the same in
   * any theme, so it draws once and Light, Dark and Both are off. Default true. */
  themed?: boolean;
  /** The content reports the width it fits in through `fitWidth` (a frame, whose page the stage
   * cannot see): the stage never measures it, nor looks for overlays the frame holds itself. */
  reportsFit?: boolean;
  /** The host's stable name for this block (its ID): the stages reserve the height they last drew
   * under it, kept in memory only, before their content measures. */
  heightKey?: string;
  /** A height to reserve when none was drawn yet in this session (a block's stored height). */
  heightHint?: number;
  /** No stage: true, or the reason shown instead (a page pin that does not match), as text or as
   * a heading that names what differs plus the message that says what the viewer can do. */
  unavailable?: boolean | string | MockupUnavailable;
  systems?: readonly { id: string; name: string; versions: readonly string[] }[];
  onSystemChange?(system: string): void;
  onVersionChange?(version: string): void;
  onSettingsChange?(settings: { size: MockupSize; theme?: MockupTheme }): void;
  /** The toolbar's words in the page's language; any one left out stays English. A string is a
   * comma list in the order Auto, Light, Dark, Both, Full screen, Close full screen, Mockup settings,
   * This mockup sets its own colours: all eight or none (`toolbarLabels`, `toolbar-labels`). */
  labels?: MockupLabels | string;
  /** What a stage draws: one node for every stage, or a function of the stage for a host whose
   * content mounts once per stage (a frame paints one theme, so Both and full screen need their
   * own). */
  children?: ReactNode | ((stage: MockupStageInfo) => ReactNode);
}

export interface MockupUnavailable {
  heading: string;
  message: string;
}

export interface MockupLabels {
  auto?: string;
  light?: string;
  dark?: string;
  both?: string;
  fullScreen?: string;
  closeFullScreen?: string;
  /** The toolbar's accessible name. */
  settings?: string;
  /** Why Light, Dark and Both are off for content that paints its own colours. */
  ownColours?: string;
}

/** The order of a comma list of toolbar words (`toolbarLabels`, `toolbar-labels`). */
const MOCKUP_LABEL_ORDER = [
  'auto',
  'light',
  'dark',
  'both',
  'fullScreen',
  'closeFullScreen',
  'settings',
  'ownColours',
] as const;

/** A comma list of the toolbar's words in `MOCKUP_LABEL_ORDER`, all eight or none: any other count,
 * or an empty word, keeps English. */
function mockupLabels(list: string): MockupLabels | undefined {
  const words = list.split(',').map((word) => word.trim());
  return words.length === MOCKUP_LABEL_ORDER.length && words.every(Boolean)
    ? Object.fromEntries(MOCKUP_LABEL_ORDER.map((key, index) => [key, words[index]]))
    : undefined;
}

const english: Required<MockupLabels> = {
  auto: 'Auto',
  light: 'Light',
  dark: 'Dark',
  both: 'Both',
  fullScreen: 'Full screen',
  closeFullScreen: 'Close full screen',
  settings: 'Mockup settings',
  ownColours: 'This mockup sets its own colours',
};

/** A stage scaled below this draws its 14px body text under 11px, too small to read with ease: Both
 * stacks its stages rather than scale them past it. */
const MOCKUP_READABLE_SCALE = 11 / 14;
/** The narrowest an Auto stage takes beside another. */
const AUTO_SIDE_WIDTH = 320;
/** The room between two stages. */
const GAP = 16;

/** The last height each block's stages drew, in this session's memory only (never storage): a
 * stage drawn again reserves it, so the page does not jump while its content loads. */
const drawnHeights = new Map<string, number>();
const DRAWN_HEIGHTS = 500;
function rememberHeight(key: string, height: number) {
  drawnHeights.delete(key);
  drawnHeights.set(key, height);
  if (drawnHeights.size > DRAWN_HEIGHTS) drawnHeights.delete(drawnHeights.keys().next().value!);
}

const boundedWidth = (width: number) =>
  Number.isFinite(width) ? Math.max(1, Math.min(4096, Math.round(width))) : 390;
const presets = [390, 1440];

type Stage = 'light' | 'dark' | undefined;

/** Whether two stages of a size sit side by side in `available` pixels: each keeps a readable scale
 * (an Auto stage at least its narrowest width, and its content's). */
function sideBySide(size: MockupSize, available: number, need: number) {
  const each = (available - GAP) / 2;
  return size === 'auto'
    ? each >= AUTO_SIDE_WIDTH && each >= need * MOCKUP_READABLE_SCALE
    : each / size >= MOCKUP_READABLE_SCALE;
}
/** A stage's width and scale in `column` pixels: Auto takes the column, or its content's width
 * scaled down when that is wider; a size takes its width, scaled down when wider. */
function stageFit(size: MockupSize, column: number, need: number) {
  const width = size === 'auto' ? Math.max(column, need) : size;
  return { width, scale: !column ? 1 : Math.min(1, column / width) };
}

/**
 * A design-system mockup in a card frame (#7244): an always-visible toolbar (the system, Auto | 390
 * | 1440, Light | Dark | Both, Full screen) over a well that holds the stage. Auto draws the content
 * at its natural size, centred, scaled down when it is wider than the column; a width draws a
 * stage of that width scaled to the column. Each
 * stage is as tall as its content, measured, so it neither clips nor leaves an empty band. The
 * toolbar changes only this viewer's view. The caller resolves the requested system and version.
 */
export function MockupBlock({
  system = 'tmt-gui',
  version = 'follow',
  size: initialSize = 'auto',
  theme: initialTheme,
  themed = true,
  reportsFit = false,
  heightKey,
  heightHint,
  unavailable = false,
  systems = [],
  onSystemChange,
  onVersionChange,
  onSettingsChange,
  labels,
  children,
}: MockupBlockProps) {
  const words = { ...english, ...(typeof labels === 'string' ? mockupLabels(labels) : labels) };
  const opening: MockupSize = initialSize === 'auto' ? 'auto' : boundedWidth(initialSize);
  const [size, setSize] = useState<MockupSize>(opening);
  const [theme, setTheme] = useState(initialTheme);
  // A new stored setting reopens the block on it.
  const [opened, setOpened] = useState({ size: opening, theme: initialTheme });
  if (opened.size !== opening || opened.theme !== initialTheme) {
    setOpened({ size: opening, theme: initialTheme });
    setSize(opening);
    setTheme(initialTheme);
  }
  const [full, setFull] = useState(false);
  // The narrowest width each stage's content fits in, as the stage measures it.
  const [needs, setNeeds] = useState<number[]>([]);
  const onNeed = useCallback(
    (index: number, need: number) =>
      setNeeds((now) => (now[index] === need ? now : Object.assign([...now], { [index]: need }))),
    [],
  );
  const close = useRef<HTMLButtonElement>(null);
  const well = useRef<HTMLDivElement>(null);
  const ownColoursId = useId();
  const [available, setAvailable] = useState(0);
  useLayoutEffect(() => {
    const node = well.current;
    if (!node) return;
    const update = () => setAvailable(contentWidth(node));
    update();
    const observer = new ResizeObserver(update);
    observer.observe(node);
    return () => observer.disconnect();
  }, [unavailable]);
  const change = (next: { size: MockupSize; theme?: MockupTheme }) => {
    setSize(next.size);
    setTheme(next.theme);
    onSettingsChange?.(next);
  };
  // A stored width other than the two presets reads as one more pressed segment.
  const custom = typeof opening === 'number' && !presets.includes(opening) ? opening : null;
  const sizes: MockupSize[] = ['auto', ...presets, ...(custom === null ? [] : [custom])];
  // Content that paints its own colours draws once, whatever the theme.
  const stages = stagesOf(themed ? theme : undefined);
  const need = Math.ceil(Math.max(0, ...needs.slice(0, stages.length)));
  const side = stages.length > 1 && sideBySide(size, available, need);
  const column = side ? (available - GAP) / 2 : available;
  const { width: stageWidth, scale } = stageFit(size, column, need);
  const render = (stage: MockupStageInfo) =>
    typeof children === 'function' ? children(stage) : children;
  return (
    <div className="tmt-block-mockup-host">
      <UiTheme>
        <section className="tmt-block-mockup" aria-label={`${system} mockup`}>
          <div className="tmt-block-mockup-toolbar" role="toolbar" aria-label={words.settings}>
            {systems.length ? (
              <>
                <select
                  aria-label="Design system"
                  value={system}
                  disabled={!onSystemChange}
                  onChange={(event) => onSystemChange?.(event.target.value)}
                >
                  {systems.map((item) => (
                    <option key={item.id} value={item.id}>
                      {item.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="Design system version"
                  value={version}
                  disabled={!onVersionChange}
                  onChange={(event) => onVersionChange?.(event.target.value)}
                >
                  <option value="follow">Follow draft</option>
                  {systems
                    .find((item) => item.id === system)
                    ?.versions.map((item) => (
                      <option key={item} value={item}>
                        {item}
                      </option>
                    ))}
                </select>
              </>
            ) : (
              // The system reads on screen; the full pin, hash included, is its title and name.
              <span
                className="tmt-block-mockup-pin"
                title={`${system}@${version}`}
                aria-label={`${system}@${version}`}
              >
                {system}
              </span>
            )}
            <div className="tmt-block-segments" role="group" aria-label="Size">
              {sizes.map((item) => (
                <button
                  key={item}
                  type="button"
                  aria-pressed={size === item}
                  onClick={() => change({ size: item, theme })}
                >
                  {item === 'auto' ? words.auto : item}
                </button>
              ))}
            </div>
            {/* A pressed theme pressed again follows the viewer once more. Content that paints its
                own colours has the themes off, yet still reachable, so the keyboard and a screen
                reader meet the reason as each button's description. */}
            <div
              className="tmt-block-segments"
              role="group"
              aria-label="Theme"
              title={themed ? undefined : words.ownColours}
            >
              {(['light', 'dark', 'both'] as const).map((mode) => (
                <button
                  key={mode}
                  type="button"
                  aria-disabled={themed ? undefined : true}
                  aria-describedby={themed ? undefined : ownColoursId}
                  aria-pressed={themed && theme === mode}
                  onClick={() => {
                    if (themed) change({ size, theme: theme === mode ? undefined : mode });
                  }}
                >
                  {words[mode]}
                </button>
              ))}
              {!themed && (
                <span id={ownColoursId} hidden>
                  {words.ownColours}
                </span>
              )}
            </div>
            {!unavailable && (
              <span className="tmt-block-mockup-end">
                {/* Only the number shows, so a page in any language mixes in no English; the words
                    stay in the title and accessible name. */}
                {scale < 1 && (
                  <span
                    className="tmt-block-mockup-scale"
                    title={`Scaled ${Math.round(scale * 100)}%`}
                    aria-label={`Scaled ${Math.round(scale * 100)}%`}
                  >
                    {Math.round(scale * 100)}%
                  </span>
                )}
                <button
                  type="button"
                  className="tmt-block-mockup-open"
                  onClick={() => setFull(true)}
                >
                  {words.fullScreen}
                  <span aria-hidden="true"> ↗</span>
                </button>
              </span>
            )}
          </div>
          {unavailable ? (
            // The notice takes the stage's place, in the shared tinted notice (#5981).
            <div className="tmt-block-mockup-notice">
              <BrowserNotice
                tone="waiting"
                variant="tinted"
                announcement="status"
                mark="◆"
                stateLabel="Stage not drawn"
                title={typeof unavailable === 'object' ? unavailable.heading : undefined}
                headingLevel="h3"
                body={
                  typeof unavailable === 'object'
                    ? unavailable.message
                    : typeof unavailable === 'string'
                      ? unavailable
                      : 'This design system version is not available.'
                }
              />
            </div>
          ) : (
            <div
              ref={well}
              className="tmt-block-mockup-well"
              data-size={size === 'auto' ? 'auto' : 'width'}
              data-arrangement={stages.length > 1 ? (side ? 'side' : 'stack') : undefined}
            >
              {available > 0 &&
                // Keyed by place, not theme: a stage's content (a frame) takes a new theme in place
                // rather than being drawn again.
                stages.map((stage, index) => (
                  <MockupStage
                    key={index}
                    width={stageWidth}
                    scale={scale}
                    fit={size === 'auto'}
                    measure={!reportsFit}
                    heightKey={heightKey && `${heightKey}|${index}|${size}|${stage ?? ''}`}
                    heightHint={heightHint}
                    theme={stage}
                    caption={stages.length > 1 && stage ? words[stage] : undefined}
                    onNeed={(next) => onNeed(index, next)}
                  >
                    {(fitWidth) => render({ theme: stage, full: false, fitWidth })}
                  </MockupStage>
                ))}
            </div>
          )}
          {!unavailable && full && (
            <Dialog open={full} onOpenChange={setFull}>
              <DialogContent
                className="tmt-block-mockup-full"
                showCloseButton={false}
                // Its title is for assistive technology only: focus starts on the one visible
                // control.
                initialFocus={() => close.current}
              >
                <div className="tmt-block-mockup-full-bar">
                  <DialogClose asChild>
                    <button ref={close} type="button" className="tmt-block-mockup-full-close">
                      {words.closeFullScreen}
                    </button>
                  </DialogClose>
                  <DialogTitle className={c.visuallyHidden}>
                    {`${system} mockup at full size`}
                  </DialogTitle>
                </div>
                <MockupFullView size={size} need={need} stages={stages} words={words}>
                  {(stage, fitWidth) => render({ theme: stage, full: true, fitWidth })}
                </MockupFullView>
              </DialogContent>
            </Dialog>
          )}
        </section>
      </UiTheme>
    </div>
  );
}

/** The stages a theme draws: one following the viewer, one in its theme, or Light then Dark. */
function stagesOf(theme?: MockupTheme): Stage[] {
  return theme === 'both' ? ['light', 'dark'] : [theme];
}

/** An element's content-box width. */
function contentWidth(node: HTMLElement) {
  const style = getComputedStyle(node);
  return Math.max(
    0,
    node.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight),
  );
}

/**
 * The full-screen view: every stage at its own width, unscaled (Auto at the view's), side by side
 * when they fit and stacked otherwise, scrolling where the window is smaller.
 */
function MockupFullView({
  size,
  need,
  stages,
  words,
  children,
}: {
  size: MockupSize;
  need: number;
  stages: Stage[];
  words: Required<MockupLabels>;
  children: (stage: Stage, fitWidth: (width: number) => void) => ReactNode;
}) {
  const view = useRef<HTMLDivElement>(null);
  const [available, setAvailable] = useState(0);
  useLayoutEffect(() => {
    const node = view.current;
    if (!node) return;
    const update = () => setAvailable(contentWidth(node));
    update();
    const observer = new ResizeObserver(update);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  const side =
    stages.length > 1 &&
    (size === 'auto' ? sideBySide(size, available, need) : 2 * size + GAP <= available);
  // Unscaled: Auto takes the view's width, or its content's where that is wider, and scrolls.
  const width = size === 'auto' ? Math.max(side ? (available - GAP) / 2 : available, need) : size;
  return (
    <div
      ref={view}
      className="tmt-block-mockup-full-viewport"
      data-size={size === 'auto' ? 'auto' : 'width'}
      data-arrangement={stages.length > 1 ? (side ? 'side' : 'stack') : undefined}
    >
      {available > 0 &&
        stages.map((stage, index) => (
          <MockupStage
            key={index}
            width={width}
            scale={1}
            fit={size === 'auto'}
            theme={stage}
            caption={stages.length > 1 && stage ? words[stage] : undefined}
          >
            {(fitWidth) => children(stage, fitWidth)}
          </MockupStage>
        ))}
    </div>
  );
}

/**
 * One stage: a size container `width` wide and as tall as its content (a size container is given
 * its height, or it draws nothing), drawn at `scale` in a box of the scaled size. Auto (`fit`) lays
 * the content out at its natural width, centred.
 */
function MockupStage({
  width,
  scale,
  fit,
  measure = true,
  heightKey,
  heightHint,
  theme,
  caption,
  onNeed,
  children,
}: {
  width: number;
  scale: number;
  fit: boolean;
  /** Measure the content's fit width and overlays here; false when the content (a frame) reports
   * its width and holds its own overlays. */
  measure?: boolean;
  /** Where this stage keeps the height it drew, to reserve it when drawn again. */
  heightKey?: string;
  heightHint?: number;
  theme?: 'light' | 'dark';
  caption?: string;
  /** Auto: the narrowest width the content fits in, measured here or reported by the content. */
  onNeed?(need: number): void;
  children: (fitWidth: (width: number) => void) => ReactNode;
}) {
  const content = useRef<HTMLDivElement>(null);
  // Reserved before the content measures: what this stage drew last, else the host's hint.
  const [height, setHeight] = useState(
    () => (heightKey && drawnHeights.get(heightKey)) || heightHint || 0,
  );
  const [reported, setReported] = useState(0);
  const fitWidth = useCallback((next: number) => setReported(Math.max(0, next)), []);
  const needRef = useRef(onNeed);
  needRef.current = onNeed;
  useLayoutEffect(() => {
    const node = content.current;
    if (!node) return;
    const update = () => {
      if (fit) {
        if (measure) fillCollapsingRoots(node);
        needRef.current?.(measure ? Math.max(reported, minContentWidth(node)) : reported);
      }
      const stage = node.parentElement;
      const drawn = Math.min(
        8192,
        Math.max(node.offsetHeight, measure && stage ? overlayHeight(stage) : 0),
      );
      // Content that says it is loading (a frame drawing new markup) keeps the height the stage
      // has, so the page does not shrink and jump back. So does a frame that has drawn but not yet
      // reported its height: it measures at most its 1px edge until it does, and the stage
      // dropped its reserved height for that moment (a shift on the first draw).
      const busy = node.querySelector('[aria-busy="true"]') !== null;
      const sized = drawn > 1;
      setHeight((now) => ((busy || !sized) && drawn < now ? now : drawn));
      if (!busy && sized && heightKey) rememberHeight(heightKey, drawn);
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(node);
    // A frame holds its own overlays and reports its own size: nothing deep in the stage to watch.
    if (!measure) return () => observer.disconnect();
    // Any change deep in the stage can change its content's width or height, or open an overlay in
    // the stage's portal beside the content.
    const mutations = new MutationObserver(update);
    mutations.observe(node.parentElement ?? node, {
      childList: true,
      subtree: true,
      characterData: true,
      attributeFilter: ['style', 'class', 'hidden', 'width', 'height', 'aria-busy'],
    });
    return () => {
      observer.disconnect();
      mutations.disconnect();
    };
  }, [fit, measure, width, reported, heightKey]);
  return (
    <figure className="tmt-block-mockup-figure">
      {caption && <figcaption className="tmt-block-mockup-caption">{caption}</figcaption>}
      <div
        className="tmt-block-mockup-viewport"
        style={{ width: width * scale, height: height * scale }}
      >
        <DsScope
          className="tmt-block-mockup-stage"
          style={{ width, height, transform: scale < 1 ? `scale(${scale})` : undefined }}
        >
          <div ref={content} data-theme={theme} data-fit={fit ? '' : undefined}>
            {children(fitWidth)}
          </div>
        </DsScope>
      </div>
    </figure>
  );
}

/** Content that shows something: text, media or a control. A scrim or an empty region only covers. */
const SHOWS = 'img,svg,canvas,video,iframe,input,button,select,textarea';

/**
 * The height a stage needs for the overlays it shows, or 0 when none shows (#7244). A fixed overlay
 * (a dialog, a sheet), or an absolute one placed against the stage, adds nothing to the content's
 * height, so an open dialog would be capped by a stage as short as the content behind it. While one
 * shows, the stage keeps its height and grows by whatever an overlay has cut off: above or below the
 * stage, or inside the overlay where the stage caps its height. A nested stage holds its own
 * overlays. A mockup's page frame applies the same rule to its page.
 */
function overlayHeight(stage: HTMLElement) {
  const box = stage.getBoundingClientRect();
  const scale = stage.offsetHeight ? box.height / stage.offsetHeight : 1;
  const walker = document.createTreeWalker(stage, NodeFilter.SHOW_ELEMENT, {
    acceptNode: (node) =>
      (node as Element).matches('[data-tmt-ds-scope], script, style, template')
        ? NodeFilter.FILTER_REJECT
        : NodeFilter.FILTER_ACCEPT,
  });
  let open = false;
  let clip = 0;
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const overlay = node as HTMLElement;
    const style = getComputedStyle(overlay);
    const placed =
      style.position === 'fixed' ||
      (style.position === 'absolute' && overlay.offsetParent === stage);
    if (!placed || style.display === 'none' || style.visibility === 'hidden') continue;
    if (!overlay.textContent?.trim() && !overlay.matches(SHOWS) && !overlay.querySelector(SHOWS))
      continue;
    const rect = overlay.getBoundingClientRect();
    let capped = 0;
    // A cap can reach 0 in a stage shorter than the overlay's margins: its content still counts.
    for (const inner of [overlay, ...overlay.querySelectorAll<HTMLElement>('*')])
      if (inner.scrollHeight > inner.clientHeight + 1)
        capped = Math.max(capped, inner.scrollHeight - inner.clientHeight);
    open = true;
    const outside = Math.max(0, box.top - rect.top) + Math.max(0, rect.bottom - box.bottom);
    clip = Math.max(clip, outside / (scale || 1) + capped);
  }
  return open ? stage.offsetHeight + clip : 0;
}

/** The narrowest width an Auto stage's content fits in without clipping: its min-content width,
 * read with the content laid out at that width for a moment (the page frame does the same). */
function minContentWidth(container: HTMLElement) {
  container.setAttribute('data-measure', '');
  const width = container.offsetWidth;
  container.removeAttribute('data-measure');
  return width;
}

/**
 * In an Auto stage, mark each root that would collapse at its natural width to take the whole
 * width instead: a flex, grid or table root (its children may have no width of their own), or one
 * that measures nothing wide while it holds something. A root drawn as `display: contents` passes
 * the check to its children. The page frame applies the same rule to a mockup's markup.
 */
function fillCollapsingRoots(container: Element) {
  for (const root of container.children) {
    const style = getComputedStyle(root);
    if (style.display === 'contents') {
      fillCollapsingRoots(root);
      continue;
    }
    const collapsing =
      /^(flex|grid|table)$/.test(style.display) ||
      (root.getBoundingClientRect().width < 1 && root.childNodes.length > 0);
    if (collapsing && !root.hasAttribute('data-tmt-fill')) root.setAttribute('data-tmt-fill', '');
  }
}
