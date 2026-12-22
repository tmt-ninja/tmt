/** Where an agent's locked blocks are on the page (#8722). Pure geometry: the layer measures, this joins. */
export interface FrameBox {
  left: number;
  top: number;
  width: number;
  height: number;
}
/** One frame: the blocks it covers, in page order, and the box around them. */
export interface LockFrame {
  readonly blocks: readonly HTMLElement[];
  readonly box: FrameBox;
}

const usable = ({ left, top, width, height }: FrameBox) =>
  [left, top, width, height].every(Number.isFinite) && width > 0 && height > 0;

function join(boxes: readonly FrameBox[]): FrameBox {
  const left = Math.min(...boxes.map((box) => box.left));
  const top = Math.min(...boxes.map((box) => box.top));
  return {
    left,
    top,
    width: Math.max(...boxes.map((box) => box.left + box.width)) - left,
    height: Math.max(...boxes.map((box) => box.top + box.height)) - top,
  };
}

/** The page's blocks that `ids` lock, without those inside another locked block, in runs: two
 * blocks are in one run when they are neighbours in the same container. */
export function lockedRuns(page: ParentNode, ids: ReadonlySet<string>): HTMLElement[][] {
  const runs: HTMLElement[][] = [];
  const last = new Map<Element | null, HTMLElement[] | undefined>();
  for (const block of page.querySelectorAll<HTMLElement>('[data-block-id]')) {
    const container = block.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
    let outer = container;
    while (outer && !ids.has(outer.dataset.blockId!))
      outer = outer.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
    if (outer) continue;
    let run: HTMLElement[] | undefined;
    if (ids.has(block.dataset.blockId!)) {
      run = last.get(container);
      if (run) run.push(block);
      else runs.push((run = [block]));
    }
    last.set(container, run);
  }
  return runs;
}

/** Closer than this, two pictures have no other block between them. */
const PICTURE_GAP = 40;

/** The parts of a frame that show pictures, from top to bottom. The frame's tint leaves them out, so it
 * does not change their colours. A block is left out whole: a picture can scroll inside it. The space
 * between two neighbouring pictures is left out too, or it would be a stripe. */
export function pictureBands(
  blocks: readonly HTMLElement[],
  measure: (block: HTMLElement) => FrameBox,
): { top: number; bottom: number }[] {
  const own = new Set<HTMLElement>();
  for (const block of blocks)
    for (const picture of block.querySelectorAll('img, iframe, canvas, video, .structured-diagram'))
      own.add(picture.closest<HTMLElement>('[data-block-id]')!);
  const bands: { top: number; bottom: number }[] = [];
  for (const { top, height } of [...own]
    .map(measure)
    .filter(usable)
    .sort((a, b) => a.top - b.top)) {
    const last = bands.at(-1);
    if (last && top - last.bottom < PICTURE_GAP) last.bottom = Math.max(last.bottom, top + height);
    else bands.push({ top, bottom: top + height });
  }
  return bands;
}

/** One frame for each run. A block that is not drawn has no box and no frame; when the boxes that are
 * left cannot be joined, each block gets its own frame. */
export function lockFrames(
  runs: readonly (readonly HTMLElement[])[],
  measure: (block: HTMLElement) => FrameBox,
): LockFrame[] {
  return runs.flatMap((run) => {
    const drawn = run.flatMap((block) => {
      const box = measure(block);
      return usable(box) ? [{ block, box }] : [];
    });
    if (!drawn.length) return [];
    // Side by side blocks are neighbours too, but one box around them could cover a third one.
    const stacked = drawn.every(
      ({ box }, index) => index === 0 || box.top >= drawn[index - 1]!.box.top,
    );
    const box = join(drawn.map((row) => row.box));
    return stacked && usable(box)
      ? [{ blocks: drawn.map((row) => row.block), box }]
      : drawn.map((row) => ({ blocks: [row.block], box: row.box }));
  });
}
