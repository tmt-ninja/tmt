import { useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { ChevronRight } from 'lucide-react';
import { BrowserAvatar } from './avatar.js';
import { browserUiClasses } from './static.js';

/** Its own entry (`tree.css`), like the blocks: the shared stylesheet carries none of it. */
const c = {
  tree: 'tmt-ui-tree',
  treeFilter: 'tmt-ui-tree-filter',
  treeFilterCount: 'tmt-ui-tree-filter-count',
  treeList: 'tmt-ui-tree-list',
  treeRow: 'tmt-ui-tree-row',
  treeChevron: 'tmt-ui-tree-chevron',
  treeLabel: 'tmt-ui-tree-label',
  treeCount: 'tmt-ui-tree-count',
  visuallyHidden: browserUiClasses.visuallyHidden,
} as const;

/** One row of a tree, in depth-first order: a row's depth is one more than its parent's. */
export interface BrowserTreeRow {
  id: string;
  label: string;
  depth: number;
  /** An agent's row carries the agent mark. */
  agent?: boolean;
  /** Needs-you count for the row and everyone below it; zero is hidden. */
  count?: number;
  /** The row's tooltip, such as the page title a team row stands for. */
  note?: string;
}

export interface BrowserTreeProps {
  rows: readonly BrowserTreeRow[];
  /** The tree's accessible name. */
  label: string;
  /** The current row; its parents start open. */
  current?: string;
  /** Rows open at first; the reader opens and folds the rest. */
  open?: readonly string[];
  /** Draws a filter field once the tree has this many rows. */
  filterFrom?: number;
  filterLabel?: string;
}

/**
 * A tree of rows that fold (#7522), such as the teams and their agents in the capsule menu: Up and
 * Down move, Right opens a row and then enters it, Left folds it and then goes to its parent. A
 * filter keeps the rows whose label matches and every parent of one.
 */
export function BrowserTree({
  rows,
  label,
  current,
  open,
  filterFrom,
  filterLabel = 'Filter',
}: BrowserTreeProps) {
  const shape = useMemo(() => {
    const parent: (number | undefined)[] = [];
    const stack: number[] = [];
    rows.forEach((row, index) => {
      stack.length = Math.min(row.depth, stack.length);
      parent.push(stack.at(-1));
      stack.push(index);
    });
    const branch = rows.map((row, index) => (rows[index + 1]?.depth ?? -1) > row.depth);
    return { parent, branch };
  }, [rows]);
  const above = (index: number) => {
    const ids: string[] = [];
    for (let at = shape.parent[index]; at !== undefined; at = shape.parent[at])
      ids.push(rows[at]!.id);
    return ids;
  };
  const [opened, setOpened] = useState(() => {
    const start = new Set(open);
    const at = rows.findIndex((row) => row.id === current);
    if (at >= 0) for (const id of above(at)) start.add(id);
    return start;
  });
  const [query, setQuery] = useState('');
  const [focused, setFocused] = useState(current ?? rows[0]?.id);
  const list = useRef<HTMLUListElement>(null);
  const needle = query.trim().toLowerCase();
  const visible = useMemo(() => {
    if (needle) {
      const keep = new Set<number>();
      rows.forEach((row, index) => {
        if (!row.label.toLowerCase().includes(needle)) return;
        keep.add(index);
        for (let at = shape.parent[index]; at !== undefined; at = shape.parent[at]) keep.add(at);
      });
      return rows.flatMap((_, index) => (keep.has(index) ? [index] : []));
    }
    return rows.flatMap((_, index) => {
      for (let at = shape.parent[index]; at !== undefined; at = shape.parent[at])
        if (!opened.has(rows[at]!.id)) return [];
      return [index];
    });
  }, [rows, shape, opened, needle]);
  const expanded = (index: number) => Boolean(needle) || opened.has(rows[index]!.id);
  const toggle = (id: string) =>
    setOpened((before) => {
      const next = new Set(before);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const focus = (id: string | undefined) => {
    if (id === undefined) return;
    setFocused(id);
    [...(list.current?.querySelectorAll<HTMLElement>('[data-tree-row]') ?? [])]
      .find((row) => row.dataset.treeRow === id)
      ?.focus();
  };
  const keydown = (event: KeyboardEvent<HTMLUListElement>) => {
    const position = visible.findIndex((index) => rows[index]!.id === focused);
    const index = visible[position];
    if (index === undefined) return;
    const row = rows[index]!;
    let next: string | undefined;
    if (event.key === 'ArrowDown') next = rows[visible[position + 1] ?? index]!.id;
    else if (event.key === 'ArrowUp') next = rows[visible[position - 1] ?? index]!.id;
    else if (event.key === 'Home') next = rows[visible[0]!]!.id;
    else if (event.key === 'End') next = rows[visible.at(-1)!]!.id;
    else if (event.key === 'ArrowRight' && shape.branch[index]) {
      const child = visible[position + 1];
      if (!expanded(index)) toggle(row.id);
      else if (child !== undefined && shape.parent[child] === index) next = rows[child]!.id;
    } else if (event.key === 'ArrowLeft') {
      if (shape.branch[index] && expanded(index) && !needle) toggle(row.id);
      else next = rows[shape.parent[index] ?? index]!.id;
    } else if ((event.key === 'Enter' || event.key === ' ') && shape.branch[index] && !needle)
      toggle(row.id);
    else return;
    event.preventDefault();
    focus(next);
  };
  const tabbable = visible.some((index) => rows[index]!.id === focused)
    ? focused
    : rows[visible[0] ?? -1]?.id;
  return (
    <div className={c.tree}>
      {filterFrom !== undefined && rows.length >= filterFrom && (
        <div className={c.treeFilter}>
          <input
            type="search"
            aria-label={filterLabel}
            placeholder={filterLabel}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'ArrowDown') {
                event.preventDefault();
                focus(rows[visible[0] ?? -1]?.id);
              }
            }}
          />
          {needle && (
            <span className={c.treeFilterCount} aria-live="polite">
              {visible.length} of {rows.length}
            </span>
          )}
        </div>
      )}
      <ul className={c.treeList} role="tree" aria-label={label} ref={list} onKeyDown={keydown}>
        {visible.map((index) => {
          const row = rows[index]!;
          const branch = shape.branch[index]!;
          return (
            <li
              key={row.id}
              className={c.treeRow}
              role="treeitem"
              data-tree-row={row.id}
              aria-level={row.depth + 1}
              aria-expanded={branch ? expanded(index) : undefined}
              aria-selected={row.id === current}
              aria-description={row.note}
              title={row.note}
              tabIndex={row.id === tabbable ? 0 : -1}
              style={{
                paddingInlineStart: `calc(var(--tmt-ui-space-xs) + ${row.depth} * var(--tmt-ui-space-l))`,
              }}
              onFocus={() => setFocused(row.id)}
            >
              {branch ? (
                <ChevronRight
                  className={c.treeChevron}
                  aria-hidden="true"
                  onClick={() => !needle && toggle(row.id)}
                />
              ) : (
                <span className={c.treeChevron} aria-hidden="true" />
              )}
              {row.agent && <BrowserAvatar name={row.label} kind="agent" size="s" decorative />}
              <span className={c.treeLabel}>{row.label}</span>
              {row.count ? (
                <span className={c.treeCount}>
                  <span className="tmt-ui-attention-dot" aria-hidden="true" />
                  {row.count}
                  <span className={c.visuallyHidden}>
                    {row.count === 1 ? ' needs you' : ' need you'}
                  </span>
                </span>
              ) : null}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
