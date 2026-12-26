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
                (Object.hasOwn(value, 'mockupFit') ? 1 : 0) +
                (Object.hasOwn(value, 'sheet') ? 1 : 0) ||
            (Object.hasOwn(value, 'sheet') && value.sheet !== true) ||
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
              value.sheet === true,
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
 * Slim opaque mockup shell (`public/mockup-renderer.html`, #8064). Everything it shares with
 * `renderer.html` is taken from that file's FRAME regions (helpers, install setup, images, height,
 * fit and scheme, link forwarding, parent messages) and from the bind above, so the two shells
 * have one owner. What is written here is only what the slim shell leaves out of a page frame:
 * no page UI, morph, annotations, selection, outline or questions.
 */
export function buildMockupRendererHtml({ regions, colabFramePrefix, frameStyle, dsProseStyle }) {
  return `<!doctype html>
<!-- Generated by scripts/generate-renderer-style.mjs from renderer.html and scripts/renderer-bind.mjs; do not edit by hand. -->
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <title>Work mockup renderer</title>
  </head>
  <body>
    <script>
      // Slim opaque mockup renderer (#8064): a page frame without the page machinery. It grants no
      // application authority.
      (() => {
${regions.helpers}
${regions.setup}
          // What a page frame keeps for its annotations and morph; a mockup has none of them.
          let stopped = false;
          const frameNode = (tag) => document.createElement(tag);
          const resolve = () => {};
          const applySource = () => false;
          const scheduleUpdateGeometry = () => {
            clearTimeout(heightTimer);
            measureHeight();
          };
          const baseStyle = document.createElement('style');
          baseStyle.textContent =
            ${literal(colabFramePrefix)};
          document.head.append(baseStyle);
          const frameSheet = document.createElement('style');
          frameSheet.textContent =
            ${literal(frameStyle)};
          document.head.append(frameSheet);
${regions.core}
${regions.links}
${regions.messages}
          document.addEventListener('click', anchor, true);
          document.addEventListener('auxclick', anchor, true);
          document.addEventListener('keydown', anchor, true);
          // Escape leaves a full-screen mockup, as it does on a page frame.
          const onKey = (event) => {
            if (
              !event.isTrusted ||
              event.defaultPrevented ||
              event.isComposing ||
              event.keyCode === 229 ||
              event.repeat ||
              event.altKey ||
              event.shiftKey ||
              event.ctrlKey ||
              event.metaKey ||
              event.key !== 'Escape' ||
              event
                .composedPath()
                .some(
                  (node) =>
                    node instanceof HTMLElement &&
                    (node.isContentEditable ||
                      !!node.closest('input,textarea,select,[role="textbox"],[role="combobox"]')),
                )
            )
              return;
            event.preventDefault();
            parent.postMessage({ type: 'colab.render.key', renderId, key: 'Escape' }, '*');
          };
          document.addEventListener('keydown', onKey);
          port.onmessage = (event) => {
            frameMessage(event.data);
          };
          port.start();
          const sizeObserver = new ResizeObserver(scheduleHeight);
          const paintObserver = new MutationObserver(scheduleScheme);
          matchMedia('(prefers-color-scheme: dark)').addEventListener('change', scheduleScheme);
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
            edited = true;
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
          addEventListener('resize', frameResized);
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
              document.removeEventListener('click', anchor, true);
              document.removeEventListener('auxclick', anchor, true);
              document.removeEventListener('keydown', anchor, true);
              document.removeEventListener('keydown', onKey);
              removeEventListener('resize', frameResized);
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
