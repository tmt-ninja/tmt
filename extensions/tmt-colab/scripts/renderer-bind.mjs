// Single owner of the opaque iframe `colab.render.bind` protocol (#8064).
// Both `public/renderer.html` and `public/mockup-renderer.html` are generated from this module
// by `scripts/generate-renderer-style.mjs` (`--write` / `--check`), so message admission, byte
// caps, and trusted-head assembly never drift between shells.

const literal = (value) => `'${value.replaceAll('\\', '\\\\').replaceAll("'", "\\'")}'`;

/**
 * The shared bind validator and `document.write()` bootstrap shared verbatim by both
 * `renderer.html` and `mockup-renderer.html`.
 */
export function buildRendererBind(dsProseStyle) {
  return `        // The parent's bundled page runtime (#1693): two plain strings the bootstrap writes into the
        // trusted head. Nothing else crosses, and neither string can end its own element.
        // Built without a literal comment opener: inside this inline script it would start the
        // HTML parser's escaped script state.
        const opener = '<' + '!--';
        const closes = (text, tag) =>
          text.includes(opener) || text.toLowerCase().includes('</' + tag);
        // The page runtime (#6085): the theme and the base plus the chunks the parent chose, in load
        // order. At most 9 scripts, each at most 1 MiB and 3 MiB together.
        const runtimeBundle = (value) => {
          if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
          const keys = Object.keys(value);
          if (keys.length !== 2 || !keys.includes('scripts') || !keys.includes('style'))
            return false;
          const { scripts, style } = value;
          const size = (text) =>
            typeof text === 'string' ? new TextEncoder().encode(text).byteLength : -1;
          if (!Array.isArray(scripts) || scripts.length < 1 || scripts.length > 9) return false;
          let total = 0;
          for (const script of scripts) {
            const bytes = size(script);
            if (bytes < 0 || bytes > 1024 * 1024 || closes(script, 'script')) return false;
            total += bytes;
          }
          return (
            total <= 3 * 1024 * 1024 &&
            size(style) >= 0 &&
            size(style) <= 256 * 1024 &&
            !closes(style, 'style')
          );
        };
        // A pinned design system (#5821): the parent's verified \`{script, style}\` for the page's
        // components, written after the runtime. The same rule as the runtime: two plain strings that
        // cannot end their own element, within their caps.
        const designSystem = (value) => {
          if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
          const keys = Object.keys(value);
          if (keys.length !== 2 || !keys.includes('script') || !keys.includes('style'))
            return false;
          const size = (text) =>
            typeof text === 'string' ? new TextEncoder().encode(text).byteLength : -1;
          return (
            size(value.script) >= 0 &&
            // DS_SCRIPT_BYTES: the added libraries' total (2 MiB, #8033) plus 512 KiB.
            size(value.script) <= 2.5 * 1024 * 1024 &&
            size(value.style) >= 0 &&
            size(value.style) <= 512 * 1024 &&
            !closes(value.script, 'script') &&
            !closes(value.style, 'style')
          );
        };
        const bind = (event) => {
          if (window.parent === window || event.source !== window.parent) return;
          const value = event.data;
          if (!value || typeof value !== 'object' || Array.isArray(value)) return;
          if (
            Object.keys(value).length !==
              5 +
                (Object.hasOwn(value, 'layout') ? 1 : 0) +
                (Object.hasOwn(value, 'runtime') ? 1 : 0) +
                (Object.hasOwn(value, 'ds') ? 1 : 0) +
                (Object.hasOwn(value, 'taskCheckboxes') ? 1 : 0) +
                (Object.hasOwn(value, 'inlinePreview') ? 1 : 0) +
                (Object.hasOwn(value, 'mockupFit') ? 1 : 0) ||
            (Object.hasOwn(value, 'taskCheckboxes') && value.taskCheckboxes !== true) ||
            (Object.hasOwn(value, 'inlinePreview') && value.inlinePreview !== true) ||
            (Object.hasOwn(value, 'mockupFit') && value.mockupFit !== true) ||
            (Object.hasOwn(value, 'layout') &&
              !['column', 'full', 'canvas', 'freeform'].includes(value.layout)) ||
            (Object.hasOwn(value, 'runtime') && !runtimeBundle(value.runtime)) ||
            (Object.hasOwn(value, 'ds') &&
              (!designSystem(value.ds) || (value.ds.script !== '' && !value.runtime))) ||
            value.type !== 'colab.render.bind' ||
            (value.theme !== 'light' && value.theme !== 'dark') ||
            typeof value.renderId !== 'string' ||
            typeof value.sourceDigest !== 'string' ||
            !/^[0-9a-f]{64}$/.test(value.sourceDigest) ||
            !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}:[0-9a-f]{64}$/.test(
              value.renderId,
            ) ||
            !value.renderId.endsWith(':' + value.sourceDigest) ||
            typeof value.source !== 'string' ||
            new TextEncoder().encode(value.source).byteLength > 2 * 1024 * 1024 ||
            event.ports.length !== 1
          )
            return;
          window.removeEventListener('message', bind);
          const port = event.ports[0];
          // The temporary callback transfers no authority; it runs before author HTML.
          window.__colabRenderStart = () =>
            install(
              value.renderId,
              port,
              value.theme,
              value.layout,
              value.source,
              !!value.runtime && !!value.ds,
              value.taskCheckboxes === true,
              value.inlinePreview === true,
              value.mockupFit === true,
              !!value.ds,
            );
          const acknowledgement =
            '<script>window.__colabRenderStart();delete window.__colabRenderStart;<\\/script>';
          // Each chunk is its own script, so one that throws leaves the others; the seal then closes
          // the runtime's registration before the design system or the author's scripts run.
          const chunks = (value.runtime?.scripts ?? []).map(
            (script) => \`<script>\${script}<\\/script>\`,
          );
          const seal =
            '<script>window.__colabRuntimeSeal?.();delete window.__colabRuntimeSeal;' +
            '<\\/script>';
          const runtime = value.runtime
            ? \`\${value.runtime.style ? \`<style type="text/tailwindcss">\${value.runtime.style}</style>\` : ''}\${chunks.join('')}\${seal}\`
            : '';
          // Even if the runtime failed to initialize, author scripts never receive the one-shot hook.
          const closeBlockRegistration =
            value.runtime && value.ds ? '<script>delete window.__colabBlockData;<\\/script>' : '';
          // A pinned design system brings the runtime, whose reset outranks the editorial layer; a page
          // that did not ask for the runtime itself keeps the editorial ramp for its text (#5917).
          const dsProse =
            ${literal(dsProseStyle)};
          const prose =
            value.ds && !parsePage(value.source).querySelector('meta[name="tmt-colab-runtime"]')
              ? dsProse
              : '';
          // A mockup that skips Tailwind (#8043) still needs Preflight's box-sizing and zero body
          // margin in @layer base so its content aligns edge-to-edge with the stage.
          const preflight =
            value.inlinePreview && !value.runtime?.style
              ? '<style>@layer base{*,::before,::after{box-sizing:border-box}body{margin:0}}</style>'
              : '';
          const ds = value.ds
            ? \`<style>\${prose}</style><style data-colab-design-style>\${value.ds.style}</style>\${value.ds.script ? \`<script>\${value.ds.script}<\\/script>\` : ''}\`
            : '';
          // A page that uses the design system (#5057) gets the root attribute that the lowest layer's
          // paper and ink rule keys on; any other page keeps the white canvas. A plain text test of the
          // source, with no parsing: a page that only mentions a name opts in, which does no harm.
          const design = usesDesign(value.source) ? ' data-colab-design' : '';
          document.open();
          document.write(
            \`<!doctype html><html\${design}><head>\${acknowledgement}\${runtime}\${closeBlockRegistration}\${preflight}\${ds}</head><body>\${value.source}</body></html>\`,
          );
          document.close();
        };
        window.addEventListener('message', bind);`;
}

/**
 * Slim opaque mockup shell (`public/mockup-renderer.html`, #8064): shares the exact
 * `colab.render.bind` protocol with `renderer.html`, omitting the 139 KB `pageUi` stylesheet,
 * 18 KB icon map, page-morph, annotations, threads, question slots, selection, and outline.
 */
export function buildMockupRendererHtml({ colabFramePrefix, frameStyle, dsProseStyle }) {
  return `<!doctype html>
<!-- Generated by scripts/generate-renderer-style.mjs from scripts/renderer-bind.mjs; do not edit by hand. -->
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <title>Work mockup renderer</title>
  </head>
  <body>
    <script>
      // Slim opaque mockup renderer (#8064). Shares the exact colab.render.bind protocol with
      // renderer.html; grants no application authority.
      (() => {
        const parsePage = (html) => new DOMParser().parseFromString(html, 'text/html');
        const usesDesign = (source) => /tmt-ui-|<tmt-icon|tmt-starter/i.test(source);
        function install(
          renderId,
          port,
          theme,
          layout,
          _boundSource,
          withRuntime,
          _taskCheckboxes,
          inlinePreview,
          mockupFit,
        ) {
          let stopped = false;
          let blockSink;
          const pendingBlocks = [];
          if (withRuntime)
            Object.defineProperty(window, '__colabBlockData', {
              configurable: true,
              value: (sink) => {
                if (typeof sink !== 'function' || blockSink) return;
                blockSink = sink;
                delete window.__colabBlockData;
                for (const value of pendingBlocks.splice(0)) blockSink(value);
              },
            });
          const sendBlockData = (value) => {
            if (blockSink) blockSink(value);
            else if (pendingBlocks.length < 21) pendingBlocks.push(value);
          };
          document.documentElement.dataset.theme = theme;
          if (inlinePreview) document.documentElement.dataset.colabInlinePreview = '';
          if (mockupFit) document.documentElement.dataset.colabMockupFit = '';
          if (layout === 'column' || layout === 'full')
            document.documentElement.dataset.colabLayout = layout;

          const baseStyle = document.createElement('style');
          baseStyle.textContent =
            ${literal(colabFramePrefix)};
          document.head.append(baseStyle);
          const frameSheet = document.createElement('style');
          frameSheet.textContent =
            ${literal(frameStyle)};
          document.head.append(frameSheet);

          let imageRequestId = '';
          const images = new Map();
          const imageReasons = {
            unavailable: 'Image unavailable',
            unsupported: 'Not shown: unsupported image type',
            'not-here': 'Image not available here',
            limit: 'Not shown: image limit reached',
          };
          function imagePlaceholder(item, reason) {
            const { image } = item;
            image.removeAttribute('src');
            const node = document.createElement('span');
            node.setAttribute('data-colab-image', '');
            node.setAttribute('role', 'img');
            const alt = image.getAttribute('alt') ?? '';
            const outcome = imageReasons[reason];
            node.setAttribute('aria-label', outcome ? (alt ? \`\${alt}. \${outcome}\` : outcome) : alt);
            if (image.hasAttribute('alt') && !alt) node.hidden = true;
            node.style.cssText =
              'display:inline-block;box-sizing:border-box;max-width:100%;border:1px dashed color-mix(in srgb,currentColor 50%,transparent);padding:8px;vertical-align:middle;overflow-wrap:anywhere;overflow:hidden';
            node.style.display = item.display;
            node.style.margin = item.margin;
            if (node.hidden) node.style.display = 'none';
            for (const dimension of ['width', 'height']) {
              const value = image.getAttribute(dimension);
              if (value && /^\\d{1,6}$/.test(value)) node.style[dimension] = \`\${value}px\`;
            }
            const small =
              (node.style.width && parseFloat(node.style.width) < 96) ||
              (node.style.height && parseFloat(node.style.height) < 48);
            if (alt && !small) {
              const label = document.createElement('span');
              label.style.cssText =
                'display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:3;overflow:hidden';
              label.textContent = alt;
              node.append(label);
            }
            if (outcome && !small) {
              const line = document.createElement('span');
              line.style.cssText = 'display:block;opacity:.65;font-size:.875em';
              line.textContent = outcome;
              node.append(line);
            }
            (item.placeholder?.isConnected ? item.placeholder : image).replaceWith(node);
            item.placeholder = node;
          }
          const imageResults = new Map();
          function showImage(reference) {
            const { url, reason } = imageResults.get(reference);
            for (const item of images.get(reference)) {
              if (!item.placeholder?.isConnected) continue;
              if (url) {
                item.image.src = url;
                item.resolvedUrl = url;
                item.image.style.maxWidth = '100%';
                item.placeholder.replaceWith(item.image);
                item.placeholder = null;
              } else imagePlaceholder(item, reason);
            }
          }
          function configureImages(next) {
            if (next !== imageRequestId) imageResults.clear();
            imageRequestId = next;
            for (const [reference, items] of images) {
              const live = items.filter(
                (item) =>
                  item.placeholder?.isConnected ||
                  (item.image.isConnected && item.image.getAttribute('src') === item.resolvedUrl),
              );
              if (live.length) images.set(reference, live);
              else images.delete(reference);
            }
            for (const items of images.values())
              for (const item of items) imagePlaceholder(item, 'unavailable');
            const references = [];
            for (const image of document.querySelectorAll('img[src^="colab-attachment:"]')) {
              const reference = image.getAttribute('src');
              const layoutStyle = getComputedStyle(image);
              const item = {
                image,
                style: image.getAttribute('style'),
                placeholder: null,
                display: layoutStyle.display === 'inline' ? 'inline-block' : layoutStyle.display,
                margin: layoutStyle.margin,
              };
              const items = images.get(reference) ?? [];
              items.push(item);
              images.set(reference, items);
              imagePlaceholder(item);
            }
            for (const [reference, items] of images) {
              if (!items.some((item) => item.placeholder?.isConnected)) continue;
              if (imageResults.has(reference)) showImage(reference);
              else if (
                /^colab-attachment:(?:[0-9a-f]{8}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})$/.test(
                  reference,
                ) &&
                references.length < 128
              )
                references.push(reference);
              else
                for (const item of items)
                  imagePlaceholder(item, references.length >= 128 ? 'limit' : 'unavailable');
            }
            port.postMessage({
              type: 'colab.render.images',
              renderId,
              requestId: next,
              references,
            });
            scheduleHeight();
          }

          let heightTimer,
            height = 0,
            content = 0,
            fitWidth = 0,
            fitGrowths = 0;
          const FIT_GROWTH_LIMIT = 4;
          function fillCollapsingRoots(container) {
            for (const root of container.children) {
              if (root.matches('script,style,template,noscript,link,meta')) continue;
              const style = getComputedStyle(root);
              if (style.display === 'contents') {
                fillCollapsingRoots(root);
                continue;
              }
              if (
                (/^(flex|grid|table)$/.test(style.display) ||
                  (root.getBoundingClientRect().width < 1 && root.childNodes.length > 0)) &&
                !root.hasAttribute('data-colab-fill')
              )
                root.setAttribute('data-colab-fill', '');
            }
          }
          function measureFitWidth() {
            const body = document.body,
              style = getComputedStyle(body),
              room = document.documentElement.clientWidth;
            body.setAttribute('data-colab-measure', '');
            const measured = body.offsetWidth;
            body.removeAttribute('data-colab-measure');
            const margins =
              (parseFloat(style.marginLeft) || 0) + (parseFloat(style.marginRight) || 0);
            const fit = Math.ceil(
              measured > room ? measured + margins : Math.min(measured + margins, room),
            );
            if (fit <= fitWidth) return fit;
            if (fitGrowths >= FIT_GROWTH_LIMIT) return fitWidth;
            fitGrowths++;
            return fit;
          }
          const shows = 'img,svg,canvas,video,iframe,input,button,select,textarea';
          function overlayNeed() {
            const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT, {
              acceptNode: (node) =>
                node.matches('[data-tmt-ds-scope],script,style,template,noscript')
                  ? NodeFilter.FILTER_REJECT
                  : NodeFilter.FILTER_ACCEPT,
            });
            let open = false,
              clip = 0;
            for (let node = walker.nextNode(); node; node = walker.nextNode()) {
              const style = getComputedStyle(node);
              const placed =
                style.position === 'fixed' ||
                (style.position === 'absolute' && node.offsetParent === document.body);
              if (!placed || style.display === 'none' || style.visibility === 'hidden') continue;
              if (!node.textContent.trim() && !node.matches(shows) && !node.querySelector(shows))
                continue;
              const rect = node.getBoundingClientRect();
              let capped = 0;
              for (const inner of [node, ...node.querySelectorAll('*')])
                if (inner.scrollHeight > inner.clientHeight + 1)
                  capped = Math.max(capped, inner.scrollHeight - inner.clientHeight);
              open = true;
              clip = Math.max(
                clip,
                Math.max(0, -rect.top) + Math.max(0, rect.bottom - innerHeight) + capped,
              );
            }
            return open ? innerHeight + clip : 0;
          }
          function measureHeight() {
            heightTimer = undefined;
            if (stopped || !document.body) return;
            if (mockupFit) fillCollapsingRoots(document.body);
            const fit = mockupFit ? measureFitWidth() : 0,
              fitChanged = fit !== fitWidth,
              lift = inlinePreview ? overlayNeed() : 0;
            const body = document.body,
              root = document.documentElement,
              rect = body.getBoundingClientRect(),
              margin = parseFloat(getComputedStyle(body).marginBottom) || 0;
            const reading = Math.max(
              rect.bottom + scrollY + margin,
              rect.top + scrollY + body.scrollHeight + margin,
            );
            const overflow = root.scrollHeight > innerHeight + 1 ? root.scrollHeight : 0;
            if (!overflow && !lift && reading === content && height && !fitChanged) return;
            content = reading;
            const next = Math.max(1, Math.ceil(Math.max(reading, overflow, lift)));
            if (next === height && !fitChanged) return;
            height = next;
            fitWidth = fit;
            parent.postMessage(
              {
                type: 'colab.render.height',
                renderId,
                height,
                ...(mockupFit ? { width: fit } : {}),
              },
              '*',
            );
          }
          let scheme, schemeTimer;
          const swatch = document.createElement('canvas').getContext('2d', {
            willReadFrequently: true,
          });
          function paintedScheme(ctx) {
            document.documentElement.removeAttribute('data-colab-scheme');
            const fills = [document.documentElement, document.body].map((node) => {
              ctx.clearRect(0, 0, 1, 1);
              ctx.fillStyle = '#000';
              ctx.fillStyle = getComputedStyle(node).backgroundColor;
              ctx.fillRect(0, 0, 1, 1);
              return ctx.getImageData(0, 0, 1, 1).data;
            });
            const fill = fills[0][3] > 0 ? fills[0] : fills[1];
            const alpha = fill[3] / 255;
            const lin = (c) => {
              const s = (c * alpha + 255 * (1 - alpha)) / 255;
              return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
            };
            const luminance = 0.2126 * lin(fill[0]) + 0.7152 * lin(fill[1]) + 0.0722 * lin(fill[2]);
            return luminance < 0.179 ? 'dark' : 'light';
          }
          function measureScheme() {
            schemeTimer = undefined;
            if (stopped || !document.body || !swatch) return;
            const next = paintedScheme(swatch);
            if (document.documentElement.hasAttribute('data-colab-design'))
              document.documentElement.dataset.colabScheme = next;
            if (next === scheme) return;
            scheme = next;
            parent.postMessage({ type: 'colab.render.scheme', renderId, scheme }, '*');
          }
          const scheduleScheme = () => {
            if (!stopped && schemeTimer === undefined) schemeTimer = setTimeout(measureScheme, 100);
          };
          const scheduleHeight = () => {
            if (!stopped && heightTimer === undefined) heightTimer = setTimeout(measureHeight, 100);
            scheduleScheme();
          };
          const preventNav = (event) => {
            if (event.type === 'keydown' && event.key !== 'Enter') return;
            const link = event.target instanceof Element ? event.target.closest('a[href]') : null;
            if (link) event.preventDefault();
          };
          document.addEventListener('click', preventNav, true);
          document.addEventListener('auxclick', preventNav, true);
          document.addEventListener('keydown', preventNav, true);
          const onKey = (event) => {
            const editing = event
              .composedPath()
              .some(
                (node) =>
                  node instanceof HTMLElement &&
                  (node.isContentEditable ||
                    !!node.closest('input,textarea,select,[role="textbox"],[role="combobox"]')),
              );
            if (
              !event.isTrusted ||
              event.defaultPrevented ||
              event.isComposing ||
              event.keyCode === 229 ||
              editing ||
              event.repeat ||
              event.altKey ||
              event.shiftKey ||
              event.ctrlKey ||
              event.metaKey
            )
              return;
            if (event.key === 'Escape') {
              event.preventDefault();
              parent.postMessage({ type: 'colab.render.key', renderId, key: 'Escape' }, '*');
            }
          };
          document.addEventListener('keydown', onKey);

          port.onmessage = (event) => {
            if (stopped) return;
            const v = event.data;
            if (!v || typeof v !== 'object' || Array.isArray(v) || v.renderId !== renderId) return;
            if (
              v.type === 'colab.render.theme' &&
              Object.keys(v).length === 3 &&
              (v.theme === 'light' || v.theme === 'dark')
            ) {
              document.documentElement.dataset.theme = v.theme;
              scheduleScheme();
              return;
            }
            if (
              inlinePreview &&
              v.type === 'colab.render.fit' &&
              Object.keys(v).length === 3 &&
              typeof v.fit === 'boolean'
            ) {
              if (v.fit === mockupFit) return;
              mockupFit = v.fit;
              if (mockupFit) document.documentElement.dataset.colabMockupFit = '';
              else delete document.documentElement.dataset.colabMockupFit;
              fitWidth = -1;
              fitGrowths = 0;
              scheduleHeight();
              return;
            }
            if (
              v.type === 'colab.render.images' &&
              Object.keys(v).length === 3 &&
              typeof v.requestId === 'string' &&
              /^[0-9a-f-]{36}$/.test(v.requestId)
            ) {
              configureImages(v.requestId);
              return;
            }
            if (
              v.type === 'colab.render.image' &&
              (Object.keys(v).length === 4 || Object.keys(v).length === 5) &&
              v.requestId === imageRequestId &&
              typeof v.reference === 'string' &&
              images.has(v.reference)
            ) {
              const url =
                typeof v.url === 'string' &&
                /^data:image\\/[a-z0-9.+-]+;base64,[A-Za-z0-9+/=]+$/i.test(v.url)
                  ? v.url
                  : undefined;
              const reason =
                typeof v.reason === 'string' && Object.hasOwn(imageReasons, v.reason)
                  ? v.reason
                  : 'unavailable';
              imageResults.set(v.reference, { url, reason });
              showImage(v.reference);
              scheduleHeight();
              return;
            }
            if (v.type === 'colab.render.block-data') {
              sendBlockData(v);
              return;
            }
            if (
              (v.type === 'colab.render.source' || v.type === 'colab.render.design') &&
              typeof v.requestId === 'string'
            ) {
              port.postMessage({
                type: v.type,
                renderId,
                requestId: v.requestId,
                applied: false,
              });
            }
          };
          port.start();

          const sizeObserver = new ResizeObserver(scheduleHeight);
          const paintObserver = new MutationObserver(scheduleScheme);
          const observer = new MutationObserver((mutations) => {
            if (
              imageRequestId &&
              mutations.some(
                (m) =>
                  (m.type === 'attributes' &&
                    m.attributeName === 'src' &&
                    m.target instanceof Element &&
                    m.target.matches('img[src^="colab-attachment:"]')) ||
                  [...m.addedNodes].some(
                    (node) =>
                      node instanceof Element &&
                      (node.matches('img[src^="colab-attachment:"]') ||
                        node.querySelector('img[src^="colab-attachment:"]')),
                  ),
              )
            )
              configureImages(imageRequestId);
            scheduleHeight();
          });
          addEventListener(
            'load',
            () => {
              observer.observe(document.body, {
                subtree: true,
                childList: true,
                characterData: true,
                attributes: true,
                attributeFilter: ['hidden', 'open', 'data-id', 'style', 'class', 'src'],
              });
              parent.postMessage({ type: 'colab.render.bound', renderId }, '*');
              if (withRuntime) {
                let frames = 0;
                let quiet = 0;
                const painted = () => {
                  quiet = globalThis.__tmtPartsPending > 0 ? 0 : quiet + 1;
                  if (quiet >= 2)
                    parent.postMessage({ type: 'colab.render.settled', renderId }, '*');
                  else if (++frames < 180) requestAnimationFrame(painted);
                };
                requestAnimationFrame(painted);
              }
              sizeObserver.observe(document.documentElement);
              sizeObserver.observe(document.body);
              paintObserver.observe(document.documentElement, {
                attributes: true,
                attributeFilter: ['class', 'style', 'data-theme'],
              });
              paintObserver.observe(document.body, {
                attributes: true,
                attributeFilter: ['class', 'style'],
              });
              measureScheme();
              measureHeight();
            },
            { once: true },
          );
          addEventListener('resize', scheduleHeight);
          addEventListener(
            'pagehide',
            () => {
              stopped = true;
              clearTimeout(heightTimer);
              clearTimeout(schemeTimer);
              sizeObserver.disconnect();
              paintObserver.disconnect();
              observer.disconnect();
              port.close();
              document.removeEventListener('click', preventNav, true);
              document.removeEventListener('auxclick', preventNav, true);
              document.removeEventListener('keydown', preventNav, true);
              document.removeEventListener('keydown', onKey);
              removeEventListener('resize', scheduleHeight);
            },
            { once: true },
          );
        }
${buildRendererBind(dsProseStyle)}
      })();
    </script>
  </body>
</html>
`;
}
