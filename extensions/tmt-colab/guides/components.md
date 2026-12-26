# Page components

Use the samples on an HTML [column page](layout.md). Group related text in one block, and run
`tmt colab page check FILE` before publishing.

## Design system

Scope device previews with `<div data-tmt-ds-scope style="width:390px;height:844px">`. The scope does not replace the page's
release pin. Use `tmt-design-system` for pinned tags. The frame supplies these classes and icons
without network access. The checker reports `unknown-ui-class` and `unknown-icon`.

Section, card and table:

```html
<section class="tmt-ui-section">
  <h2 class="tmt-ui-section-heading" data-variant="label">Checks</h2>
  <div class="tmt-ui-card">
    <div class="tmt-ui-card-head"><h3 class="tmt-ui-card-title">Release</h3></div>
    <table class="tmt-ui-table"><tr><th>Check</th><td>✓ Done</td></tr></table>
  </div>
</section>
```

Actions and a count chip:

```html
<p>
  <button class="tmt-ui-action" data-variant="primary"><span class="tmt-ui-action-label">Approve</span></button>
  <button class="tmt-ui-count-chip" data-tone="attention">Needs you <span class="tmt-ui-count">2</span></button>
</p>
```

Callout:

```html
<div class="tmt-ui-notice" data-tinted data-tone="waiting"><h3 class="tmt-ui-notice-heading">Decide before release</h3></div>
```

Disclosure, field and code:

```html
<details class="tmt-ui-disclosure"><summary>More detail</summary><p>Details</p></details>
<div class="tmt-ui-field"><label class="tmt-ui-field-label" for="note">Note</label><input class="tmt-ui-field-control" id="note"></div>
<p><tmt-icon name="circle-check"></tmt-icon> <code class="tmt-ui-code">tmt colab page check</code></p>
```

## Text

```html
<section><h2>Heading</h2><p>Read <a href="/page/10000000">the plan</a>.</p><ul><li>One</li></ul></section>
```

## Links

Plain `a[href]` links open through the trusted app, without navigating the page's isolated frame.
Use `/page/PAGE_PREFIX` for another page in the same space, optionally followed by `#element-id`.
Use `https://example.com/path` for an outside destination: the app shows its full URL and asks
the reader to Open or Cancel before opening a new tab. Same-page `#element-id` links scroll
inside the page. Do not script `location` changes or `window.open`; direct frame navigation still
stops the preview. Other URL schemes are refused.

## Summary

Use the [section card](#section) for the result and next step.

## Section

```html
<section class="tmt-ui-card" data-gap="tight"><h2 class="tmt-ui-card-title">Finding</h2><p>One topic.</p></section>
```

## Table

The table fills its block; never set a width. Use the [design-system example](#design-system).

## Code

```html
<section>
  <pre><code>tmt colab page check page.html</code></pre>
</section>
```

## State

Write a mark and a word, never colour alone: `●` running, `◆` waiting on the reader, `✓` done,
`✕` failed or blocked, `◌` idle. Colour only the waiting mark, with the starter's `waiting` class
([page-style](page-style.md)); leave the others neutral.

```html
<p><span class="waiting">◆</span> Waiting for your decision</p>
<p>✕ Blocked on the release</p>
```

## Compare

```html
<section class="tmt-ui-card flex flex-wrap gap-4">
  <div class="flex-1"><h3>Now</h3><p>Current behavior.</p></div>
  <div class="flex-1"><h3>After</h3><p>Proposed behavior.</p></div>
</section>
```

## Questions

See [legacy HTML](legacy-html.md#add-grouped-questions) for grouped questions.

## Thread reference

Use `tmt colab threads PAGE --json` to find a thread's exact `writer` and `id` in the
`threads` array. Place those full UUIDs in the inline element:

```html
<tmt-thread-ref data-writer="10000000-0000-4000-8000-000000000001" data-thread="20000000-0000-4000-8000-000000000002"></tmt-thread-ref>
```

Clicking opens the discussion. Element content is ignored; only the two attributes are allowed.

## Review

Copy the markup and registration rules in [reviews](reviews.md) (`tmt colab skill reviews`).

## Images

See [attachments](attachments.md).

```html
<div>
  <img
    src="colab-attachment:9c01aa3e"
    alt="Weekly trend"
    width="640"
    height="360"
    style="max-width: 100%; height: auto"
  />
</div>
```
