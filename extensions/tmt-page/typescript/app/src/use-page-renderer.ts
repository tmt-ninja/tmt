import { gatePageViewSource, watchPageView } from './page-view-source.js';
import { gateWorkBundleSource, workBundleSource } from './work-bundle-source.js';
import type { PageRouting } from './page-routing.js';
import type { MountMockup } from './structured-page.js';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from 'react';
import type { ImageDownload } from './image-download.js';
import { pageMarkup } from './page-markup.js';
import {
  followedSystem,
  loadDesignFrame,
  readerDesignSystem,
  type DesignSystemSource,
} from './design-system.js';
import { whenIdle } from './when-idle.js';
import { mountRenderer, sourceFrameKey } from './renderer.js';
import { leftPages } from './left-pages.js';
import type {
  AnchorCheck,
  OutlineSnapshot,
  PageScheme,
  RenderState,
  SelectionRect,
} from './renderer.js';
import type { QuoteSelector } from './thread-records.js';
import { framedLayout } from './page-layout.js';
import type { DocumentImageInput } from './document-images.js';
import { toolbarInset } from './toolbar-inset.js';
import type { PageSnapshot, PageTransport, PageView } from './transport.js';

type RendererOptions = Parameters<typeof mountRenderer>[2];

/** What the page does when its renderer reports something. The page passes the newest handlers on
 * every render; the renderer, mounted once per source, calls whichever are current. */
export interface RendererHandlers {
  onSelection(
    quote: QuoteSelector | null | undefined,
    rect: SelectionRect | null | undefined,
  ): void;
  onTaskCheckbox?: RendererOptions['onTaskCheckbox'];
  onAnnotate(): void;
  /** A plain press in the frame's content (#7266). */
  onContentClick?(): void;
  onToggleSelectionMode(): void;
  onKey(key: Parameters<NonNullable<RendererOptions['onKey']>>[0]): void;
  onOpenThread(id: string): void;
  onOpenList(id: string): void;
  onAttachmentDownload?(id: string): void;
  onImageDownload?(image: ImageDownload): void;
}

/** The page's inline layers, which the renderer reports its slots and anchors to. A new function
 * remounts the renderer, as it always has. */
export interface RendererLayers {
  onSlots: RendererOptions['onSlots'];
  onEditLocks?: RendererOptions['onEditLocks'];
  onQuestions: RendererOptions['onQuestions'];
  onReadings: RendererOptions['onReadings'];
}

const NO_PLACES: ReadonlyMap<string, SelectionRect> = new Map();

/**
 * The page's frame: mounts the renderer for the page and layout, tears it down and mounts it again
 * when its frame key changes or the connection ends, and owns what the frame reports back (the page
 * scheme, which anchors resolved, whether they were checked) and the one-time reveal of the anchor
 * a shell item opened the page at. Any other source change is applied to the open frame (#5022):
 * on success `onContentApplied` runs, so the layers place their overlays again without a loading
 * state; when the frame refuses, does not answer or fails, the page mounts afresh as before. The
 * page owns `host`, `renderer` and `state`, because its layers read them too.
 */
export function usePageRenderer({
  snapshot,
  view,
  endedError,
  host,
  renderer,
  setState,
  toolbar,
  workBandSize = 0,
  viewportBottom,
  anchor,
  layers,
  handlers,
  resetPageLinks,
  requestPageLink,
  onContentApplied,
  designSystem,
  pageView,
  workBundle,
  images,
}: {
  snapshot: PageSnapshot;
  view: PageView;
  endedError: unknown;
  host: RefObject<HTMLDivElement | null>;
  renderer: RefObject<Awaited<ReturnType<typeof mountRenderer>> | null>;
  setState(state: RenderState | 'loading'): void;
  toolbar: RefObject<HTMLElement | null>;
  workBandSize?: number;
  /** Window space at the bottom the page's tools cover, read when the page places a modal: a page's
   * modal stays above it (#6090; a phone's bottom bar since #7026). */
  viewportBottom?: () => number;
  /** The element a shell item opened the page at. */
  anchor: string | undefined;
  layers: RendererLayers;
  handlers: RendererHandlers;
  resetPageLinks(): void;
  requestPageLink: RendererOptions['onLink'];
  /** The open frame now shows a new source, applied in place. */
  onContentApplied(): void;
  /** Reads a pinned design system's bundle (#5821); absent draws the in-page notice. */
  designSystem?: DesignSystemSource;
  pageView?: RendererOptions['pageView'];
  workBundle?: RendererOptions['workBundle'];
  /** The page's images: the binding and list its blocks read through too, and whether they can be
   * read yet (#6976). The frame's images wait for that as the blocks' do (#7402). */
  images: DocumentImageInput;
}) {
  const taskCheckboxes = !!handlers.onTaskCheckbox;
  // Admission can temporarily disappear on reconnect. Keep the admitted frame drawn while the
  // checkbox interaction follows the connection.
  useEffect(() => {
    renderer.current?.setTaskCheckboxes(taskCheckboxes);
  }, [renderer, taskCheckboxes]);
  const [resolved, setResolved] = useState<string[]>([]);
  const [anchorsChecked, setAnchorsChecked] = useState<AnchorCheck>(false);
  const [anchorPlaces, setAnchorPlaces] = useState<ReadonlyMap<string, SelectionRect>>(NO_PLACES);
  // Until the frame reports what its page paints, the cards keep the app theme.
  const [pageScheme, setPageScheme] = useState<PageScheme>();
  const [reported, setReported] = useState<{ page: string; outline: OutlineSnapshot }>();
  // A page just opened has none yet, never that of the page before it.
  const outline = reported?.page === snapshot.id ? reported.outline : undefined;
  // A shell item can open the page at one exact element; when it is not there, say so once.
  const [missingAnchor, setMissingAnchor] = useState<string>();
  const revealed = useRef('');
  const [rendererMounts, setRendererMounts] = useState(0);
  const bandSize = useRef(workBandSize);
  bandSize.current = workBandSize;
  const bottom = useRef(viewportBottom);
  bottom.current = viewportBottom;
  useEffect(() => {
    renderer.current?.resize();
  }, [workBandSize, renderer]);
  const current = useRef(handlers);
  current.current = handlers;
  const designSystems = useRef(designSystem);
  designSystems.current = designSystem;
  // The frame is mounted again only when its key changes (#5022): the page, its layout and type,
  // and the part the source decides (whether it may hold scripts, whether it uses the design
  // system). `remounts` counts the in-place updates that fell back to a fresh frame.
  // Frozen legacy HTML is recoverable, but is never rendered by a blocks page.
  const renderSource = view.pageType === 'blocks' ? '' : view.source;
  const frameKey = useMemo(() => sourceFrameKey(renderSource), [renderSource]);
  const [remounts, setRemounts] = useState(0);
  // A page that follows a design system's draft (#5967) redraws when the draft changes.
  const followed = useMemo(() => followedSystem(pageMarkup(renderSource)), [renderSource]);
  const [drafts, setDrafts] = useState(0);
  useEffect(
    () =>
      followed
        ? designSystems.current?.watch(followed, () => setDrafts((count) => count + 1))
        : undefined,
    [followed],
  );
  const latestSource = useRef(renderSource);
  latestSource.current = renderSource;
  // The source the open frame shows, or is being mounted or updated with.
  const frameSource = useRef<string | undefined>(undefined);
  const contentApplied = useRef(onContentApplied);
  contentApplied.current = onContentApplied;

  const imageBinding = images.binding;
  const imageScope = imageBinding?.scope?.();
  const imageDescriptors = JSON.stringify(images.descriptors);
  const imageInput = useRef(images);
  imageInput.current = images;
  useEffect(() => {
    renderer.current?.images(imageInput.current);
  }, [renderer, imageBinding, imageScope, imageDescriptors, images.ready]);

  useEffect(() => {
    setResolved([]);
    setAnchorsChecked(false);
  }, [snapshot.id]);

  useEffect(() => {
    const key = anchor ? `${snapshot.id}:${anchor}` : '';
    if (!anchor || !renderer.current || revealed.current === key) return;
    // Once per opening: a later live edit of the page never pulls the reader back to it.
    revealed.current = key;
    setMissingAnchor(undefined);
    void renderer.current.reveal(anchor).then((found) => {
      if (found === false) setMissingAnchor(anchor);
    });
  }, [anchor, renderer, rendererMounts, snapshot.id]);
  useEffect(() => {
    if (!anchor) setMissingAnchor(undefined);
  }, [anchor]);

  const { onSlots, onQuestions, onReadings, onEditLocks } = layers;
  // The window is placed right after this commit, before the effect below has put in the frame.
  const startHeight = useRef<number>(undefined);
  useLayoutEffect(() => {
    startHeight.current = leftPages.take(snapshot.id, 'frameHeight');
    if (startHeight.current)
      host.current?.style.setProperty('min-height', `${startHeight.current}px`);
    // The router placed the window before a reloaded page came.
    const depth = startHeight.current && leftPages.back(snapshot.id)?.depth;
    if (depth) window.scrollTo(0, depth);
  }, [host, snapshot.id]);
  useEffect(() => {
    const controller = new AbortController();
    const box = host.current;
    setReported(undefined);
    // A page of blocks draws itself: a frame for it would only cost each opening its load (#9038).
    if (view.pageType === 'blocks') {
      box?.replaceChildren();
      return () => controller.abort();
    }
    leftPages.placed(snapshot.id);
    if (view.pageType === 'shell') {
      host.current?.replaceChildren();
      setState('ready');
      return () => controller.abort();
    }
    if (endedError) {
      host.current?.replaceChildren();
      setState('failed');
      return () => controller.abort();
    }
    setState('loading');
    resetPageLinks();
    // Source revisions replace only author content. Parent selection and composer
    // state keep the original quote and rectangle even if that quote is now stale.
    setResolved([]);
    setAnchorsChecked(false);
    setAnchorPlaces(NO_PLACES);
    setPageScheme(undefined);
    frameSource.current = latestSource.current;
    void mountRenderer(host.current!, latestSource.current, {
      signal: controller.signal,
      startHeight: startHeight.current,
      layout: view.layout,
      sheet: !framedLayout(view.layout),
      onAnchorPlaces: setAnchorPlaces,
      pageView,
      workBundle,
      designSystem: {
        release: async (system, lock) => designSystems.current?.release(system, lock),
        draft: async (system) => {
          const source = designSystems.current;
          if (!source) throw new Error('No design systems here.');
          return source.draft(system);
        },
        watch: (system, changed) => designSystems.current?.watch(system, changed) ?? (() => {}),
      },
      onState: (next) => {
        if (next !== 'ready') resetPageLinks();
        setState(next);
      },
      onScheme: setPageScheme,
      onLink: requestPageLink,
      onSlots,
      onEditLocks,
      onQuestions,
      onReadings,
      onOutline: (outline) => setReported({ page: snapshot.id, outline }),
      // The phone title block scrolls away; it takes viewport room but is not a fixed inset.
      viewportInset: () => toolbarInset(toolbar.current),
      frameLead: () => bandSize.current,
      frameTail: () => {
        const canvas = host.current?.closest<HTMLElement>('.canvas[data-sheet]');
        return canvas ? Number.parseFloat(getComputedStyle(canvas).paddingBlockEnd) || 0 : 0;
      },
      outlineInset: () =>
        window.innerWidth <= 640
          ? (host.current?.parentElement?.querySelector<HTMLElement>('.html-outline')
              ?.offsetHeight ?? 0)
          : 0,
      revealChrome: () =>
        [toolbar.current, host.current?.parentElement?.querySelector('.html-outline')].filter(
          (element): element is HTMLElement => !!element,
        ),
      viewportBottom: () => bottom.current?.() ?? 0,
      taskCheckboxes: !!current.current.onTaskCheckbox,
      onTaskCheckbox: (source, ordinal, anchor, precedingOutline) =>
        current.current.onTaskCheckbox?.(source, ordinal, anchor, precedingOutline),
      onSelection: (_value, quote, rect) => current.current.onSelection(quote, rect),
      onAnchors: (ids, checked = false) => {
        setResolved(ids);
        setAnchorsChecked(checked);
      },
      onAnnotate: () => current.current.onAnnotate(),
      onContentClick: () => current.current.onContentClick?.(),
      onToggleSelectionMode: () => current.current.onToggleSelectionMode(),
      onKey: (key) => current.current.onKey(key),
      onOpenThread: (id) => current.current.onOpenThread(id),
      onOpenList: (id) => current.current.onOpenList(id),
      onAttachmentDownload: (id) => current.current.onAttachmentDownload?.(id),
      onImageDownload: (image) => current.current.onImageDownload?.(image),
    })
      .then((handle) => {
        if (controller.signal.aborted) handle.destroy();
        else {
          renderer.current = handle;
          handle.setTaskCheckboxes(!!current.current.onTaskCheckbox);
          handle.images(imageInput.current);
          setRendererMounts((count) => count + 1);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          host.current?.replaceChildren();
          setState('failed');
        }
      });
    return () => {
      // Retire messages before replacing the frame, retaining its layout and the
      // parent's frozen selection. Unmount removes the host itself.
      const height = Number.parseFloat(box?.querySelector('iframe')?.style.height ?? '');
      if (height) leftPages.note(snapshot.id, { frameHeight: height });
      renderer.current?.release();
      resetPageLinks();
      controller.abort();
      renderer.current = null;
      frameSource.current = undefined;
    };
  }, [
    snapshot.id,
    frameKey,
    remounts,
    view.layout,
    view.pageType,
    pageView,
    workBundle,
    endedError,
    host,
    renderer,
    setState,
    toolbar,
    onSlots,
    onEditLocks,
    onQuestions,
    onReadings,
    resetPageLinks,
    requestPageLink,
  ]);
  // The frame holds the height itself from here on.
  useEffect(() => {
    startHeight.current = undefined;
    host.current?.style.removeProperty('min-height');
  }, [host, snapshot.id]);

  useEffect(() => {
    if (!drafts) return;
    const handle = renderer.current;
    if (!handle) {
      setRemounts((count) => count + 1);
      return;
    }
    void handle.refreshDesign(latestSource.current).then((result) => {
      if (renderer.current !== handle || result === 'superseded') return;
      if (result === 'applied') contentApplied.current();
      else setRemounts((count) => count + 1);
    });
  }, [drafts, renderer]);

  // Declared after the mount effect, so in a commit that also remounts, the frame being mounted
  // already holds this source and nothing is sent.
  useEffect(() => {
    const source = renderSource;
    if (frameSource.current === undefined || frameSource.current === source) return;
    const handle = renderer.current;
    frameSource.current = source;
    // A frame still being created was given an older source: mount it again with this one.
    if (!handle) {
      setRemounts((count) => count + 1);
      return;
    }
    void handle.update(source).then((result) => {
      if (renderer.current !== handle || result === 'superseded') return;
      if (result === 'applied') contentApplied.current();
      else setRemounts((count) => count + 1);
    });
  }, [renderSource, renderer]);

  return {
    resolved,
    anchorsChecked,
    anchorPlaces,
    pageScheme,
    missingAnchor,
    outline,
    rendererMounts,
  };
}

export function useMockupMount(
  designSystems: DesignSystemSource | undefined,
  requestPageLink: NonNullable<RendererOptions['onLink']>,
  images: DocumentImageInput,
) {
  // An open page has what a frame draws a design system with before a frame first asks (#9095).
  useEffect(() => whenIdle(loadDesignFrame), []);
  // A mockup's markup and screens read the page's own `colab-attachment:` images through the same
  // gated binding and list as the page frame (#8036): every open mockup frame follows each change.
  const imageInput = useRef(images);
  imageInput.current = images;
  const frames = useRef(new Set<Awaited<ReturnType<typeof mountRenderer>>>());
  const imageBinding = images.binding;
  const imageScope = imageBinding?.scope?.();
  const imageDescriptors = JSON.stringify(images.descriptors);
  useEffect(() => {
    for (const frame of frames.current) frame.images(imageInput.current);
  }, [imageBinding, imageScope, imageDescriptors, images.ready]);
  // A mockup block's markup renders in the same sandboxed frame and runtime admission as an HTML
  // page (#6005): never in the parent's DOM.
  return useCallback<MountMockup>(
    (frameHost, source, signal, theme, onReady, fit, onFitWidth, onEscape) => {
      // Keep a ref-counted follow on any custom design-system draft so mockups on the page share
      // one compiled draft and doc cache instead of compiling per frame (#8043).
      const page = pageMarkup(source);
      const followed = followedSystem(page);
      let stopFollow = followed ? designSystems?.watch(followed, () => {}) : undefined;
      const releaseFollow = () => {
        stopFollow?.();
        stopFollow = undefined;
      };
      signal.addEventListener('abort', releaseFollow, { once: true });
      return mountRenderer(frameHost, page, {
        signal,
        images: imageInput.current,
        fitContent: true,
        // A mockup's frame carries no page markers: it uses its stage's whole width (#7244).
        inlinePreview: true,
        // Tailwind's default palette, shadows and radii in every mockup (#7828).
        mockupTheme: true,
        // The stage's Auto turns on and off in the open frame (`setFit`), so the width it fits in
        // is always reported back.
        mockupFit: fit === true,
        ...(onFitWidth ? { onFitWidth } : {}),
        theme,
        onState: () => onReady?.(),
        onLink: requestPageLink,
        // Escape in a full-screen mockup's frame leaves full screen (#7449).
        ...(onEscape
          ? {
              onKey: (key) => {
                if (key === 'Escape') onEscape();
              },
            }
          : {}),
        // The renderer knows this one by identity: any system but the built-in gets a notice.
        designSystem:
          designSystems === readerDesignSystem
            ? designSystems
            : {
                release: async (system, lock) => designSystems?.release(system, lock),
                draft: async (system) => {
                  if (!designSystems) throw new Error('No design systems here.');
                  return designSystems.draft(system);
                },
                watch: (system, changed) => designSystems?.watch(system, changed) ?? (() => {}),
              },
      }).then(
        (frame) => {
          // A change while the frame was being created reaches it here.
          frame.images(imageInput.current);
          frames.current.add(frame);
          signal.addEventListener('abort', () => frames.current.delete(frame), { once: true });
          return {
            ...frame,
            destroy: () => {
              releaseFollow();
              frames.current.delete(frame);
              frame.destroy();
            },
          };
        },
        (error) => {
          releaseFollow();
          throw error;
        },
      );
    },
    [designSystems, requestPageLink],
  );
}

// Both the route and the preview must check the displayed document's own live writer proof.
export function useBlockSources(
  transport: PageTransport,
  space: string | undefined,
  routing: PageRouting,
  binding: RefObject<PageSnapshot['binding']>,
  view: Pick<PageView, 'ownerOnlyContent' | 'ownerOnlyWorkBundle'>,
) {
  const pageViewSource = useMemo(() => {
    if (!transport.management || view.ownerOnlyContent !== true) return undefined;
    const admitted = () => binding.current?.ownerOnlyContent?.() === true;
    return gatePageViewSource(
      (publish, failed) =>
        watchPageView(transport, space, publish, failed, (id) => routing.pageHref(id)),
      admitted,
    );
  }, [transport, space, routing, binding, view.ownerOnlyContent]);
  const workSource = useMemo(() => {
    if (!transport.management || view.ownerOnlyWorkBundle !== true) return undefined;
    const admitted = () => binding.current?.ownerOnlyWorkBundle?.() === true;
    const source = workBundleSource(transport, space, (id) => routing.pageHref(id));
    return gateWorkBundleSource(source, admitted);
  }, [transport, space, routing, binding, view.ownerOnlyWorkBundle]);
  return { pageViewSource, workSource };
}
