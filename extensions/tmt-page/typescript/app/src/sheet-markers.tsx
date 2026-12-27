import type { SelectionRect } from './renderer.js';
import { text } from './strings.js';

interface SheetThread {
  readonly id: string;
  readonly ordinal: number;
  readonly selector: { readonly exact?: string };
}
const SIZE = 24;

/** The comment markers of a page that is a sheet of its own (#9003): beside the sheet, each level with
 * its passage's last line. As in the render frame, threads closer than one marker share a `+n`. */
export function SheetMarkers({
  threads,
  places,
  selected,
  onOpen,
  onOpenList,
}: {
  threads: readonly SheetThread[];
  /** Where each thread's passage ends, in the frame. */
  places: ReadonlyMap<string, SelectionRect>;
  selected: string | null;
  onOpen(id: string): void;
  onOpenList(id: string): void;
}) {
  const lines = threads
    .flatMap((thread) => {
      const rect = places.get(thread.id);
      return rect ? [{ thread, middle: rect.y + rect.height / 2 }] : [];
    })
    .sort((a, b) => a.middle - b.middle || a.thread.ordinal - b.thread.ordinal);
  const groups: { middle: number; threads: SheetThread[] }[] = [];
  for (const { thread, middle } of lines) {
    const group = groups.at(-1);
    if (group && middle - group.middle < SIZE + 4) group.threads.push(thread);
    else groups.push({ middle, threads: [thread] });
  }
  return (
    <div className="sheet-markers">
      {groups.map(({ middle, threads: [first, ...more] }) => {
        const title = more.length
          ? text.sheetMarker.threads([first!, ...more].map(({ ordinal }) => ordinal))
          : text.sheetMarker.thread(first!.ordinal, first!.selector.exact?.slice(0, 80) ?? '');
        return (
          <button
            key={first!.id}
            type="button"
            className="annotation-number"
            data-sheet-marker={first!.id}
            data-colab-thread={more.length ? undefined : first!.id}
            data-colab-group={more.length ? more.length + 1 : undefined}
            data-colab-selected={
              [first!, ...more].some(({ id }) => id === selected) ? '' : undefined
            }
            style={{ top: Math.max(4, middle - SIZE / 2) }}
            title={title}
            aria-label={
              more.length ? text.sheetMarker.openList(title) : text.sheetMarker.open(title)
            }
            onClick={() => (more.length ? onOpenList : onOpen)(first!.id)}
          >
            {more.length ? `+${more.length + 1}` : first!.ordinal}
          </button>
        );
      })}
    </div>
  );
}
