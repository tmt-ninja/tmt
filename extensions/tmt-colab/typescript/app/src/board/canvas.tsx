// The drawing surface (#9466): the component, without its own menus, library and web embeds. This
// module and all it imports load when a board is opened, never with a page.
import './assets.js';
import '@excalidraw/excalidraw/index.css';
import './board.css';
import { CaptureUpdateAction, Excalidraw, exportToBlob } from '@excalidraw/excalidraw';
import type { ExcalidrawElement, FileId } from '@excalidraw/excalidraw/element/types';
import type { BinaryFileData, ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types';
import {
  ArrowUpRight,
  Circle,
  Eraser,
  Hand,
  ImagePlus,
  MousePointer2,
  Pencil,
  Redo2,
  SquareDashed,
  Square,
  Type,
  Undo2,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { editScene, lineStyle } from './scene.js';
import {
  parseBoard,
  readBoard,
  COLORS,
  type Board,
  type BoardEdit,
  type Color,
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
  replace(board: unknown): void;
  /** Put a picture into an empty place and look at it. */
  picture(file: Blob, name: string, size: readonly [number, number]): Promise<void>;
  look(view: BoardView): void;
}

type Tool =
  | 'selection'
  | 'hand'
  | 'freedraw'
  | 'rectangle'
  | 'ellipse'
  | 'arrow'
  | 'text'
  | 'eraser';
const TOOLS: readonly (readonly [Tool, string, typeof Hand, string])[] = [
  ['selection', 'Select', MousePointer2, 'V'],
  ['hand', 'Move the board', Hand, 'H'],
  ['freedraw', 'Pen', Pencil, 'P'],
  ['rectangle', 'Box', Square, 'R'],
  ['ellipse', 'Ellipse', Circle, 'O'],
  ['arrow', 'Arrow', ArrowUpRight, 'A'],
  ['text', 'Text', Type, 'T'],
  ['eraser', 'Eraser', Eraser, 'E'],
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

  const pick = (next: Tool) => api?.setActiveTool({ type: next });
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
  };
  // The component keeps its history to itself; its keys are the only way in.
  const surface = useRef<HTMLDivElement>(null);
  const press = (redo: boolean) => {
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    surface.current?.querySelector('.excalidraw')?.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: redo ? 'Z' : 'z',
        code: 'KeyZ',
        shiftKey: redo,
        ctrlKey: !mac,
        metaKey: mac,
        bubbles: true,
      }),
    );
  };
  const chooser = useRef<HTMLInputElement>(null);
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
    <div className="colab-board" ref={surface} data-tool={tool}>
      {!readonly && (
        <div className="colab-board-tools" role="toolbar" aria-label="Drawing tools">
          {TOOLS.map(([type, label, Icon, key]) => (
            <button
              key={type}
              type="button"
              aria-pressed={tool === type}
              aria-label={label}
              title={`${label} · ${key}`}
              onClick={() => pick(type)}
            >
              <Icon aria-hidden="true" />
            </button>
          ))}
          <button
            type="button"
            aria-label="Picture"
            title="Picture"
            onClick={() => chooser.current?.click()}
          >
            <ImagePlus aria-hidden="true" />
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
