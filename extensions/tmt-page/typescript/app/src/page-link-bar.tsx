import { BrowserAction } from '@tmt/browser-ui/react';
import { createContext, useEffect, useMemo, useRef, useState } from 'react';
import {
  classifyPageLink,
  shownLink,
  type PageLinkRequest,
  type PageLinkTarget,
} from './page-link-request.js';
import { text } from './strings.js';
import './page-link-bar.css';

interface PendingLink {
  request: PageLinkRequest;
  target: PageLinkTarget;
  surface?: HTMLElement;
}
interface LinkContext {
  base(): string;
  space?: string;
  navigate?(route: string, anchor?: string): void;
  inset(): number;
  pageSurface?(): HTMLElement | null;
}

/** An outside URL a message body links (#4083, #7113): it goes to the page's link bar, which shows
 * the whole URL and opens it in a new tab only when the person confirms. Undefined where no page
 * owns a bar; the body then keeps the URL as inert text. */
export const OutsideLinkContext = createContext<
  ((href: string, trigger: HTMLElement) => void) | undefined
>(undefined);

let outsideRequests = 0;

/** The parent owns disclosure and navigation. Frame claims never authenticate a gesture. */
export function usePageLinks(context: LinkContext) {
  const latest = useRef(context);
  latest.current = context;
  const [pending, setPending] = useState<PendingLink>();
  const held = useRef<PendingLink | undefined>(undefined);
  const used = useRef<string | undefined>(undefined);
  const owner = useMemo(() => {
    const reset = () => {
      held.current = undefined;
      setPending(undefined);
    };
    const open = (value: PendingLink) => {
      if (value.target.kind === 'refused' || used.current === value.request.renderId) return;
      reset();
      if (value.target.kind === 'internal' && !value.request.newTab) {
        used.current = value.request.renderId;
        latest.current.navigate?.(value.target.route, value.target.anchor);
        return;
      }
      // noopener returns null on success too: never infer a blocked popup from that result.
      window.open(value.target.href, '_blank', 'noopener,noreferrer');
    };
    const request = (request: PageLinkRequest, active: boolean, trigger?: HTMLElement) => {
      if (held.current || used.current === request.renderId) return;
      const target = classifyPageLink(request.href, latest.current.base(), latest.current.space);
      const surface =
        trigger?.closest<HTMLElement>('.tmt-side-panel-body') ?? latest.current.pageSurface?.();
      const value = { request, target, surface: surface ?? undefined };
      if (target.kind === 'internal' && active && latest.current.navigate) open(value);
      else {
        held.current = value;
        setPending(value);
      }
    };
    return {
      reset,
      request,
      confirm(value: PendingLink) {
        if (held.current === value) open(value);
      },
      cancel(value: PendingLink) {
        if (held.current === value) reset();
      },
      /** A message body's outside link: always held for the bar, never opened here. */
      outside(href: string, trigger: HTMLElement) {
        request(
          {
            type: 'colab.render.link',
            renderId: `message-${++outsideRequests}`,
            href,
            newTab: true,
          },
          false,
          trigger,
        );
      },
    };
  }, []);
  useEffect(
    () => () => {
      held.current = undefined;
    },
    [],
  );
  return {
    ...owner,
    bar: pending ? (
      <PageLinkBar
        key={pending.request.renderId}
        pending={pending}
        inset={() => latest.current.inset()}
        cancel={() => owner.cancel(pending)}
        open={() => owner.confirm(pending)}
      />
    ) : null,
  };
}

function PageLinkBar({
  pending,
  inset,
  cancel,
  open,
}: {
  pending: PendingLink;
  inset(): number;
  cancel(): void;
  open(): void;
}) {
  const root = useRef<HTMLDivElement>(null);
  const placement = useRef({ inset, cancel });
  placement.current = { inset, cancel };
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const target = pending.target;
  const refused = target.kind === 'refused';
  const internal = target.kind === 'internal';
  const href = refused ? '' : target.href;
  const title = refused
    ? text.pageLink.refused
    : internal
      ? text.pageLink.internal
      : text.pageLink.external;
  const surface = pending.surface;
  const fromPanel = surface?.classList.contains('tmt-side-panel-body');
  useEffect(() => {
    const node = root.current!;
    const pageChrome = fromPanel
      ? []
      : [
          ...(surface
            ?.closest('.page')
            ?.querySelectorAll<HTMLElement>('.tmt-side-rail, .tmt-side-panel') ?? []),
        ];
    const place = () => {
      const insetTop = Math.max(0, placement.current.inset());
      if (!surface) {
        node.style.top = `${insetTop}px`;
        return true;
      }
      const rect = surface.getBoundingClientRect();
      const viewport = node.ownerDocument.documentElement;
      const left = Math.max(0, rect.left);
      const top = Math.max(fromPanel ? 0 : insetTop, rect.top);
      let right = Math.min(viewport.clientWidth, rect.right);
      let bottom = Math.min(viewport.clientHeight, rect.bottom);
      for (const chrome of pageChrome) {
        // Fixed parts, by the place they take: a panel still on its way in reserves it already.
        const box = {
          left: chrome.offsetLeft,
          top: chrome.offsetTop,
          width: chrome.offsetWidth,
          height: chrome.offsetHeight,
        };
        if (
          !box.width ||
          !box.height ||
          box.left >= right ||
          box.left + box.width <= left ||
          box.top >= bottom ||
          box.top + box.height <= top
        )
          continue;
        // Desktop tools sit at the right of the page; the phone sheet and rail sit below it.
        if (box.left > left && box.height > box.width) right = box.left;
        else bottom = box.top;
      }
      if (!surface.isConnected || right <= left || bottom <= top) {
        placement.current.cancel();
        return false;
      }
      node.style.setProperty('--colab-link-top', `${top}px`);
      node.style.setProperty('--colab-link-right', `${viewport.clientWidth - right}px`);
      node.style.setProperty('--colab-link-width', `${right - left}px`);
      node.style.setProperty('--colab-link-height', `${bottom - top}px`);
      return true;
    };
    if (!place()) return;
    node.showPopover();
    node.querySelector<HTMLButtonElement>('button')?.focus();
    let resize: ResizeObserver | undefined;
    if (surface) {
      resize = new ResizeObserver(place);
      resize.observe(surface);
      for (const chrome of pageChrome) resize.observe(chrome);
    }
    window.addEventListener('resize', place);
    window.addEventListener('scroll', place, true);
    return () => {
      resize?.disconnect();
      window.removeEventListener('resize', place);
      window.removeEventListener('scroll', place, true);
      if (node.matches(':popover-open')) node.hidePopover();
    };
  }, [surface, fromPanel]);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(timer);
  }, [copied]);
  const shown = !refused && !internal ? shownLink(href) : undefined;
  return (
    <div
      ref={root}
      popover="auto"
      role="dialog"
      aria-label={title}
      className="page-link-bar"
      data-surface={surface ? (fromPanel ? 'panel' : 'page') : undefined}
      onToggle={(event) => {
        if (event.newState === 'closed') cancel();
      }}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation();
          event.preventDefault();
          cancel();
        }
      }}
    >
      {!refused && (
        <small>{internal ? text.pageLink.internalLabel : text.pageLink.externalLabel}</small>
      )}
      <h2>{title}</h2>
      {!refused && (
        <p className="page-link-url" dir="ltr">
          {internal ? (
            target.label
          ) : (
            <>
              <span>{shown!.origin}</span>
              {shown!.rest}
            </>
          )}
        </p>
      )}
      {!refused && <p className="page-link-hint">{text.pageLink.copyHint}</p>}
      {copyFailed && <p role="status">{text.pageLink.copyFailed}</p>}
      <div className="page-link-actions">
        {!refused && (
          <BrowserAction
            type="button"
            variant="primary"
            label={text.pageLink.open}
            onActivate={(event) => {
              if (event.isTrusted) open();
            }}
          />
        )}
        {!refused && (
          <BrowserAction
            type="button"
            variant="text"
            label={copied ? text.pageLink.copied : text.pageLink.copy}
            onActivate={(event) => {
              if (!event.isTrusted) return;
              void navigator.clipboard.writeText(href).then(
                () => {
                  setCopied(true);
                  setCopyFailed(false);
                },
                () => setCopyFailed(true),
              );
            }}
          />
        )}
        <BrowserAction
          type="button"
          variant={refused ? 'secondary' : 'text'}
          label={refused ? text.pageLink.close : text.pageLink.cancel}
          onActivate={(event) => {
            if (event.isTrusted) cancel();
          }}
        />
      </div>
    </div>
  );
}
