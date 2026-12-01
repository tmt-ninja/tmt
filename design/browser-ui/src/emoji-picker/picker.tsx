import { useEffect, useId, useMemo, useState, type KeyboardEvent, type Ref } from 'react';
import { BrowserAction } from '../action.js';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../ui/select.js';
import { EMOJI_CATEGORIES, searchEmoji, withEmojiTone, type EmojiEntry } from './model.js';
import './emoji-picker.css';

const STORAGE_KEY = 'tmt-ui-emoji-picker-v1';
const RECENT_LIMIT = 24;
const COLUMNS = 8;

type Preferences = { recent: string[]; tone: number };
type Group = 'Suggested' | 'Recent' | (typeof EMOJI_CATEGORIES)[number];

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
  const categoryEntries = groups?.[EMOJI_CATEGORIES.findIndex((group) => group === category)] ?? [];
  const choices = searching
    ? searchEmoji(groups?.flat() ?? [], query)
    : category === 'Suggested' || category === 'Recent'
      ? (category === 'Suggested' ? suggested : preferences.recent).map((emoji) => ({
          ...entries.get(emoji),
          emoji,
          name: entries.get(emoji)?.name ?? emoji,
          terms: '',
        }))
      : categoryEntries;
  const visible = choices
    .map((entry) => ({
      emoji:
        category === 'Recent' && !searching
          ? entry.emoji
          : withEmojiTone(entry, preferences.tone, accepts),
      name: entry.name,
    }))
    .filter(({ emoji }) => accepts(emoji));
  const current = Math.min(active, visible.length - 1);
  const scrollToChoice = (index: number, owner: Document) => {
    if (index < 0 || index >= visible.length || busy) return;
    setActive(index);
    owner.getElementById(`${id}-${index}`)?.focus();
  };
  const browse = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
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
        next = Math.min(index + COLUMNS, visible.length - 1);
        break;
      case 'Home':
        next = index - (index % COLUMNS);
        break;
      case 'End':
        next = Math.min(index - (index % COLUMNS) + COLUMNS - 1, visible.length - 1);
        break;
      default:
        return;
    }
    event.preventDefault();
    scrollToChoice(next, event.currentTarget.ownerDocument);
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
  const categories: Group[] = [
    ...(suggested.length ? ['Suggested' as const] : []),
    'Recent',
    ...EMOJI_CATEGORIES,
  ];

  return (
    <div className="tmt-emoji-picker" aria-busy={busy || undefined}>
      <div className="tmt-emoji-picker-search">
        <input
          ref={searchRef}
          type="search"
          aria-label="Search emoji"
          placeholder="Search emoji"
          value={query}
          onChange={(event) => {
            setQuery(event.currentTarget.value);
            setActive(0);
          }}
          onKeyDown={(event) => {
            if (event.key === 'ArrowDown' && visible.length) {
              event.preventDefault();
              scrollToChoice(current, event.currentTarget.ownerDocument);
            }
          }}
        />
        <Select
          value={String(preferences.tone)}
          onValueChange={(value) => {
            const next = { ...preferences, tone: Number(value) };
            setPreferences(next);
            writePreferences(next);
          }}
        >
          <SelectTrigger aria-label="Skin tone">
            <SelectValue />
          </SelectTrigger>
          <SelectContent aria-label="Skin tones">
            {SWATCHES.map((swatch, tone) => (
              <SelectItem key={swatch} value={String(tone)}>
                {swatch}{' '}
                {tone === 0
                  ? 'Default'
                  : ['Light', 'Medium-light', 'Medium', 'Medium-dark', 'Dark'][tone - 1]}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <div className="tmt-emoji-picker-categories" role="group" aria-label="Emoji categories">
        {categories.map((group) => (
          <button
            key={group}
            type="button"
            aria-pressed={!searching && group === category}
            onClick={() => {
              setCategory(group);
              setQuery('');
              setActive(0);
            }}
          >
            {group}
          </button>
        ))}
      </div>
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
      {!groups && !loadError && (searching || category !== 'Suggested') && (
        <p role="status">Loading emoji…</p>
      )}
      {groups && visible.length === 0 && (
        <p role="status">{searching ? 'No emoji found.' : 'No recent emoji.'}</p>
      )}
      {visible.length > 0 && (
        <div
          className="tmt-emoji-picker-grid"
          role="grid"
          aria-label={searching ? 'Emoji results' : category}
          key={searching ? 'search' : category}
        >
          {Array.from({ length: Math.ceil(visible.length / COLUMNS) }, (_, row) => (
            <div className="tmt-emoji-picker-row" role="row" key={row}>
              {visible.slice(row * COLUMNS, (row + 1) * COLUMNS).map(({ emoji, name }, column) => {
                const index = row * COLUMNS + column;
                return (
                  <div role="gridcell" key={emoji} aria-selected={emoji === value}>
                    <button
                      id={`${id}-${index}`}
                      type="button"
                      title={name}
                      aria-label={name === emoji ? emoji : `${emoji} ${name}`}
                      disabled={busy}
                      tabIndex={index === current ? 0 : -1}
                      onFocus={() => setActive(index)}
                      onKeyDown={(event) => browse(event, index)}
                      onClick={() => void choose(emoji)}
                    >
                      {emoji}
                    </button>
                  </div>
                );
              })}
            </div>
          ))}
        </div>
      )}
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
