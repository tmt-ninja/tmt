import {
  memo,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
  type Ref,
} from 'react';
import {
  Apple,
  Smile,
  Clock,
  Flag,
  Leaf,
  Package,
  Plane,
  Shapes,
  Star,
  Trophy,
  Users,
  X,
} from 'lucide-react';
import { BrowserAction } from '../action.js';
import { useWindowedRows } from '../windowed-list/use-windowed-rows.js';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../ui/select.js';
import { EMOJI_CATEGORIES, searchEmoji, withEmojiTone, type EmojiEntry } from './model.js';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip.js';
import './emoji-picker.css';

const STORAGE_KEY = 'tmt-ui-emoji-picker-v1';
const RECENT_LIMIT = 24;
const COLUMNS = 8;

type Preferences = { recent: string[]; tone: number };
const CATEGORY_ICON = {
  Suggested: Star,
  Recent: Clock,
  Smileys: Smile,
  People: Users,
  Nature: Leaf,
  Food: Apple,
  Activity: Trophy,
  Travel: Plane,
  Objects: Package,
  Symbols: Shapes,
  Flags: Flag,
};
type Group = keyof typeof CATEGORY_ICON;
type GridGroup = Group | 'Emoji results';

// Scrolling only changes which rows are present. Reuse the cells in overlapping rows.
const EmojiRow = memo(function EmojiRow({
  index,
  measure,
  render,
}: {
  index: number;
  measure: Ref<HTMLDivElement>;
  render(row: number): ReactNode;
}) {
  return (
    <div ref={measure} className="tmt-emoji-picker-row" role="row" aria-rowindex={index + 1}>
      {render(index)}
    </div>
  );
});

// Keep each heading and the full grid height in the scroller so category jumps
// work even before a section has drawn its first row.
function EmojiGrid({
  label,
  count,
  active,
  children,
}: {
  label: string;
  count: number;
  active: number | undefined;
  children(row: number): ReactNode;
}) {
  const list = useRef<HTMLDivElement>(null);
  const rows = useWindowedRows({
    list,
    count,
    estimate: 36,
    overscan: 4,
    clipToViewport: true,
    kept: active === undefined ? undefined : Math.floor(active / COLUMNS),
  });
  return (
    <div
      ref={list}
      role="grid"
      aria-labelledby={label}
      aria-rowcount={count}
      aria-colcount={COLUMNS}
    >
      {rows.parts.map((part, at) =>
        part.kind === 'space' ? (
          <div
            key={at === 0 ? 'before' : at === rows.parts.length - 1 ? 'after' : 'between'}
            aria-hidden="true"
            style={{ height: part.height }}
          />
        ) : (
          <EmojiRow
            key={part.index}
            index={part.index}
            measure={rows.measure(part.index)}
            render={children}
          />
        ),
      )}
    </div>
  );
}

const TONE_NAMES = ['Default', 'Light', 'Medium-light', 'Medium', 'Medium-dark', 'Dark'];

function readPreferences(): Preferences {
  try {
    const saved = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '{}');
    return {
      recent: Array.isArray(saved?.recent)
        ? saved.recent.filter((emoji: unknown) => typeof emoji === 'string').slice(0, RECENT_LIMIT)
        : [],
      tone: Number.isInteger(saved?.tone) && saved.tone >= 0 && saved.tone <= 5 ? saved.tone : 0,
    };
  } catch {
    return { recent: [], tone: 0 };
  }
}

function writePreferences(value: Preferences) {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(value));
  } catch {
    // The picker remains usable when browser storage is unavailable.
  }
}

const acceptsAll = () => true;
const SWATCHES = ['👋', '👋🏻', '👋🏼', '👋🏽', '👋🏾', '👋🏿'];
export interface BrowserEmojiPickerProps {
  loadCatalogue(): Promise<EmojiEntry[][]>;
  value?: string;
  suggested?: readonly string[];
  accepts?: (emoji: string) => boolean;
  busy?: boolean;
  error?: string;
  searchRef?: Ref<HTMLInputElement>;
  removeLabel?: string;
  /** Return false when the host refused the change. */
  onSelect(emoji: string): boolean | void | Promise<boolean | void>;
  onRemove?(): void;
}

export function BrowserEmojiPicker({
  loadCatalogue,
  value,
  suggested = [],
  accepts = acceptsAll,
  busy,
  error,
  searchRef,
  removeLabel = 'Remove emoji',
  onSelect,
  onRemove,
}: BrowserEmojiPickerProps) {
  const id = useId();
  const scroll = useRef<HTMLDivElement>(null);
  const queuedJump = useRef<Group | null>(null);
  const queuedFocus = useRef<string | null>(null);
  const [groups, setGroups] = useState<EmojiEntry[][]>();
  const [loadError, setLoadError] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [query, setQuery] = useState('');
  const [category, setCategory] = useState<Group>(suggested.length ? 'Suggested' : 'Smileys');
  const [preferences, setPreferences] = useState(readPreferences);
  const [active, setActive] = useState(0);
  useEffect(() => {
    let mounted = true;
    void loadCatalogue().then(
      (result) => {
        if (mounted) setGroups(result);
      },
      () => {
        if (mounted) setLoadError(true);
      },
    );
    return () => {
      mounted = false;
    };
  }, [attempt, loadCatalogue]);

  const entries = useMemo(() => {
    const result = new Map<string, EmojiEntry>();
    for (const entry of groups?.flat() ?? []) {
      result.set(entry.emoji, entry);
      for (const variant of Object.values(entry.variants ?? {})) result.set(variant, entry);
    }
    return result;
  }, [groups]);
  const searching = query.trim().length > 0;
  const categories: Group[] = [
    ...(suggested.length ? ['Suggested' as const] : []),
    ...(preferences.recent.some(accepts) ? ['Recent' as const] : []),
    ...EMOJI_CATEGORIES,
  ];
  const collect = (group: GridGroup): EmojiEntry[] => {
    if (group === 'Emoji results') return searchEmoji(groups?.flat() ?? [], query);
    if (group === 'Suggested' || group === 'Recent') {
      return (group === 'Suggested' ? suggested : preferences.recent).map((emoji) => ({
        ...entries.get(emoji),
        emoji,
        name: entries.get(emoji)?.name ?? emoji,
        terms: '',
      }));
    }
    return groups?.[EMOJI_CATEGORIES.indexOf(group)] ?? [];
  };
  const sections = (searching ? ['Emoji results' as const] : categories).map((group) => ({
    group,
    visible: collect(group)
      .map((entry) => ({
        emoji: group === 'Recent' ? entry.emoji : withEmojiTone(entry, preferences.tone, accepts),
        name: entry.name,
      }))
      .filter(({ emoji }) => accepts(emoji)),
  }));
  const activeGroup = searching ? 'Emoji results' : category;
  const activeSize = sections.find(({ group }) => group === activeGroup)?.visible.length ?? 0;
  const sectionId = (group: GridGroup) => `${id}-${group.replaceAll(' ', '-')}`;
  const applyJump = (group: Group) => {
    const viewport = scroll.current;
    const section = viewport?.ownerDocument.getElementById(sectionId(group));
    if (viewport && section) {
      viewport.scrollTop +=
        section.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
    }
  };
  useLayoutEffect(() => {
    const pending = queuedJump.current;
    if (searching || pending === null) return;
    queuedJump.current = null;
    applyJump(pending);
  });
  useLayoutEffect(() => {
    const target = queuedFocus.current;
    if (target === null) return;
    queuedFocus.current = null;
    scroll.current?.ownerDocument.getElementById(target)?.focus();
  });
  const jump = (group: Group) => {
    setCategory(group);
    setActive(0);
    if (searching) {
      queuedJump.current = group;
      setQuery('');
    } else applyJump(group);
  };
  const updateQuery = (next: string) => {
    setQuery(next);
    setActive(0);
    if (scroll.current) scroll.current.scrollTop = 0;
    if (!next.trim()) setCategory(categories[0]!);
  };
  const scrollToChoice = (group: GridGroup, index: number, size: number, owner: Document) => {
    if (index < 0 || index >= size || busy) return;
    const target = `${sectionId(group)}-${index}`;
    const button = owner.getElementById(target);
    // Moving past the window mounts the destination as the next kept row.
    if (button) button.focus();
    else queuedFocus.current = target;
    setActive(index);
  };
  const browse = (
    event: KeyboardEvent<HTMLButtonElement>,
    group: GridGroup,
    index: number,
    size: number,
  ) => {
    let next: number;
    switch (event.key) {
      case 'ArrowLeft':
        next = index - 1;
        break;
      case 'ArrowRight':
        next = index + 1;
        break;
      case 'ArrowUp':
        next = index - COLUMNS;
        break;
      case 'ArrowDown':
        next = Math.min(index + COLUMNS, size - 1);
        break;
      case 'Home':
        next = index - (index % COLUMNS);
        break;
      case 'End':
        next = Math.min(index - (index % COLUMNS) + COLUMNS - 1, size - 1);
        break;
      default:
        return;
    }
    event.preventDefault();
    scrollToChoice(group, next, size, event.currentTarget.ownerDocument);
  };
  const choose = async (emoji: string) => {
    if ((await onSelect(emoji)) === false) return;
    const saved = readPreferences();
    const next = {
      tone: saved.tone,
      recent: [emoji, ...saved.recent.filter((item) => item !== emoji)].slice(0, RECENT_LIMIT),
    };
    writePreferences(next);
    setPreferences(next);
  };
  return (
    <div className="tmt-emoji-picker" aria-busy={busy || undefined}>
      <div className="tmt-emoji-picker-search">
        <div className="tmt-emoji-picker-field">
          <input
            ref={searchRef}
            type="search"
            aria-label="Search emoji"
            placeholder="Search emoji"
            value={query}
            onChange={(event) => updateQuery(event.currentTarget.value)}
            onKeyDown={(event) => {
              if (event.key === 'ArrowDown' && activeSize) {
                event.preventDefault();
                scrollToChoice(
                  activeGroup,
                  Math.min(active, activeSize - 1),
                  activeSize,
                  event.currentTarget.ownerDocument,
                );
              }
            }}
          />
          {query && (
            <button
              type="button"
              aria-label="Clear search"
              onClick={(event) => {
                const input = event.currentTarget.previousElementSibling as HTMLInputElement;
                updateQuery('');
                input.focus();
              }}
            >
              <X aria-hidden="true" />
            </button>
          )}
        </div>
        <Select
          value={String(preferences.tone)}
          onValueChange={(value) => {
            const next = { ...preferences, tone: Number(value) };
            setPreferences(next);
            writePreferences(next);
          }}
        >
          <SelectTrigger
            aria-label={`Skin tone: ${TONE_NAMES[preferences.tone]}`}
            className="tmt-emoji-picker-tone"
          >
            <SelectValue>
              <span aria-hidden="true">{SWATCHES[preferences.tone]}</span>
              <span className="tmt-emoji-picker-tone-name">{TONE_NAMES[preferences.tone]}</span>
            </SelectValue>
          </SelectTrigger>
          <SelectContent aria-label="Skin tones">
            {SWATCHES.map((swatch, tone) => (
              <SelectItem key={swatch} value={String(tone)}>
                {swatch} {TONE_NAMES[tone]}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <TooltipProvider delayDuration={350}>
        <div className="tmt-emoji-picker-categories" role="group" aria-label="Emoji categories">
          {categories.map((group) => {
            const Icon = CATEGORY_ICON[group];
            return (
              <Tooltip key={group}>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    aria-label={group}
                    aria-current={!searching && group === category ? 'true' : undefined}
                    onClick={() => jump(group)}
                  >
                    <Icon aria-hidden="true" />
                  </button>
                </TooltipTrigger>
                <TooltipContent>{group}</TooltipContent>
              </Tooltip>
            );
          })}
        </div>
      </TooltipProvider>
      <div className="tmt-emoji-picker-scroll" ref={scroll}>
        {loadError && (
          <div role="status">
            Emoji catalogue couldn’t load.{' '}
            <button
              type="button"
              onClick={() => {
                setLoadError(false);
                setAttempt(attempt + 1);
              }}
            >
              Retry
            </button>
          </div>
        )}
        {!groups && !loadError && <p role="status">Loading emoji…</p>}
        {sections.map(({ group, visible }) => (
          <section id={sectionId(group)} aria-labelledby={`${sectionId(group)}-label`} key={group}>
            <div className="tmt-emoji-picker-heading" id={`${sectionId(group)}-label`}>
              {group}
            </div>
            {groups && !visible.length && group === 'Emoji results' && (
              <p role="status">No emoji found.</p>
            )}
            {visible.length > 0 && (
              <EmojiGrid
                label={`${sectionId(group)}-label`}
                count={Math.ceil(visible.length / COLUMNS)}
                active={group === activeGroup ? Math.min(active, visible.length - 1) : undefined}
              >
                {(row) =>
                  visible
                    .slice(row * COLUMNS, (row + 1) * COLUMNS)
                    .map(({ emoji, name }, column) => {
                      const index = row * COLUMNS + column;
                      return (
                        <div role="gridcell" key={emoji} aria-selected={emoji === value}>
                          <button
                            id={`${sectionId(group)}-${index}`}
                            type="button"
                            title={name}
                            aria-label={name === emoji ? emoji : `${emoji} ${name}`}
                            disabled={busy}
                            tabIndex={
                              group === activeGroup &&
                              index === Math.min(active, visible.length - 1)
                                ? 0
                                : -1
                            }
                            onFocus={() => {
                              if (group !== 'Emoji results') setCategory(group);
                              setActive(index);
                            }}
                            onKeyDown={(event) => browse(event, group, index, visible.length)}
                            onClick={() => void choose(emoji)}
                          >
                            {emoji}
                          </button>
                        </div>
                      );
                    })
                }
              </EmojiGrid>
            )}
          </section>
        ))}
      </div>
      {error !== undefined && (
        <p className="tmt-emoji-picker-error" role="alert">
          {error}
        </p>
      )}
      {value && onRemove && (
        <BrowserAction
          type="button"
          variant="text"
          presentation="compact"
          label={removeLabel}
          disabled={busy}
          onActivate={onRemove}
        />
      )}
    </div>
  );
}
