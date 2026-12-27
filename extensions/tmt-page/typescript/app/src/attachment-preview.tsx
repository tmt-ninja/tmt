import { ImageViewer, type BlockImage } from '@tmt/browser-ui/blocks';
import { Dialog, UiTheme } from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import '@tmt/browser-ui/blocks.css';
import { useLayoutEffect, useRef, useSyncExternalStore } from 'react';
import type { attachment } from '@tmt/colab-client';
import { useNotificationModalPresence } from './reply-notification-context.js';
import { getTheme, subscribeTheme } from './theme.js';

/**
 * A Chat, comment or Files-panel image opens in the design system's image viewer, the one image
 * blocks open in (#6969). The viewer's title is the filename. Only the opener's verified object URL is drawn, and Download goes through the opener's
 * verified download; a filename is text only, never a URL. The original tile owns return focus,
 * even when the viewer moved to another image.
 */
export function AttachmentPreview({
  images,
  index,
  url,
  error,
  trigger,
  select,
  close,
  download,
}: {
  /** A file that left the page while it was opening still has its name. */
  images: readonly Pick<attachment.AttachmentDescriptor, 'filename'>[];
  index: number;
  url?: string;
  error?: string;
  trigger: HTMLElement;
  select(index: number): void;
  close(): void;
  download(): void;
}) {
  const reportModal = useNotificationModalPresence();
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  // Where focus goes back if the tile itself is gone by then (its turn was redrawn).
  const conversation = useRef(trigger.closest<HTMLElement>('.conversation-turn'));
  useLayoutEffect(() => {
    reportModal(true);
    return () => reportModal(false);
  }, [reportModal]);
  // The viewer draws the current image; the others are read when the person moves to them.
  const shown = images.map((image, at): BlockImage => {
    const base = { alt: image.filename, caption: image.filename, filename: image.filename };
    if (at !== index) return { ...base, src: '', status: 'loading' };
    if (url) return { ...base, src: url, status: 'ready' };
    if (error) return { ...base, src: '', status: 'error', notice: error };
    return { ...base, src: '', status: 'loading' };
  });
  return (
    <UiTheme theme={theme}>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open) close();
        }}
      >
        <ImageViewer
          images={shown}
          index={index}
          failed={new Set()}
          onMove={(delta) => {
            const next = index + delta;
            if (next >= 0 && next < images.length) select(next);
          }}
          onClose={close}
          onDownload={download}
          onCloseAutoFocus={() => {
            if (trigger.isConnected && trigger.getClientRects().length)
              trigger.focus({ preventScroll: true });
            else if (conversation.current?.isConnected)
              conversation.current
                .querySelector<HTMLButtonElement>('button:not(:disabled)')
                ?.focus({ preventScroll: true });
            else document.querySelector<HTMLButtonElement>('.page-header-actions button')?.focus();
          }}
        />
      </Dialog>
    </UiTheme>
  );
}
