import { type BlockImage, ImageBlock } from '@tmt/browser-ui/blocks';
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from 'react';
import { BlockImageSession } from './block-image-session.js';
import { type BlockImageSpec, blockImages } from './block-image-list.js';
import type { BlockRecord } from './block-model.js';
import { usePageFact } from './page-facts.js';
import type { BlockUpload } from './use-block-editing.js';
import {
  type DocumentImage,
  type DocumentImageInput,
  IMAGE_REFERENCE,
  readableBinding,
} from './document-images.js';

/** The one verified descriptor named by a full ID or an unambiguous 8-digit prefix. */
function descriptorOf(reference: string, descriptors: DocumentImageInput['descriptors'] = []) {
  if (!IMAGE_REFERENCE.test(reference)) return undefined;
  const token = reference.slice('colab-attachment:'.length);
  const matches = descriptors.filter((d) =>
    token.length === 8 ? d.attachmentId.startsWith(token) : d.attachmentId === token,
  );
  return matches.length === 1 ? matches[0] : undefined;
}

export function holds(
  reference: string,
  descriptors: DocumentImageInput['descriptors'] | undefined,
) {
  return descriptorOf(reference, descriptors) !== undefined;
}

export function attachmentOf(
  reference: string,
  descriptors: DocumentImageInput['descriptors'] | undefined,
): string | undefined {
  return descriptorOf(reference, descriptors)?.attachmentId;
}

export type BlockImageSource = DocumentImageInput;

const BlockImagesContext = createContext<BlockImageSession | undefined>(undefined);

function openSession(
  binding: BlockImageSource['binding'],
  scope: string | undefined,
  before?: BlockImageSession,
) {
  if (binding && scope !== 'closed' && scope !== 'blocked')
    return new BlockImageSession(binding, scope, undefined, before);
}

function useBlockImageSession(source: BlockImageSource | undefined) {
  const binding = source?.binding;
  const readable = readableBinding(source);
  const scope = binding?.scope?.();
  const [session, setSession] = useState(() => openSession(readable, scope));
  const latest = useRef(session);
  useLayoutEffect(() => {
    // The first drawing's own session, unless its effects ran before and closed it. While the
    // connection is away it keeps what it read, and its successor takes that over.
    const before = latest.current;
    const held = before?.holds(binding) ? before : undefined;
    const own = held?.matches(readable, scope)
      ? held
      : (openSession(readable, scope, held) ?? held);
    if (before !== own) before?.close();
    else own?.resume();
    latest.current = own;
    setSession(own);
  }, [binding, readable, scope]);
  useLayoutEffect(() => () => latest.current?.close(), []);
  const current = session?.holds(binding) ? session : undefined;
  useLayoutEffect(() => {
    current?.sync(source?.descriptors ?? []);
  }, [current, source?.descriptors]);
  return current;
}

/** The images of the blocks inside: a new session draws the image blocks and no other. */
export function BlockImages({ children }: { children: ReactNode }) {
  return (
    <BlockImagesContext.Provider value={useBlockImageSession(usePageFact('imageSource'))}>
      {children}
    </BlockImagesContext.Provider>
  );
}

function useBlockImages(
  source: DocumentImageInput | undefined,
  images: readonly BlockImageSpec[],
  uploading: boolean,
) {
  const session = useContext(BlockImagesContext);
  const anchor = useRef<HTMLSpanElement>(null);
  const [, refresh] = useReducer((version: number) => version + 1, 0);
  const descriptors = source?.descriptors;
  const wanted = useMemo(() => {
    const entries = new Map<string, NonNullable<ReturnType<typeof descriptorOf>>>();
    if (!uploading) {
      for (const { reference } of images) {
        const descriptor = descriptorOf(reference, descriptors);
        if (descriptor) entries.set(reference, descriptor);
      }
    }
    return entries;
  }, [descriptors, images, uploading]);
  useEffect(() => {
    if (!session || !wanted.size) return;
    const listener = {
      priority() {
        const rect = anchor.current?.closest('[data-block-id]')?.getBoundingClientRect();
        return rect ? Math.max(rect.top - window.innerHeight, -rect.bottom, 0) : Infinity;
      },
      changed: refresh,
    };
    const stop = [...new Set(wanted.values())].map((descriptor) =>
      session.watch(descriptor, listener),
    );
    // Account for budget decisions made when the requests registered.
    refresh();
    return () => stop.forEach((unwatch) => unwatch());
  }, [session, wanted]);

  const found = new Map<string, DocumentImage>();
  for (const [reference, descriptor] of wanted) {
    const result = session?.result(descriptor);
    if (result) found.set(reference, { reference, ...result });
  }
  const retry = useCallback(
    (reference: string) => {
      const descriptor = wanted.get(reference);
      if (descriptor) session?.retry(descriptor);
    },
    [session, wanted],
  );
  return { anchor, found, retry };
}

/** The honest copy of a tile the page does not draw. */
const NOTICES = {
  outside: 'Image not shown on this page',
  missing: 'File not found',
  unsupported: 'Not an image',
  limit: 'Too many images to show here',
  'not-here': 'Image not available here',
} as const;

/**
 * What the DS image part draws for one image (#6005 image step, the spec's states): the read
 * image; the grey tile while it is read; `× Failed to load` with Retry when the read failed; and a
 * not-found tile, never fetched, for a reference the page does not hold or any other source.
 */
export function drawnImage(
  spec: BlockImageSpec,
  found: ReadonlyMap<string, DocumentImage>,
  source: DocumentImageInput | undefined,
  retry?: (reference: string) => void,
): BlockImage {
  const base = {
    src: '',
    alt: spec.alt,
    ...(spec.caption && { caption: spec.caption }),
    ...(spec.tag && { tag: spec.tag }),
    ...(spec.filename && { filename: spec.filename }),
  };
  const notFound = (notice: string): BlockImage => ({ ...base, status: 'not-found', notice });
  if (!IMAGE_REFERENCE.test(spec.reference)) return notFound(NOTICES.outside);
  if (!holds(spec.reference, source?.descriptors)) return notFound(NOTICES.missing);
  if (!source?.binding) return notFound(NOTICES['not-here']);
  const image = found.get(spec.reference);
  if (!image) return { ...base, status: 'loading' };
  if ('url' in image) return { ...base, src: image.url, status: 'ready' };
  if (image.reason === 'unavailable')
    return {
      ...base,
      status: 'error',
      ...(retry && { onRetry: () => retry(spec.reference) }),
    };
  return notFound(NOTICES[image.reason]);
}

/** An image block: its attachments read through the page's authorized path, drawn by DS
 * `ImageBlock`, each unreadable one in its error state. */
export function StructuredImages({
  block,
  upload,
  onDownload,
}: {
  block: BlockRecord;
  /** This tab is adding the block's file (#6202): its tile while it uploads, or failed. */
  upload?: BlockUpload;
  /** Download a file card's file, by its full attachment ID, through the page's confirmed path. */
  onDownload?(attachmentId: string): void;
}) {
  const source = usePageFact('imageSource');
  const { images, files, variant, layout, size } = useMemo(() => blockImages(block), [block]);
  const { anchor, found, retry } = useBlockImages(source, images, !!upload || variant === 'file');
  if (upload) {
    // The spec's grey tile while the file uploads, then `× Failed to load` with Retry.
    const alt = images[0]?.alt ?? files[0]?.name ?? 'File';
    return (
      <ImageBlock
        images={[
          upload.state === 'loading'
            ? { src: '', alt, status: 'loading' }
            : { src: '', alt, status: 'error', onRetry: upload.retry },
        ]}
        layout="single"
        size={size}
      />
    );
  }
  return (
    <>
      <span ref={anchor} hidden />
      <ImageBlock
        images={
          variant === 'file' ? [] : images.map((image) => drawnImage(image, found, source, retry))
        }
        files={files.map(({ reference, ...file }) => {
          // Only a file the page lists can be downloaded, and never through a plain link.
          const id = reference && attachmentOf(reference, source?.descriptors);
          return id && onDownload ? { ...file, onDownload: () => onDownload(id) } : file;
        })}
        variant={variant}
        layout={layout}
        size={size}
      />
    </>
  );
}
