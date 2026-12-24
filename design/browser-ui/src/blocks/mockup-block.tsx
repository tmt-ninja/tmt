import { watchMeasure } from '../measure.js';
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { Button, DsScope, UiTheme } from '../ui/index.js';
import { BrowserNotice } from '../notice.js';
import { BusyMark } from '../spinner.js';
import { browserUiClasses as c } from '../static.js';

/** `auto` draws the content at its natural size in the column; a width draws a stage of that width
 * (390 or 1440, or a stored custom width), scaled down to fit. */
export type MockupSize = 'auto' | number;
/** Light or Dark paints every stage in that theme, Both draws one of each; absent follows the
 * viewer. */
export type MockupTheme = 'light' | 'dark' | 'both';
/** How a block of several screens lays them out, as an image block lays out its images (#7449):
 * a sideways strip, tiles, or one at a time. */
export type MockupLayout = 'carousel' | 'grid' | 'single';
/** One screen of a block that holds several: its name and how it opens. */
export interface MockupScreen {
  /** The screen's name, its caption and its place in the screen controls. */
  label?: string;
  size?: MockupSize;
  theme?: MockupTheme;
  /** False when the screen paints its own colours (see `themed`). Default: the block's. */
  themed?: boolean;
  /** A height to reserve when none was drawn yet in this browser. */
  heightHint?: number;
}
/** One stage a block draws: its theme (absent follows the viewer), its screen, and whether the block
 * is in its full-screen view (the same stage, drawn larger). */
export interface MockupStageInfo {
  theme?: 'light' | 'dark';
  full: boolean;
  /** The screen the stage draws: 0 for a block of one. */
  screen: number;
  /** The stage lays its content out at its natural width (Auto). */
  auto: boolean;
  /** For content that lays itself out where the stage cannot measure it (a frame): the narrowest
   * width it fits in, so an Auto stage too narrow for it scales it down rather than clip it. */
  fitWidth(width: number): void;
  /** Leaves the full-screen view, for content that hears Escape itself (a frame). */
  closeFull(): void;
}

export interface MockupBlockProps {
  system?: string;
  version?: string;
  /** How the block opens; the toolbar changes it for this viewer only. Default `auto`. */
  size?: MockupSize;
  /** How the block opens; the toolbar changes it for this viewer only. */
  theme?: MockupTheme;
  /** Several screens, each with its own size and theme (#7449); absent is one screen of `size` and
   * `theme`. The toolbar's size and theme change the shown screen, for this viewer only. */
  screens?: readonly MockupScreen[];
  /** How several screens sit: a sideways strip (default), tiles, or one at a time. */
  layout?: MockupLayout;
  /** False when the content paints its own colours and reads no theme token: it looks the same in
   * any theme, so it draws once and Light, Dark and Both are off. Default true. */
  themed?: boolean;
  /** The content reports the width it fits in through `fitWidth` (a frame, whose page the stage
   * cannot see): the stage never measures it, nor looks for overlays the frame holds itself. */
  reportsFit?: boolean;
  /** The host's stable name for this block (its ID): the stages reserve the height they last drew
   * under it, kept in this browser (as a hash, numbers only), before their content measures. */
  heightKey?: string;
  /** A height to reserve when none was drawn yet in this browser (a block's stored height). */
  heightHint?: number;
  /** No stage: true, or the reason shown instead (a page pin that does not match), as text or as
   * a heading that names what differs plus the message that says what the viewer can do. */
  unavailable?: boolean | string | MockupUnavailable;
  systems?: readonly { id: string; name: string; versions: readonly string[] }[];
  onSystemChange?(system: string): void;
  onVersionChange?(version: string): void;
  onSettingsChange?(settings: { size: MockupSize; theme?: MockupTheme }, screen: number): void;
  /** The toolbar's words in the page's language; any one left out stays English. A string is a
   * comma list in the order Auto, Light, Dark, Both, Full screen, Close full screen, Mockup settings,
   * This mockup sets its own colours: all eight or none (`toolbarLabels`, `toolbar-labels`). */
  labels?: MockupLabels | string;
  /** What a stage draws: one node for every stage, or a function of the stage for a host whose
   * content mounts once per stage (a frame paints one theme, so Both needs two). A stage keeps its
   * content through full screen, size and theme: only the box around it changes. */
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
/** The narrowest a grid tile takes beside another: an overview, its detail in full screen. */
const GRID_TILE = 280;
/** The room between two stages. */
const GAP = 16;
/** The most screens a block draws. */
const SCREENS = 8;
/** A carousel's screen takes this share of the strip, so the next one shows at its edge. */
const SLIDE = 0.85;

/**
 * The last height each stage drew (#7414, #7449): in memory for this tab, and in this browser's
 * storage so a page opened again reserves the box before its frame draws and nothing below moves.
 * Only numbers are kept, under a one-way hash of the host's key, the 500 most recent; a stored value
 * outside sane bounds, or an entry of another shape, is ignored.
 */
const HEIGHTS_ITEM = 'tmt-ui-mockup-heights';
const DRAWN_HEIGHTS = 500;
const saneHeight = (height: unknown): height is number =>
  typeof height === 'number' && Number.isInteger(height) && height >= 16 && height <= 8192;
let drawnHeights: Map<string, number> | undefined;
function heights() {
  if (drawnHeights) return drawnHeights;
  drawnHeights = new Map();
  try {
    const stored: unknown = JSON.parse(globalThis.localStorage?.getItem(HEIGHTS_ITEM) ?? '[]');
    if (Array.isArray(stored))
      for (const entry of stored.slice(-DRAWN_HEIGHTS))
        if (
          Array.isArray(entry) &&
          entry.length === 2 &&
          typeof entry[0] === 'string' &&
          /^[0-9a-z]{1,12}$/.test(entry[0]) &&
          saneHeight(entry[1])
        )
          drawnHeights.set(entry[0], entry[1]);
  } catch {
    // Storage off or unreadable: this tab's memory alone.
  }
  return drawnHeights;
}
let saving: ReturnType<typeof setTimeout> | undefined;
function saveHeights() {
  if (saving !== undefined) return;
  saving = setTimeout(() => {
    saving = undefined;
    try {
      globalThis.localStorage?.setItem(HEIGHTS_ITEM, JSON.stringify([...heights()]));
    } catch {
      // Storage full or off: the heights stay in memory.
    }
  }, 500);
}
/** A short one-way name for a key (cyrb53): the host's IDs never reach storage. */
function hashed(key: string) {
  let h1 = 0xdeadbeef;
  let h2 = 0x41c6ce57;
  for (let index = 0; index < key.length; index++) {
    const code = key.charCodeAt(index);
    h1 = Math.imul(h1 ^ code, 2654435761);
    h2 = Math.imul(h2 ^ code, 1597334677);
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36);
}
function rememberedHeight(key: string) {
  return heights().get(hashed(key));
}
function rememberHeight(key: string, height: number) {
  if (!saneHeight(height)) return;
  const name = hashed(key);
  const map = heights();
  if (map.get(name) === height) return;
  map.delete(name);
  map.set(name, height);
  if (map.size > DRAWN_HEIGHTS) map.delete(map.keys().next().value!);
  saveHeights();
}
/** The box a stage reserves before anything was drawn or hinted: a short band, scaled with the
 * stage. A whole screen declares its stage's height (the page check asks for it), so what reaches
 * this guess is mostly a part of a UI; a phone's height here held a 640px box over a 100px mockup. */
const FIRST_HEIGHT = 240;

const boundedWidth = (width: number) =>
  Number.isFinite(width) ? Math.max(1, Math.min(4096, Math.round(width))) : 390;
const presets = [390, 1440];

type Stage = 'light' | 'dark' | undefined;
interface View {
  size: MockupSize;
  theme?: MockupTheme;
}

/** Whether two stages of a size sit side by side in `available` pixels: each keeps a readable scale
 * (an Auto stage at least its narrowest width, and its content's). */
function sideBySide(size: MockupSize, available: number, need: number) {
  const each = (available - GAP) / 2;
  return size === 'auto'
    ? each >= AUTO_SIDE_WIDTH && each >= need * MOCKUP_READABLE_SCALE
    : each / size >= MOCKUP_READABLE_SCALE;
}
/** A stage's width and scale in `column` pixels: Auto takes the column, or its content's width
 * scaled down when that is wider; a size takes its width, scaled down when wider. In full screen
 * nothing scales: Auto takes the column or its content's width, a size its own, and the view
 * scrolls where they are larger. */
function stageFit(size: MockupSize, column: number, need: number, full: boolean) {
  const width = size === 'auto' ? Math.max(column, need) : size;
  return { width, scale: full || !column ? 1 : Math.min(1, column / width) };
}

/**
 * A design-system mockup in a card frame (#7244): an always-visible toolbar (the system, Auto | 390
 * | 1440, Light | Dark | Both, Full screen) over a well that holds the stage. Auto draws the content
 * at its natural size, centred, scaled down when it is wider than the column; a width draws a
 * stage of that width scaled to the column. Each stage is as tall as its content, measured, so it
 * neither clips nor leaves an empty band, and reserves the height it drew last before it measures.
 * The toolbar changes only this viewer's view. The caller resolves the requested system and version.
 *
 * Full screen lifts this same block into the top layer (a manual popover, #7449): nothing is moved
 * or drawn again, so a frame inside keeps its page and only gets a larger box. Several screens sit
 * in a strip, in tiles or one at a time; a screen's content is drawn when it is first shown.
 */
export function MockupBlock({
  system = 'tmt-gui',
  version = 'follow',
  size: initialSize = 'auto',
  theme: initialTheme,
  screens,
  layout = 'carousel',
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
  const list: readonly MockupScreen[] = screens?.length
    ? screens.slice(0, SCREENS)
    : [{ size: initialSize, theme: initialTheme, heightHint }];
  const several = list.length > 1;
  const opening: View[] = list.map((screen) => ({
    size: screen.size === undefined || screen.size === 'auto' ? 'auto' : boundedWidth(screen.size),
    theme: screen.theme,
  }));
  // A new stored setting reopens the block on it.
  const signature = JSON.stringify(opening);
  const [views, setViews] = useState(opening);
  const [opened, setOpened] = useState(signature);
  if (opened !== signature) {
    setOpened(signature);
    setViews(opening);
  }
  // The screen shown, and every screen shown so far (its content stays drawn).
  const [shown, setShown] = useState(0);
  const [visited, setVisited] = useState<ReadonlySet<number>>(() => new Set([0]));
  const at = Math.min(shown, list.length - 1);
  const show = (screen: number) => {
    setShown(screen);
    setVisited((now) => (now.has(screen) ? now : new Set(now).add(screen)));
  };
  const [full, setFull] = useState(false);
  // The block's height while it is lifted out of the page, so nothing behind it moves.
  const [held, setHeld] = useState<number>();
  // The narrowest width each stage's content fits in, as the stage measures it, by screen and stage.
  const [needs, setNeeds] = useState<Record<string, number>>({});
  const onNeed = useCallback(
    (key: string, need: number) =>
      setNeeds((now) => (now[key] === need ? now : { ...now, [key]: need })),
    [],
  );
  const host = useRef<HTMLDivElement>(null);
  const sheet = useRef<HTMLElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  const well = useRef<HTMLDivElement>(null);
  const ownColoursId = useId();
  const [available, setAvailable] = useState(0);
  useLayoutEffect(() => {
    const node = well.current;
    if (!node) return;
    return watchMeasure(node, () => {
      const width = contentWidth(node);
      return () => setAvailable(width);
    }).dispose;
  }, [unavailable]);
  const openFull = (screen = at) => {
    show(screen);
    setHeld(host.current?.offsetHeight);
    setFull(true);
  };
  const closeFull = useCallback(() => setFull(false), []);
  // Into the top layer and back, in place; the rest of the page takes no input meanwhile.
  const wasFull = useRef(false);
  useLayoutEffect(() => {
    const node = sheet.current;
    if (!node) return;
    if (!full) {
      if (wasFull.current) toggle.current?.focus();
      wasFull.current = false;
      return;
    }
    wasFull.current = true;
    const popover = typeof node.showPopover === 'function';
    if (popover && !node.matches(':popover-open')) node.showPopover();
    const restore = inertOutside(node);
    toggle.current?.focus();
    return () => {
      restore();
      if (popover && node.matches(':popover-open')) node.hidePopover();
    };
  }, [full]);
  // The screen the controls are sliding the strip to, until it is most in view.
  const steering = useRef<number>(undefined);
  // A carousel shows the screen most in view; a screen is drawn once it comes into view.
  useEffect(() => {
    const node = well.current;
    if (!node || !several || layout !== 'carousel' || full) return;
    if (typeof IntersectionObserver !== 'function') return;
    const ratios = new Map<number, number>();
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries)
          ratios.set(Number((entry.target as HTMLElement).dataset.screen), entry.intersectionRatio);
        let best = -1;
        let ratio = 0;
        for (const [screen, value] of ratios) if (value > ratio) [best, ratio] = [screen, value];
        // While the controls slide the strip to a screen, the screens it passes are not shown.
        if (steering.current !== undefined) {
          if (best === steering.current && ratio >= 0.5) steering.current = undefined;
          return;
        }
        if (best >= 0 && ratio >= 0.5) show(best);
      },
      { root: node, threshold: [0, 0.5, 1] },
    );
    for (const slide of node.querySelectorAll<HTMLElement>(':scope > [data-screen]'))
      observer.observe(slide);
    return () => observer.disconnect();
  }, [several, layout, full, available, list.length]);
  // Moving by the controls brings the screen into the strip's view, sideways only.
  const move = (delta: number) => {
    const next = Math.max(0, Math.min(list.length - 1, at + delta));
    show(next);
    if (layout !== 'carousel' || full || next === at) return;
    steering.current = next;
    slideTo(well.current, next, true);
  };
  // A strip is as tall as the screen it shows, not its tallest one: a phone screen beside a
  // desktop one leaves no empty band under the desktop.
  const [stripHeight, setStripHeight] = useState<number>();
  useLayoutEffect(() => {
    const node = well.current;
    const slide = node?.querySelector<HTMLElement>(`:scope > [data-screen="${at}"]`);
    if (!node || !slide || !several || layout !== 'carousel' || full) {
      setStripHeight(undefined);
      return;
    }
    const style = getComputedStyle(node);
    const inset =
      style.boxSizing === 'border-box'
        ? parseFloat(style.paddingTop) + parseFloat(style.paddingBottom)
        : 0;
    const update = () => setStripHeight(slide.getBoundingClientRect().height + inset);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(slide);
    return () => observer.disconnect();
  }, [at, several, layout, full, available]);
  // Back from full screen, the strip shows the screen that was shown there.
  const shownRef = useRef(at);
  shownRef.current = at;
  useLayoutEffect(() => {
    if (!full && layout === 'carousel' && several) slideTo(well.current, shownRef.current, false);
  }, [full, layout, several]);
  const view = views[at] ?? opening[0]!;
  const change = (next: View) => {
    setViews((now) => Object.assign([...now], { [at]: next }));
    onSettingsChange?.(next, at);
  };
  const screenThemed = (screen: number) => list[screen]?.themed ?? themed;
  // A stored width other than the two presets reads as one more pressed segment.
  const openingSize = opening[at]?.size ?? 'auto';
  const custom =
    typeof openingSize === 'number' && !presets.includes(openingSize) ? openingSize : null;
  const sizes: MockupSize[] = ['auto', ...presets, ...(custom === null ? [] : [custom])];
  // Tiles side by side when each keeps a tile's width; one column otherwise.
  const tiled = several && layout === 'grid' && !full;
  const columns = tiled && available >= 2 * GRID_TILE + GAP ? 2 : 1;
  const column = tiled
    ? (available - GAP * (columns - 1)) / columns
    : several && layout === 'carousel' && !full
      ? Math.floor(available * SLIDE)
      : available;
  // The toolbar's size and theme change the shown screen; tiles keep their own.
  const settings = !tiled;
  const arrangement = several ? (full ? 'single' : layout) : undefined;
  const render = (stage: MockupStageInfo) =>
    typeof children === 'function' ? children(stage) : children;
  /** How a screen's stages sit in the column: their theme, side by side or stacked, width and scale. */
  const fitOf = (screen: number) => {
    const own = views[screen] ?? opening[screen]!;
    const stages = stagesOf(screenThemed(screen) ? own.theme : undefined);
    const need = Math.ceil(
      Math.max(0, ...stages.map((_, index) => needs[`${screen}:${index}`] ?? 0)),
    );
    const side =
      stages.length > 1 &&
      (full && own.size !== 'auto'
        ? 2 * own.size + GAP <= column
        : sideBySide(own.size, column, need));
    const { width, scale } = stageFit(own.size, side ? (column - GAP) / 2 : column, need, full);
    return { own, stages, side, width, scale };
  };
  const shownFit = fitOf(at);
  // What the toolbar's scale says: the shown screen's, or nothing for tiles.
  const shownScale = settings ? shownFit.scale : 1;
  const arrangementOf = (fit: ReturnType<typeof fitOf>) =>
    fit.stages.length > 1 ? (fit.side ? 'side' : 'stack') : undefined;
  const screenStages = (screen: number) => {
    const { own, stages, width, scale, ...fit } = fitOf(screen);
    // Tiles draw as they come near; a strip or one at a time draws a screen once it is shown. A
    // screen not drawn yet still holds its box.
    const live = tiled || visited.has(screen) || screen === at;
    return (
      <div
        key={screen}
        className="tmt-block-mockup-screen"
        data-screen={screen}
        data-arrangement={
          several ? arrangementOf({ own, stages, width, scale, ...fit }) : undefined
        }
        hidden={several && (full || layout === 'single') && screen !== at}
        style={several && layout === 'carousel' && !full ? { width: column } : undefined}
      >
        {tiled && (
          <div className="tmt-block-mockup-tile-bar">
            <span className="tmt-block-mockup-caption">{list[screen]?.label}</span>
            <button
              type="button"
              className="tmt-block-mockup-open"
              aria-label={`${words.fullScreen}: ${list[screen]?.label ?? screen + 1}`}
              onClick={() => openFull(screen)}
            >
              {words.fullScreen}
              <span aria-hidden="true"> ↗</span>
            </button>
          </div>
        )}
        {stages.map((stage, index) => (
          // Keyed by place, not theme: a stage's content (a frame) takes a new theme, size or box
          // in place rather than being drawn again.
          <MockupStage
            key={index}
            width={width}
            scale={scale}
            fit={own.size === 'auto'}
            measure={!reportsFit}
            heightKey={
              // Full screen draws at another width: what it measures is not kept for the page.
              heightKey && !full
                ? `${heightKey}|${screen}|${index}|${own.size === 'auto' ? `auto@${Math.round(width)}` : own.size}|${stage ?? ''}`
                : undefined
            }
            heightHint={list[screen]?.heightHint}
            theme={stage}
            caption={stages.length > 1 && stage ? words[stage] : undefined}
            onNeed={(next) => onNeed(`${screen}:${index}`, next)}
          >
            {(fitWidth) =>
              live &&
              render({
                theme: stage,
                full,
                screen,
                auto: own.size === 'auto',
                fitWidth,
                closeFull,
              })
            }
          </MockupStage>
        ))}
      </div>
    );
  };
  const keys = (event: KeyboardEvent) => {
    if (!full) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closeFull();
    } else if (several && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')) {
      if ((event.target as HTMLElement).closest('select')) return;
      event.preventDefault();
      move(event.key === 'ArrowLeft' ? -1 : 1);
    }
  };
  // Tab stays in the full-screen view: past its last control it comes back to its first.
  const edge = (end: 'first' | 'last') => {
    const node = sheet.current;
    if (!node) return;
    const stops = [
      ...node.querySelectorAll<HTMLElement>(
        'button:not([disabled]), select:not([disabled]), iframe',
      ),
    ].filter((item) => item.getClientRects().length > 0);
    (end === 'first' ? stops[0] : stops.at(-1))?.focus();
  };
  return (
    <div
      ref={host}
      className="tmt-block-mockup-host"
      style={full && held ? { height: held } : undefined}
    >
      <UiTheme>
        <section
          ref={sheet}
          className="tmt-block-mockup"
          popover="manual"
          data-full={full || undefined}
          role={full ? 'dialog' : undefined}
          aria-modal={full || undefined}
          aria-label={full ? `${system} mockup at full size` : `${system} mockup`}
          onKeyDown={keys}
        >
          <span
            className="tmt-block-mockup-guard"
            tabIndex={full ? 0 : undefined}
            aria-hidden="true"
            onFocus={() => edge('last')}
          />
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
            {settings && (
              <div className="tmt-block-segments" role="group" aria-label="Size">
                {sizes.map((item) => (
                  <button
                    key={item}
                    type="button"
                    aria-pressed={view.size === item}
                    onClick={() => change({ size: item, theme: view.theme })}
                  >
                    {item === 'auto' ? words.auto : item}
                  </button>
                ))}
              </div>
            )}
            {/* A pressed theme pressed again follows the viewer once more. Content that paints its
                own colours has the themes off, yet still reachable, so the keyboard and a screen
                reader meet the reason as each button's description. */}
            {settings && (
              <div
                className="tmt-block-segments"
                role="group"
                aria-label="Theme"
                title={screenThemed(at) ? undefined : words.ownColours}
              >
                {(['light', 'dark', 'both'] as const).map((mode) => (
                  <button
                    key={mode}
                    type="button"
                    aria-disabled={screenThemed(at) ? undefined : true}
                    aria-describedby={screenThemed(at) ? undefined : ownColoursId}
                    aria-pressed={screenThemed(at) && view.theme === mode}
                    onClick={() => {
                      if (screenThemed(at))
                        change({ size: view.size, theme: view.theme === mode ? undefined : mode });
                    }}
                  >
                    {words[mode]}
                  </button>
                ))}
                {!screenThemed(at) && (
                  <span id={ownColoursId} hidden>
                    {words.ownColours}
                  </span>
                )}
              </div>
            )}
            {!unavailable && (
              <span className="tmt-block-mockup-end">
                {/* Only the number shows, so a page in any language mixes in no English; the words
                    stay in the title and accessible name. */}
                {shownScale < 1 && (
                  <span
                    className="tmt-block-mockup-scale"
                    title={`Scaled ${Math.round(shownScale * 100)}%`}
                    aria-label={`Scaled ${Math.round(shownScale * 100)}%`}
                  >
                    {Math.round(shownScale * 100)}%
                  </span>
                )}
                <button
                  ref={toggle}
                  type="button"
                  className="tmt-block-mockup-open"
                  onClick={() => (full ? closeFull() : openFull())}
                >
                  {full ? words.closeFullScreen : words.fullScreen}
                  {!full && <span aria-hidden="true"> ↗</span>}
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
              data-layout={arrangement}
              data-columns={tiled ? columns : undefined}
              data-size={view.size === 'auto' ? 'auto' : 'width'}
              data-arrangement={several ? undefined : arrangementOf(shownFit)}
              style={stripHeight === undefined ? undefined : { height: stripHeight }}
            >
              {available > 0 && list.map((_, screen) => screenStages(screen))}
            </div>
          )}
          {!unavailable && several && (full || layout !== 'grid') && (
            <div className="tmt-block-mockup-controls">
              <Button
                type="button"
                variant="outline"
                size="icon-xs"
                aria-label="Previous screen"
                disabled={at === 0}
                onClick={() => move(-1)}
              >
                ←
              </Button>
              <span aria-live="polite">
                {at + 1} / {list.length}
              </span>
              <Button
                type="button"
                variant="outline"
                size="icon-xs"
                aria-label="Next screen"
                disabled={at >= list.length - 1}
                onClick={() => move(1)}
              >
                →
              </Button>
              <span>{list[at]?.label}</span>
            </div>
          )}
          <span
            className="tmt-block-mockup-guard"
            tabIndex={full ? 0 : undefined}
            aria-hidden="true"
            onFocus={() => edge('first')}
          />
        </section>
      </UiTheme>
    </div>
  );
}

/** The stages a theme draws: one following the viewer, one in its theme, or Light then Dark. */
function stagesOf(theme?: MockupTheme): Stage[] {
  return theme === 'both' ? ['light', 'dark'] : [theme];
}

/** Scroll a carousel's strip sideways to a screen, at its start edge (the snap point). */
function slideTo(strip: HTMLElement | null, screen: number, smooth: boolean) {
  const slide = strip?.querySelector<HTMLElement>(`:scope > [data-screen="${screen}"]`);
  if (!strip || !slide) return;
  const still = globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  strip.scrollTo({
    left: slide.offsetLeft - parseFloat(getComputedStyle(strip).paddingLeft),
    behavior: smooth && !still ? 'smooth' : 'instant',
  });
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
 * Everything outside `node` takes no input while it is the full-screen view: each sibling along its
 * ancestors becomes inert (the top layer already covers them; this keeps them out of Tab and of a
 * screen reader's reach). Returns the undo, which leaves alone what was inert before.
 */
function inertOutside(node: Element): () => void {
  const made: HTMLElement[] = [];
  for (let at: Element = node; at.parentElement; at = at.parentElement) {
    for (const sibling of at.parentElement.children)
      if (
        sibling !== at &&
        sibling instanceof HTMLElement &&
        !sibling.inert &&
        !/^(SCRIPT|STYLE|TEMPLATE|LINK|META)$/.test(sibling.tagName)
      ) {
        sibling.inert = true;
        made.push(sibling);
      }
    if (at.parentElement === document.body) break;
  }
  return () => {
    for (const item of made) item.inert = false;
  };
}

/**
 * One stage: a size container `width` wide and as tall as its content (a size container is given
 * its height, or it draws nothing), drawn at `scale` in a box of the scaled size. Auto (`fit`) lays
 * the content out at its natural width, centred. Until the content measures, the stage holds the
 * height it drew last in this browser, else the host's hint, else a first guess.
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
    () =>
      (heightKey && rememberedHeight(heightKey)) ||
      (saneHeight(heightHint) ? heightHint : 0) ||
      FIRST_HEIGHT,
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
      }
      const need = fit && measure ? Math.max(reported, minContentWidth(node)) : reported;
      const stage = node.parentElement;
      const drawn = Math.min(
        8192,
        Math.max(node.offsetHeight, measure && stage ? overlayHeight(stage) : 0),
      );
      // Content that says it is loading (a frame drawing new markup) keeps the height the stage
      // has, so the page does not shrink and jump back. So does a frame that has drawn but not yet
      // reported its height: it measures at most its 1px edge until it does, and the stage
      // dropped its reserved height for that moment (a shift on the first draw). A hidden screen
      // measures nothing and keeps its height too.
      const busy = node.querySelector('[aria-busy="true"]') !== null;
      const sized = drawn > 1;
      return () => {
        if (fit) needRef.current?.(need);
        setHeight((now) => ((busy || !sized) && drawn < now ? now : drawn));
        if (!busy && sized && heightKey) rememberHeight(heightKey, Math.round(drawn));
      };
    };

    // A frame holds its own overlays and reports its own size: watch only its busy state so a
    // height reported before `aria-busy` clears still sizes the stage once the frame is ready (#8043).
    if (!measure) {
      const { refresh, dispose } = watchMeasure(node, update);
      const busyObserver = new MutationObserver(refresh);
      busyObserver.observe(node, { subtree: true, attributeFilter: ['aria-busy'] });
      return () => {
        dispose();
        busyObserver.disconnect();
      };
    }
    // Any change deep in the stage can change its content's width or height, or open an overlay in
    // the stage's portal beside the content.
    const refresh = () => update()();
    refresh();
    const observer = new ResizeObserver(refresh);
    observer.observe(node);
    const mutations = new MutationObserver(refresh);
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

/**
 * What a stage shows while its content loads (#7449): the leaf's busy mark, centred in the box the
 * stage reserved, with no word on screen. `announce` gives it a status for assistive technology,
 * for content that has started loading (a page of stages waiting their turn holds no live status
 * each).
 */
export function MockupLoading({
  announce = true,
  label = 'Loading…',
}: {
  announce?: boolean;
  label?: string;
}) {
  return (
    <div className="tmt-block-mockup-loading" role={announce ? 'status' : undefined}>
      <BusyMark />
      <span className={c.visuallyHidden}>{label}</span>
    </div>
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
    // A short stage can cap a control at zero. The image canvas deliberately clips the
    // original for panning, so its overflow must never grow the stage (#6969).
    for (const inner of [overlay, ...overlay.querySelectorAll<HTMLElement>('*')])
      if (
        inner.scrollHeight > inner.clientHeight + 1 &&
        !inner.classList.contains('tmt-block-image-viewer-canvas')
      )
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
