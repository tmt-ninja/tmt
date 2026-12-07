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

/** How a mockup block opens (#7244): Auto unless its preset names a width, and in its theme. The
 * stage takes its content's height; a stored `height` only reserves space until it first draws. */
export function mockupStage(block: BlockRecord): {
  size: 'auto' | number;
  theme?: 'light' | 'dark' | 'both';
} {
  const preset = choice(block.props.preset, ['auto', '390', '1440', 'custom'] as const, 'auto');
  const size =
    preset === 'auto'
      ? 'auto'
      : preset === 'custom'
        ? (integer(block.props.width, 1, 4000) ?? 390)
        : Number(preset);
  const theme = choice(block.props.theme, ['light', 'dark', 'both', 'viewer'] as const, 'viewer');
  return { size, ...(theme === 'viewer' ? {} : { theme }) };
}

/** Whether a mockup's markup follows the theme: built-in `tmt-gui` markup that reads a
 * `--tmt-ui-*` token, or uses a `tmt-ui-` tag or class. Markup that paints only its own colours
 * looks the same in Light and Dark, so the block draws it once (#7244). A space system's tag prefix
 * and token names are known only to its bundle, which the frame resolves: its markup always offers
 * the themes, as offering them where they change nothing costs less than withholding them. */
export function mockupThemed(block: BlockRecord): boolean {
  const system = typeof block.props.system === 'string' ? block.props.system : 'tmt-gui';
  if (system !== 'tmt-gui') return true;
  const markup = typeof block.props.markup === 'string' ? block.props.markup : '';
  return /var\(\s*--tmt-ui-|<tmt-ui-|\bclass\s*=\s*["'](?:[^"']*\s)?tmt-ui-/i.test(markup);
}

/**
 * The page source a mockup block's markup renders as, in the sandboxed render frame and never in
 * the parent (#6005): the markup the serve's page check admitted, pinned to the block's design
 * system and lock when they are a pin's grammar (default `tmt-gui`, following); a markup that is
 * not text renders nothing.
 */
export function mockupSource(block: BlockRecord): string {
  const markup = typeof block.props.markup === 'string' ? block.props.markup : '';
  const pin = pinContent(block.props.system ?? 'tmt-gui', block.props.lock);
  return pin ? writePin(markup, pin) : markup;
}
