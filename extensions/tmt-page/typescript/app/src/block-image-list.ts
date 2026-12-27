import type { BlockFile } from '@tmt/browser-ui/blocks';

/** The image block's layouts and sizes, as the validator takes them. */
const LAYOUTS = ['carousel', 'grid', 'single'] as const;
const SIZES = ['s', 'm', 'l'] as const;

/** One image of an image block, read from its untrusted props as plain values. */
export interface BlockImageSpec {
  reference: string;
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
export function blockImages(block: { props: Record<string, unknown> }): {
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
    const caption = text(value.caption);
    const tag = text(value.tag);
    const filename = text(value.filename);
    return [
      {
        reference,
        // An agent may leave out alt text; the caption or the file's name stands in for it.
        alt: text(value.alt)?.trim() || caption || filename || 'Image',
        ...(caption && { caption }),
        ...(tag && { tag }),
        ...(filename && { filename }),
      },
    ];
  });
  // A file card (#6202) names its file. Its reference stays apart from the card: the owner's page
  // downloads it through its own path, and the shared reader's frame only asks the parent for it.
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
