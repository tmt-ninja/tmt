import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import {
  INLINE_SLOT_LIMIT,
  INLINE_SLOT_HEIGHT,
  type AnchorPosition,
  type InlineSlot,
  type RenderState,
  type mountRenderer,
} from './renderer.js';

/** The newest places. A card that only moves is told here, so that a moving page draws again nothing
 * but its cards' boxes, not the page around them and its Chat (#9245). */
export class SlotPlaces {
  #slots: readonly AnchorPosition[] = [];
  readonly #listeners = new Set<() => void>();
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };
  get(id: string) {
    return this.#slots.find((slot) => slot.id === id);
  }
  set(slots: readonly AnchorPosition[], moved: boolean) {
    this.#slots = slots;
    if (moved) for (const listener of this.#listeners) listener();
  }
}

/** One measurement batch owns inline block spacers; layers cannot overwrite siblings. */
export function useInlineSlots({
  renderer,
  host,
  state,
  contentRevision,
  source,
  identity,
}: {
  renderer: RefObject<Awaited<ReturnType<typeof mountRenderer>> | null>;
  host: RefObject<HTMLDivElement | null>;
  state: RenderState | 'loading';
  /** Counts sources the open frame applied in place (#5022): each one measures again. */
  contentRevision: number;
  source: string;
  identity: string;
}) {
  const [positions, setPositions] = useState<AnchorPosition[]>([]);
  const [places] = useState(() => new SlotPlaces());
  const onSlots = useCallback(
    (slots: AnchorPosition[], moved = false) => {
      places.set(slots, moved);
      if (!moved) setPositions(slots);
    },
    [places],
  );
  const [readingIds, setReadingIds] = useState<ReadonlySet<string>>(new Set());
  const current = useRef({ renderer, host });
  current.current = { renderer, host };
  useEffect(() => {
    if (state !== 'ready') return;
    const scope = current.current.host.current?.parentElement;
    const nodes = [...(scope?.querySelectorAll<HTMLElement>('[data-inline-slot]') ?? [])];
    // A chip-form group keeps its separate measured chip and panel.
    const chips = new Map(
      [...(scope?.querySelectorAll<HTMLElement>('[data-inline-chip]') ?? [])].map((node) => [
        node.dataset.inlineChip!,
        node,
      ]),
    );
    // Preserve every existing control and its order. New reading bands can use only the
    // remaining budget, never a colliding ID or a slot belonging to a sibling layer.
    const ordinary = nodes.filter(
      (node, index) =>
        !node.hasAttribute('data-inline-reading') &&
        nodes.findIndex(
          (other) =>
            !other.hasAttribute('data-inline-reading') &&
            other.dataset.inlineSlot === node.dataset.inlineSlot,
        ) === index,
    );
    const occupied = new Set(ordinary.map((node) => node.dataset.inlineSlot));
    const reading = nodes
      .filter(
        (node, index) =>
          node.hasAttribute('data-inline-reading') &&
          !occupied.has(node.dataset.inlineSlot) &&
          nodes.findIndex(
            (other) =>
              other.hasAttribute('data-inline-reading') &&
              other.dataset.inlineSlot === node.dataset.inlineSlot,
          ) === index,
      )
      .slice(0, Math.max(0, INLINE_SLOT_LIMIT - ordinary.length));
    const admitted = [...ordinary, ...reading];
    const ids = reading.map((node) => node.dataset.inlineSlot!);
    setReadingIds((previous) =>
      previous.size === ids.length && ids.every((id) => previous.has(id)) ? previous : new Set(ids),
    );
    let frame: number | undefined;
    let previous = '';
    const measured = new Map<string, InlineSlot>();
    const measure = () => {
      frame = undefined;
      const heights = admitted.map((node): InlineSlot => {
        const id = node.dataset.inlineSlot!;
        const gap = [...node.querySelectorAll<HTMLElement>('.question-description-space')].find(
          (gap) => !gap.closest('[hidden]'),
        );
        // display:none keeps the mounted draft but has no measurable box. Retain its
        // request so the frame can report the same slot visible when details reopens.
        if (node.style.display === 'none')
          return (
            measured.get(id) ?? {
              id,
              height: 0,
              ...(chips.has(id) ? { chip: { width: 1, height: 1 } } : gap ? { before: 0 } : {}),
            }
          );
        const box = node.getBoundingClientRect();
        const chip = chips.get(node.dataset.inlineSlot!)?.getBoundingClientRect();
        if (chip)
          return {
            id: node.dataset.inlineSlot!,
            height: Math.min(INLINE_SLOT_HEIGHT, Math.ceil(box.height)),
            chip: { width: Math.ceil(chip.width), height: Math.ceil(chip.height) },
          };
        if (!gap)
          return {
            id: node.dataset.inlineSlot!,
            height: Math.min(INLINE_SLOT_HEIGHT, Math.ceil(box.height)),
          };
        const description = gap.getBoundingClientRect();
        return {
          id: node.dataset.inlineSlot!,
          before: Math.min(INLINE_SLOT_HEIGHT, Math.max(0, Math.ceil(description.top - box.top))),
          height: Math.min(
            INLINE_SLOT_HEIGHT,
            Math.max(0, Math.ceil(box.bottom - description.bottom)),
          ),
        };
      });
      heights.forEach((slot) => measured.set(slot.id, slot));
      const next = JSON.stringify(heights);
      if (next !== previous) {
        previous = next;
        current.current.renderer.current?.slots(heights);
      }
    };
    const observer = new ResizeObserver(() => {
      if (frame === undefined) frame = requestAnimationFrame(measure);
    });
    nodes.forEach((node) => observer.observe(node));
    chips.forEach((node) => observer.observe(node));
    measure();
    return () => {
      observer.disconnect();
      if (frame !== undefined) cancelAnimationFrame(frame);
    };
  }, [state, contentRevision, source, identity]);
  return { positions, places, onSlots, readingIds };
}
