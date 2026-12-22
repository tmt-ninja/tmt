# Visual source

The blog consumes the shared TMT browser token and editorial package entries.
The document pins the dark scheme: ink paper, rice-paper text and muted text come
from `--tmt-ui-*` semantic roles. Blog-only tone uses the shared accent role
for the ninja accent and highlighter, and a blend of text/secondary for summaries.
Fonts, the type ramp, prose, tables, figures, code and tags come from
`@tmt/browser-ui/static.css` and `@tmt/browser-ui/editorial.css`; no Colab application
code is imported. Blog-only post title/body metrics retain the larger reading tone
listed in the site README where the shared ramp has no exact match. The original
template's source references below record its origin.

Source repository: https://github.com/pj-tmt/tmt

Verified original Colab source commit: `2981a7ba178cc60c35a8c42445f11377e1e4b205`.

- `site/src/colab/colab-landing.css`, last path change
  `031b1569c427515a0e4876930a9fce04f13a2acd`.
  SHA-256: `6e94873a76261684a11a65320213e241781e45f07518a3eb9e766c5ddb845cb0`.
- The original neutral palette was inherited by that landing from `site/src/styles.css`, last
  path change `4f76003de96c1d7b1c536860769f6cdb231509fe`.
  SHA-256 at the verified main commit:
  `78b3fa6af5145b568ef907948d25faea8d617f520f3900ec346d26c74e047619`.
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
- `site/src/blog/og.png` is the 1200×630 link-preview card for every blog page:
  the earlier team icon beside the journal title, description and `tmt.ninja/blog`,
  in the black-only palette with a red top rule, rendered once in headless Chromium.
  SHA-256: `2ae614b15dd9f28246226093116795330bd19dcdf1457d701ce6486e1948b07a`.
- `site/src/blog/share/<slug>.png` is an optional 1200×630 card for one article,
  used instead of `og.png` on that article's pages. `what-one-percent-buys.png`
  charts that article's published dollars per 1% for 27 September to 30 October 2026
  (Ultra, formerly Max 20x, $26–35; Max 5x ~$17; Codex Pro 200 $9.7; Pro 100 $9.5)
  in the same palette.
  SHA-256: `356b46f2f0749757269e8c6fb83cf0c159f8685f76c69a1161cec38c05956658`.
  `shugyo-week-1.png` plots that article's Claude weekly allowance for 28 October to
  3 November 2026 with its Sunday forecast fork and "30% → 12%" in the same palette.
  SHA-256: `2de8fcaace675f4c4a46c2c51831d992b4177c63c657e849442143363b4fef9b`.
  `half-the-token-price.png` charts that article's high-effort Terra ÷ Sol ratios for
  23–30 October 2026 (2.9× tokens per line, 3.9× lead fixes, 1.0× dollars per
  1,000 lines) in the same palette.
  SHA-256: `3a504e07330556580e3d3b76d51788c1f6264bbe85424453233645476f5c74f5`.
  `when-should-you-wake-an-agent.png` is the owner-selected dot plot (B) of
  1,364 messages, 1,005 deliveries and 126 estimated wake-ups avoided in 24 hours,
  rendered from the article's Colab proposal using the journal mark and palette.
  SHA-256: `1c8ac89af8ff836796b5b7095bf9acf6ce1ba39815d359318916483500eae4e7`.
  `small-prs-and-agent-reviewers.png` charts that article's before/after ratios for
  17–30 October against 1–15 November 2026 (reviews per ticket 1.30 → 1.02, CI runs
  per ticket 1.44 → 1.23, reviews per 1,000 lines 1.84 → 1.29) under the headline Ben
  chose on 29 November 2026, "What did bundling PRs improve?", in the same palette.
  SHA-256: `aeb22c8eeb53b75168338f270bb288a61bce336e5778ffea8168b1de082841e5`.
  `what-one-percent-buys-two-reset-weeks.png` charts that article's API-equivalent
  dollars per 1% for 25 November to 9 December 2026 (Claude Ultra 11/25 $34.29,
  12/02 pre/post reset $34.04 / $34.66; Codex Pro Lite 11/25 Windows B–D $5.46–5.54,
  12/02 full $5.30 into paid credits 12/06) in the same palette, approved by Ben on
  Colab page `d535a817` (W-323) on 12 December 2026.
  SHA-256: `15abe72ed00cb51ec8e077cab32ddd5233156c7fb8238a36a87c736b402295d4`.
  `gpt-6-3-astra-first-34-hours.png` is the owner-selected three-number card
  (Option B) for the first 34 hours on GPT-6.3 Astra over a $100 Pro Lite plan
  ($11.61 per 1%, 2.2× last week's Sol 6.2 rate, 50% of the weekly limit used
  with a 50% vs 20.2% elapsed bar), approved by Ben on Colab page `885eb4c6`
  on 13 December 2026.
  SHA-256: `3c4076177d9940198fcaa5f1984b8a06488b42abe7053b0e85976eb92fd72ac8`.
  `gpt-6-3-astra-usage-cut-200-plan.png` compares the December 13 launch
  reading (2.2×) with the December 18 audit (2.1×) against the December 2 Sol
  baseline of $5.30 per point, assuming twice the allowance on Pro 200.
  Ben approved the red and black card and article previews on 19 December
  2026 before import from Colab page `ff9ec14b` (W-424).
  SHA-256: `885952bdbc15d8464d6ef1d24e1c80ffd4008d52fd4de522f2da13a07b253366`.
  `codex-100k-tokens-after-compaction.png` shows the first request after
  compaction in two Codex sessions of different ages (102,189 input tokens at
  18 days and 27,552 at 35 hours). Ben chose the window bars and approved
  the interim post on 20 December 2026 before import from Colab page
  `f9b93a74` (W-426).
  SHA-256: `bb7f94ddb82ab51f9c0edb3733f994546e6a6382055a0299fbf1cc3d97420469`.

The owner-approved blog home mock (1 November 2026, #5908) supplies the shared
sticky header/footer, index questions, statistics and date/article/key-number rows.
The selected Wrapped mark replaces the earlier team tile in the blog header.
Product and Colab navigation is configured but hidden until those destinations
are published, by the lead's explicit decision.
The owner-supplied X handle links to `https://x.com/tmtTofu` as “Follow on X”.
The committed `stats.json` snapshot is refreshed by `stats-update.mjs` (see the
site README); build-time validation does not query host activity.

The landing loads canonical design tokens but uses its own layout CSS. Shared
site chrome exposes its own prefixed CSS tokens with site-color fallbacks; blog
article typography uses the shared editorial layer with its dark scheme pinned and
the documented larger post title/body reading tone.
These are committed local adaptations; builds never fetch the product repository.

Upstream TMT source is MIT licensed. See LICENSE for the retained notice.
