/** Where an agent's locked blocks are on the page (#8722). Pure geometry: the layer measures, this joins. */
export interface FrameBox {
  left: number;
  top: number;
  width: number;
  height: number;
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

/** So many free blocks between two locked ones still leave one region. */
const FREE_BETWEEN = 2;

/** The page's blocks in `ids`, without those inside another such block, in regions (#8818): two
 * blocks of one container are in one region when at most two others are between them. */
export function lockedRegions(page: ParentNode, ids: ReadonlySet<string>): HTMLElement[][] {
  const regions: HTMLElement[][] = [];
  const last = new Map<Element | null, { region: HTMLElement[]; free: number }>();
  for (const block of page.querySelectorAll<HTMLElement>('[data-block-id]')) {
    const container = block.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
    let outer = container;
    while (outer && !ids.has(outer.dataset.blockId!))
      outer = outer.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
    if (outer) continue;
    const open = last.get(container);
    if (!ids.has(block.dataset.blockId!)) {
      if (open) open.free++;
    } else if (open && open.free <= FREE_BETWEEN) {
      open.region.push(block);
      open.free = 0;
    } else {
      const region = [block];
      regions.push(region);
      last.set(container, { region, free: 0 });
    }
  }
  return regions;
}

/** The block is in the region: one of its blocks, inside one, or between two of them. */
export function inRegion(region: readonly HTMLElement[], block: HTMLElement): boolean {
  const [first, last] = [region[0]!, region.at(-1)!];
  return (
    last.contains(block) ||
    first.contains(block) ||
    Boolean(
      first.compareDocumentPosition(block) & Node.DOCUMENT_POSITION_FOLLOWING &&
      block.compareDocumentPosition(last) & Node.DOCUMENT_POSITION_FOLLOWING,
    )
  );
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

/** The one box around a region. A block that is not drawn has no box; a region without any has none. */
export function regionBox(
  region: readonly HTMLElement[],
  measure: (block: HTMLElement) => FrameBox,
): FrameBox | undefined {
  const boxes = region.map(measure).filter(usable);
  return boxes.length ? join(boxes) : undefined;
}
