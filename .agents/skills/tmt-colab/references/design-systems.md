# Design-system ownership

Space-defined systems are `tmt:design-system` page trees: configuration and
components are page content, and published bundles are release attachments.
`design/systems/compiler.mjs` owns compilation and validation. The app's
`design-system.ts` resolves a page's draft-following or release-locked pin;
a mockup block's stages render in scopes as tall as their content (#7244).
[The compiler's `checkElements`](../../../../design/systems/compiler.mjs) and the
[Go page check](../../../../go/internal/adapters/colab/pagecheck/design.go) validate
design components against the same rules. The [catalog and vector tests](../../../../go/internal/adapters/colab/pagecheck/design_test.go)
check the Go implementation against `finding-texts.json` and `design-component-check-v1.json`.
`design-system-pages.ts` reads and compiles those page trees for a page;
`design-system-changes.ts` and `design-system-ui.tsx` own creating, publishing and
presenting them, and load with the Design route. `design-frame.ts` holds the styles
and script a frame draws a system with, as a late chunk: keep both out of the
modules the first paint imports, which `verify-runtime.mjs` caps.

[The Go CLI](../../../../go/internal/colabcmd/design.go) implements read-only
`tmt colab design` queries. The built-in GUI
bundle ships with the executable and app. Design draws it from the shipped bundle
and docs navigation through `design-built-in.ts`; opening Design does not create
or update a mirrored page tree. The first Comment or Chat creates a discussion
page for that docs key, and later visits reuse it. Design continues to draw the
shipped source rather than the discussion page's stored copy. A space's own
matching system takes precedence in CLI queries.

The page runtime exposes declared browser-ui parts from layered, content-hashed
chunks; the parent sends a page only the chunks its verified components declare
(`runtime-chunks.ts`, `page-runtime.ts`). Runtime 5 library declarations and exact version admission
are defined by the [Colab contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#design-systems-from-the-command-line-5921).
Page-level modals fit the visible band
the parent sends the frame (`renderer.ts`, `page-frame.css`); a mockup stage keeps
its own box. Live page lists stay in trusted parent chrome. Work-bundle data requires proven owner-only authorship,
and unproven baselines fail closed. The Colab contract owns admission; the
runtime and parent-view code implement it without giving author frames independent
data access or routing authority.

Shared browser components and token generation have one owner in
[the presentation leaf](../../../../design/browser-ui/README.md), reached through
[tmt-design](../../tmt-design/SKILL.md). Colab consumes that output; it does not
copy its implementation. The Colab contract owns pin and bundle behavior.

TerminalFrame renders in TypeScript in the pinned UI chunk. Run
`test/terminal-frame.test.ts` in the Colab app. It expands the frozen
`terminal-frame-assets/terminal-frame.json` and compares registry, grids, hits
and errors byte for byte. The fixture header names the Rust source checkout,
WASM digest and original command. The recording script is historical and can
be read at commit `3ccb8a81a753`. Never generate expected bytes from TypeScript.
Get TUI approval of the decoded delta before any fixture change. Regenerate
`runtime-pin.json` with the runtime verifier whenever the bundle changes.
