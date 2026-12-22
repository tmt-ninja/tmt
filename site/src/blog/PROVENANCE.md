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
  SHA-256 of `og.png`: `dceaf997b4d51a459c00dee82f342ec2ff2708cf4e7c787689c912f1215c3eed`. Story cards:
  - `codex-100k-tokens-after-compaction.png`: `1fb23a8dc24536ff0c1f83b63392077e66e5bb5cceaf3bcff06e31da7cb5a70c`
  - `gpt-6-3-astra-first-34-hours.png`: `a8bac88b24cb8200326b8d6b9eb4c5c702ba2354610ad77d6f593cf655f8faec`
  - `gpt-6-3-astra-usage-cut-200-plan.png`: `e799acb56aa7d8c7186fa7a81580cd04c6a0c6b700030064d52dc71a33e2fdcb`
  - `half-the-token-price.png`: `d4ad17ac547e24e35a161bd0a1244cf63578f11c9baf3df9b110323c64ce7cfc`
  - `hello-from-tmt.png`: `9ef2ea31d443d3fefd89d7ab93edcbf5d874f89f38cee72afbbe98745be8c55c`
  - `shugyo-week-1.png`: `f843456400ff8eb0f24cc6ccd9f2304e36835858b0b55cd40857eba774037c26`
  - `small-prs-and-agent-reviewers.png`: `9121f985a1a4d14322af8fe9fccf5efca5cbc106f28a92fc0363616b85dfc0ff`
  - `what-one-percent-buys-after-october.png`: `9102b80b443cb37262834c1102b1e5eed90b39d649af0592fde9f3f7ff67fd58`
  - `what-one-percent-buys-two-reset-weeks.png`: `8b2ccd008bac0e2bdca7c6f9f1f587a5cb71392e2fe4ac13c516c69855f90a7c`
  - `what-one-percent-buys.png`: `ec0262b9717825504b2c1f3d23e46073fb218f7f9b5f07e04ec0cfa9d5214097`
  - `when-should-you-wake-an-agent.png`: `daef30c56e0abe268fbed2984df4d38edf9c034c674d17d6699e51d2c5d293f8`

The Colab landing loads canonical design tokens but uses its own layout CSS, and it shares
the prefixed chrome tokens with Home. The blog and team site use neither. Builds never fetch
another repository.

Upstream TMT source is MIT licensed. See LICENSE for the retained notice.
