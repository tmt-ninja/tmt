// The drawing surface (#9466): the component, without its own menus, library and web embeds. This
// module and all it imports load when a board is opened, never with a page.
import '@excalidraw/excalidraw/index.css';
import './board.css';
import {
  CaptureUpdateAction,
  Excalidraw,
  exportToBlob,
  exportToCanvas,
} from '@excalidraw/excalidraw';
import type { ExcalidrawElement, FileId } from '@excalidraw/excalidraw/element/types';
import type {
  BinaryFileData,
  BinaryFiles,
  ExcalidrawImperativeAPI,
} from '@excalidraw/excalidraw/types';
import { useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKey } from 'react';
import {
  BoardTools,
  KeyList,
  MENU_ICONS,
  MenuRow,
  StyleBar,
  type Selected,
  type Tool,
} from './bars.js';
import { drawable, takeDrawing } from './draw-on.js';
import { closedKey, isWriting, physicalKey } from './keys.js';
import {
  pictureBlob,
  pictureSize,
  pictureUrl,
  smallPicture,
  withoutAddresses,
} from './pictures.js';
import { placeFor, reveal, type Box, type Lying } from './place.js';
import { type Item } from './record.js';
import { afterBoth, drawBoard, editScene, followScene, lineStyle, toneNotes } from './scene.js';
import {
  boardAreas,
  keepBoard,
  parseBoard,
  tidyItems,
  type Area,
  type Board,
  readBoard,
  COLORS,
  type BoardEdit,
  type BoardItem,
  type Color,
  type Place,
} from './structure.js';

/** Where the person looks: kept in this browser, and with each message that carries it. */
export interface BoardView {
  readonly x: number;
  readonly y: number;
  readonly zoom: number;
}
/** Where a board's pictures are kept. Both fail with a reason to show. */
export interface Pictures {
  add(file: Blob): Promise<string>;
  read(id: string): Promise<Blob>;
  /** Settles once a picture, and what shows it, is with the board or refused. */
  storing(stored: Promise<void>): void;
  /** What shows a picture that was stored after this drawing had gone. */
  late(items: readonly BoardItem[]): void;
}
export interface BoardPicture {
  readonly picture: Blob;
  readonly structure: Board;
  readonly view: BoardView;
}
export interface BoardHandle {
  /** The whole board, or what is selected with the words and arrows that belong to it. */
  give(selected?: boolean): Promise<BoardPicture>;
  /** Each returns what takes it back: only what it changed, whatever a person drew since. */
  edit(edit: BoardEdit): () => void;
  /** Go to an empty place beside what is there. */
  area(): void;
  /** Look at a part of the board. */
  show(at: Place): void;
  /** How many items are selected, and the areas with a small picture of each. */
  selected(): number;
  /** The board as it is kept, and a drawing made from such items alone. */
  items(): Board;
  draw(board: Board): void;
  areas(): Promise<(Area & { readonly picture: string })[]>;
  /** Whether Escape still has something to end on the board itself. */
  busy(): boolean;
  /** What an empty board begins with. It is not a step to undo. */
  start(item: BoardItem): void;
  replace(board: unknown): () => void;
  /** Put a picture into an empty place and look at it, or with its middle at a place in the window. */
  picture(
    file: Blob,
    name: string,
    size: readonly [number, number],
    middle?: readonly [number, number],
  ): Promise<void>;
  look(view: BoardView): void;
  /** The board stands somewhere else in the window. */
  moved(): void;
  /** Gives the keys to the board, after a button beside it was pressed. */
  focus(): void;
  /** Somebody else changed the board, or the serve did not take a change. */
  follow(before: ReadonlyMap<string, BoardItem>, after: ReadonlyMap<string, BoardItem>): void;
  /** Hands over what is drawn now, finished or not: the board is about to go. */
  flush(): void;
  /** Where an item stands on the surface now, in its pixels. */
  where(id: string): Place | undefined;
}

/** Between two areas, wide enough to tell them apart (`boardAreas`). */
const GAP = 260;

/** The first point of a line is its place, and the others can lie on any side of it. */
const reachOf = (one: ExcalidrawElement) => {
  let points: readonly (readonly number[])[] =
    'points' in one
      ? one.points
      : [
          [0, 0],
          [one.width, one.height],
        ];
  const { angle } = one;
  if (angle) {
    // It is turned about the middle of its box, so all corners of a box count.
    const [left, top] = [
      Math.min(...points.map(([x]) => x)),
      Math.min(...points.map(([, y]) => y)),
    ];
    const [right, bottom] = [
      Math.max(...points.map(([x]) => x)),
      Math.max(...points.map(([, y]) => y)),
    ];
    const [middle, half] = [(left + right) / 2, (top + bottom) / 2];
    const corners =
      'points' in one
        ? points
        : [
            [left, top],
            [right, top],
            [right, bottom],
            [left, bottom],
          ];
    points = corners.map(([x, y]) => [
      middle + (x! - middle) * Math.cos(angle) - (y! - half) * Math.sin(angle),
      half + (x! - middle) * Math.sin(angle) + (y! - half) * Math.cos(angle),
    ]);
  }
  const xs = points.map(([x]) => one.x + x!);
  const ys = points.map(([, y]) => one.y + y!);
  return {
    left: Math.min(...xs),
    top: Math.min(...ys),
    right: Math.max(...xs),
    bottom: Math.max(...ys),
  };
};
const bounds = (elements: readonly ExcalidrawElement[]) => {
  const all = elements.map(reachOf);
  if (!all.length) return { left: 0, top: 0, right: -GAP, bottom: 0 };
  return {
    left: Math.min(...all.map(({ left }) => left)),
    top: Math.min(...all.map(({ top }) => top)),
    right: Math.max(...all.map(({ right }) => right)),
    bottom: Math.max(...all.map(({ bottom }) => bottom)),
  };
};

const lying = (one: ExcalidrawElement): Lying => ({
  ...reachOf(one),
  is:
    one.type === 'text'
      ? 'words'
      : one.type === 'arrow' || one.type === 'line' || one.type === 'freedraw'
        ? 'line'
        : one.type === 'image'
          ? 'picture'
          : 'thing',
});
/** What the person sees of the board, without its edge and the tools at its foot. */
const viewOf = (api: ExcalidrawImperativeAPI): Box => {
  const { scrollX, scrollY, zoom, width, height } = api.getAppState();
  return {
    left: 12 / zoom.value - scrollX,
    top: 12 / zoom.value - scrollY,
    right: (width - 12) / zoom.value - scrollX,
    bottom: (height - 76) / zoom.value - scrollY,
  };
};
/** Where the view has to go to show this, when it does not yet. */
const follow = (api: ExcalidrawImperativeAPI, box: Box) => {
  const [across, down] = reveal(box, viewOf(api));
  const { scrollX, scrollY } = api.getAppState();
  return across || down ? { scrollX: scrollX - across, scrollY: scrollY - down } : {};
};

/** What is selected and still there: the component keeps the ids of things that have gone. */
const chosen = (api: ExcalidrawImperativeAPI) => {
  const { selectedElementIds: ids } = api.getAppState();
  return api.getSceneElements().filter(({ id }) => ids[id]);
};

const render = (elements: readonly ExcalidrawElement[], files: BinaryFiles, dark: boolean) =>
  exportToBlob({
    elements: elements as never,
    files,
    mimeType: 'image/png',
    exportPadding: 24,
    maxWidthOrHeight: 1600,
    appState: {
      exportBackground: true,
      // The component turns it over in the dark: this gives the board's own dark ground.
      viewBackgroundColor: dark ? '#ebebeb' : '#ffffff',
      exportWithDarkMode: dark,
    },
  });
/** The picture of these items with these files, whatever a canvas shows meanwhile. */
export async function pictureOf(
  items: readonly BoardItem[],
  pictures: ReadonlyMap<string, Blob>,
  dark: boolean,
) {
  const drawn = drawBoard({ board: 1, items });
  const files = await Promise.all(
    [...pictures].map(async ([id, file]) => [
      id,
      {
        id: id as FileId,
        dataURL: (await pictureUrl(file)) as never,
        mimeType: file.type as never,
        created: Date.now(),
      },
    ]),
  );
  return render(toneNotes(drawn, dark) ?? drawn, Object.fromEntries(files), dark);
}

export function BoardCanvas({
  items,
  view: seen,
  pictures,
  dark,
  hand,
  onHand,
  onAreas,
  readonly = false,
  onDraw,
  onView,
  onRefused,
  onReady,
}: {
  items: readonly BoardItem[];
  /** Where this person looked last. */
  view: BoardView | undefined;
  pictures: Pictures;
  dark: boolean;
  /** Boxes and arrows drawn as by hand, too: a switch of the trial. */
  hand: boolean;
  onHand(): void;
  onAreas(count: number): void;
  readonly?: boolean;
  /** The whole board, each time a stroke, a drag or an edit is finished. */
  onDraw(items: readonly BoardItem[]): void;
  onView(view: BoardView): void;
  /** A picture that the board did not take, and why. It is off the board again, or the board is gone. */
  onRefused(reason: string, gone?: boolean): void;
  onReady(handle: BoardHandle | undefined): void;
}) {
  const [api, setApi] = useState<ExcalidrawImperativeAPI>();
  // The component hands itself out before it has read its first drawing; an edit made then is lost.
  const [filled, setFilled] = useState(false);
  const [tool, setTool] = useState<string>('freedraw');
  const [selected, setSelected] = useState<Selected>();
  const [list, setList] = useState(false);
  const listRef = useRef(list);
  listRef.current = list;
  const [room, setRoom] = useState<readonly [number, number]>([0, 0]);
  const names = useRef(
    new Map(items.flatMap(({ file, name }) => (file && name ? [[file, name] as const] : []))),
  );
  const handle = useRef<BoardHandle>(undefined);
  const handRef = useRef(hand);
  handRef.current = hand;
  const darkRef = useRef(dark);
  darkRef.current = dark;
  // The component reads these once.
  const [begin] = useState(() => {
    const drawn = drawBoard({ board: 1, items });
    return toneNotes(drawn, dark) ?? drawn;
  });
  const initial = useMemo(
    () => ({
      scrollToContent: !seen,
      elements: begin,
      appState: {
        viewBackgroundColor: 'transparent',
        ...(seen && {
          scrollX: seen.x,
          scrollY: seen.y,
          zoom: { value: seen.zoom as never },
        }),
        currentItemStrokeColor: COLORS.ink,
        currentItemStrokeWidth: 1.6,
        currentItemFontSize: 16,
        currentItemArrowType: 'round' as const,
        currentItemRoughness: lineStyle(hand).roughness,
        currentItemFontFamily: lineStyle(hand).fontFamily,
      },
    }),
    // The component reads it once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  /** The drawing as the component told it last: it is gone from there before this one is. */
  const latest = useRef<readonly ExcalidrawElement[]>(undefined);
  /** While a paste is on its way: what was on the board before it, or came from somebody else. */
  const pasteBefore = useRef<Set<string>>(undefined);
  const handed = useRef<number>(undefined);
  /** The board's own name for each picture that it has. A picture has another one until then. */
  const stored = useRef(
    new Map(items.flatMap(({ file }) => (file ? [[file, file] as const] : []))),
  );
  const moving = useRef(new Set<string>());
  const ended = useRef(false);
  /** What somebody else changed on the thing whose words a person writes just now: as it was when the
   * writing hid the change, and as it is. */
  const behind = useRef(new Map<string, { base: Item; theirs: Item }>());
  const itemsOf = (elements: readonly ExcalidrawElement[]) =>
    keepBoard(elements as never, (file) => names.current.get(file)).items.map((item) =>
      item.file ? { ...item, file: stored.current.get(item.file) ?? item.file } : item,
    );
  const keepPicture = (api: ExcalidrawImperativeAPI, id: FileId) => {
    const file = api.getFiles()[id];
    if (!file || moving.current.has(id)) return;
    moving.current.add(id);
    pictures.storing(storePicture(api, id, file));
  };
  const storePicture = async (api: ExcalidrawImperativeAPI, id: FileId, file: BinaryFileData) => {
    try {
      const small = await smallPicture(pictureBlob(file.dataURL));
      const own = await pictures.add(small);
      const name = names.current.get(id);
      if (name) names.current.set(own, name);
      stored.current.set(id, own);
      stored.current.set(own, own);
      if (ended.current) {
        pictures.late(itemsOf(latest.current!).filter((item) => item.file === own));
        return;
      }
      // Somebody else's change to it draws it by the board's name.
      if (!api.getFiles()[own])
        api.addFiles([{ ...file, id: own as FileId, dataURL: (await pictureUrl(small)) as never }]);
      handOver(api, true);
    } catch (error) {
      if (ended.current) return onRefused((error as Error).message, true);
      const without = api
        .getSceneElements()
        .filter((one) => one.type !== 'image' || one.fileId !== id);
      api.updateScene({ elements: without, captureUpdate: CaptureUpdateAction.NEVER });
      onRefused((error as Error).message);
    } finally {
      moving.current.delete(id);
    }
  };
  /** Gives the board what is drawn. It waits for the pictures, unless it is the last chance. */
  const handOver = (api: ExcalidrawImperativeAPI, again = false, last = false) => {
    const elements = latest.current;
    // A stroke that was in hand when the board closed goes out, too: the serve then takes it back.
    if (!elements) return;
    const now = elements.reduce((sum, one) => (sum * 31 + one.versionNonce) % 1e9, elements.length);
    if (now === handed.current && !again && !behind.current.size) return;
    const missing = elements.flatMap((one) =>
      one.type === 'image' && !one.isDeleted && one.fileId && !stored.current.has(one.fileId)
        ? [one.fileId]
        : [],
    );
    for (const id of missing) keepPicture(api, id);
    if (missing.length && !last) return;
    handed.current = now;
    const items = itemsOf(elements).filter(
      ({ file }) => !file || !missing.includes(file as FileId),
    );
    if (!behind.current.size) return onDraw(items);
    const mine = new Map(items.map((item) => [item.id, item]));
    const all = new Map(
      items.map((item) => {
        const both = behind.current.get(item.id);
        return [item.id, both ? afterBoth(item, both.base, both.theirs) : item];
      }),
    );
    onDraw([...all.values()]);
    if (last || api.getAppState().editingTextElement) return;
    behind.current.clear();
    const next = followScene(elements, mine, all);
    api.updateScene({
      elements: toneNotes(next, darkRef.current) ?? next,
      captureUpdate: CaptureUpdateAction.NEVER,
    });
  };
  const loadPictures = (api: ExcalidrawImperativeAPI, wanted: Iterable<BoardItem>) => {
    for (const { file: id, name } of wanted) {
      if (!id || api.getFiles()[id] || moving.current.has(id)) continue;
      stored.current.set(id, id);
      if (name) names.current.set(id, name);
      moving.current.add(id);
      void pictures
        .read(id)
        .then(async (file) =>
          api.addFiles([
            {
              id: id as FileId,
              dataURL: (await pictureUrl(file)) as never,
              mimeType: file.type as never,
              created: Date.now(),
            },
          ]),
        )
        // Its frame stays; the next opening asks again.
        .catch(() => undefined)
        .finally(() => moving.current.delete(id));
    }
  };

  // The switch changes the whole board. What was kept opens as each thing was drawn.
  const drawnBy = useRef(hand);
  useEffect(() => {
    if (!api || !filled || drawnBy.current === hand) return;
    drawnBy.current = hand;
    const { roughness, fontFamily } = lineStyle(hand);
    const elements = api.getSceneElements().map((one) =>
      one.type === 'freedraw' || one.type === 'image'
        ? one
        : {
            ...one,
            roughness,
            ...(one.type === 'text' && { fontFamily }),
            version: one.version + 1,
            versionNonce: one.versionNonce + 1,
          },
    );
    api.updateScene({
      elements: elements as ExcalidrawElement[],
      appState: { currentItemRoughness: roughness, currentItemFontFamily: fontFamily } as never,
      captureUpdate: CaptureUpdateAction.NEVER,
    });
  }, [api, filled, hand]);

  useEffect(() => {
    const elements = api && toneNotes(api.getSceneElements(), dark);
    if (elements) api.updateScene({ elements, captureUpdate: CaptureUpdateAction.NEVER });
  }, [api, dark]);

  useEffect(() => {
    if (!api || !filled) return;
    loadPictures(api, items);
    if (!readonly && !items.length) api.setActiveTool({ type: 'freedraw' });
    const view = (): BoardView => {
      const { scrollX: x, scrollY: y, zoom } = api.getAppState();
      return { x, y, zoom: zoom.value };
    };
    const change = (elements: readonly ExcalidrawElement[]) => {
      for (const { id } of elements) pasteBefore.current?.add(id);
      // One entry in the component's own undo, so one press takes an agent's drawing back.
      api.updateScene({
        elements: toneNotes(elements, darkRef.current) ?? elements,
        captureUpdate: CaptureUpdateAction.IMMEDIATELY,
      });
    };
    const reversible = (run: () => void) => {
      const all = () => new Map(api.getSceneElements().map((one) => [one.id, { ...one }] as const));
      const before = all();
      run();
      const after = all();
      return () => {
        const fresh = (one: ExcalidrawElement) => ({
          ...one,
          version: Math.max(one.version, after.get(one.id)?.version ?? 0) + 1,
          versionNonce: one.versionNonce + 1,
        });
        const now = api.getSceneElements();
        const left = now.flatMap((one) => {
          const was = before.get(one.id);
          const made = after.get(one.id);
          // Untouched by it, or changed again since by a person.
          if (!made || was?.version === made.version || one.version !== made.version) return [one];
          return was ? [fresh(was)] : [];
        });
        const removed = [...before.values()].filter(({ id }) => !after.has(id)).map(fresh);
        change([...left, ...removed] as ExcalidrawElement[]);
      };
    };
    const narrow = () => api.getAppState().width < 590;
    /** What somebody else drew must not appear out of sight. */
    const inSight = (ids: readonly string[]) => {
      const { items } = readBoard(api.getSceneElements() as never);
      const { scrollX, scrollY, zoom, width, height } = api.getAppState();
      const out = items.some(({ id, at }) => {
        if (!ids.includes(id) || at?.length !== 4) return false;
        const [x, y] = [(at[0]! + scrollX) * zoom.value, (at[1]! + scrollY) * zoom.value];
        return (
          x < 0 ||
          y < 0 ||
          x + at[2]! * zoom.value > width ||
          // The tools lie on the foot of the board.
          y + at[3]! * zoom.value > height - 70
        );
      });
      if (!out) return;
      // A phone has no room for all of it, so it shows what is new.
      const shown = narrow() ? items.filter(({ id }) => ids.includes(id)) : items;
      const seen = boardAreas(shown).findLast(({ at: [x, , across] }) =>
        shown.some(({ id, at }) => ids.includes(id) && at && at[0]! >= x && at[0]! <= x + across),
      );
      if (seen) made.show(seen.at);
    };
    const made: BoardHandle = {
      async give(only = false) {
        const ids = api.getAppState().selectedElementIds;
        const elements = api
          .getSceneElements()
          .filter(
            (one) => !only || ids[one.id] || (one.type === 'text' && !!ids[one.containerId ?? '']),
          );
        const files = api.getFiles();
        const picture = await render(elements, files, darkRef.current);
        return {
          picture,
          structure: readBoard(elements as never, (file) => names.current.get(file)),
          view: view(),
        };
      },
      start: (item) => {
        if (api.getSceneElements().length) return;
        const text = item.text!.replace(/(.{1,48})(?:\s+|$)/g, '$1\n').trim();
        api.updateScene({
          elements: editScene([], { put: [{ ...item, text }] }, handRef.current),
          captureUpdate: CaptureUpdateAction.NEVER,
        });
      },
      edit: (edit) => {
        const back = reversible(() =>
          change(editScene(api.getSceneElements(), edit, handRef.current)),
        );
        inSight([...(edit.put ?? []), ...(edit.change ?? [])].map(({ id }) => id));
        return back;
      },
      replace: (value) =>
        reversible(() => {
          const board = parseBoard(value);
          const now = readBoard(api.getSceneElements() as never);
          const wanted = new Set(board.items.map(({ id }) => id));
          const same = new Map(now.items.map((item) => [item.id, JSON.stringify(item)]));
          change(
            editScene(
              api.getSceneElements(),
              {
                remove: now.items.flatMap(({ id }) => (wanted.has(id) ? [] : [id])),
                // An item that came back as it went out stays as the person drew it.
                put: board.items.filter((item) => !same.has(item.id)),
                change: board.items
                  .filter(({ id }) => same.has(id))
                  .filter((item) => same.get(item.id) !== JSON.stringify(item))
                  // What an agent sees and has left out is gone; the rest of the drawing stays.
                  .map((item) => {
                    const was = now.items.find(({ id }) => id === item.id)!;
                    const changed = Object.entries(item).filter(
                      ([name, value]) => JSON.stringify(was[name]) !== JSON.stringify(value),
                    );
                    const left = Object.keys(was).filter((name) => !(name in item));
                    return {
                      ...Object.fromEntries(left.map((name) => [name, undefined])),
                      ...Object.fromEntries(changed),
                      id: item.id,
                    };
                  }),
              },
              handRef.current,
            ),
          );
          inSight(board.items.map(({ id }) => id));
        }),
      async picture(file, name, [width, height], middle) {
        const id = crypto.randomUUID() as string as FileId;
        names.current.set(id, name);
        const dataURL = await pictureUrl(await smallPicture(file));
        // On an empty board the component's grey stand-in would be the first thing to see.
        const first = surface.current;
        if (first && !api.getSceneElements().length) first.dataset.arriving = '';
        const { right, top } = bounds(api.getSceneElements());
        // One that comes to a place in the view fits into it, unless that made it too small to read.
        const view = viewOf(api);
        const fits = Math.min((view.right - view.left) / width, (view.bottom - view.top) / height);
        const by = Math.min(1, 720 / width, middle ? Math.max(fits, 240 / width) : 1);
        const [across, down] = [Math.round(width * by), Math.round(height * by)];
        const { scrollX, scrollY, zoom, offsetLeft, offsetTop } = api.getAppState();
        const boxAt = (left: number, top: number) => ({
          left,
          top,
          right: left + across,
          bottom: top + down,
        });
        const corner = middle
          ? placeFor(
              boxAt(
                (middle[0] - offsetLeft) / zoom.value - scrollX - across / 2,
                (middle[1] - offsetTop) / zoom.value - scrollY - down / 2,
              ),
              view,
              api.getSceneElements().map(lying),
              true,
            ).map(Math.round)
          : [right + GAP, top];
        const item = {
          id: crypto.randomUUID(),
          kind: 'picture',
          file: id,
          at: [...corner, across, down],
        };
        change(editScene(api.getSceneElements(), { put: [item] }, handRef.current));
        // After its element: for a file that comes first the component waits half a second.
        api.addFiles([
          {
            id,
            dataURL: dataURL as never,
            mimeType: pictureBlob(dataURL).type as never,
            created: Date.now(),
          },
        ]);
        const added = api.getSceneElements().filter((one) => one.id === item.id);
        const [one] = added;
        // Room beside it for the first remark, where the board is wide enough.
        if (one && !middle)
          made.show([
            one.x,
            one.y,
            one.width + (one.width < 480 && !narrow() ? 300 : 0),
            one.height,
          ]);
        api.setActiveTool({ type: middle ? 'selection' : 'freedraw' });
        if (middle)
          api.updateScene({
            appState: {
              selectedElementIds: { [item.id]: true },
              ...follow(api, boxAt(corner[0]!, corner[1]!)),
            } as never,
          });
        const ready = new Image();
        ready.src = dataURL;
        await ready.decode().catch(() => undefined);
        await new Promise((next) => requestAnimationFrame(() => requestAnimationFrame(next)));
        delete first?.dataset.arriving;
      },
      area() {
        const { right, top } = bounds(api.getSceneElements());
        const { height, zoom } = api.getAppState();
        api.updateScene({
          appState: {
            scrollX: -(right + GAP - 40),
            scrollY: height / zoom.value / 4 - top,
          } as never,
        });
        api.setActiveTool({ type: 'freedraw' });
        focus();
      },
      show([x, y, width, height]) {
        const state = api.getAppState();
        const zoom = Math.min(1, (state.width - 80) / width, (state.height - 150) / height);
        api.updateScene({
          appState: {
            zoom: { value: Math.max(0.1, zoom) as never },
            scrollX: state.width / zoom / 2 - x - width / 2,
            scrollY: (state.height - 60) / zoom / 2 - y - height / 2,
          } as never,
        });
        focus();
      },
      items: () => ({ board: 1, items: itemsOf(api.getSceneElements()) }),
      follow: (before, after) => {
        const { editingTextElement: text } = api.getAppState();
        const busy = new Set(
          text ? [text.id, ('containerId' in text && text.containerId) || ''] : [],
        );
        for (const id of new Set([...busy, ...behind.current.keys()])) {
          const [was, theirs] = [before.get(id), after.get(id)] as unknown as (Item | undefined)[];
          if (!theirs) behind.current.delete(id);
          else if (was && was !== theirs)
            behind.current.set(id, { base: behind.current.get(id)?.base ?? was, theirs });
        }
        const next = followScene(api.getSceneElements(), before, after, busy);
        for (const { id } of next) pasteBefore.current?.add(id);
        api.updateScene({
          elements: toneNotes(next, darkRef.current) ?? next,
          captureUpdate: CaptureUpdateAction.NEVER,
        });
        loadPictures(api, after.values());
      },
      flush: () => {
        ended.current = true;
        handOver(api, false, true);
      },
      draw: (board) =>
        api.updateScene({
          elements: drawBoard(board),
          captureUpdate: CaptureUpdateAction.NEVER,
        }),
      selected: () => chosen(api).length,
      async areas() {
        const elements = api.getSceneElements();
        const { items } = readBoard(elements as never, (file) => names.current.get(file));
        return Promise.all(
          boardAreas(items).map(async (area) => {
            const [x, , width] = area.at;
            const canvas = await exportToCanvas({
              elements: elements.filter(
                (one) => one.x + Math.min(0, one.width) >= x - 1 && one.x <= x + width + 1,
              ),
              files: api.getFiles(),
              exportPadding: 16,
              maxWidthOrHeight: 520,
              appState: { exportBackground: false, exportWithDarkMode: darkRef.current },
            });
            return { ...area, picture: canvas.toDataURL('image/png') };
          }),
        );
      },
      busy() {
        const state = api.getAppState();
        return (
          listRef.current ||
          chosen(api).length > 0 ||
          state.activeTool.type !== 'selection' ||
          !!state.editingTextElement
        );
      },
      where(id) {
        const one = api.getSceneElements().find((element) => element.id === id);
        const { x, y, zoom } = view();
        if (!one) return undefined;
        const { left, top, right, bottom } = bounds([one]);
        return [(left + x) * zoom, (top + y) * zoom, (right - left) * zoom, (bottom - top) * zoom];
      },
      moved: () => api.refresh(),
      focus: () => surface.current?.querySelector<HTMLElement>('.excalidraw-container')?.focus(),
      look: ({ x, y, zoom }) =>
        api.updateScene({
          appState: { scrollX: x, scrollY: y, zoom: { value: zoom as never } } as never,
        }),
    };
    handle.current = made;
    onReady(made);
    return () => {
      handle.current = undefined;
      onReady(undefined);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, filled]);

  const surface = useRef<HTMLDivElement>(null);
  const chooser = useRef<HTMLInputElement>(null);
  // Our buttons take no keys: after a press the board has them again.
  const focus = () =>
    surface.current?.querySelector<HTMLElement>('.excalidraw-container')?.focus({
      preventScroll: true,
    });
  // The pen is for remarks, so it begins red and thin; things begin in ink. Each keeps its color.
  const colors = useRef<{ pen: Color; rest: Color }>({ pen: 'red', rest: 'ink' });
  useEffect(() => {
    if (!api || !filled) return;
    const pen = tool === 'freedraw';
    api.updateScene({
      appState: {
        currentItemStrokeColor: COLORS[colors.current[pen ? 'pen' : 'rest']],
        currentItemStrokeWidth: pen ? 0.8 : 1.6,
      } as never,
    });
  }, [api, filled, tool]);
  const pick = (next: Tool) => {
    api?.setActiveTool({ type: next } as never);
    focus();
  };
  const send = (init: KeyboardEventInit) =>
    surface.current
      ?.querySelector('.excalidraw-container')
      ?.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }));
  /** A note where the person looks, open for its words. */
  const note = () => {
    if (!api) return;
    const { scrollX, scrollY, zoom, width, height } = api.getAppState();
    const id = crypto.randomUUID();
    const [across, down] = [180, 120];
    // The next one does not cover the last one.
    const step = (api.getSceneElements().filter((one) => one.customData?.note).length % 6) * 24;
    const at = [
      Math.round(width / 2 / zoom.value - scrollX - across / 2 + step),
      Math.round(height / 2 / zoom.value - scrollY - down / 2 + step),
      across,
      down,
    ];
    const elements = editScene(api.getSceneElements(), { put: [{ id, kind: 'note', at }] }, hand);
    api.updateScene({
      elements: toneNotes(elements, dark) ?? elements,
      appState: { selectedElementIds: { [id]: true } } as never,
      captureUpdate: CaptureUpdateAction.IMMEDIATELY,
    });
    api.setActiveTool({ type: 'selection' });
    api.updateScene({ appState: { selectedElementIds: { [id]: true } } as never });
    focus();
    requestAnimationFrame(() => send({ key: 'Enter', code: 'Enter' }));
  };
  const keyDown = (event: ReactKey) => {
    if (readonly || event.nativeEvent.isComposing || isWriting(event.target)) return;
    // The component's own list covers the window and does not know our keys.
    const ends = event.key === 'Escape' && list;
    if (ends || event.key === '?' || (event.shiftKey && event.code === 'Slash')) {
      event.preventDefault();
      event.stopPropagation();
      setList(!list);
      return;
    }
    // The component's Escape goes back to the arrow and leaves the selection as it is.
    if (event.key === 'Escape' && api) {
      const state = api.getAppState();
      if (
        state.activeTool.type === 'selection' &&
        !state.editingLinearElement &&
        chosen(api).length
      ) {
        event.preventDefault();
        event.stopPropagation();
        api.updateScene({
          appState: {
            selectedElementIds: {},
            selectedGroupIds: {},
            editingGroupId: null,
            selectedLinearElement: null,
          } as never,
        });
        return;
      }
    }
    if (closedKey(event)) {
      // The browser's own search stays.
      if (event.code !== 'KeyF') event.preventDefault();
      event.stopPropagation();
      return;
    }
    const plain = !event.ctrlKey && !event.metaKey && !event.altKey;
    const key = plain ? physicalKey(event) : undefined;
    const now = key ?? event.key;
    const ours = plain && (now === 'n' || now === 'N' || now === '9');
    if (!key && !ours) return;
    event.preventDefault();
    event.stopPropagation();
    if (now === '9') chooser.current?.click();
    else if (ours) note();
    else send({ key: now, code: event.code, shiftKey: event.shiftKey });
  };
  /** Change what is selected, and the words in it, as one step. */
  const restyle = (change: (one: ExcalidrawElement) => object, next: object = {}) => {
    if (!api) return;
    const { selectedElementIds: ids } = api.getAppState();
    api.updateScene({
      appState: next as never,
      elements: api.getSceneElements().map((one) =>
        ids[one.id] || (one.type === 'text' && ids[one.containerId ?? ''])
          ? {
              ...one,
              ...change(one),
              version: one.version + 1,
              versionNonce: one.versionNonce + 1,
            }
          : one,
      ) as ExcalidrawElement[],
      captureUpdate: CaptureUpdateAction.IMMEDIATELY,
    });
    focus();
  };
  const paint = (name: Color) =>
    restyle((one) => (one.customData?.note ? {} : { strokeColor: COLORS[name] }), {
      currentItemStrokeColor: COLORS[name],
    });
  const line = (byHand: boolean) => {
    const { roughness, fontFamily } = lineStyle(byHand);
    restyle((one) => ({ roughness, ...(one.type === 'text' && { fontFamily }) }));
  };
  // The component keeps its history to itself; its keys are the only way in.
  const press = (redo: boolean) => {
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    send({ key: redo ? 'Z' : 'z', code: 'KeyZ', shiftKey: redo, ctrlKey: !mac, metaKey: mac });
    focus();
  };
  const dispatchPaste = (clipboardData: DataTransfer) =>
    surface.current
      ?.querySelector('.excalidraw-container')
      ?.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
      );
  const pasted = useRef('');
  /** The last pasted text once more, as the component takes it after Shift+Ctrl+V. */
  const pastePlain = () => {
    const text = new DataTransfer();
    text.setData('text/plain', pasted.current);
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    send({ key: 'v', code: 'KeyV', shiftKey: true, ctrlKey: !mac, metaKey: mac });
    dispatchPaste(text);
  };
  // The component's own way for a dropped or pasted picture is no step for Undo.
  const pointer = useRef<readonly [number, number]>(undefined);
  /** Where a paste is meant to go: at the pointer, or in the middle when that is on a bar or not on
   * the board. */
  const spot = (): readonly [number, number] => {
    const at = pointer.current;
    if (at && document.elementFromPoint(...at) instanceof HTMLCanvasElement) return at;
    const { left, top, width, height } = surface.current!.getBoundingClientRect();
    return [left + width / 2, top + height / 2];
  };
  /** What the component has just pasted goes to its place, as part of the same step for Undo. */
  const settle = (elements: readonly ExcalidrawElement[]) => {
    const was = pasteBefore.current;
    if (!api || !was) return false;
    const now = elements.filter((one) => !one.isDeleted);
    const fresh = now.filter(({ id }) => !was.has(id));
    // A picture has its size once it has its file.
    if (!fresh.length || fresh.some((one) => one.type === 'image' && !one.fileId)) return false;
    pasteBefore.current = undefined;
    const box = bounds(fresh);
    const others = now.filter(({ id }) => was.has(id)).map(lying);
    const [left, top] = placeFor(
      box,
      viewOf(api),
      others,
      fresh.some(({ type }) => type === 'image'),
    );
    const [across, down] = [left - box.left, top - box.top];
    const there = {
      left,
      top,
      right: box.right + across,
      bottom: box.bottom + down,
    };
    const view = follow(api, there);
    if (!across && !down && !('scrollX' in view)) return false;
    const ids = new Set(fresh.map(({ id }) => id));
    api.updateScene({
      elements: elements.map((one) =>
        ids.has(one.id)
          ? {
              ...one,
              x: one.x + across,
              y: one.y + down,
              version: one.version + 1,
              versionNonce: one.versionNonce + 1,
            }
          : one,
      ),
      appState: view as never,
      captureUpdate: CaptureUpdateAction.NEVER,
    });
    return true;
  };
  const bring = (file: File, middle?: readonly [number, number]) =>
    void pictureSize(file)
      .then((size) => handle.current?.picture(file, file.name || 'picture.png', size, middle))
      .then(focus)
      .catch(() => onRefused('It could not be read.'));
  const take = (
    event: { preventDefault(): void; stopPropagation(): void },
    files: FileList,
    middle: readonly [number, number],
  ) => {
    const file = [...files].find(({ type }) => type.startsWith('image/'));
    if (!file || readonly) return;
    event.preventDefault();
    event.stopPropagation();
    bring(file, middle);
  };
  return (
    <div
      className="board-canvas"
      ref={surface}
      data-tool={tool}
      onKeyDownCapture={(event) => {
        pasteBefore.current = undefined;
        keyDown(event);
      }}
      onPointerDownCapture={() => {
        pasteBefore.current = undefined;
      }}
      onPointerMove={(event) => {
        pointer.current = [event.clientX, event.clientY];
      }}
      onPointerLeave={(event) => {
        // A finger leaves whenever it is lifted, and still said where.
        if (event.pointerType === 'mouse') pointer.current = undefined;
      }}
      onDropCapture={(event) => {
        pointer.current = [event.clientX, event.clientY];
        take(event, event.dataTransfer.files, pointer.current);
      }}
      onPasteCapture={(event) => {
        if (isWriting(event.target)) return;
        const at = spot();
        take(event, event.clipboardData.files, at);
        if (event.isPropagationStopped()) return;
        pasted.current = event.clipboardData.getData('text/plain');
        if (readonly || !api) return;
        // The component takes no paste while the pointer lies on a bar, or beside the board.
        const [clientX, clientY] = at;
        document.dispatchEvent(new PointerEvent('pointermove', { clientX, clientY }));
        pasteBefore.current = new Set(api.getSceneElements().map(({ id }) => id));
        const own = withoutAddresses(event.clipboardData);
        if (!own) return;
        event.preventDefault();
        event.stopPropagation();
        dispatchPaste(own);
        onRefused('Copy the picture itself and paste it.');
      }}
    >
      <div className="board-surface">
        <Excalidraw
          excalidrawAPI={setApi}
          initialData={initial}
          theme={dark ? 'dark' : 'light'}
          viewModeEnabled={readonly}
          aiEnabled={false}
          validateEmbeddable={false}
          handleKeyboardGlobally={false}
          autoFocus
          onPaste={(data) => {
            // It offers charts for a table, whose bars a kept item has no name for. A table is words.
            if (!data.spreadsheet) return true;
            pastePlain();
            return false;
          }}
          onLinkOpen={(_, event) => event.preventDefault()}
          UIOptions={{
            canvasActions: {
              changeViewBackgroundColor: false,
              clearCanvas: false,
              export: false,
              loadScene: false,
              saveToActiveFile: false,
              toggleTheme: false,
              saveAsImage: false,
            },
          }}
          onChange={(elements, state) => {
            if (state.isLoading) return;
            // Neither has a name in a kept item: a cropped picture, and an arrow with corners, which
            // the component's own key 5 goes on to when it is pressed again.
            if (state.croppingElementId || state.currentItemArrowType !== 'round')
              api?.updateScene({
                appState: { croppingElementId: null, currentItemArrowType: 'round' } as never,
              });
            // The words that a person types into a note, and a note that Undo brings back.
            const toned = toneNotes(elements, darkRef.current);
            if (toned)
              api?.updateScene({ elements: toned, captureUpdate: CaptureUpdateAction.NEVER });
            setFilled(true);
            if (settle(elements)) return;
            setTool(state.activeTool.type);
            onAreas(boardAreas(readBoard(elements as never).items).length);
            const { scrollX: x, scrollY: y, zoom, width, height } = state;
            // The dots move with the board.
            const paper = surface.current?.style;
            paper?.setProperty('--board-x', `${x * zoom.value}px`);
            paper?.setProperty('--board-y', `${y * zoom.value}px`);
            paper?.setProperty('--board-dot', `${20 * zoom.value}px`);
            setRoom((was) => (was[0] === width && was[1] === height ? was : [width, height]));
            const picked = elements.filter(
              (one) => !one.isDeleted && state.selectedElementIds[one.id],
            );
            // While something moves, a bar beside it would only be in the way.
            const still = !state.selectedElementsAreBeingDragged && !state.editingTextElement;
            // The things that a selected arrow joins count, too: the bar must not lie on them.
            const joined = picked.flatMap((one) =>
              one.type === 'arrow' || one.type === 'line'
                ? [one.startBinding?.elementId, one.endBinding?.elementId]
                : [],
            );
            const box = picked.length && still ? bounds(picked) : undefined;
            const reach = bounds([...picked, ...elements.filter(({ id }) => joined.includes(id))]);
            // The bar covers nothing where it can: over the selection when something is under it.
            const covers = (top: number) => {
              const middle = (box!.left + box!.right) / 2;
              const [half, tall] = [165 / zoom.value, 46 / zoom.value];
              return elements.some(
                (one) =>
                  !one.isDeleted &&
                  !state.selectedElementIds[one.id] &&
                  !state.selectedElementIds[(one.type === 'text' && one.containerId) || ''] &&
                  one.x < middle + half &&
                  one.x + one.width > middle - half &&
                  one.y < top + tall &&
                  one.y + one.height > top,
              );
            };
            const gap = 16 / zoom.value;
            const next = box && {
              above: covers(reach.bottom + gap) && !covers(reach.top - gap - 46 / zoom.value),
              at: [
                (box.left + x) * zoom.value,
                (reach.top + y) * zoom.value,
                (box.right - box.left) * zoom.value,
                (reach.bottom - reach.top) * zoom.value,
              ] as Place,
              color: (Object.keys(COLORS) as Color[]).find((name) =>
                picked.every(({ strokeColor }) => strokeColor === COLORS[name]),
              ),
              hand: picked.every(({ roughness }) => roughness > 0),
            };
            setSelected((was) => (JSON.stringify(was) === JSON.stringify(next) ? was : next));
            onView({ x: state.scrollX, y: state.scrollY, zoom: state.zoom.value });
            latest.current = elements;
            const busy =
              state.newElement ||
              state.multiElement ||
              state.editingTextElement ||
              state.selectedElementsAreBeingDragged ||
              state.isResizing ||
              state.isRotating ||
              state.cursorButton === 'down';
            if (!busy && api) handOver(api);
          }}
        />
        {!readonly && (
          <>
            {selected && tool === 'selection' && (
              <StyleBar
                selected={selected}
                room={room}
                paint={paint}
                line={line}
                copy={() => {
                  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
                  send({ key: 'd', code: 'KeyD', ctrlKey: !mac, metaKey: mac });
                  focus();
                }}
                remove={() => {
                  send({ key: 'Delete', code: 'Delete' });
                  focus();
                }}
              />
            )}
            {list && (
              <KeyList
                close={() => {
                  setList(false);
                  focus();
                }}
              />
            )}
            <BoardTools
              tool={tool}
              pick={(next) => (next === 'image' ? chooser.current?.click() : pick(next))}
              note={note}
              undo={press}
              more={(close) => (
                <>
                  {drawable().map(({ target, name }, at) => (
                    <MenuRow
                      key={at}
                      icon={MENU_ICONS.mockup}
                      label={`${name} from this page`}
                      onPress={async () => {
                        close();
                        const drawing = await takeDrawing(target).catch(() => undefined);
                        if (drawing)
                          await handle.current?.picture(drawing.file, drawing.name, drawing.size);
                      }}
                    />
                  ))}
                  <hr />
                  <MenuRow
                    icon={MENU_ICONS.tidy}
                    label="Tidy up"
                    onPress={() => {
                      close();
                      const put = tidyItems(readBoard(api!.getSceneElements() as never).items);
                      if (put.length)
                        handle.current?.edit({
                          change: put.map(({ id, at }) => ({ id, at })),
                        });
                      focus();
                    }}
                  />
                  <MenuRow
                    icon={MENU_ICONS.copy}
                    label="Copy as picture"
                    onPress={() => {
                      close();
                      // The picture is made while the browser waits: Safari allows no later write.
                      const picture = handle.current!.give().then((given) => given.picture);
                      void navigator.clipboard
                        .write([new ClipboardItem({ 'image/png': picture })])
                        .catch(() => undefined);
                      focus();
                    }}
                  />
                  <MenuRow
                    icon={MENU_ICONS.hand}
                    label="Draw everything by hand"
                    pressed={hand}
                    onPress={onHand}
                  />
                  <MenuRow
                    icon={MENU_ICONS.keys}
                    label="Keys"
                    keyName="?"
                    onPress={() => {
                      close();
                      setList(true);
                      focus();
                    }}
                  />
                </>
              )}
            />
            <input
              ref={chooser}
              type="file"
              accept="image/png,image/jpeg,image/webp,image/gif"
              hidden
              onChange={(event) => {
                const file = event.target.files?.[0];
                event.target.value = '';
                if (!file) return;
                bring(file);
              }}
            />
          </>
        )}
      </div>
    </div>
  );
}
