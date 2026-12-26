// The drawing surface (#9466): the component, without its own menus, library and web embeds. This
// module and all it imports load when a board is opened, never with a page.
import '@excalidraw/excalidraw/index.css';
import './board.css';
import { CaptureUpdateAction, Excalidraw, exportToBlob } from '@excalidraw/excalidraw';
import type { ExcalidrawElement, FileId } from '@excalidraw/excalidraw/element/types';
import type { BinaryFileData, ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types';
import {
  ArrowUpRight,
  Circle,
  Diamond,
  Eraser,
  Hand,
  ImagePlus,
  MousePointer2,
  Minus,
  Pencil,
  Redo2,
  SquareDashed,
  Square,
  StickyNote,
  Type,
  Undo2,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKey } from 'react';
import { closedKey, isWriting, physicalKey } from './keys.js';
import { editScene, lineStyle } from './scene.js';
import {
  parseBoard,
  readBoard,
  COLORS,
  type Board,
  type BoardEdit,
  type BoardItem,
  type Color,
  type Place,
} from './structure.js';

/** Where the person looks: kept with the board, and with each message that carries it. */
export interface BoardView {
  readonly x: number;
  readonly y: number;
  readonly zoom: number;
}
export interface KeptBoard {
  readonly elements: readonly ExcalidrawElement[];
  readonly files: Readonly<Record<string, BinaryFileData & { name?: string }>>;
  readonly view?: BoardView;
}
export interface BoardPicture {
  readonly picture: Blob;
  readonly structure: Board;
  readonly view: BoardView;
}
export interface BoardHandle {
  give(): Promise<BoardPicture>;
  edit(edit: BoardEdit): void;
  /** Whether Escape still has something to end on the board itself. */
  busy(): boolean;
  /** What an empty board begins with. It is not a step to undo. */
  start(item: BoardItem): void;
  replace(board: unknown): void;
  /** Put a picture into an empty place and look at it. */
  picture(file: Blob, name: string, size: readonly [number, number]): Promise<void>;
  look(view: BoardView): void;
  /** Where an item stands on the surface now, in its pixels. */
  where(id: string): Place | undefined;
}

type Tool =
  | 'selection'
  | 'rectangle'
  | 'diamond'
  | 'ellipse'
  | 'arrow'
  | 'line'
  | 'freedraw'
  | 'text'
  | 'image'
  | 'eraser';
/** In the order of their number keys: the place is the number, and the last one is 0. */
const TOOLS: readonly (readonly [Tool, string, typeof Hand])[] = [
  ['selection', 'Select', MousePointer2],
  ['rectangle', 'Box', Square],
  ['diamond', 'Diamond', Diamond],
  ['ellipse', 'Ellipse', Circle],
  ['arrow', 'Arrow', ArrowUpRight],
  ['line', 'Line', Minus],
  ['freedraw', 'Pen', Pencil],
  ['text', 'Text', Type],
  ['image', 'Picture', ImagePlus],
  ['eraser', 'Eraser', Eraser],
];
const GAP = 120;

const dataUrl = (file: Blob) =>
  new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error ?? new Error('The picture could not be read.'));
    reader.readAsDataURL(file);
  });
const bounds = (elements: readonly ExcalidrawElement[]) =>
  elements.length
    ? {
        left: Math.min(...elements.map(({ x, width }) => Math.min(x, x + width))),
        top: Math.min(...elements.map(({ y, height }) => Math.min(y, y + height))),
        right: Math.max(...elements.map(({ x, width }) => Math.max(x, x + width))),
      }
    : { left: 0, top: 0, right: -GAP };

export function BoardCanvas({
  kept,
  dark,
  hand,
  readonly = false,
  onKeep,
  onReady,
}: {
  kept: KeptBoard | undefined;
  dark: boolean;
  /** Boxes and arrows drawn as by hand, too: a switch of the trial. */
  hand: boolean;
  readonly?: boolean;
  onKeep(board: KeptBoard): void;
  onReady(handle: BoardHandle | undefined): void;
}) {
  const [api, setApi] = useState<ExcalidrawImperativeAPI>();
  // The component hands itself out before it has read what is kept; an edit made then is lost.
  const [filled, setFilled] = useState(false);
  const [tool, setTool] = useState<string>('freedraw');
  const [color, setColor] = useState<Color>('ink');
  const names = useRef(
    new Map(Object.values(kept?.files ?? {}).map((one) => [one.id as string, one.name])),
  );
  const handle = useRef<BoardHandle>(undefined);
  const handRef = useRef(hand);
  handRef.current = hand;
  const initial = useMemo(
    () => ({
      elements: kept?.elements ?? [],
      files: kept?.files ?? {},
      appState: {
        viewBackgroundColor: 'transparent',
        ...(kept?.view && {
          scrollX: kept.view.x,
          scrollY: kept.view.y,
          zoom: { value: kept.view.zoom as never },
        }),
        currentItemStrokeColor: COLORS.ink,
        currentItemStrokeWidth: 2,
        currentItemRoughness: lineStyle(hand).roughness,
        currentItemFontFamily: lineStyle(hand).fontFamily,
      },
    }),
    // The component reads it once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  useEffect(() => {
    if (!api || !filled) return;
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
    if (!api || !filled) return;
    if (!readonly && !kept?.elements.length) api.setActiveTool({ type: 'freedraw' });
    const view = (): BoardView => {
      const { scrollX: x, scrollY: y, zoom } = api.getAppState();
      return { x, y, zoom: zoom.value };
    };
    const change = (elements: readonly ExcalidrawElement[]) =>
      // One entry in the component's own undo, so one press takes an agent's drawing back.
      api.updateScene({ elements, captureUpdate: CaptureUpdateAction.IMMEDIATELY });
    const made: BoardHandle = {
      async give() {
        const elements = api.getSceneElements();
        const files = api.getFiles();
        const picture = await exportToBlob({
          elements,
          files,
          mimeType: 'image/png',
          exportPadding: 24,
          maxWidthOrHeight: 1600,
          appState: {
            exportBackground: true,
            viewBackgroundColor: '#ffffff',
            exportWithDarkMode: false,
          },
        });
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
      edit: (edit) => change(editScene(api.getSceneElements(), edit, handRef.current)),
      replace(value) {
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
              put: board.items.filter((item) => same.get(item.id) !== JSON.stringify(item)),
            },
            handRef.current,
          ),
        );
        api.scrollToContent(undefined, {
          fitToViewport: true,
          viewportZoomFactor: 0.8,
          maxZoom: 1,
        });
      },
      async picture(file, name, [width, height]) {
        const id = crypto.randomUUID() as string as FileId;
        names.current.set(id, name);
        api.addFiles([
          {
            id,
            dataURL: (await dataUrl(file)) as never,
            mimeType: file.type as never,
            created: Date.now(),
          },
        ]);
        const { right, top } = bounds(api.getSceneElements());
        const by = Math.min(1, 720 / width);
        const item = {
          id: crypto.randomUUID(),
          kind: 'picture',
          file: id,
          at: [right + GAP, top, Math.round(width * by), Math.round(height * by)],
        };
        change(editScene(api.getSceneElements(), { put: [item] }, handRef.current));
        const added = api.getSceneElements().filter((one) => one.id === item.id);
        api.scrollToContent(added, { fitToViewport: true, viewportZoomFactor: 0.7, maxZoom: 1 });
        api.setActiveTool({ type: 'freedraw' });
      },
      busy() {
        const state = api.getAppState();
        return (
          Object.keys(state.selectedElementIds).length > 0 ||
          state.activeTool.type !== 'selection' ||
          !!state.editingTextElement ||
          !!state.openDialog
        );
      },
      where(id) {
        const one = api.getSceneElements().find((element) => element.id === id);
        const { x, y, zoom } = view();
        return one && [(one.x + x) * zoom, (one.y + y) * zoom, one.width * zoom, one.height * zoom];
      },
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
  const pick = (next: Tool | 'hand') => {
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
    api.updateScene({
      elements: editScene(api.getSceneElements(), { put: [{ id, kind: 'note', at }] }, hand),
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
    if (closedKey(event)) {
      event.preventDefault();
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
  const paint = (name: Color) => {
    if (!api) return;
    setColor(name);
    const { selectedElementIds } = api.getAppState();
    api.updateScene({
      appState: { currentItemStrokeColor: COLORS[name] } as never,
      elements: api.getSceneElements().map((one) =>
        selectedElementIds[one.id] ||
        (one.type === 'text' && selectedElementIds[one.containerId ?? ''])
          ? {
              ...one,
              strokeColor: COLORS[name],
              version: one.version + 1,
              versionNonce: one.versionNonce + 1,
            }
          : one,
      ) as ExcalidrawElement[],
      captureUpdate: CaptureUpdateAction.IMMEDIATELY,
    });
    focus();
  };
  // The component keeps its history to itself; its keys are the only way in.
  const press = (redo: boolean) => {
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    send({ key: redo ? 'Z' : 'z', code: 'KeyZ', shiftKey: redo, ctrlKey: !mac, metaKey: mac });
    focus();
  };
  const area = () => {
    if (!api) return;
    const { right, top } = bounds(api.getSceneElements());
    const { height, zoom } = api.getAppState();
    api.updateScene({
      appState: {
        scrollX: -(right + GAP * 2),
        scrollY: height / zoom.value / 4 - top,
      } as never,
    });
    pick('freedraw');
  };
  return (
    <div className="colab-board" ref={surface} data-tool={tool} onKeyDownCapture={keyDown}>
      {!readonly && (
        <div className="colab-board-tools" role="toolbar" aria-label="Drawing tools">
          <button
            type="button"
            aria-pressed={tool === 'hand'}
            aria-label="Move the board"
            aria-keyshortcuts="H"
            title="Move the board · H, or hold Space"
            onClick={() => pick('hand')}
          >
            <Hand aria-hidden="true" />
          </button>
          {TOOLS.map(([type, label, Icon], at) => {
            const number = (at + 1) % 10;
            return (
              <button
                key={type}
                type="button"
                aria-pressed={tool === type}
                aria-label={label}
                aria-keyshortcuts={`${number}`}
                title={`${label} · ${number}`}
                onClick={() => (type === 'image' ? chooser.current?.click() : pick(type))}
              >
                <Icon aria-hidden="true" />
                <span className="colab-board-number" aria-hidden="true">
                  {number}
                </span>
              </button>
            );
          })}
          <button
            type="button"
            aria-label="Note"
            aria-keyshortcuts="N"
            title="Note · N"
            onClick={note}
          >
            <StickyNote aria-hidden="true" />
          </button>
          <input
            ref={chooser}
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif"
            hidden
            onChange={async (event) => {
              const file = event.target.files?.[0];
              event.target.value = '';
              if (!file) return;
              const { width, height } = await createImageBitmap(file);
              await handle.current?.picture(file, file.name, [width, height]);
            }}
          />
          <span className="colab-board-colors" role="group" aria-label="Color">
            {(Object.keys(COLORS) as Color[]).map((name) => (
              <button
                key={name}
                type="button"
                aria-label={name}
                title={name}
                aria-pressed={color === name}
                data-color={name}
                onClick={() => paint(name)}
              />
            ))}
          </span>
          <button type="button" aria-label="Undo" title="Undo" onClick={() => press(false)}>
            <Undo2 aria-hidden="true" />
          </button>
          <button type="button" aria-label="Redo" title="Redo" onClick={() => press(true)}>
            <Redo2 aria-hidden="true" />
          </button>
          <button type="button" onClick={area}>
            <SquareDashed aria-hidden="true" /> New area
          </button>
        </div>
      )}
      <div className="colab-board-surface">
        <Excalidraw
          excalidrawAPI={setApi}
          initialData={initial}
          theme={dark ? 'dark' : 'light'}
          viewModeEnabled={readonly}
          aiEnabled={false}
          validateEmbeddable={false}
          handleKeyboardGlobally={false}
          autoFocus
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
          onChange={(elements, state, files) => {
            if (state.isLoading) return;
            setFilled(true);
            setTool(state.activeTool.type);
            onKeep({
              elements,
              files: Object.fromEntries(
                Object.entries(files).map(([id, one]) => [
                  id,
                  { ...one, name: names.current.get(id) },
                ]),
              ),
              view: { x: state.scrollX, y: state.scrollY, zoom: state.zoom.value },
            });
          }}
        />
      </div>
    </div>
  );
}
