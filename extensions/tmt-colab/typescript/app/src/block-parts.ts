import type { PageViewRowFilter, WorkBundleTicket } from '@tmt/browser-ui/blocks';
import type { BlockRecord } from './block-model.js';
import type { ParentPageViewSpec } from './parent-page-view.js';
import { pinContent } from './design-system.js';
import { writePin } from './design-system-pages.js';

/** A page writer's props are untrusted (#6005): each part reads only the fields it draws, as plain
 * values of their schema type; an enum outside its set takes the part's default. */
const text = (value: unknown): string | undefined =>
  typeof value === 'string' ? value : undefined;
const choice = <T extends string>(value: unknown, values: readonly T[], fallback: T): T =>
  values.includes(value as T) ? (value as T) : fallback;
const integer = (value: unknown, min: number, max: number): number | undefined =>
  typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max
    ? value
    : undefined;
const strings = (value: unknown): string[] =>
  Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : [];

/** A page view's filters, as authored. */
export function pageViewFilters(block: BlockRecord): PageViewRowFilter[] {
  const value = block.props.filters;
  return (Array.isArray(value) ? value : [])
    .filter(
      (filter): filter is PageViewRowFilter =>
        !!filter &&
        ['project', 'state', 'owner'].includes((filter as PageViewRowFilter).field) &&
        typeof (filter as PageViewRowFilter).value === 'string',
    )
    .slice(0, 20);
}

/** A live page view's spec for the trusted parent's owner list (`ParentPageView`). */
export function pageViewSpec(block: BlockRecord): ParentPageViewSpec {
  const props = block.props;
  return {
    tag: 'tmt-ui-page-view',
    index: 0,
    title: text(props.label) || 'Pages',
    filters: pageViewFilters(block),
    limit: integer(props.limit, 1, 200) ?? 20,
    sort: choice(props.sort, ['updated', 'title'] as const, 'updated'),
    groupBy: choice(props.groupBy, ['state', 'project', 'owner', 'none'] as const, 'state'),
    columns: strings(props.columns).slice(0, 32),
    density: choice(props.density, ['compact', 'comfortable'] as const, 'compact'),
    selectable: props.selectable === true,
    ...(text(props.selected) && { selected: text(props.selected) }),
    state: choice(props.state, ['auto', 'loading', 'empty', 'error'] as const, 'auto'),
  };
}

/** A work bundle's fields: the page it points at, its number, work line and ticket links (the
 * validator admits only `https://github.com/` tickets). */
export function workBundleProps(block: BlockRecord): {
  page: string;
  number?: number;
  work?: string;
  tickets: WorkBundleTicket[];
} {
  const props = block.props;
  const tickets = (Array.isArray(props.tickets) ? props.tickets : [])
    .filter(
      (ticket): ticket is WorkBundleTicket =>
        !!ticket &&
        typeof (ticket as WorkBundleTicket).label === 'string' &&
        typeof (ticket as WorkBundleTicket).href === 'string' &&
        (ticket as WorkBundleTicket).href.startsWith('https://github.com/'),
    )
    .slice(0, 20);
  return {
    page: text(props.page) ?? '',
    ...(integer(props.number, 1, 0xffffffff) !== undefined && {
      number: integer(props.number, 1, 0xffffffff),
    }),
    ...(text(props.work) !== undefined && { work: text(props.work) }),
    tickets,
  };
}

type Props = Record<string, unknown>;

/** How a mockup screen opens (#7244): Auto unless its preset names a width, and in its theme. The
 * stage takes its content's height; a stored `height` only reserves space until it first draws. */
function stageOf(props: Props): { size: 'auto' | number; theme?: 'light' | 'dark' | 'both' } {
  const preset = choice(props.preset, ['auto', '390', '1440', 'custom'] as const, 'auto');
  const size =
    preset === 'auto'
      ? 'auto'
      : preset === 'custom'
        ? (integer(props.width, 1, 4000) ?? 390)
        : Number(preset);
  const theme = choice(props.theme, ['light', 'dark', 'both', 'viewer'] as const, 'viewer');
  return { size, ...(theme === 'viewer' ? {} : { theme }) };
}
export const mockupStage = (block: BlockRecord) => stageOf(block.props);

/** Whether a mockup's markup follows the theme: built-in `tmt-gui` markup that reads a
 * `--tmt-ui-*` token, or uses a `tmt-ui-` tag or class. Markup that paints only its own colours
 * looks the same in Light and Dark, so the block draws it once (#7244). A space system's tag prefix
 * and token names are known only to its bundle, which the frame resolves: its markup always offers
 * the themes, as offering them where they change nothing costs less than withholding them. */
function themedMarkup(system: unknown, markup: string): boolean {
  if ((typeof system === 'string' ? system : 'tmt-gui') !== 'tmt-gui') return true;
  return /var\(\s*--tmt-ui-|<tmt-ui-|\bclass\s*=\s*["'](?:[^"']*\s)?tmt-ui-/i.test(markup);
}
export const mockupThemed = (block: BlockRecord): boolean =>
  themedMarkup(block.props.system, text(block.props.markup) ?? '');

/**
 * The page source a mockup's markup renders as, in the sandboxed render frame and never in the
 * parent (#6005): the markup the serve's page check admitted, pinned to the block's design system
 * and lock when they are a pin's grammar (default `tmt-gui`, following); a markup that is not text
 * renders nothing.
 */
function pinnedSource(block: BlockRecord, markup: string): string {
  const pin = pinContent(block.props.system ?? 'tmt-gui', block.props.lock);
  return pin ? writePin(markup, pin) : markup;
}
export const mockupSource = (block: BlockRecord): string =>
  pinnedSource(block, text(block.props.markup) ?? '');

/** The height a mockup's markup declares for its stage (#7449): the first design-system scope's
 * `height` in pixels (`<div data-tmt-ds-scope style="width:390px;height:844px">`), which the stage
 * reserves before its frame draws. */
export function declaredHeight(markup: string): number | undefined {
  for (const tag of markup.matchAll(/<[a-z][^>]*>/gi)) {
    if (!/\sdata-tmt-ds-scope(?=[\s=>/])/i.test(tag[0])) continue;
    const style = /\sstyle\s*=\s*("([^"]*)"|'([^']*)')/i.exec(tag[0]);
    const height = /(?:^|;)\s*height\s*:\s*(\d+(?:\.\d+)?)px/i.exec(style?.[2] ?? style?.[3] ?? '');
    const value = height ? Math.round(Number(height[1])) : NaN;
    return value >= 16 && value <= 8192 ? value : undefined;
  }
  return undefined;
}

/** One screen of a mockup block, ready for the stage: its source, name and how it opens. */
export interface MockupScreenPart {
  source: string;
  label?: string;
  size: 'auto' | number;
  theme?: 'light' | 'dark' | 'both';
  themed: boolean;
  heightHint?: number;
}

/** A mockup block's screens (#7449): each of its `screens`, or the one its `markup` draws. Each is
 * pinned to the block's design system; a block's stored `height` reserves space for every screen
 * that declares none. */
export function mockupScreens(block: BlockRecord): MockupScreenPart[] {
  const listed = Array.isArray(block.props.screens)
    ? (block.props.screens as unknown[])
        .filter((entry): entry is Props => !!entry && typeof entry === 'object')
        .slice(0, 8)
    : [];
  const stored = integer(block.props.height, 16, 8192);
  return (listed.length ? listed : [block.props]).map((entry) => {
    const markup = text(entry.markup) ?? '';
    const label = text(entry.label);
    const hint = declaredHeight(markup) ?? stored;
    return {
      source: pinnedSource(block, markup),
      ...(label !== undefined && { label }),
      ...stageOf(entry),
      themed: themedMarkup(block.props.system, markup),
      ...(hint !== undefined && { heightHint: hint }),
    };
  });
}

/** How a block of several screens lays them out (#7449): like an image block's images. */
export const mockupLayout = (block: BlockRecord) =>
  choice(block.props.layout, ['carousel', 'grid', 'single'] as const, 'carousel');
