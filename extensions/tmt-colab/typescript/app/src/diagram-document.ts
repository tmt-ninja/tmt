/**
 * The document Mermaid draws in. Mermaid puts each text it measures into the document it runs in,
 * and each measuring makes the browser bring that document's style and layout up to date. In the
 * page that work grows with the page, so a drawing gets a small document of its own (#9083).
 *
 * The build gives Mermaid's modules and d3-selection this binding under the name `document`
 * (`mermaidFiveKinds` in vite.config.ts).
 */
export let drawingDocument: Document = document;

/** Runs `draw` with an empty document of its own, which is gone afterwards. One at a time: the
 * binding is shared. `font` is the page's own, which a drawing in the page inherited. */
export async function inOwnDocument<T>(font: string, draw: () => Promise<T>): Promise<T> {
  const frame = document.createElement('iframe');
  frame.tabIndex = -1;
  frame.setAttribute('aria-hidden', 'true');
  // Rendered, or nothing in it has a size; never seen and never in the way. One width whatever the
  // window's: a Gantt chart measures its texts scaled to it, twice its own 720 px here.
  const { style } = frame;
  style.position = 'fixed';
  style.inset = '0 auto auto 0';
  style.width = '1440px';
  style.height = '1000px';
  style.border = '0';
  style.visibility = 'hidden';
  style.pointerEvents = 'none';
  document.body.append(frame);
  try {
    const own = frame.contentDocument!;
    // An empty frame is in quirks mode, the page is not.
    own.open();
    own.write('<!doctype html><title></title><body></body>');
    own.close();
    // The language chooses the font for a script the page's own does not hold.
    own.documentElement.lang = document.documentElement.lang;
    own.body.style.margin = '0';
    own.body.style.font = font;
    drawingDocument = own;
    return await draw();
  } finally {
    drawingDocument = document;
    frame.remove();
  }
}
