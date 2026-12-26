// The pictures of a board on their way to the serve and back (#9466). It takes PNG, WebP, JPEG and
// GIF up to 1 MiB each.
export const PICTURE_BYTES = 1024 * 1024;
const TAKEN = new Set(['image/png', 'image/webp', 'image/jpeg', 'image/gif']);

export const pictureUrl = (file: Blob) =>
  new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error ?? new Error('The picture could not be read.'));
    reader.readAsDataURL(file);
  });
/** The page's policy lets nobody fetch a data URL. */
export function pictureBlob(url: string): Blob {
  const [head = '', body = ''] = url.split(',', 2);
  const type = /^data:([^;,]*)/.exec(head)?.[1] ?? '';
  const bytes = head.endsWith(';base64') ? atob(body) : decodeURIComponent(body);
  return new Blob([Uint8Array.from(bytes, (one) => one.charCodeAt(0))], { type });
}

export async function pictureSize(file: Blob): Promise<readonly [number, number]> {
  const { naturalWidth, naturalHeight } = await opened(file);
  return [naturalWidth || 800, naturalHeight || 600];
}
async function opened(file: Blob) {
  const image = new Image();
  image.src = await pictureUrl(file);
  await image.decode();
  return image;
}

/** Small enough to be kept. The words in a screen capture have to stay readable, so it gives up
 * quality before it gives up pixels. What is still too large then goes on as it is, and the board
 * says why it does not take it. */
export async function smallPicture(file: Blob): Promise<Blob> {
  if (TAKEN.has(file.type) && file.size <= PICTURE_BYTES) return file;
  const image = await opened(file);
  let small = file;
  for (const [scale, quality] of [
    [1, 0.92],
    [1, 0.82],
    [1, 0.7],
    [0.8, 0.8],
    [0.65, 0.8],
    [0.5, 0.75],
  ] as const) {
    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round((image.naturalWidth || 800) * scale));
    canvas.height = Math.max(1, Math.round((image.naturalHeight || 600) * scale));
    canvas.getContext('2d')!.drawImage(image, 0, 0, canvas.width, canvas.height);
    const next = await new Promise<Blob | null>((done) =>
      canvas.toBlob(done, 'image/webp', quality),
    );
    if (next) small = next;
    if (small.size <= PICTURE_BYTES && TAKEN.has(small.type)) return small;
  }
  return small;
}

/** What was copied off a page without the addresses of its pictures, or nothing when it has none. The
 * component would ask their hosts for them, and the board asks nobody. */
export function withoutAddresses(copied: DataTransfer): DataTransfer | undefined {
  const page = new DOMParser().parseFromString(copied.getData('text/html'), 'text/html');
  const pictures = page.querySelectorAll('img');
  if (!pictures.length) return undefined;
  for (const picture of pictures) picture.remove();
  const own = new DataTransfer();
  for (const type of copied.types)
    if (type !== 'Files')
      own.setData(type, type === 'text/html' ? page.body.innerHTML : copied.getData(type));
  return own;
}
