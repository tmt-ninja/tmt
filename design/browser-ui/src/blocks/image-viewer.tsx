import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
} from 'react';
import { Button, DialogContent, DialogTitle } from '../ui/index.js';
import type { BlockImage } from './image-block.js';

export const imageIdentity = (image: BlockImage, index: number) => image.id ?? String(index);
export const imageTileKey = (image: BlockImage, index: number) =>
  JSON.stringify([imageIdentity(image, index), image.preview ?? image.src]);

interface Size {
  width: number;
  height: number;
}
/** The image's scale (1 is one image pixel per CSS pixel) and its top-left corner in the canvas. */
interface View {
  scale: number;
  x: number;
  y: number;
}
interface Point {
  x: number;
  y: number;
}

/** The zoom buttons and keys step along these scales; a pinch or Ctrl+wheel zooms freely. */
const STEPS = [0.1, 0.25, 0.33, 0.5, 0.67, 0.75, 1, 1.25, 1.5, 2, 3, 4, 6, 8];
const MAX_SCALE = 8;
/** One arrow press pans this far; with Shift, a canvas's width or height less this. */
const KEY_PAN = 48;
/** The touch travel that changes image (sideways) or closes the viewer (down), at fit. */
const SWIPE = 50;
const SWIPE_CLOSE = 80;

/** The whole image in the canvas, never enlarged past its own pixels. */
const fitScale = (image: Size, box: Size) =>
  Math.min(1, box.width / image.width, box.height / image.height);

/** An image smaller than the canvas sits centred; a larger one cannot be dragged off its edges. */
function clamp(view: View, image: Size, box: Size): View {
  const axis = (offset: number, length: number, room: number) =>
    length <= room ? (room - length) / 2 : Math.min(0, Math.max(room - length, offset));
  return {
    scale: view.scale,
    x: axis(view.x, image.width * view.scale, box.width),
    y: axis(view.y, image.height * view.scale, box.height),
  };
}

/** Scales about `point`, so the pixel under the pointer (or the canvas centre) stays put. */
function zoomAbout(view: View, scale: number, point: Point, image: Size, box: Size): View {
  const next = Math.max(fitScale(image, box), Math.min(MAX_SCALE, scale));
  const ratio = next / view.scale;
  return clamp(
    {
      scale: next,
      x: point.x - (point.x - view.x) * ratio,
      y: point.y - (point.y - view.y) * ratio,
    },
    image,
    box,
  );
}

/**
 * The full-size viewer of an image block (#6969): it fills the window (or its mockup stage) and
 * opens with the image fitted. Zoom by the buttons, + and -, Ctrl+wheel or a trackpad or touch
 * pinch, about the pointer; 1:1 by its button, `1` or a double-click, and back with `0`. Once the
 * image is larger than the canvas it pans by drag (mouse, pen or one finger), by wheel or
 * two-finger trackpad scroll, and by the arrow keys. At fit the arrows and a sideways swipe change
 * image, and a downward swipe closes, as Escape does.
 */
export function ImageViewer({
  images,
  open,
  index,
  failed,
  onMove,
  onClose,
  onCloseAutoFocus,
}: {
  images: readonly BlockImage[];
  open: boolean;
  index: number;
  failed: ReadonlySet<string>;
  onMove(delta: number): void;
  onClose(): void;
  /** The host returns focus to the image that opened the viewer. */
  onCloseAutoFocus(): void;
}) {
  const at = Math.min(index, images.length - 1);
  const current = images[at];
  const id = current ? imageIdentity(current, at) : undefined;
  const load = current?.loadOriginal;
  const [attempt, setAttempt] = useState(0);
  const [original, setOriginal] = useState<{
    id: typeof id;
    load: typeof load;
    attempt: number;
    url?: string;
  }>();
  useEffect(() => {
    if (!open || !load || current?.src) return;
    const request = new AbortController();
    void Promise.resolve()
      .then(() => {
        if (request.signal.aborted) return;
        return load(request.signal);
      })
      .then(
        (url) => {
          if (!request.signal.aborted) setOriginal({ id, load, attempt, url });
        },
        () => {
          if (!request.signal.aborted) setOriginal({ id, load, attempt });
        },
      );
    return () => request.abort();
  }, [open, id, current?.src, load, attempt]);
  const resolved =
    original?.id === id && original?.load === load && original?.attempt === attempt
      ? original
      : undefined;
  const originalUrl = current?.src || resolved?.url;
  const displayedUrl = originalUrl || current?.preview;
  const canvas = useRef<HTMLDivElement>(null);
  const [box, setBox] = useState<Size>();
  const [measured, setNatural] = useState<{ url: string; id: typeof id; size: Size }>();
  const natural = measured?.url === displayedUrl && measured?.id === id ? measured?.size : undefined;
  const remember = (node: HTMLImageElement) => {
    if (!displayedUrl || !node.naturalWidth) return;
    setNatural({ url: displayedUrl, id, size: { width: node.naturalWidth, height: node.naturalHeight } });
  };
  // `undefined` while fitted: the fit follows the canvas as it resizes.
  const [zoomed, setZoomed] = useState<View>();
  const [dragging, setDragging] = useState(false);
  const pointers = useRef(new Map<number, Point>());
  const gesture = useRef<
    | { kind: 'pan' | 'swipe'; from: Point; view: View; touch: boolean }
    | { kind: 'pinch'; distance: number; middle: Point; view: View }
    | undefined
  >(undefined);

  useLayoutEffect(() => {
    const node = canvas.current;
    if (!node) return;
    const measure = () => setBox({ width: node.clientWidth, height: node.clientHeight });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [id]);
  // A different item or a newly loaded original opens fitted.
  useLayoutEffect(() => {
    setZoomed(undefined);
    setDragging(false);
    pointers.current.clear();
    gesture.current = undefined;
  }, [id, displayedUrl]);

  const ready = natural && box && box.width > 0 && box.height > 0 ? { natural, box } : undefined;
  const canZoom = !!originalUrl && !!ready;
  const fit = ready ? fitScale(ready.natural, ready.box) : 1;
  const view: View | undefined = ready
    ? zoomed
      ? clamp(zoomed, ready.natural, ready.box)
      : clamp({ scale: fit, x: 0, y: 0 }, ready.natural, ready.box)
    : undefined;
  const overflow = (axis: 'x' | 'y') =>
    !!ready &&
    !!view &&
    (axis === 'x'
      ? ready.natural.width * view.scale > ready.box.width + 0.5
      : ready.natural.height * view.scale > ready.box.height + 0.5);
  const pannable = overflow('x') || overflow('y');
  const centre = (): Point => ({ x: (box?.width ?? 0) / 2, y: (box?.height ?? 0) / 2 });
  const set = (next: View) => {
    if (!ready) return;
    setZoomed(Math.abs(next.scale - fit) < 0.001 ? undefined : next);
  };
  const zoomTo = (scale: number, point = centre()) => {
    if (!canZoom || !ready || !view) return;
    set(zoomAbout(view, scale, point, ready.natural, ready.box));
  };
  const step = (direction: 1 | -1) => {
    if (!view) return;
    const next =
      direction > 0
        ? (STEPS.find((value) => value > view.scale * 1.01) ?? MAX_SCALE)
        : ([...STEPS].reverse().find((value) => value < view.scale / 1.01) ?? 0);
    zoomTo(next);
  };
  // The size a double-click or `1` shows: the image's own pixels, or twice that if it already fits.
  const actual = fit < 1 ? 1 : 2;
  const pan = (dx: number, dy: number) => {
    if (!ready || !view) return;
    set(clamp({ scale: view.scale, x: view.x + dx, y: view.y + dy }, ready.natural, ready.box));
  };

  // A wheel listener must not be passive, or a trackpad pinch (Ctrl+wheel) zooms the whole page.
  const wheel = useRef<(event: WheelEvent) => void>(() => {});
  wheel.current = (event) => {
    event.preventDefault();
    if (!ready || !view || !canvas.current) return;
    const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? ready.box.height : 1;
    if (event.ctrlKey || event.metaKey) {
      const bounds = canvas.current.getBoundingClientRect();
      zoomTo(view.scale * Math.exp((-event.deltaY * unit) / 200), {
        x: event.clientX - bounds.left,
        y: event.clientY - bounds.top,
      });
    } else pan(-event.deltaX * unit, -event.deltaY * unit);
  };
  useEffect(() => {
    const node = canvas.current;
    if (!node) return;
    const listener = (event: WheelEvent) => wheel.current(event);
    node.addEventListener('wheel', listener, { passive: false });
    return () => node.removeEventListener('wheel', listener);
  }, [id]);

  const local = (event: { clientX: number; clientY: number }): Point => {
    const bounds = canvas.current!.getBoundingClientRect();
    return { x: event.clientX - bounds.left, y: event.clientY - bounds.top };
  };
  const pinch = () => {
    const [a, b] = [...pointers.current.values()];
    return {
      distance: Math.hypot(a!.x - b!.x, a!.y - b!.y),
      middle: { x: (a!.x + b!.x) / 2, y: (a!.y + b!.y) / 2 },
    };
  };
  /** Starts the gesture the pointers now down make: two pinch; one pans an image larger than the
   * canvas, or (a finger, at fit) swipes. */
  const begin = (touch: boolean) => {
    const points = [...pointers.current.values()];
    if (!view || points.length === 0) gesture.current = undefined;
    else if (points.length >= 2)
      gesture.current = canZoom ? { kind: 'pinch', ...pinch(), view } : undefined;
    else gesture.current = { kind: pannable ? 'pan' : 'swipe', from: points[0]!, view, touch };
  };
  const down = (event: PointerEvent<HTMLDivElement>) => {
    if (event.pointerType === 'mouse' && event.button !== 0) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    pointers.current.set(event.pointerId, local(event));
    begin(event.pointerType === 'touch');
    setDragging(gesture.current?.kind === 'pan');
  };
  const move = (event: PointerEvent<HTMLDivElement>) => {
    if (!pointers.current.has(event.pointerId) || !ready) return;
    pointers.current.set(event.pointerId, local(event));
    const current = gesture.current;
    if (current?.kind === 'pan') {
      const point = pointers.current.get(event.pointerId)!;
      set(
        clamp(
          {
            scale: current.view.scale,
            x: current.view.x + point.x - current.from.x,
            y: current.view.y + point.y - current.from.y,
          },
          ready.natural,
          ready.box,
        ),
      );
    } else if (current?.kind === 'pinch' && pointers.current.size >= 2) {
      const now = pinch();
      const zoomed = zoomAbout(
        current.view,
        (current.view.scale * now.distance) / Math.max(1, current.distance),
        current.middle,
        ready.natural,
        ready.box,
      );
      set(
        clamp(
          {
            scale: zoomed.scale,
            x: zoomed.x + now.middle.x - current.middle.x,
            y: zoomed.y + now.middle.y - current.middle.y,
          },
          ready.natural,
          ready.box,
        ),
      );
    }
  };
  const up = (event: PointerEvent<HTMLDivElement>) => {
    const point = pointers.current.get(event.pointerId);
    if (!point) return;
    pointers.current.delete(event.pointerId);
    const ended = gesture.current;
    if (ended?.kind === 'swipe' && ended.touch && event.type === 'pointerup') {
      const dx = point.x - ended.from.x;
      const dy = point.y - ended.from.y;
      if (Math.abs(dx) > SWIPE && Math.abs(dx) > Math.abs(dy)) onMove(dx < 0 ? 1 : -1);
      else if (dy > SWIPE_CLOSE && dy > Math.abs(dx)) onClose();
    }
    // A pinch that drops to one finger goes on as a pan (or swipe) from where it is.
    begin(ended?.kind === 'pinch' || (ended !== undefined && ended.touch));
    setDragging(gesture.current?.kind === 'pan');
  };

  const keys = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const far = (length: number | undefined) =>
      event.shiftKey ? Math.max(KEY_PAN, (length ?? 0) - KEY_PAN) : KEY_PAN;
    const horizontal = event.key === 'ArrowLeft' ? 1 : event.key === 'ArrowRight' ? -1 : 0;
    const vertical = event.key === 'ArrowUp' ? 1 : event.key === 'ArrowDown' ? -1 : 0;
    if (horizontal && overflow('x')) pan(horizontal * far(box?.width), 0);
    else if (horizontal) onMove(-horizontal);
    else if (vertical && overflow('y')) pan(0, vertical * far(box?.height));
    else if (event.key === '+' || event.key === '=') step(1);
    else if (event.key === '-') step(-1);
    else if (event.key === '0') setZoomed(undefined);
    else if (event.key === '1') zoomTo(actual);
    else return;
    event.preventDefault();
  };

  const unavailable =
    !current ||
    current.status === 'error' ||
    current.status === 'not-found' ||
    failed.has(imageTileKey(current, at));
  const percent = `${Math.round((view?.scale ?? 1) * 100)}%`;
  return (
    <DialogContent
      className="tmt-block-image-viewer"
      onKeyDown={keys}
      onCloseAutoFocus={(event) => {
        event.preventDefault();
        onCloseAutoFocus();
      }}
    >
      <DialogTitle>{current?.caption || current?.alt || 'Image viewer'}</DialogTitle>
      <div
        ref={canvas}
        className="tmt-block-image-viewer-canvas"
        data-pannable={pannable || undefined}
        data-dragging={dragging || undefined}
        data-scale={canZoom && view ? view.scale.toFixed(3) : undefined}
        onPointerDown={unavailable ? undefined : down}
        onPointerMove={move}
        onPointerUp={up}
        onPointerCancel={up}
        onLostPointerCapture={up}
        onDoubleClick={(event) => {
          if (unavailable || !view) return;
          if (zoomed) setZoomed(undefined);
          else zoomTo(actual, local(event));
        }}
      >
        {current &&
          (unavailable ? (
            <div
              className="tmt-block-image-placeholder tmt-block-image-failed"
              role="group"
              aria-label={current.alt}
            >
              <span>
                {current.status === 'not-found'
                  ? current.notice || 'File not found'
                  : '× Failed to load'}
              </span>
            </div>
          ) : displayedUrl && (
            <img
              key={displayedUrl}
              src={displayedUrl}
              alt={current.alt}
              draggable={false}
              ref={(node) => {
                if (node?.complete && !natural) remember(node);
              }}
              onLoad={(event) => remember(event.currentTarget)}
              style={
                view && natural
                  ? {
                      width: natural.width,
                      height: natural.height,
                      transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})`,
                    }
                  : { visibility: 'hidden' }
              }
            />
          ))}
      </div>
      <div className="tmt-block-image-viewer-controls">
        {images.length > 1 && (
          <>
            <Button
              type="button"
              variant="outline"
              size="icon-xs"
              aria-label="Previous image"
              disabled={index === 0}
              onClick={() => onMove(-1)}
            >
              ←
            </Button>
            <span aria-live="polite">
              {index + 1} / {images.length}
            </span>
            <Button
              type="button"
              variant="outline"
              size="icon-xs"
              aria-label="Next image"
              disabled={index >= images.length - 1}
              onClick={() => onMove(1)}
            >
              →
            </Button>
          </>
        )}
        <Button
          type="button"
          variant="outline"
          size="icon-xs"
          aria-label="Zoom out"
          disabled={!canZoom || !view || view.scale <= fit + 0.001}
          onClick={() => step(-1)}
        >
          −
        </Button>
        {canZoom && <span className="tmt-block-image-viewer-scale">{percent}</span>}
        <Button
          type="button"
          variant="outline"
          size="icon-xs"
          aria-label="Zoom in"
          disabled={!canZoom || !view || view.scale >= MAX_SCALE - 0.001}
          onClick={() => step(1)}
        >
          +
        </Button>
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={!canZoom}
          aria-label={zoomed ? 'Fit to window' : 'Actual size'}
          onClick={() => (zoomed ? setZoomed(undefined) : zoomTo(actual))}
        >
          {zoomed ? 'Fit' : '1:1'}
        </Button>
        {resolved && !originalUrl ? (
          <>
            <span role="status">× Failed to load original</span>
            <Button type="button" variant="outline" size="xs" onClick={() => setAttempt(attempt + 1)}>
              Retry
            </Button>
          </>
        ) : current?.onDownload ? (
          <Button type="button" variant="outline" size="xs" onClick={current.onDownload}>
            Download
          </Button>
        ) : originalUrl && (
          <Button variant="outline" size="xs" asChild>
            <a
              href={originalUrl}
              download={current?.filename || 'image'}
              aria-label={`Download ${current?.filename || 'image'}`}
            >
              Download
            </a>
          </Button>
        )}
      </div>
    </DialogContent>
  );
}
