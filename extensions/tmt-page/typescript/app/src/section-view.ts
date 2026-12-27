import '@tmt/browser-ui/work.css';
import { SECTIONS, SECTION_TITLE, type SectionState, type SectionSummary } from './bootstrap.js';
import type { BlockRecord } from './block-model.js';
import { ROOT } from './blocks.js';
import { text } from './strings.js';
import { isTopic, type TopicItem } from './topics.js';

/** How a counted section draws (#6619): one of four marks, its tone, and its count with the state
 * word when the state is more than the count says. */
export interface SectionMarkView {
  shape: 'dot' | 'half' | 'target' | 'ring' | 'unknown';
  tone?: 'working' | 'waiting' | 'blocked' | 'muted';
  /** "3/5", "0/3 · Needs you", or the word alone for a section without to-dos. */
  count: string;
  /** The state word, for an accessible name. */
  word: string;
  /** The count alone ("0/3"), or the word for a section without to-dos. */
  short: string;
}

const t = text.sections;

export function sectionWord(state: SectionState): string {
  return t.state[state];
}

export function sectionMark(section: SectionSummary): SectionMarkView {
  const { state } = section;
  const word = sectionWord(state);
  const shape =
    state === 'done'
      ? 'dot'
      : state === 'needs-you' || state === 'blocked'
        ? 'target'
        : state === 'not-started'
          ? 'ring'
          : state === 'unchecked'
            ? 'unknown'
            : 'half';
  const tone =
    state === 'blocked'
      ? 'blocked'
      : state === 'needs-you'
        ? 'waiting'
        : state === 'not-started' || state === 'unchecked'
          ? 'muted'
          : undefined;
  // The count says done, in progress and not started by itself; other states add their word.
  const plain = state === 'done' || state === 'working' || state === 'not-started';
  const count =
    section.total === 0
      ? word
      : plain
        ? t.count(section.done, section.total)
        : `${t.count(section.done, section.total)} · ${word}`;
  const short = section.total === 0 ? word : t.count(section.done, section.total);
  return { shape, ...(tone ? { tone } : {}), count, word, short };
}

/** How a counted section's progress draws in the outline and under its heading: one continuous bar
 * filled to its share of checked to-dos, its count beside it (#6997). A blocked section takes the
 * blocked tone; a section waiting on the reader keeps its real progress, and its waiting questions
 * are a separate "? N" mark (`questions`). */
export interface SectionProgressView {
  /** The share its bar fills, 0 to 1: whole for a finished or blocked section. */
  share: number;
  tone?: 'blocked';
  /** The state word, for an accessible name. */
  word: string;
  /** Question blocks still waiting for an answer: the "? N" mark, 0 when none. */
  questions: number;
  /** The outline's count: "3/5", "2/2" when every to-do is checked, "Done" for one finished
   * otherwise (a released pull request), "Blocked", or empty when its questions are all it has. */
  short: string;
  /** Beside the heading: "3/5", "2/2", "Done", or the count with its word ("0/2 · Needs you"). */
  count: string;
}

export function sectionProgress(section: SectionSummary): SectionProgressView {
  const { state, done, total } = section;
  const word = sectionWord(state);
  // Done is counted (#6997): every to-do checked, or a pull request released.
  const finished = state === 'done';
  const tone = state === 'blocked' ? 'blocked' : undefined;
  const plain = state === 'working' || state === 'not-started';
  const fraction = t.count(done, total);
  const questions = section.questions ?? 0;
  // Progress is mechanical (#6997): a section whose to-dos are all checked says N/N, not a word.
  const counted = total > 0 && done === total;
  return {
    share: finished || tone ? 1 : total ? done / total : 0,
    ...(tone ? { tone } : {}),
    word,
    questions,
    short: finished && !counted ? word : tone ? word : total ? fraction : questions ? '' : word,
    count: finished
      ? counted
        ? fraction
        : word
      : !total
        ? word
        : plain
          ? fraction
          : `${fraction} · ${word}`,
  };
}

/** An HTML page's sections on the outline the frame measured (#6619): the owner reads the source,
 * the frame lists only visible headings, so each section takes the next heading with its level and
 * title, and one the frame does not show is left out. */
export function htmlOutlineSections(
  sections: readonly SectionSummary[],
  headings: readonly { id: string; title: string; level: number }[],
): SectionSummary[] {
  const out: SectionSummary[] = [];
  let next = 0;
  for (const section of sections) {
    const at = headings.findIndex(
      (heading, index) =>
        index >= next && heading.level === section.level && heading.title === section.title,
    );
    if (at < 0) continue;
    out.push({ ...section, id: headings[at]!.id });
    next = at + 1;
  }
  return out;
}

/** Done sections over counted sections, the page's one section number. */
export function sectionTotals(sections: readonly SectionSummary[]) {
  return {
    done: sections.filter((section) => section.state === 'done').length,
    total: sections.length,
  };
}

/** The section a status detail names: the first one waiting on a person or blocked. */
export function stuckSection(sections: readonly SectionSummary[]) {
  return sections.find((section) => section.state === 'needs-you' || section.state === 'blocked');
}

/** A GitHub pull request URL, as `PullLink::parse` in `work_facts.rs` accepts it. */
const PULL =
  /^https:\/\/github\.com\/[A-Za-z0-9_.][A-Za-z0-9_.-]{0,99}\/[A-Za-z0-9_.][A-Za-z0-9_.-]{0,99}\/pull\/[1-9][0-9]*$/;
/** The candidate URLs a text holds, as `text_urls` and the link marks give them. */
function pullLinks(
  text: string | undefined,
  marks: readonly { mark: string; value?: string }[] = [],
) {
  const candidates = marks.flatMap((mark) =>
    mark.mark === 'link' && mark.value ? [mark.value] : [],
  );
  for (const tail of (text ?? '').split('https://github.com/').slice(1))
    candidates.push(
      `https://github.com/${/^[A-Za-z0-9/_.-]{0,320}/.exec(tail)![0].replace(/\.+$/, '')}`,
    );
  return candidates
    .map((url) => url.split(/[?#]/)[0]!.replace(/\/+$/, ''))
    .filter((url) => PULL.test(url));
}

/** A section title cut at 256 UTF-8 bytes on a character boundary, as `cut` in `sections.rs`. */
function cutTitle(title: string) {
  const bytes = new TextEncoder().encode(title);
  if (bytes.length <= SECTION_TITLE) return title;
  let end = SECTION_TITLE;
  // A continuation byte is not a character boundary.
  while (end > 0 && (bytes[end]! & 0xc0) === 0x80) end -= 1;
  return new TextDecoder().decode(bytes.subarray(0, end));
}

/**
 * An open structured page's sections from its blocks in document order (#6687), so a to-do checked or a
 * heading marked done shows at once, here and in another browser, without waiting for the serve's
 * facts. The shape follows `sections.rs`: each heading with what follows it up to the next heading
 * of its level or higher, counted when it holds a to-do, a pull request link or a waiting question,
 * unless the heading says otherwise. A section with no pull request takes its state from the blocks
 * alone; one with a link keeps the state the serve's facts gave it, which needs GitHub.
 */
/** A page of blocks' checked and all to-dos (#6997), as the serve's `todoCount` counts them. */
export function pageTodoCount(blocks: readonly BlockRecord[]): { done: number; total: number } {
  let done = 0;
  let total = 0;
  for (const block of blocks) {
    if (block.type !== 'todo') continue;
    total += 1;
    if (block.props.checked === true) done += 1;
  }
  return { done, total };
}

/** One heading's own to-dos for the Tidy panel (#7157); `id` is absent for those before any heading.
 * `level` nests a subsection under the heading above it, as the page does. */
export interface TodoGroup {
  readonly id?: string;
  readonly title?: string;
  readonly level: number;
  readonly todos: readonly {
    readonly id: string;
    readonly text: string;
    readonly checked: boolean;
  }[];
}

/** A page of blocks' to-dos under the nearest heading above each, in document order (#7157). Each
 * to-do appears once; a heading is listed when it or a subsection under it holds a to-do. */
export function pageTodoGroups(blocks: readonly BlockRecord[]): TodoGroup[] {
  const groups: {
    id?: string;
    title?: string;
    level: number;
    todos: TodoGroup['todos'][number][];
    kept: boolean;
  }[] = [];
  const open: (typeof groups)[number][] = [];
  let current: (typeof groups)[number] = { level: 0, todos: [], kept: false };
  groups.push(current);
  for (const block of blocks) {
    if (block.parent === ROOT && open[0]?.level === TOPIC_LEVEL) {
      open.length = 0;
      current = groups[0]!; // under no heading
    }
    const level = sectionLevel(block);
    if (level) {
      while (open.length && open.at(-1)!.level >= level) open.pop();
      current = { id: block.id, title: cutTitle(block.text ?? ''), level, todos: [], kept: false };
      groups.push(current);
      open.push(current);
    } else if (block.type === 'todo') {
      current.todos.push({
        id: block.id,
        text: block.text ?? '',
        checked: block.props.checked === true,
      });
      current.kept = true;
      for (const section of open) section.kept = true;
    }
  }
  return groups
    .filter((group) => group.kept)
    .map(({ kept: _kept, level, ...group }) => ({ ...group, level: shownLevel(level) }));
}

/** A topic block (#9479) holds its sections, and what follows it on the page is outside it. */
const TOPIC_LEVEL = 1;
const sectionLevel = ({ type, props }: BlockRecord): number | undefined =>
  type === 'topic'
    ? TOPIC_LEVEL
    : type === 'heading'
      ? typeof props.level === 'number'
        ? props.level
        : 2
      : undefined;

/** A topic's title reads as an H2, as the topics that are still marked headings do. */
const shownLevel = (level: number) => (level === TOPIC_LEVEL ? 2 : level);

interface ScannedSection {
  id: string;
  title: string;
  level: number;
  done: number;
  total: number;
  questions: number;
  blocked: boolean;
  pulls: Set<string>;
  /** `progress: off` (#6619): not counted. A retired hand-marked `done` (#6997) is automatic. */
  excluded: boolean;
}

function scanSections(
  blocks: readonly BlockRecord[],
  waiting: ReadonlySet<string>,
): ScannedSection[] {
  const found: ScannedSection[] = [];
  const open: ScannedSection[] = [];
  for (const block of blocks) {
    if (block.parent === ROOT && open[0]?.level === TOPIC_LEVEL) open.length = 0;
    const level = sectionLevel(block);
    if (level) {
      while (open.length && open.at(-1)!.level >= level) open.pop();
      const progress = block.props.progress;
      const section: ScannedSection = {
        id: block.id,
        title: cutTitle(block.text ?? ''),
        level,
        done: 0,
        total: 0,
        questions: 0,
        blocked: false,
        pulls: new Set(),
        excluded: progress === 'off',
      };
      found.push(section);
      open.push(section);
      continue;
    }
    const links = [
      ...pullLinks(block.text, block.marks),
      ...Object.values(block.cells ?? {}).flatMap((cell) => pullLinks(cell)),
    ];
    for (const section of open) {
      if (block.type === 'todo') {
        section.total += 1;
        if (block.props.checked === true) section.done += 1;
      } else if (block.type === 'question' && waiting.has(block.id)) section.questions += 1;
      else if (block.type === 'callout' && block.props.tone === 'blocked') section.blocked = true;
      for (const link of links) section.pulls.add(link);
    }
  }
  return found;
}

/** The titles that the page outline lists, in the page's order. An archived topic is one quiet line
 * on the page and is not listed (#9479). */
export function outlineHeadings(blocks: readonly BlockRecord[]) {
  const topics = new Map<string, string>();
  const found: (TopicItem & { title: string; level: number })[] = [];
  for (const block of blocks) {
    const within = block.type === 'topic' ? block.id : topics.get(block.parent);
    if (within) topics.set(block.id, within);
    const title = block.text?.trim();
    if (!title || !(block.type === 'heading' || (block.type === 'topic' && !block.props.archived)))
      continue;
    found.push({
      id: block.id,
      title,
      level: block.props.level === 3 ? 3 : 2,
      ...(isTopic(block) && { topic: true }),
      ...(within && { within }),
    });
  }
  return found;
}

/** Display-only per-heading to-do counts for an open page's outline (#7108): uncapped so headings
 * past the 64-section contract limit still show their plain `done/total` and bar without computed
 * states or altering page-level totals. */
export interface OutlineSectionCount {
  readonly id: string;
  readonly done: number;
  readonly total: number;
}

export function outlineSectionCounts(blocks: readonly BlockRecord[]): OutlineSectionCount[] {
  return scanSections(blocks, new Set())
    .filter((section) => !section.excluded && section.total > 0)
    .map(({ id, done, total }) => ({ id, done, total }));
}

/** Each heading's progress as the page outline names it (#7157): its live section's own count,
 * else the uncapped outline count past the section cap (#7108). A heading with progress off has
 * neither, so it gets none. */
export function sectionCountLabels(
  sections: Iterable<SectionSummary>,
  counts: readonly OutlineSectionCount[],
): Map<string, string> {
  const labels = new Map(counts.map(({ id, done, total }) => [id, t.count(done, total)]));
  for (const section of sections) labels.set(section.id, sectionProgress(section).count);
  return labels;
}

export function liveSections(
  blocks: readonly BlockRecord[],
  served: readonly SectionSummary[] | undefined,
  /** The question blocks still waiting for an answer (#6997): the answer is in the page's
   * discussion, never in the block's props. */
  waiting: ReadonlySet<string> = new Set(),
): SectionSummary[] {
  const found = scanSections(blocks, waiting);
  const byId = new Map((served ?? []).map((section) => [section.id, section]));
  return found
    .filter(
      (section) =>
        !section.excluded && (section.total > 0 || section.pulls.size > 0 || section.questions > 0),
    )
    .slice(0, SECTIONS)
    .map((section): SectionSummary => {
      const complete = section.total > 0 && section.done === section.total;
      const served = byId.get(section.id)?.state;
      const byTodos: SectionState = complete
        ? 'done'
        : section.done > 0
          ? 'working'
          : 'not-started';
      // A section with a pull request (`computed_state`): done needs its facts (released), so the
      // serve's word stands while the to-dos still agree. Open to-dos make a blocked callout or a
      // waiting question decide whatever the facts; otherwise the facts' waiting states stand, and
      // past those (closed PRs) the to-dos decide. Facts that no longer fit the blocks, or none yet,
      // are unchecked until the serve reads again (`folded_state` without facts).
      const todosComplete = section.done === section.total;
      const withPulls: SectionState =
        served === 'done' && todosComplete
          ? 'done'
          : !todosComplete && section.blocked
            ? 'blocked'
            : !todosComplete && section.questions > 0
              ? 'needs-you'
              : served === 'waiting-ci' || served === 'waiting-release' || served === 'unchecked'
                ? served
                : served === 'working' || served === 'not-started'
                  ? byTodos
                  : 'unchecked';
      const state: SectionState =
        section.pulls.size > 0
          ? withPulls
          : complete
            ? 'done'
            : section.blocked
              ? 'blocked'
              : section.questions > 0
                ? 'needs-you'
                : byTodos;
      return {
        id: section.id,
        title: section.title,
        level: shownLevel(section.level),
        done: section.done,
        total: section.total,
        state,
        ...(section.questions > 0 ? { questions: section.questions } : {}),
      };
    });
}
