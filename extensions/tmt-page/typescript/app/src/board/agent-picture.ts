import { binary, encodeBinary, requireValue } from '@tmt/colab-client';
import { mountUrl } from '../bootstrap.js';
import { jsonResponse } from '../registration.js';
import { getTheme } from '../theme.js';
import { pictureOf } from './canvas.js';
import { PICTURE_BYTES } from './pictures.js';
import type { BoardItem } from './structure.js';

/** The serve takes a request of 64 KiB. */
const PART_BYTES = 32 * 1024;
const ITEMS_BYTES = 16 * 1024 * 1024;

/**
 * The picture that an agent asked for with `board show --picture` (#9466). The things come with the
 * ask, so the board that a person has open here is not touched. Only this browser can answer, and
 * the serve asks another tab after a while.
 */
export async function drawForAgent(ask: string): Promise<void> {
  const mount = mountUrl();
  const read = async (what: string, cap: number) =>
    (await jsonResponse(await fetch(new URL(`api/board-picture/${what}`, mount)), cap)) as Record<
      string,
      unknown
    >;
  const send = async (index: number, count: number, bytes = '') => {
    const response = await fetch(new URL('api/board-picture', mount), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ version: 1, ask, index, count, bytes }),
    });
    requireValue(response.ok);
  };
  try {
    const { items, files = [] } = await read(ask, ITEMS_BYTES);
    const pictures = new Map<string, Blob>();
    for (const file of files as string[]) {
      const { kind, bytes } = await read(`${ask}/${file}`, 2 * PICTURE_BYTES);
      pictures.set(file, new Blob([binary(bytes, PICTURE_BYTES)], { type: kind as string }));
    }
    const drawn = await pictureOf(
      Object.values(items as Record<string, BoardItem>),
      pictures,
      getTheme() === 'dark',
    );
    const picture = new Uint8Array(await drawn.arrayBuffer());
    const count = Math.ceil(picture.length / PART_BYTES);
    for (let index = 0; index < count; index++)
      await send(
        index,
        count,
        encodeBinary(picture.subarray(index * PART_BYTES, (index + 1) * PART_BYTES)),
      );
  } catch {
    await send(0, 0).catch(() => undefined);
  }
}
