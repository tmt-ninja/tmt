# Page runtime

Use React for interactive HTML. The app loads React 19, htm and curated Lucide icons with no network
or build step. For utilities, see [page style](page-style.md#tailwind-utilities).

## Ask for React

Put one marker in the page. The first `meta` with this name decides; its tokens are separated by
ASCII whitespace and `react` loads React (`tailwind` is still accepted and adds nothing; other tokens
are ignored):

```html
<meta name="tmt-colab-runtime" content="react" />
```

Without `react`, `tmt` does not exist.

## Script

Everything is on one global, `tmt`. There is no JSX, Babel or import: `html` is htm bound to React,
so components are tagged templates, and `{...}` values are escaped like React text.

```html
<meta name="tmt-colab-runtime" content="react" />
<div id="app"></div>
<script>
  const { React, createRoot, html, icons } = tmt;
  const projects = [['Build', 'text-working'], ['Review', 'text-waiting'], ['Deploy', 'text-blocked']];
  function App() {
    const [query, setQuery] = React.useState('');
    const matches = projects.filter(([name]) => name.toLowerCase().includes(query.toLowerCase()));
    return html`
      <section class="flex flex-col gap-4">
        <label><${icons.Search} aria-label="Search" /> <input placeholder="Filter" value=${query} onInput=${(e) => setQuery(e.target.value)} /></label>
        <ul>${matches.map(([name, tone]) => html`<li key=${name} class=${tone}>${name}</li>`)}</ul>
      </section>
    `;
  }
  createRoot(document.getElementById('app')).render(html`<${App} />`);
</script>
```

Use ordinary React: `useState`, `useEffect`, `useMemo`, keys on lists. Mount into an element you
write; do not replace `body`. Keep the page's data in the script or in attributes: the frame has
no network, forms or storage.

## Look

Tailwind's utility classes and the token theme work as on every page: read
[page-style](page-style.md#tailwind-utilities) (`tmt colab skill page-style`). A React page also gets
Tailwind's reset (preflight), so set list markers, heading sizes and margins with classes.

A page frame is as tall as the page, so `position: fixed` with `inset: 0` covers the whole page,
not the screen. Design-system dialogs and sheets already open where the reader is. For your own
modal, place it in the part on screen with `top: var(--tmt-ui-viewport-top, 0)` and
`height: var(--tmt-ui-viewport-height, 100vh)`. For the same reason, never size content in the
page's flow with `vh` or `dvh`: it grows with the page, and the app falls back to scrolling inside
the frame.

On a `column` or `full` page, the app sets the width and gaps ([layout](layout.md)); do not set your own
page width, margin or block gap. Do not add a header, product mark or sticky bar.

## Icons

List icons with `Object.keys(tmt.icons)`. Use `<${icons.Check} />`; give it an accessible name
when it carries meaning.

## Never

- No CDN, `<script src>`, `@import`, font or stylesheet links: the frame denies all network access
  and the page would show nothing.
- No `import` or `require`; no `eval` or `new Function`.
- No second copy of React or Tailwind in the page.
- Do not copy the runtime into the page source; the marker is the only thing the page carries.
