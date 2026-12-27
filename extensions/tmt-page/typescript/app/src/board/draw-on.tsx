// "Draw on this" (#9466): a picture or a mockup of the page goes onto the board of the conversation.
import { PenLine } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { framePictures } from '../renderer.js';
import { drawOn, type Drawing } from './boards.js';

const PLACES = '.tmt-block-images img, .tmt-block-mockup iframe';

const png = (canvas: HTMLCanvasElement) =>
  new Promise<Blob>((resolve, reject) =>
    canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new Error('Not drawn.'))), 'image/png'),
  );
async function draw(image: HTMLImageElement, width: number, height: number, scale: number) {
  await image.decode();
  const canvas = document.createElement('canvas');
  canvas.width = Math.round(width * scale);
  canvas.height = Math.round(height * scale);
  const pen = canvas.getContext('2d')!;
  pen.fillStyle = '#fff';
  pen.fillRect(0, 0, canvas.width, canvas.height);
  pen.drawImage(image, 0, 0, canvas.width, canvas.height);
  return png(canvas);
}

/** The pictures and mockups that stand on the page now. */
export const drawable = () =>
  [...document.querySelectorAll(PLACES)]
    .filter((target) => target.closest('.canvas-structured'))
    .slice(0, 6)
    .map((target) => ({
      target,
      name: target instanceof HTMLImageElement ? target.alt || 'Picture' : 'Mockup',
    }));

export async function takeDrawing(target: Element): Promise<Drawing | undefined> {
  if (target instanceof HTMLImageElement) {
    const { naturalWidth: width, naturalHeight: height } = target;
    if (!width) return undefined;
    const by = Math.min(1, 2000 / Math.max(width, height));
    return {
      file: await draw(target, width, height, by),
      name: target.alt || 'Picture',
      size: [width * by, height * by],
    };
  }
  const drawn = await framePictures.get(target as HTMLIFrameElement)?.();
  if (!drawn) return undefined;
  const image = new Image();
  image.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(drawn.svg)}`;
  const scale = Math.min(2, 4000 / Math.max(drawn.width, drawn.height));
  return {
    file: await draw(image, drawn.width, drawn.height, scale),
    name:
      target.closest('.tmt-block-mockup')?.querySelector('.tmt-block-mockup-name')?.textContent ||
      'Mockup',
    size: [drawn.width, drawn.height],
  };
}

export function DrawOn() {
  const [at, setAt] = useState<{ target: Element; top: number; right: number }>();
  const [state, setState] = useState<'busy' | 'failed'>();
  // Chat opens and the page moves under a pointer that rests: that is nobody pointing at a picture.
  const pressed = useRef<readonly [number, number]>(undefined);
  useEffect(() => {
    const placed = (target: Element) => {
      const box = target.getBoundingClientRect();
      return { target, top: Math.max(box.top, 60) + 8, right: innerWidth - box.right + 8 };
    };
    const place = (target: Element) => setAt(placed(target));
    // Without a pointer that hovers, the button stands on the picture in the middle of the window.
    if (matchMedia('(hover: none)').matches) {
      let frame = 0;
      let last = '';
      const look = () => {
        frame = requestAnimationFrame(look);
        const middle = innerHeight / 2;
        const seen = [...document.querySelectorAll(PLACES)].find((one) => {
          const { top, bottom, height } = one.getBoundingClientRect();
          return (
            height > 80 && top < middle && bottom > middle && one.closest('.canvas-structured')
          );
        });
        const box = seen?.getBoundingClientRect();
        const now = box ? `${Math.round(box.top)} ${Math.round(box.right)}` : '';
        if (now === last) return;
        last = now;
        if (seen) place(seen);
        else setAt(undefined);
      };
      look();
      return () => cancelAnimationFrame(frame);
    }
    const over = (event: Event) => {
      const node = event.target as Element | null;
      if (node?.closest('.board-draw-on')) return;
      const [x, y] = pressed.current ?? [];
      if (event.type === 'pointerover' && x !== undefined && y !== undefined) {
        const { clientX, clientY } = event as PointerEvent;
        if (Math.hypot(clientX - x, clientY - y) < 4) return;
      }
      pressed.current = undefined;
      const block = node?.closest('.tmt-block-images figure, .tmt-block-mockup');
      const target = block?.closest('.canvas-structured') && block.querySelector(PLACES);
      if (!target) return setAt(undefined);
      setState(undefined);
      place(target);
    };
    // The pointer rests inside a mockup's frame, which tells the page nothing: the button goes along.
    const along = () =>
      setAt((now) => {
        if (!now?.target.isConnected) return undefined;
        const box = now.target.getBoundingClientRect();
        return box.bottom < 110 || box.top > innerHeight ? undefined : placed(now.target);
      });
    document.addEventListener('pointerover', over);
    document.addEventListener('focusin', over);
    addEventListener('scroll', along, true);
    return () => {
      document.removeEventListener('pointerover', over);
      document.removeEventListener('focusin', over);
      removeEventListener('scroll', along, true);
    };
  }, []);
  if (!at) return null;
  return (
    <button
      type="button"
      className="board-draw-on"
      style={{ top: at.top, right: at.right }}
      disabled={state === 'busy'}
      onClick={async (event) => {
        pressed.current = [event.clientX, event.clientY];
        setState('busy');
        try {
          const drawing = await takeDrawing(at.target);
          if (!drawing || !drawOn(drawing)) throw new Error('Nothing to draw on.');
          setAt(undefined);
        } catch {
          setState('failed');
        }
      }}
    >
      <PenLine aria-hidden="true" />{' '}
      {state === 'failed' ? 'This cannot go on a board' : 'Draw on this'}
    </button>
  );
}
