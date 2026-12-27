import { previewType } from './attachment-file.js';

/** The caller owns admitted plaintext and clears it. Only a bounded, matching raster
 * reaches a browser decoder; the display copy never changes the descriptor's authority. */
export function rasterDataUrl(mediaType: string, bytes: Uint8Array): Promise<string> {
  const type = previewType(mediaType, bytes);
  if (!type) return Promise.reject(new Error('Not a bounded raster'));
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(new Blob([new Uint8Array(bytes)], { type }));
  });
}

// Remove the probe and data-URL fallback for block images when Remote alpha.329 is out of support.
const rasterBlobSupport = new WeakMap<Document, Promise<boolean>>();
const PROBE_PNG =
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==';

/** Test the actual parent policy once per document, after an authorized raster read. */
export function supportsRasterBlob(parent = document): Promise<boolean> {
  let support = rasterBlobSupport.get(parent);
  if (!support) {
    support = probeRasterBlob(parent);
    rasterBlobSupport.set(parent, support);
  }
  return support;
}

async function probeRasterBlob(parent: Document): Promise<boolean> {
  let url: string | undefined;
  try {
    const bytes = Uint8Array.from(atob(PROBE_PNG), (byte) => byte.charCodeAt(0));
    url = URL.createObjectURL(new Blob([bytes], { type: 'image/png' }));
    const image = parent.createElement('img');
    image.src = url;
    await image.decode();
    return true;
  } catch {
    return false;
  } finally {
    if (url) URL.revokeObjectURL(url);
  }
}
