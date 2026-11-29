import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { FileText } from 'lucide-react';
import { Button, Dialog, UiTheme } from '../ui/index.js';
import { ImageViewer, imageIdentity, imageTileKey } from './image-viewer.js';

export interface BlockImage {
  /** Full-size source when already available. */
  src: string;
  id?: string;
  preview?: string;
  loadOriginal?(signal: AbortSignal): Promise<string>;
  onDownload?(): void;
  alt: string;
  caption?: string;
  tag?: string;
  /** `loading` is the grey tile; `error` a read that failed (with Retry when `onRetry` is given);
   * `not-found` a file the host does not show, with `notice` as its honest copy and no Retry. */
  status?: 'loading' | 'ready' | 'error' | 'not-found';
  /** The `not-found` tile's text (default "File not found"). */
  notice?: string;
  filename?: string;
  /** The host swaps this source in place (an attachment it resolves), so a load error before the
   * swap is not a failure. */
  hostResolved?: boolean;
  onRetry?(): void;
}
export interface BlockFile {
  name: string;
  size: string;
  /** The file's media type; the card shows the type icon, not this string. */
  type?: string;
  /** A plain download link; a host that confirms downloads passes `onDownload` instead. */
  href?: string;
  /** Download through the host's own path (a confirmation, an authorized read). */
  onDownload?(): void;
}
export interface ImageBlockProps {
  images: readonly BlockImage[];
  files?: readonly BlockFile[];
  variant?: 'image' | 'file';
  layout?: 'carousel' | 'grid' | 'single';
  size?: 's' | 'm' | 'l';
}

/** The caller supplies admitted attachment URLs and retry/download ownership. */
export function ImageBlock({
  images,
  files = [],
  variant = 'image',
  layout = 'carousel',
  size = 'm',
}: ImageBlockProps) {
  const [index, setIndex] = useState(0);
  const [open, setOpen] = useState(false);
  const [session, setSession] = useState(0);
  const [failed, setFailed] = useState<ReadonlySet<string>>(() => new Set());
  const opener = useRef<HTMLButtonElement>(null);
  const openerIndex = useRef(0);
  // Set when the viewer closes: the opener takes focus once the render that reveals it commits.
  const [restoreFocus, setRestoreFocus] = useState(false);
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {
    setIndex((previous) => Math.max(0, Math.min(previous, images.length - 1)));
    if (images.length === 0) setOpen(false);
  }, [images.length]);
  // After commit, not on a frame: a single-image layout shows the opener only once its index
  // has rendered, and a frame can run before that render commits (#5249).
  useLayoutEffect(() => {
    if (!restoreFocus) return;
    setRestoreFocus(false);
    opener.current?.focus();
  }, [restoreFocus, index]);
  const current = images[Math.min(index, images.length - 1)];
  const move = (delta: number) => {
    const next = Math.max(0, Math.min(images.length - 1, index + delta));
    setIndex(next);
    if (!open && layout === 'carousel') {
      const item = list.current?.children[next] as HTMLElement | undefined;
      item?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  };
  const show = (at: number, button: HTMLButtonElement) => {
    opener.current = button;
    openerIndex.current = at;
    setIndex(at);
    setSession((value) => value + 1);
    setOpen(true);
  };
  return (
    <UiTheme>
      <section
        className="tmt-block-images"
        data-layout={layout}
        data-size={size}
        role="region"
        aria-label={variant === 'file' ? 'Files' : 'Images'}
        aria-roledescription={variant === 'image' && layout === 'carousel' ? 'carousel' : undefined}
      >
        {variant === 'image' && (
          <>
            <div
              className="tmt-block-image-list"
              ref={list}
              onScroll={(event) => {
                if (layout !== 'carousel' || open) return;
                const element = event.currentTarget;
                let nearest = 0;
                let distance = Number.POSITIVE_INFINITY;
                for (const [at, child] of [...element.children].entries()) {
                  const offset = Math.abs(
                    child.getBoundingClientRect().left - element.getBoundingClientRect().left,
                  );
                  if (offset < distance) {
                    nearest = at;
                    distance = offset;
                  }
                }
                setIndex(nearest);
              }}
            >
              {images.map((image, at) => (
                <figure
                  key={imageIdentity(image, at)}
                  hidden={layout === 'single' && at !== index && !open}
                >
                  {!image.alt?.trim() ? (
                    <div role="alert">Image needs alt text.</div>
                  ) : image.status === 'not-found' ? (
                    // A failed tile keeps its slot, named by the image's alt text.
                    <div
                      className="tmt-block-image-placeholder tmt-block-image-failed"
                      role="group"
                      aria-label={image.alt}
                      data-state="not-found"
                    >
                      <span>{image.notice || 'File not found'}</span>
                    </div>
                  ) : image.status === 'error' || failed.has(imageTileKey(image, at)) ? (
                    <div
                      className="tmt-block-image-placeholder tmt-block-image-failed"
                      role="group"
                      aria-label={image.alt}
                      data-state="error"
                    >
                      <span>× Failed to load</span>
                      {image.onRetry && (
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            setFailed((old) => {
                              const next = new Set(old);
                              next.delete(imageTileKey(image, at));
                              return next;
                            });
                            image.onRetry?.();
                          }}
                        >
                          Retry
                        </Button>
                      )}
                    </div>
                  ) : (
                    <button
                      type="button"
                      disabled={image.status === 'loading'}
                      aria-label={`Image ${at + 1}: open viewer`}
                      onClick={(event) => show(at, event.currentTarget)}
                    >
                      {image.status === 'loading' ? (
                        <span className="tmt-block-image-placeholder" />
                      ) : (
                        <img
                          src={image.preview ?? image.src}
                          alt={image.alt}
                          onError={() => {
                            if (!image.hostResolved)
                              setFailed((old) => new Set(old).add(imageTileKey(image, at)));
                          }}
                        />
                      )}
                    </button>
                  )}
                  {(image.caption || image.tag) && (
                    <figcaption>
                      {image.caption} {image.tag}
                    </figcaption>
                  )}
                </figure>
              ))}
            </div>
            {images.length > 1 && layout !== 'grid' && (
              <div className="tmt-block-image-controls">
                <Button
                  type="button"
                  variant="outline"
                  size="icon-xs"
                  aria-label="Previous image"
                  disabled={index === 0}
                  onClick={() => move(-1)}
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
                  onClick={() => move(1)}
                >
                  →
                </Button>
                <span>{current?.caption}</span>
              </div>
            )}
          </>
        )}
        {files.map((file) => (
          // The spec's card: type icon, name (truncated), size, Download.
          <div className="tmt-block-file" key={file.name}>
            <FileText aria-hidden="true" />
            <span className="tmt-block-file-name" title={file.name}>
              {file.name}
            </span>
            {file.size && <span className="tmt-block-file-size">{file.size}</span>}
            {file.onDownload ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                aria-label={`Download ${file.name}`}
                onClick={file.onDownload}
              >
                Download
              </Button>
            ) : (
              file.href && (
                <a href={file.href} download={file.name} aria-label={`Download ${file.name}`}>
                  Download
                </a>
              )
            )}
          </div>
        ))}
        {variant === 'image' && (
          <Dialog open={open} onOpenChange={setOpen}>
            {/* A new viewer for each opening, so it starts fitted. */}
            <ImageViewer
              key={session}
              images={images}
              open={open}
              index={index}
              failed={failed}
              onMove={move}
              onClose={() => setOpen(false)}
              onCloseAutoFocus={() => {
                if (layout === 'single') setIndex(openerIndex.current);
                setRestoreFocus(true);
              }}
            />
          </Dialog>
        )}
      </section>
    </UiTheme>
  );
}
