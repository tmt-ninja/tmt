import { type BlockFile, type BlockImage, ImageBlock } from '@tmt/browser-ui/blocks';
import {
  createContext,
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
import type { BlockRecord } from './block-model.js';
import type { BlockUpload } from './use-block-editing.js';
import { type DocumentImage, type DocumentImageInput, IMAGE_REFERENCE } from './document-images.js';

/** The image block's layouts and sizes, as the validator takes them. */
const LAYOUTS = ['carousel', 'grid', 'single'] as const;
const SIZES = ['s', 'm', 'l'] as const;

/** One image of an image block, read from its untrusted props as plain values. */
export interface BlockImageSpec {
  reference: string;
  preview?: string;
  alt: string;
  caption?: string;
  tag?: string;
  filename?: string;
}

const text = (value: unknown): string | undefined =>
  typeof value === 'string' ? value : undefined;

/** An image block's images and its validated layout and size (#6005 image step). Only a
 * `colab-attachment:` source is ever resolved; any other source (an `https:` one the serve admits
 * for agents) is drawn in its error state, never fetched. */
export function blockImages(block: BlockRecord): {
  images: BlockImageSpec[];
  files: (BlockFile & { reference?: string })[];
  variant: 'image' | 'file';
  layout: (typeof LAYOUTS)[number];
  size: (typeof SIZES)[number];
} {
  const list = Array.isArray(block.props.images) ? block.props.images.slice(0, 100) : [];
  const images = list.flatMap((item): BlockImageSpec[] => {
    if (!item || typeof item !== 'object') return [];
    const value = item as Record<string, unknown>;
    const reference = text(value.src);
    if (reference === undefined) return [];
    const preview = text(value.preview);
    const caption = text(value.caption);
    const tag = text(value.tag);
    const filename = text(value.filename);
    return [
      {
        reference,
        ...(preview && { preview }),
        // An agent may leave out alt text; the caption or the file's name stands in for it.
        alt: text(value.alt)?.trim() || caption || filename || 'Image',
        ...(caption && { caption }),
        ...(tag && { tag }),
        ...(filename && { filename }),
      },
    ];
  });
  // A file card (#6202) names its file; its reference is never handed to the part, which would draw
  // it as a plain link (the page's files are read only through the authorized path).
  const files = (Array.isArray(block.props.files) ? block.props.files.slice(0, 100) : []).flatMap(
    (item): (BlockFile & { reference?: string })[] => {
      if (!item || typeof item !== 'object') return [];
      const value = item as Record<string, unknown>;
      const name = text(value.name);
      if (!name) return [];
      const type = text(value.type);
      const reference = text(value.href);
      return [
        {
          name,
          size: text(value.size) ?? '',
          ...(type && { type }),
          ...(reference && { reference }),
        },
      ];
    },
  );
  return {
    images,
    files,
    variant: block.props.variant === 'file' ? 'file' : 'image',
    layout: LAYOUTS.find((value) => value === block.props.layout) ?? 'carousel',
    size: SIZES.find((value) => value === block.props.size) ?? 'm',
  };
}

/** The one verified descriptor named by a full ID or an unambiguous 8-digit prefix. */
function descriptorOf(reference: string, descriptors: DocumentImageInput['descriptors'] = []) {
  if (!IMAGE_REFERENCE.test(reference)) return undefined;
  const token = reference.slice('colab-attachment:'.length);
  const matches = descriptors.filter((d) =>
    token.length === 8 ? d.attachmentId.startsWith(token) : d.attachmentId === token,
  );
  return matches.length === 1 ? matches[0] : undefined;
}

function previewOf(spec: BlockImageSpec, descriptors: DocumentImageInput['descriptors'] = []) {
  const original = descriptorOf(spec.reference, descriptors);
  const preview = spec.preview && descriptorOf(spec.preview, descriptors);
  return original && preview && preview.attachmentId !== original.attachmentId
    ? preview
    : undefined;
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

export interface BlockImageSource extends DocumentImageInput {
  ready?: boolean;
}

export const BlockImagesContext = createContext<BlockImageSession | undefined>(undefined);

export function useBlockImageSession(source: BlockImageSource | undefined) {
  const binding = source?.ready === false ? undefined : source?.binding;
  const scope = binding?.scope?.();
  const [session, setSession] = useState<BlockImageSession>();
  useLayoutEffect(() => {
    if (!binding || scope === 'closed' || scope === 'blocked') return;
    const next = new BlockImageSession(binding, scope);
    setSession(next);
    return () => next.close();
  }, [binding, scope]);
  const current = session?.matches(binding, scope) ? session : undefined;
  useLayoutEffect(() => {
    current?.sync(source?.descriptors ?? []);
  }, [current, source?.descriptors]);
  return current;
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
      for (const image of images) {
        const preview = previewOf(image, descriptors);
        const descriptor = preview ?? descriptorOf(image.reference, descriptors);
        const reference = preview ? image.preview! : image.reference;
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
  const originals = useMemo(() => {
    const loads = new Map<string, (signal: AbortSignal) => Promise<string>>();
    if (!session) return loads;
    for (const image of images) {
      const descriptor = descriptorOf(image.reference, descriptors);
      if (descriptor && previewOf(image, descriptors))
        loads.set(image.reference, (signal) => session.load(descriptor, signal));
    }
    return loads;
  }, [descriptors, images, session]);
  return { anchor, found, retry, originals };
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
  loadOriginal?: BlockImage['loadOriginal'],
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
  const preview = previewOf(spec, source.descriptors);
  const reference = preview ? spec.preview! : spec.reference;
  const image = found.get(reference);
  if (!image) return { ...base, status: 'loading' };
  if ('url' in image)
    return preview
      ? { ...base, preview: image.url, status: 'ready', loadOriginal }
      : { ...base, src: image.url, status: 'ready' };
  if (image.reason === 'unavailable')
    return {
      ...base,
      status: 'error',
      ...(retry && { onRetry: () => retry(reference) }),
    };
  return notFound(NOTICES[image.reason]);
}

/** An image block: its attachments read through the page's authorized path, drawn by DS
 * `ImageBlock`, each unreadable one in its error state. */
export function StructuredImages({
  block,
  source,
  upload,
  onDownload,
}: {
  block: BlockRecord;
  source?: DocumentImageInput;
  /** This tab is adding the block's file (#6202): its tile while it uploads, or failed. */
  upload?: BlockUpload;
  /** Download a file card's file, by its full attachment ID, through the page's confirmed path. */
  onDownload?(attachmentId: string): void;
}) {
  const { images, files, variant, layout, size } = useMemo(() => blockImages(block), [block]);
  const { anchor, found, retry, originals } = useBlockImages(
    source, images, !!upload || variant === 'file',
  );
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
          variant === 'file'
            ? []
            : images.map((image, index) => ({
                ...drawnImage(image, found, source, retry, originals.get(image.reference)),
                id: JSON.stringify([image.reference, index]),
              }))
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
