import { attachment } from '@tmt/colab-client';
import { attachmentFilename, RASTER_TYPES, storedMediaType } from './attachment-file.js';
import type { AttachmentInput, StoredAttachment } from './attachment-service.js';
import type { BlockType } from './block-model.js';
import type { DocumentFiles } from './document-files.js';

/**
 * Files a person adds to a page of blocks (#6202): each is uploaded against the page's attachment
 * target and shown by a new image block (a raster image) or a file card (anything else); the
 * blocks and the page's attachment list change in one batch.
 */

/** What the editor adds files through: how many the page lists now, and one upload. */
export interface BlockFiles {
  count(): number;
  upload(input: AttachmentInput): Promise<StoredAttachment>;
}

export async function uploadBlockFile(files: DocumentFiles, input: AttachmentInput) {
  // The first document can accept a drop while its attachment view is still verifying.
  await files.attachments.settle?.();
  return files.attachments.upload(input, files.target(), () => {});
}

/** The page did not take a file, and the message tells the person why. */
export class BlockFileRefused extends Error {}

/** Why a file is not added. */
export type BlockFileRefusal = 'empty' | 'too-large' | 'unreadable';

/** A picked file, read and checked: what is uploaded, and whether it draws as an image. */
export interface BlockFile {
  input: AttachmentInput;
  image: boolean;
}

/** A file card's size, short: 16 B, 2.4 KB, 8 MB (binary multiples). */
export function cardSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const [value, unit] = bytes < 1024 * 1024 ? [bytes / 1024, 'KB'] : [bytes / 1024 / 1024, 'MB'];
  return `${value < 10 ? Number(value.toFixed(1)) : Math.round(value)} ${unit}`;
}

/** Whether a page that lists `listed` files can take `adding` more (the descriptor cap). */
export const fitsAttachments = (listed: number, adding: number) =>
  listed + adding <= attachment.DOCUMENT_ATTACHMENTS;

/** Reads a picked file. Its bytes, not its name or the browser's declared type, decide what it is
 * (`storedMediaType`): a raster image draws as an image, anything else as a file card. */
export async function readBlockFile(file: File): Promise<BlockFile | BlockFileRefusal> {
  if (file.size === 0) return 'empty';
  if (file.size > attachment.ATTACHMENT_PLAINTEXT_BYTES) return 'too-large';
  let bytes: Uint8Array;
  try {
    bytes = new Uint8Array(await file.arrayBuffer());
  } catch {
    return 'unreadable';
  }
  if (bytes.length === 0) return 'empty';
  if (bytes.length > attachment.ATTACHMENT_PLAINTEXT_BYTES) return 'too-large';
  const mediaType = storedMediaType(bytes);
  return {
    input: { filename: attachmentFilename(file.name), mediaType, bytes },
    image: (RASTER_TYPES as readonly string[]).includes(mediaType),
  };
}

/** The block that shows `file`: an image block of the stored attachment, or a file card. The
 * placeholder drawn while it uploads has no stored attachment yet. */
export function fileBlock(
  { input, image }: BlockFile,
  stored?: Pick<StoredAttachment, 'original'>,
) {
  const { filename: name, mediaType, bytes } = input;
  return shownFile({ name, mediaType, size: bytes.length, image }, stored);
}
/** The same for a file that is stored already (#9447). */
export function storedBlock(stored: Pick<StoredAttachment, 'original'>) {
  const { filename: name, mediaType, plaintextBytes } = stored.original.descriptor;
  const image = (RASTER_TYPES as readonly string[]).includes(mediaType);
  return shownFile({ name, mediaType, size: Number(plaintextBytes), image }, stored);
}
function shownFile(
  {
    name,
    mediaType,
    size,
    image,
  }: { name: string; mediaType: string; size: number; image: boolean },
  stored?: Pick<StoredAttachment, 'original'>,
): { type: BlockType; props: Record<string, unknown> } {
  const reference = `colab-attachment:${stored?.original.descriptor.attachmentId ?? '00000000'}`;
  if (image)
    return { type: 'image', props: { layout: 'single', images: [{ src: reference, alt: name }] } };
  return {
    type: 'image',
    props: {
      variant: 'file',
      files: [
        {
          name,
          size: cardSize(size),
          type: mediaType,
          ...(stored && { href: reference }),
        },
      ],
    },
  };
}
