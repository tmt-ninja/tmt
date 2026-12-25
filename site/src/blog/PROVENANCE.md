# Visual source

The Journal and the team site look like a workshop made of cut paper, run by seven black
cats (owner's choice of concept C on 22 December 2026, and of the seven cats the same day).
Everything visible was drawn for this site by the Marketing squad as flat vector shapes; no
stock art, icon set or third-party illustration is used. Studies made with an image tool
served as pose references and were redrawn by hand. The way to draw more of it is the
[tmt-blog skill](../../../.agents/skills/tmt-blog/SKILL.md).

- Palette: stock `#c2c8c8`, paper `#f4f4ee`, bright paper `#fffef8`, ink `#16191b`, greys
  `#969b9b` and `#505556`, red `#f23b24` with fold `#a92119`.
- `workshop/`: the cart with its cat, the belt, the numbered objects, the till receipt, the
  wordmark and the house of the team site.
- `motion/data/`: films of the same drawings, compiled by `motion/compile.mjs` from the
  squad's own Lottie exports. The player is our own code; no Lottie runtime ships.
- `site/src/blog/mark.svg` is the hand-built Wrapped ninja selected by Ben for #5945.
  Its hood, rounded terminal prompt, oval face and scarf were redrawn from the
  selected image-generation concept and refined in the shared Colab page. The
  fixed rice-paper fill makes the external SVG visible on the dark blog header.
  Its square viewBox adds the equivalent of #5979's 11.5-unit inset around a
  73-unit artwork viewport in a 96-unit tile (Ben's 12% choice, #5983). The
  underlying paths are unchanged; the 30px header matches the product mark.
  SHA-256: `517aa33d0e80920faf50c6343d86838d9fd155d3add49a4aa1c4fb8c84eb4188`.
- `site/src/blog/favicon.png` is a raster rendering of the same mark on a black
  rounded square, used for both the tab and touch icon. It is rendered at
  192×192 from the padded SVG, with no additional inset and a 51.2px corner
  radius, matching the product tile's 25.6-unit radius in a 96-unit viewport.
  SHA-256: `8b662538017fa34c69e109f378bdbde407dce938bc5ac6bef8ddb81e2378a5a0`.
- `site/src/blog/og.png` is the 1200×630 link-preview card of the team site, the Journal home
  and the topic pages. `site/src/blog/share/<slug>.png` is the card of one story: its title,
  date and opening picture. They replaced the black cards of the earlier look in December 2026.
  SHA-256 of `og.png`: `58ef80000a2ac11db8e7b9c7149aa85fbb8c501935b693a1efb7c0d27debb14b`. Story cards:
  - `codex-100k-tokens-after-compaction.png`: `9c899c69f24e9f38a801e8879b24c505460b2aef295a8deb8dfe20946aa08aa4`
  - `gpt-6-3-astra-first-34-hours.png`: `840fd1933d2a8ccbd7cab66fc115b1e4f32a5f0b6feb10dd84902646d75fa031`
  - `gpt-6-3-astra-usage-cut-200-plan.png`: `83a2b8cd84b5b9df7481f00a1560fecb53544e4fd0f22411aec8e0747bd23b54`
  - `half-the-token-price.png`: `083ee8d3a0f66c0fd66df4a22cb9d276cbec3629343c5f9dd745dc1322454b81`
  - `hello-from-tmt.png`: `8c44442d004c9526582940bd72f650711f48afb873aee9e984346ee48a03a18e`
  - `opus-sonnet-or-astra.png`: `fb39fa8cb87d895063f55b5a7a546d0cddca240fd5545c2db69d9d9d049e0253`
  - `shugyo-week-1.png`: `9a21125de21cedd8cb8c23997f9567b9bbb74926e83a0e6d31bcaeba4014d319`
  - `small-prs-and-agent-reviewers.png`: `2b016632ce5286ad850619fdab5fafd1bdf7bdfdf89c92a5d5aa9ec445c6aee2`
  - `we-deleted-our-agents-instructions.png`: `71b225f9e9fc7e02adcc74ca6720e83a27628ddeeb0f552a7728216b2fa339d3`
  - `we-merged-84-percent-more-pull-requests.png`: `d28984e2f6bb5db800aaf34349250a8f819d4fd488f59018b51010ac5c5360fd`
  - `what-one-percent-buys-after-october.png`: `b0ec46d0cf03e2ea4535043250c2f777b8741d137dc631c12ce9604b28e5b52b`
  - `what-one-percent-buys-two-reset-weeks.png`: `d952471ecdb4670cca09c81b3612a29a181ed15f2bf75fb496cc6e018e766acd`
  - `what-one-percent-buys.png`: `8d5c4683e50c73e423292371230f6206043dd6b3b801a37d4e8e0ae7e97d79cd`
  - `when-should-you-wake-an-agent.png`: `f1b0f008e1d8013cad350f341ff2a89e44581d3e3181c2b435a547443d901baa`

The Colab landing loads canonical design tokens but uses its own layout CSS, and it shares
the prefixed chrome tokens with Home. The blog and team site use neither. Builds never fetch
another repository.

Upstream TMT source is MIT licensed. See LICENSE for the retained notice.
